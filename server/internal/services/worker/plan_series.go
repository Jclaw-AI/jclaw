package worker

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"
)

func planSeriesID(rec TaskRecord) string {
	if sid := strings.TrimSpace(stringFromAny(rec.Metadata["series_id"])); sid != "" {
		return sid
	}
	return rec.ID
}

func isoWeekOf(t time.Time) string {
	y, wk := t.ISOWeek()
	return fmt.Sprintf("%d-W%02d", y, wk)
}

func (s *Service) restDayReason(ctx context.Context, d time.Time, country string) string {
	ds := d.Format("2006-01-02")
	if s.calendarIsMakeupWorkday(ctx, ds, country) {
		return ""
	}
	switch d.Weekday() {
	case time.Saturday, time.Sunday:
		return "周末"
	}
	if hol := s.holidaysInRange(ctx, ds, ds, country); len(hol) > 0 {
		if name := hol[ds]; name != "" {
			return "节假日（" + name + "）"
		}
		return "节假日"
	}
	return ""
}

func (s *Service) handlePlanSettleContinue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	actor := normalizeUsername(identity.Username)
	body := readOptionalJSONMap(r)
	id := strings.TrimSpace(stringFrom(body, "id"))
	continueDate := strings.TrimSpace(stringFrom(body, "continue_date"))
	continueHours := floatFromBody(body, "continue_hours")
	actualHours := floatFromBody(body, "actual_hours")
	phaseNote := truncateRunes(strings.TrimSpace(stringFrom(body, "phase_note")), 2000)
	allowRestDay := boolFromAny(body["allow_rest_day"])
	if id == "" || continueDate == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "id 和 continue_date 必填"})
		return
	}
	if continueHours <= 0 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "continue_hours 必须大于 0"})
		return
	}

	rec, found, err := s.tasks.Get(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found || !isPlanItem(rec) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "计划项不存在"})
		return
	}
	owner := planItemOwner(rec)
	if !s.canManagePlanOf(r, actor, owner) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "无权结算该成员的计划项"})
		return
	}
	expectedVersionRaw := strings.TrimSpace(stringFrom(body, "expected_version"))
	expectedVersion := rec.UpdatedAt.UTC()
	if expectedVersionRaw != "" {
		var versionErr error
		expectedVersion, versionErr = time.Parse(time.RFC3339Nano, expectedVersionRaw)
		if versionErr != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": "expected_version 必须是 RFC3339 时间"})
			return
		}
	}
	expectedVersionRaw = expectedVersion.UTC().Format(time.RFC3339Nano)
	idempotencyKey := strings.TrimSpace(stringFrom(body, "idempotency_key"))
	if len(idempotencyKey) > 200 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "idempotency_key 最长 200 字符"})
		return
	}

	loc := workerLocation()
	cd, perr := time.ParseInLocation("2006-01-02", continueDate, loc)
	if perr != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": "continue_date 格式应为 YYYY-MM-DD"})
		return
	}
	digest := planSettleRequestDigest(id, expectedVersionRaw, continueDate, continueHours, actualHours, phaseNote, allowRestDay)
	if idempotencyKey == "" {

		idempotencyKey = "legacy:" + digest
	}
	command := planSettleContinueCommand{
		SourceID: id, Actor: actor, ExpectedOwner: owner,
		IdempotencyKey: idempotencyKey, RequestDigest: digest, ExpectedVersion: expectedVersion,
		ContinueDate: continueDate, ContinueHours: continueHours, ActualHours: actualHours,
		PhaseNote: phaseNote,
	}
	replay, replayFound, replayErr := s.lookupSettleContinueReplay(r.Context(), command)
	if replayErr != nil {
		var domainErr *planSettleDomainError
		if errors.As(replayErr, &domainErr) {
			writeJSON(w, http.StatusOK, map[string]any{"error": domainErr.Message})
		} else {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": replayErr.Error()})
		}
		return
	}
	if replayFound {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "replayed": true,
			"settled": planItemView(replay.Settled), "next": planItemView(replay.Next),
		})
		return
	}

	todayStr := time.Now().In(loc).Format("2006-01-02")
	if continueDate < todayStr {
		writeJSON(w, http.StatusOK, map[string]any{"error": "续做日不能早于今天"})
		return
	}
	country := s.countryOf(r.Context(), owner)
	if !allowRestDay {
		if reason := s.restDayReason(r.Context(), cd, country); reason != "" {
			writeJSON(w, http.StatusOK, map[string]any{
				"error":    "续做日 " + continueDate + " 是" + reason + "，请改到工作日（或显式允许休息日补活）",
				"rest_day": true,
				"reason":   reason,
			})
			return
		}
	}

	maxRollovers := s.config.PlanMaxRollovers
	if maxRollovers <= 0 {
		maxRollovers = 1
	}
	capRatio := s.config.PlanChainCapRatio
	if capRatio <= 0 {
		capRatio = 1.0
	}
	command.MaxRollovers = maxRollovers
	command.CapRatio = capRatio
	result, err := s.settleContinueAtomic(r.Context(), command)
	if err != nil {
		var domainErr *planSettleDomainError
		if errors.As(err, &domainErr) {
			payload := map[string]any{"error": domainErr.Message}
			if domainErr.Limit {
				payload["remaining_hours"] = domainErr.Remaining
				payload["limit"] = true
			}
			writeJSON(w, http.StatusOK, payload)
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !result.Replayed {
		s.scheduleTaskVoiceRemindersBestEffort(r.Context(), result.Next)
	}

	s.recomputePlanTimeline(r.Context(), owner, time.Now().UTC(), nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "replayed": result.Replayed,
		"settled": planItemView(result.Settled),
		"next":    planItemView(result.Next),
	})
}

func rolledOverBackfillTargets(items []TaskRecord) []string {
	continued := map[string]struct{}{}
	for _, r := range items {
		if cf := strings.TrimSpace(stringFromAny(r.Metadata["continues_from"])); cf != "" {
			continued[cf] = struct{}{}
		}
	}
	targets := []string{}
	for _, r := range items {
		if !strings.EqualFold(r.Status, "done") {
			continue
		}
		if boolFromAny(r.Metadata["rolled_over"]) {
			continue
		}
		if _, ok := continued[r.ID]; ok {
			targets = append(targets, r.ID)
		}
	}
	return targets
}

func (s *Service) backfillRolledOverOnce(ctx context.Context) {
	if s.tasks == nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	result, err := s.queryTasksReported(cctx, "rolled-over-backfill", TaskQuery{PlanOnly: true})
	recs := result.Records
	if err != nil {
		log.Printf("worker rolled_over backfill: list failed: %v", err)
		return
	}
	plan := make([]TaskRecord, 0, len(recs))
	for _, r := range recs {
		if isPlanItem(r) {
			plan = append(plan, r)
		}
	}
	targets := rolledOverBackfillTargets(plan)
	if len(targets) == 0 {
		return
	}
	patched := 0
	for _, id := range targets {
		if _, _, err := s.tasks.Update(cctx, id, map[string]any{"rolled_over": true}); err != nil {
			log.Printf("worker rolled_over backfill: patch %s failed: %v", id, err)
			continue
		}
		patched++
	}
	log.Printf("[worker] rolled_over backfill: 补了 %d/%d 条历史续做块(阶段完成)", patched, len(targets))
}

func (s *Service) handlePlanWorkload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	actor := normalizeUsername(identity.Username)
	user := normalizeUsername(firstString(r.URL.Query().Get("user"), actor))

	if user != actor {
		visible, _, err := s.teamVisibleUsernames(actor)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if _, ok := visible[user]; !ok {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "无权查看该成员工时"})
			return
		}
	}
	from := strings.TrimSpace(r.URL.Query().Get("from"))
	to := strings.TrimSpace(r.URL.Query().Get("to"))

	items, err := s.planItemsForUserWeek(r.Context(), user, "")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	type seriesAgg struct {
		title, owner        string
		actual, estimate    float64
		chunks              int
		firstDate, lastDate string
		hasOpen, inRange    bool
	}
	bySeries := map[string]*seriesAgg{}
	order := []string{}
	for _, rec := range items {
		sid := planSeriesID(rec)
		a := bySeries[sid]
		if a == nil {
			a = &seriesAgg{title: rec.Title, owner: planItemOwner(rec)}
			bySeries[sid] = a
			order = append(order, sid)
		}
		est := planEstimateHours(rec.Metadata)
		act := numFromAny(rec.Metadata["actual_hours"])
		if act <= 0 {
			act = est
		}
		a.estimate += est
		a.actual += act
		a.chunks++
		if pd := stringFromAny(rec.Metadata["plan_date"]); pd != "" {
			if a.firstDate == "" || pd < a.firstDate {
				a.firstDate = pd
			}
			if pd > a.lastDate {
				a.lastDate = pd
			}
			if (from == "" || pd >= from) && (to == "" || pd <= to) {
				a.inRange = true
			}
		}
		if !strings.EqualFold(rec.Status, "done") {
			a.hasOpen = true
		}
	}

	series := []map[string]any{}
	for _, sid := range order {
		a := bySeries[sid]
		if (from != "" || to != "") && !a.inRange {
			continue
		}
		series = append(series, map[string]any{
			"series_id":            sid,
			"title":                a.title,
			"owner":                a.owner,
			"total_actual_hours":   round1(a.actual),
			"total_estimate_hours": round1(a.estimate),
			"chunks":               a.chunks,
			"first_date":           a.firstDate,
			"last_date":            a.lastDate,
			"closed":               !a.hasOpen,
		})
	}
	sort.Slice(series, func(i, j int) bool {
		fi, fj := stringFromAny(series[i]["first_date"]), stringFromAny(series[j]["first_date"])
		if fi != fj {
			return fi > fj
		}
		return stringFromAny(series[i]["series_id"]) < stringFromAny(series[j]["series_id"])
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": user, "from": from, "to": to, "series": series})
}
