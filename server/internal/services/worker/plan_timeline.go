package worker

import (
	"context"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

const planTimelineDefaultHours = 1.0

func planTimelineLocation(country string) *time.Location {
	if strings.EqualFold(strings.TrimSpace(country), "CN") {
		if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil {
			return loc
		}
	}
	if loc, err := time.LoadLocation("Asia/Tokyo"); err == nil {
		return loc
	}
	return time.FixedZone("JST", 9*60*60)
}

func roundUp5(t time.Time) time.Time {
	t = t.Truncate(time.Minute)
	if m := t.Minute() % 5; m != 0 {
		t = t.Add(time.Duration(5-m) * time.Minute)
	}
	return t
}

type planTimelineItem struct {
	rec      TaskRecord
	dayOrder int
	hasOrder bool
	hours    float64
}

type planTimelineAnchor struct {
	start time.Time
	end   time.Time
}

func (s *Service) recomputePlanTimeline(ctx context.Context, user string, now time.Time, recs []TaskRecord) {
	user = normalizeUsername(user)
	if user == "" {
		return
	}
	if recs == nil {

		loaded, err := s.planItemsNarrowed(ctx, "plan-timeline", user, "", false, planDateAround(now))
		if err != nil {
			return
		}
		recs = loaded
	}
	country := s.countryOf(ctx, user)
	loc := planTimelineLocation(country)
	policy := dailyPlannerPolicyForLocation(loc)
	nowLocal := now.In(loc)
	today := nowLocal.Format("2006-01-02")

	items := planTimelineItemsForDay(recs, user, today)
	if len(items) == 0 {
		return
	}
	anchors := planTimelineAnchorsForDay(recs, user, today, loc)

	dayStart := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), policy.WorkStart, 0, 0, 0, loc)
	workEnd := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), policy.WorkEnd, 0, 0, 0, loc)
	lunchStart := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), policy.LunchStart, 0, 0, 0, loc)
	lunchEnd := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), policy.LunchEnd, 0, 0, 0, loc)

	cursor := dayStart

	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.hasOrder != b.hasOrder {
			return a.hasOrder
		}
		if a.hasOrder && b.hasOrder && a.dayOrder != b.dayOrder {
			return a.dayOrder < b.dayOrder
		}
		aHigh := strings.EqualFold(stringFromAny(a.rec.Metadata["value_level"]), "high")
		bHigh := strings.EqualFold(stringFromAny(b.rec.Metadata["value_level"]), "high")
		if aHigh != bHigh {
			return aHigh
		}
		return a.rec.CreatedAt.Before(b.rec.CreatedAt)
	})

	overflowed := []string{}
	for _, it := range items {
		dur := time.Duration(it.hours * float64(time.Hour))
		allowOT := boolFromAny(it.rec.Metadata["slot_allow_overtime"])

		start, end := nextPlanTimelineSlot(cursor, dur, lunchStart, lunchEnd, anchors)

		if end.After(workEnd) && !allowOT {
			s.writeSlotOverflow(ctx, it.rec)
			overflowed = append(overflowed, taskTitleForChase(map[string]any{"title": it.rec.Title, "message": it.rec.Title}))
			continue
		}
		s.writeSlot(ctx, it.rec, start, end)
		cursor = end
	}

	if len(overflowed) > 0 {
		s.recordPlanOverload(ctx, user, overflowed)
	}

	eodWindow := workEnd.Add(-30 * time.Minute)
	if !nowLocal.Before(eodWindow) && nowLocal.Before(workEnd) {
		s.recordPlanEod(ctx, user, len(items), today)
	}
}

func planTimelineItemsForDay(recs []TaskRecord, user, today string) []planTimelineItem {
	out := make([]planTimelineItem, 0, len(recs))
	for _, r := range recs {
		if planItemOwner(r) != user {
			continue
		}
		m := r.Metadata
		if stringFromAny(m["plan_date"]) != today {
			continue
		}
		if !strings.EqualFold(stringFromAny(m["plan_status"]), "approved") {
			continue
		}
		if !workerTaskStatusActive(r.Status) {
			continue
		}
		hours := numFromAny(m["estimate_hours"])
		if hours <= 0 {
			hours = planTimelineDefaultHours
		}
		order, hasOrder := 0, false
		if v, ok := m["day_order"]; ok && v != nil {
			order, hasOrder = int(numFromAny(v)), true
		}
		out = append(out, planTimelineItem{rec: r, dayOrder: order, hasOrder: hasOrder, hours: hours})
	}
	return out
}

func planTimelineAnchorsForDay(recs []TaskRecord, user, today string, loc *time.Location) []planTimelineAnchor {
	anchors := make([]planTimelineAnchor, 0, len(recs))
	for _, r := range recs {
		if planItemOwner(r) != user || !workerTaskStatusDone(r.Status) {
			continue
		}
		m := r.Metadata
		if stringFromAny(m["plan_date"]) != today ||
			!strings.EqualFold(stringFromAny(m["plan_status"]), "approved") ||
			boolFromAny(m["slot_overflow"]) {
			continue
		}
		start, okStart := parseWorkerTime(stringFromAny(m["slot_start"]))
		end, okEnd := parseWorkerTime(stringFromAny(m["slot_end"]))
		if !okStart || !okEnd || !end.After(start) || start.In(loc).Format("2006-01-02") != today {
			continue
		}
		anchors = append(anchors, planTimelineAnchor{start: start, end: end})
	}
	sort.Slice(anchors, func(i, j int) bool {
		if anchors[i].start.Equal(anchors[j].start) {
			return anchors[i].end.Before(anchors[j].end)
		}
		return anchors[i].start.Before(anchors[j].start)
	})
	return anchors
}

func nextPlanTimelineSlot(cursor time.Time, dur time.Duration, lunchStart, lunchEnd time.Time, anchors []planTimelineAnchor) (time.Time, time.Time) {
	for {
		start := cursor
		if !start.Before(lunchStart) && start.Before(lunchEnd) {
			start = lunchEnd
		}
		end := start.Add(dur)
		if start.Before(lunchStart) && end.After(lunchStart) {
			end = end.Add(lunchEnd.Sub(lunchStart))
		}

		var conflictEnd time.Time
		for _, anchor := range anchors {
			if !anchor.start.Before(end) {
				break
			}
			if anchor.end.After(start) {
				conflictEnd = anchor.end
				break
			}
		}
		if conflictEnd.IsZero() {
			return start, end
		}
		cursor = conflictEnd
	}
}

func (s *Service) writeSlot(ctx context.Context, rec TaskRecord, start, end time.Time) {
	startStr := start.Format(time.RFC3339)
	endStr := end.Format(time.RFC3339)
	m := rec.Metadata
	if stringFromAny(m["slot_start"]) == startStr && stringFromAny(m["slot_end"]) == endStr &&
		stringFromAny(m["slot_source"]) == "derived" && !boolFromAny(m["slot_overflow"]) {
		return
	}
	if _, _, err := s.updateTaskCompat(ctx, rec.ID, map[string]any{
		"slot_start":    startStr,
		"slot_end":      endStr,
		"slot_source":   "derived",
		"slot_overflow": false,
	}); err != nil {
		log.Printf("worker plan-timeline write slot failed task=%s: %v", rec.ID, err)
	}
}

func (s *Service) writeSlotOverflow(ctx context.Context, rec TaskRecord) {
	m := rec.Metadata
	if boolFromAny(m["slot_overflow"]) && stringFromAny(m["slot_start"]) == "" && stringFromAny(m["slot_end"]) == "" {
		return
	}
	if _, _, err := s.updateTaskCompat(ctx, rec.ID, map[string]any{
		"slot_overflow": true,
		"slot_start":    "",
		"slot_end":      "",
		"slot_source":   "derived",
	}); err != nil {
		log.Printf("worker plan-timeline write overflow failed task=%s: %v", rec.ID, err)
	}
}

func (s *Service) recordPlanOverload(ctx context.Context, user string, titles []string) {
	if s.feed == nil || len(titles) == 0 {
		return
	}
	user = normalizeUsername(user)
	if user == "" {
		return
	}
	day := time.Now().In(planTimelineLocation(s.countryOf(ctx, user))).Format("2006-01-02")
	s.recordFeed(ctx, FeedNotification{
		Recipients: []string{user},
		Kind:       feedPlanOverload,
		Title:      feedTitleKey(feedPlanOverload),
		RefType:    "digest",
		RefID:      "plan_overload:" + user + ":" + day,
		Actor:      user,
		Payload:    map[string]any{"count": len(titles), "titles": strings.Join(titles, "、"), "date": day, "url": "/workbench-next/?tab=tasks"},
		DedupeKey:  "plan_overload:" + user + ":" + day,
		Push: &PushPayload{
			Title: "今天可能排不完",
			Body:  "有 " + strconv.Itoa(len(titles)) + " 项预计做不完，建议改期",
			Kind:  "plan-overload",
			Tag:   "plan-overload-" + day,
			Sound: "default",
			Data:  map[string]any{"kind": "plan_overload", "url": "/workbench-next/?tab=tasks"},
		},
	})
}

func (s *Service) recordPlanEod(ctx context.Context, user string, remaining int, day string) {
	if s.feed == nil || remaining <= 0 {
		return
	}
	user = normalizeUsername(user)
	if user == "" {
		return
	}
	s.recordFeed(ctx, FeedNotification{
		Recipients: []string{user},
		Kind:       feedPlanEod,
		Title:      feedTitleKey(feedPlanEod),
		RefType:    "digest",
		RefID:      "plan_eod:" + user + ":" + day,
		Actor:      user,
		Payload:    map[string]any{"count": remaining, "date": day, "url": "/workbench-next/?tab=tasks"},
		DedupeKey:  "plan_eod:" + user + ":" + day,
		Push: &PushPayload{
			Title: "快下班了，确认下今天的计划",
			Body:  "还有 " + strconv.Itoa(remaining) + " 项待收尾，去汇报或结算一下",
			Kind:  "plan-eod",
			Tag:   "plan-eod-" + day,
			Sound: "default",
			Data:  map[string]any{"kind": "plan_eod", "url": "/workbench-next/?tab=tasks"},
		},
	})
}

func (s *Service) recomputePlanTimelineAllUsers(ctx context.Context, now time.Time) {
	recs, err := s.planItemsNarrowed(ctx, "plan-timeline-all", "", "", false, planDateAround(now))
	if err != nil {
		return
	}

	today := now.In(planTimelineLocation("JP")).Format("2006-01-02")
	todayCN := now.In(planTimelineLocation("CN")).Format("2006-01-02")
	seen := map[string]struct{}{}
	owners := []string{}
	for _, r := range recs {
		m := r.Metadata
		pd := stringFromAny(m["plan_date"])
		if pd != today && pd != todayCN {
			continue
		}
		if !strings.EqualFold(stringFromAny(m["plan_status"]), "approved") || !workerTaskStatusActive(r.Status) {
			continue
		}
		owner := planItemOwner(r)
		if owner == "" {
			continue
		}
		if _, ok := seen[owner]; ok {
			continue
		}
		seen[owner] = struct{}{}
		owners = append(owners, owner)
	}
	for _, owner := range owners {
		s.recomputePlanTimeline(ctx, owner, now, recs)
	}
}

func (s *Service) handlePlanDayOrder(w http.ResponseWriter, r *http.Request) {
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
	date := strings.TrimSpace(stringFrom(body, "date"))
	ids := anyStrings(body["ids"])
	if validPlanDate(date) != date {
		writeJSON(w, http.StatusOK, map[string]any{"error": "date 必须是 YYYY-MM-DD"})
		return
	}
	if len(ids) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "ids 必填"})
		return
	}
	seenIDs := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			writeJSON(w, http.StatusOK, map[string]any{"error": "ids 不能包含空值"})
			return
		}
		if _, duplicate := seenIDs[id]; duplicate {
			writeJSON(w, http.StatusOK, map[string]any{"error": "ids 不能重复"})
			return
		}
		seenIDs[id] = struct{}{}
	}

	recs, err := s.planItemsNarrowed(r.Context(), "plan-day-order-ids", "", "", false, func(q *TaskQuery) {
		q.PlanDateFrom, q.PlanDateTo = date, date
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	byID := map[string]TaskRecord{}
	for _, rec := range recs {
		byID[rec.ID] = rec
	}

	owner := ""
	for _, id := range ids {
		rec, found := byID[id]
		if !found || !workerTaskStatusActive(rec.Status) || stringFromAny(rec.Metadata["plan_date"]) != date {
			writeJSON(w, http.StatusOK, map[string]any{"error": "ids 必须全部是指定日期的有效计划项"})
			return
		}
		recOwner := planItemOwner(rec)
		if recOwner == "" {
			writeJSON(w, http.StatusOK, map[string]any{"error": "计划项缺少负责人"})
			return
		}
		if owner == "" {
			owner = recOwner
		} else if owner != recOwner {
			writeJSON(w, http.StatusOK, map[string]any{"error": "ids 必须属于同一成员"})
			return
		}
	}
	if owner != actor {
		visible, _, verr := s.teamVisibleUsernames(actor)
		if verr != nil || func() bool { _, ok := visible[owner]; return !ok }() {
			writeJSON(w, http.StatusOK, map[string]any{"error": "无权调整该成员计划顺序"})
			return
		}
	}

	for i, id := range ids {
		rec := byID[id]
		if intFromAny(rec.Metadata["day_order"], -1) == i {
			continue
		}
		if _, _, err := s.updateTaskCompat(r.Context(), id, map[string]any{"day_order": i}); err != nil {
			log.Printf("worker day-order write failed task=%s: %v", id, err)
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "调整计划顺序失败"})
			return
		}
		s.recordTransition(r.Context(), id, actor, "day_order", "", "", "调整日计划顺序")
	}

	s.recomputePlanTimeline(r.Context(), owner, time.Now().UTC(), nil)

	after, _ := s.planItemsNarrowed(r.Context(), "plan-day-order", owner, "", false, func(q *TaskQuery) {
		q.PlanDateFrom, q.PlanDateTo = date, date
	})
	items := []map[string]any{}
	for _, rec := range after {
		if stringFromAny(rec.Metadata["plan_date"]) == date {
			items = append(items, planItemView(rec))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "date": date, "items": items})
}
