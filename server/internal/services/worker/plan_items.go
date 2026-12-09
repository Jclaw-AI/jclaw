package worker

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func planQuadrant(planKind, valueLevel string) string {
	high := strings.EqualFold(strings.TrimSpace(valueLevel), "high")
	if normalizePlanKind(planKind) == "initiative" {
		if high {
			return "growth"
		}
		return "explore"
	}
	if high {
		return "core"
	}
	return "chore"
}

func numFromAny(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:

		f, _ := n.Float64()
		return f
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f
	}
	return 0
}

func planSlotDurationHours(m map[string]any) float64 {
	startRaw := strings.TrimSpace(stringFromAny(m["slot_start"]))
	endRaw := strings.TrimSpace(stringFromAny(m["slot_end"]))
	if startRaw == "" || endRaw == "" {
		return 0
	}
	start, err := time.Parse(time.RFC3339Nano, startRaw)
	if err != nil {
		return 0
	}
	end, err := time.Parse(time.RFC3339Nano, endRaw)
	if err != nil || !end.After(start) {
		return 0
	}
	return round1(end.Sub(start).Hours())
}

func planEstimateHours(m map[string]any) float64 {
	if h := numFromAny(m["estimate_hours"]); h > 0 {
		return h
	}
	return planSlotDurationHours(m)
}

func floatFromBody(body map[string]any, key string) float64 { return numFromAny(body[key]) }

func normalizePlanKind(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "initiative", "plan", "计划":
		return "initiative"
	default:
		return "routine"
	}
}

func planItemOwner(rec TaskRecord) string {
	if rec.Assignee != "" {
		return normalizeUsername(rec.Assignee)
	}
	if a := anyStrings(rec.Metadata["assignees"]); len(a) > 0 {
		return normalizeUsername(a[0])
	}
	return ""
}

func isPlanItem(rec TaskRecord) bool {
	return rec.Metadata != nil && strings.TrimSpace(stringFromAny(rec.Metadata["plan_kind"])) != ""
}

func planReminderEligibleRecord(rec TaskRecord) bool {
	return isPlanItem(rec) && strings.EqualFold(strings.TrimSpace(stringFromAny(rec.Metadata["plan_status"])), "approved")
}

func planReminderEligibleTask(task map[string]any) bool {
	return strings.TrimSpace(stringFromAny(task["plan_kind"])) != "" &&
		strings.EqualFold(strings.TrimSpace(stringFromAny(task["plan_status"])), "approved")
}

var weekOfDatePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

func normalizeWeekOfKey(weekOf string) string {
	s := strings.TrimSpace(weekOf)
	if s == "" || !weekOfDatePattern.MatchString(s) {
		return s
	}
	t, err := time.ParseInLocation("2006-01-02", s, workerLocation())
	if err != nil {
		return s
	}
	return isoWeekOf(t)
}

func planWeekOfFromPlanDate(planDate string) string {
	planDate = validPlanDate(planDate)
	if planDate == "" {
		return ""
	}
	t, err := time.ParseInLocation("2006-01-02", planDate, workerLocation())
	if err != nil {
		return ""
	}
	return isoWeekOf(t)
}

func normalizePlanWeekOf(weekOf, planDate string) string {
	if derived := planWeekOfFromPlanDate(planDate); derived != "" {
		return derived
	}
	return normalizeWeekOfKey(weekOf)
}

func isUnapprovedPlanItem(task map[string]any) bool {
	if strings.TrimSpace(stringFromAny(task["plan_kind"])) == "" {
		return false
	}
	return strings.TrimSpace(stringFromAny(task["plan_status"])) != "approved"
}

func taskIsPlan(task map[string]any) bool {
	return strings.TrimSpace(stringFromAny(task["plan_kind"])) != "" || numFromAny(task["estimate_hours"]) > 0
}

func (s *Service) planDayLoadHours(ctx context.Context, owner, planDate, excludeTaskID string) float64 {
	if strings.TrimSpace(planDate) == "" {
		return 0
	}

	items, _ := s.planItemsNarrowed(ctx, "plan-day-load", owner, "", false, func(q *TaskQuery) {
		q.PlanDateFrom, q.PlanDateTo = planDate, planDate
	})
	total := 0.0
	for _, it := range items {
		if it.ID == excludeTaskID {
			continue
		}
		if stringFromAny(it.Metadata["plan_date"]) == planDate {
			total += planEstimateHours(it.Metadata)
		}
	}
	return total
}

func (s *Service) fillPlanScheduleForm(ctx context.Context, form, body, task map[string]any, owner, taskID string) {
	planDate := strings.TrimSpace(stringFromAny(body["plan_date"]))
	if planDate == "" {
		return
	}
	form["plan_date"] = planDate
	hours := numFromAny(body["estimate_hours"])
	if hours <= 0 {
		hours = planEstimateHours(task)
	}
	if hours > 0 {
		form["estimate_hours"] = hours
	}

	label := "\n改到 " + planDate
	if hours > 0 {
		label += " · " + trimNum(hours) + "H"
	}
	form["schedule_label"] = label
	cap := dailyCapacityHours()
	if load := s.planDayLoadHours(ctx, owner, planDate, taskID); load+hours > cap {
		form["capacity_warning"] = planDate + " 当天已排 " + trimNum(load) + "h,再加本项 " + trimNum(hours) + "h 共 " + trimNum(load+hours) + "h,超出 " + trimNum(load+hours-cap) + "h"
	}
}

func planItemView(rec TaskRecord) map[string]any {
	m := rec.Metadata
	if m == nil {
		m = map[string]any{}
	}
	view := map[string]any{
		"id":                   rec.ID,
		"version":              rec.UpdatedAt.UTC().Format(time.RFC3339Nano),
		"created_at":           rec.CreatedAt,
		"title":                rec.Title,
		"description":          rec.Description,
		"status":               rec.Status,
		"progress_state":       firstString(stringFromAny(m["progress_state"]), "normal"),
		"plan_kind":            normalizePlanKind(stringFromAny(m["plan_kind"])),
		"value_level":          firstString(stringFromAny(m["value_level"]), "normal"),
		"quadrant":             firstString(stringFromAny(m["quadrant"]), planQuadrant(stringFromAny(m["plan_kind"]), stringFromAny(m["value_level"]))),
		"estimate_hours":       planEstimateHours(m),
		"slot_start":           stringFromAny(m["slot_start"]),
		"slot_end":             stringFromAny(m["slot_end"]),
		"slot_overflow":        boolFromAny(m["slot_overflow"]),
		"day_order":            m["day_order"],
		"actual_hours":         numFromAny(m["actual_hours"]),
		"series_id":            firstString(stringFromAny(m["series_id"]), rec.ID),
		"continues_from":       stringFromAny(m["continues_from"]),
		"settled_at":           firstString(stringFromAny(m["settled_at"]), rec.CompletedAt),
		"rolled_over":          boolFromAny(m["rolled_over"]),
		"source":               firstString(stringFromAny(m["source"]), "self"),
		"week_of":              stringFromAny(m["week_of"]),
		"plan_date":            stringFromAny(m["plan_date"]),
		"plan_status":          firstString(stringFromAny(m["plan_status"]), "draft"),
		"deliverable_expected": stringFromAny(m["deliverable_expected"]),
		"deliverable_type":     stringFromAny(m["deliverable_type"]),
		"recurrence":           stringFromAny(m["recurrence"]),
		"due_at":               rec.DueAt,
		"pool_origin":          stringFromAny(m["pool_origin"]),
		"department":           stringFromAny(m["department"]),
		"owner":                planItemOwner(rec),
		"transitions":          m["transitions"],
		"attachments":          m["attachments"],
		"workbench_goal":       m["workbench_goal"],
		"workbench_task":       m["workbench_task"],
		"workbench_refs":       m["workbench_refs"],
		"auto_approved":        stringFromAny(m["auto_approved"]),
	}

	applyRecurringStatus(view, m, time.Now())
	return view
}

func planRecurringInitialLastRun(rec TaskRecord, now time.Time) string {
	today := workerLocalToday(now)
	if planDate := validPlanDate(stringFromAny(rec.Metadata["plan_date"])); planDate > today {
		return planDate
	}
	return today
}

func recurringTaskFromPlanItem(rec TaskRecord, recurrence string, lastRun string) RecurringTask {
	m := rec.Metadata
	if m == nil {
		m = map[string]any{}
	}
	assignees := anyStrings(m["assignees"])
	if len(assignees) == 0 {
		if owner := planItemOwner(rec); owner != "" {
			assignees = []string{owner}
		}
	}
	valueLevel := firstString(strings.TrimSpace(stringFromAny(m["value_level"])), "normal")
	createdAt := ""
	if !rec.CreatedAt.IsZero() {
		createdAt = rec.CreatedAt.UTC().Format(time.RFC3339)
	}
	assignedBy := ""
	if m["workbench_goal"] != nil || m["workbench_task"] != nil {
		assignedBy = firstString(stringFromAny(m["inserted_by"]), rec.Creator)
	}
	return RecurringTask{
		WorkbenchGoal:       m["workbench_goal"],
		WorkbenchTask:       m["workbench_task"],
		WorkbenchAssignedBy: assignedBy,
		ID:                  rec.ID,
		Title:               rec.Title,
		Description:         rec.Description,
		Priority:            firstString(rec.Priority, "normal"),
		Assignees:           assignees,
		Creator:             normalizeUsername(rec.Creator),
		Recurrence:          recurrence,
		Source:              firstString(strings.TrimSpace(stringFromAny(m["source"])), "self"),
		PlanKind:            normalizePlanKind(stringFromAny(m["plan_kind"])),
		ValueLevel:          valueLevel,
		Quadrant:            firstString(strings.TrimSpace(stringFromAny(m["quadrant"])), planQuadrant(stringFromAny(m["plan_kind"]), valueLevel)),
		EstimateHours:       planEstimateHours(m),
		DeliverableExpected: strings.TrimSpace(stringFromAny(m["deliverable_expected"])),
		DeliverableType:     firstString(strings.TrimSpace(stringFromAny(m["deliverable_type"])), "note"),
		Attachments:         normalizeAttachments(m["attachments"]),
		Active:              true,
		LastRun:             lastRun,
		CreatedAt:           createdAt,
	}
}

func (s *Service) syncPlanRecurringTemplate(ctx context.Context, rec TaskRecord) error {
	if strings.TrimSpace(rec.ID) == "" || !isPlanItem(rec) {
		return nil
	}
	recurrence := normalizeRecurrence(stringFromAny(rec.Metadata["recurrence"]))
	active := recurrence != "" &&
		strings.TrimSpace(stringFromAny(rec.Metadata["plan_status"])) == "approved" &&
		workerTaskStatusActive(rec.Status)
	if !active {
		return s.deactivateRecurringTemplate(ctx, rec.ID, rec.Creator)
	}
	lastRun := planRecurringInitialLastRun(rec, time.Now())
	tpl := recurringTaskFromPlanItem(rec, recurrence, lastRun)

	if through := s.materializeRecurringWeek(ctx, tpl, lastRun); through > tpl.LastRun {
		tpl.LastRun = through
	}
	s.upsertRecurringTemplate(tpl, tpl.LastRun)

	return s.deactivateRecurringTemplateFor(ctx, rec.ID, rec.Creator, recurringStopWeekEnd)
}

func (s *Service) planItemsForUserWeek(ctx context.Context, user, weekOf string) ([]TaskRecord, error) {
	return s.planItemsForUserWeekEx(ctx, user, weekOf, false)
}

func (s *Service) planItemsForUserWeekEx(ctx context.Context, user, weekOf string, includeCancelled bool) ([]TaskRecord, error) {
	recs, err := s.planItemsQuery(ctx, "plan-items-week", planItemsTaskQuery(user, weekOf, includeCancelled))
	if err != nil {
		return nil, err
	}
	return filterPlanItemsForWeek(recs, user, weekOf, includeCancelled), nil
}

func planItemsTaskQuery(user, weekOf string, includeCancelled bool) TaskQuery {
	q := TaskQuery{PlanOnly: true, PlanWeek: normalizeWeekOfKey(weekOf)}
	if user = normalizeUsername(user); user != "" {
		q.Owners = []string{user}
	}
	if !includeCancelled {
		q.ExcludeStatuses = []string{"cancelled"}
	}
	return q
}

func (s *Service) planItemsNarrowed(ctx context.Context, site, user, weekOf string, includeCancelled bool, narrow func(*TaskQuery)) ([]TaskRecord, error) {
	q := planItemsTaskQuery(user, weekOf, includeCancelled)
	if narrow != nil {
		narrow(&q)
	}
	recs, err := s.planItemsQuery(ctx, site, q)
	if err != nil {
		return nil, err
	}
	return filterPlanItemsForWeek(recs, user, weekOf, includeCancelled), nil
}

func (s *Service) planItemsQuery(ctx context.Context, site string, q TaskQuery) ([]TaskRecord, error) {
	if s.tasks == nil {
		return nil, errors.New("task store unavailable")
	}
	q.PlanOnly = true
	result, err := s.queryTasksReported(ctx, site, q)
	if err != nil {
		return nil, err
	}
	return result.Records, nil
}

func (s *Service) planWeekReadItems(ctx context.Context, user, weekOf string, includeCancelled bool) ([]TaskRecord, error) {
	q := planItemsTaskQuery(user, weekOf, includeCancelled)
	key := "plan-week|" + normalizeUsername(user) + "|" + q.PlanWeek + "|" + strconv.FormatBool(includeCancelled)
	v, err, _ := s.planWeekListFlight.Do(key, func() (any, error) {

		listCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		return s.planItemsQuery(listCtx, "plan-week", q)
	})
	if err != nil {
		return nil, err
	}
	recs, _ := v.([]TaskRecord)
	return filterPlanItemsForWeek(recs, user, weekOf, includeCancelled), nil
}

func filterPlanItemsForWeek(recs []TaskRecord, user, weekOf string, includeCancelled bool) []TaskRecord {
	user = normalizeUsername(user)
	weekOf = normalizeWeekOfKey(weekOf)
	out := []TaskRecord{}
	for _, r := range recs {
		if !isPlanItem(r) {
			continue
		}
		if !includeCancelled && strings.EqualFold(r.Status, "cancelled") {
			continue
		}

		if weekOf != "" {
			if planWeek := planWeekOfFromPlanDate(stringFromAny(r.Metadata["plan_date"])); planWeek != "" {
				if planWeek != weekOf {
					continue
				}
				if user != "" && planItemOwner(r) != user {
					continue
				}
				out = append(out, r)
				continue
			}
			stored := stringFromAny(r.Metadata["week_of"])
			if stored != weekOf && normalizeWeekOfKey(stored) != weekOf {
				continue
			}
		}
		if user != "" && planItemOwner(r) != user {
			continue
		}
		out = append(out, r)
	}
	return out
}

func dailyCapacityHours() float64 {
	if v := intEnv("JCLAW_WORKER_DAILY_CAPACITY_HOURS", 0); v > 0 {
		return float64(v)
	}
	return 8
}

func mondayOfISOWeek(weekOf string) (time.Time, bool) {
	parts := strings.SplitN(strings.TrimSpace(weekOf), "-W", 2)
	if len(parts) != 2 {
		return time.Time{}, false
	}
	year, e1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	week, e2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if e1 != nil || e2 != nil || week < 1 || week > 53 {
		return time.Time{}, false
	}
	loc := workerLocation()

	jan4 := time.Date(year, 1, 4, 0, 0, 0, 0, loc)
	offset := (int(jan4.Weekday()) + 6) % 7
	week1Monday := jan4.AddDate(0, 0, -offset)
	return week1Monday.AddDate(0, 0, (week-1)*7), true
}

func countryFromTimezone(tz string) string {
	t := strings.ToLower(strings.TrimSpace(tz))
	switch {
	case strings.Contains(t, "tokyo"), strings.Contains(t, "japan"), t == "jst", t == "jp":
		return "JP"
	default:
		return "CN"
	}
}

func (s *Service) countryOf(ctx context.Context, user string) string {
	if s.db == nil {
		return "CN"
	}
	dir, err := orgscope.Directory(ctx, s.db)
	if err != nil {
		return "CN"
	}
	if emp, ok := dir[normalizeUsername(user)]; ok {
		return countryFromTimezone(emp.Timezone)
	}
	return "CN"
}

func (s *Service) holidaysInRange(ctx context.Context, start, end, country string) map[string]string {
	out := map[string]string{}
	if s.db == nil {
		return out
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT holiday_date::text, COALESCE(name,'') FROM admin_holidays
		   WHERE holiday_date::text >= $1 AND holiday_date::text <= $2
		     AND upper(country) = $3
		     AND lower(COALESCE(metadata->>'holiday_type','public')) <> 'makeup_workday'
		     AND lower(trim(COALESCE(status, ''))) <> 'rejected'`,
		start, end, strings.ToUpper(country))
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var d, n string
		if err := rows.Scan(&d, &n); err == nil {
			out[d] = n
		}
	}
	return out
}

func (s *Service) planWeekDays(ctx context.Context, weekOf, country string, items []TaskRecord) ([]map[string]any, int, float64) {
	monday, ok := mondayOfISOWeek(weekOf)
	if !ok {
		return []map[string]any{}, 5, round1(5 * dailyCapacityHours())
	}
	sunday := monday.AddDate(0, 0, 6)
	holidays := s.holidaysInRange(ctx, monday.Format("2006-01-02"), sunday.Format("2006-01-02"), country)
	return planWeekDaysWithHolidays(weekOf, items, holidays)
}

func planWeekDaysWithHolidays(weekOf string, items []TaskRecord, holidays map[string]string) ([]map[string]any, int, float64) {
	monday, ok := mondayOfISOWeek(weekOf)
	if !ok {
		return []map[string]any{}, 5, round1(5 * dailyCapacityHours())
	}

	scheduled := map[string]bool{}
	for _, it := range items {
		if d := strings.TrimSpace(stringFromAny(it.Metadata["plan_date"])); d != "" {
			scheduled[d] = true
		}
	}
	weekdayNames := []string{"周一", "周二", "周三", "周四", "周五", "周六", "周日"}
	days := make([]map[string]any, 0, 7)
	working := 0
	for i := 0; i < 7; i++ {
		ds := monday.AddDate(0, 0, i).Format("2006-01-02")
		hn, isHol := holidays[ds]
		isWeekend := i >= 5
		isRest := isWeekend || isHol
		if !isRest || scheduled[ds] {
			working++
		}
		day := map[string]any{"date": ds, "weekday": weekdayNames[i], "is_holiday": isHol, "is_weekend": isWeekend, "is_rest": isRest}
		if isHol && hn != "" {
			day["holiday_name"] = hn
		}
		days = append(days, day)
	}
	return days, working, round1(float64(working) * dailyCapacityHours())
}

func (s *Service) planReviewCountries(ctx context.Context, users []string) map[string]string {
	countries := make(map[string]string, len(users))
	for _, user := range users {
		countries[user] = "CN"
	}
	if s.db == nil || len(users) == 0 {
		return countries
	}
	directory, err := orgscope.Directory(ctx, s.db)
	if err != nil {
		return countries
	}
	for _, user := range users {
		if employee, ok := directory[normalizeUsername(user)]; ok {
			countries[user] = countryFromTimezone(employee.Timezone)
		}
	}
	return countries
}

func planWeekAgg(items []TaskRecord, capacityHours float64) (map[string]any, map[string]any) {
	capacity := capacityHours
	planned := 0.0
	type qd struct {
		count int
		hours float64
	}
	dist := map[string]*qd{"core": {}, "growth": {}, "chore": {}, "explore": {}}
	for _, r := range items {
		if strings.EqualFold(r.Status, "cancelled") {
			continue
		}
		h := planEstimateHours(r.Metadata)
		planned += h
		q := firstString(stringFromAny(r.Metadata["quadrant"]), planQuadrant(stringFromAny(r.Metadata["plan_kind"]), stringFromAny(r.Metadata["value_level"])))
		if d, ok := dist[q]; ok {
			d.count++
			d.hours += h
		}
	}
	distOut := map[string]any{}
	for k, d := range dist {
		distOut[k] = map[string]any{"count": d.count, "hours": round1(d.hours)}
	}
	cap := map[string]any{"planned_hours": round1(planned), "capacity_hours": capacity, "over": planned > capacity}
	return cap, distOut
}

func round1(f float64) float64 { return float64(int(f*10+0.5)) / 10 }

func (s *Service) managerOf(ctx context.Context, user string) string {
	if s.db == nil {
		return ""
	}
	dir, err := orgscope.Directory(ctx, s.db)
	if err != nil {
		return ""
	}
	if emp, ok := dir[normalizeUsername(user)]; ok {
		return emp.ReportsTo
	}
	return ""
}

func (s *Service) isSelfPlanManager(ctx context.Context, user, roles string) bool {
	if workerHasAnyRole(roles, "boss", "ceo", "manager", "lead", "admin", "system_admin", "super_admin") {
		return true
	}
	if s.db == nil {
		return false
	}
	dir, err := orgscope.Directory(ctx, s.db)
	if err != nil {
		return false
	}
	emp, ok := dir[normalizeUsername(user)]
	if !ok {
		return false
	}
	switch digestRole(emp, dir) {
	case "boss", "manager":
		return true
	}
	return false
}

func (s *Service) handlePlanItemsRoot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	username := normalizeUsername(identity.Username)
	body := readOptionalJSONMap(r)
	title := strings.TrimSpace(stringFrom(body, "title"))
	planDate := strings.TrimSpace(stringFrom(body, "plan_date"))
	weekOf := normalizePlanWeekOf(stringFrom(body, "week_of"), planDate)
	deliverable := strings.TrimSpace(stringFrom(body, "deliverable_expected"))
	if title == "" || weekOf == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "title 和 week_of 必填"})
		return
	}

	planKind := normalizePlanKind(stringFrom(body, "plan_kind"))
	valueLevel := firstString(strings.ToLower(strings.TrimSpace(stringFrom(body, "value_level"))), "normal")

	department := s.resolvePoolDepartment(body, username, s.workerAdminLikeIdentity(r.Context(), identity))
	wbTask, wbTaskPresent, wbTaskOK := s.resolveWorkbenchTask(w, r, body, username, nil)
	if !wbTaskOK {
		return
	}
	goal, goalPresent, goalOK := s.resolveWorkbenchGoal(w, r, body, username, nil)
	if !goalOK {
		return
	}
	var wbRefs map[string]any
	if raw, has := body["workbench_refs"]; has {
		refs, err := parseWorkbenchRefs(raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		wbRefs = refs
	}
	task := TaskRecord{
		Title:       title,
		Description: strings.TrimSpace(stringFrom(body, "description")),
		Status:      "open",
		Priority:    "normal",
		Creator:     username,
		Assignee:    username,
		Metadata: map[string]any{
			"source":               "self",
			"department":           department,
			"assignees":            []any{username},
			"plan_kind":            planKind,
			"value_level":          valueLevel,
			"quadrant":             planQuadrant(planKind, valueLevel),
			"estimate_hours":       floatFromBody(body, "estimate_hours"),
			"week_of":              weekOf,
			"plan_date":            planDate,
			"plan_status":          "draft",
			"deliverable_expected": deliverable,
			"deliverable_type":     firstString(strings.TrimSpace(stringFrom(body, "deliverable_type")), "note"),
			"recurrence":           strings.TrimSpace(stringFrom(body, "recurrence")),
			"attachments":          normalizeAttachments(body["attachments"]),
		},
	}
	if goalPresent {
		task.Metadata["workbench_goal"] = goal
	}
	if wbTaskPresent {
		task.Metadata["workbench_task"] = wbTask
	}
	if wbRefs != nil {
		task.Metadata["workbench_refs"] = wbRefs
	}

	if !s.applyContinuesWork(w, r.Context(), body, username, task.Metadata) {
		return
	}

	autoApproved := workbenchTaskAutoApprovable("draft", wbTask, wbTaskPresent)
	if autoApproved {
		now := time.Now()
		applyWorkbenchTaskAutoApprove(task.Metadata, nil, username, now)
		task.Metadata["transitions"] = appendTransitionList(nil, now.UTC().Format(time.RFC3339), username,
			workbenchTaskAutoApproveLabel, "", "approved", workbenchTaskAutoApproveNote)
	}
	created, err := s.createTaskWithVoiceReminders(r.Context(), task, identity.Roles)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if autoApproved {
		s.afterWorkbenchTaskAutoApprove(r.Context(), created)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item": planItemView(created)})
}

func (s *Service) handlePlanItemsNested(w http.ResponseWriter, r *http.Request) {
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/plan/items/"), "/")
	parts := strings.Split(rest, "/")
	id := parts[0]
	if id == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "id required"})
		return
	}
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}
	rec, found, err := s.tasks.Get(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "not found"})
		return
	}
	actor := normalizeUsername(identity.Username)

	owner := planItemOwner(rec)
	status := stringFromAny(rec.Metadata["plan_status"])
	isOwner := actor != "" && actor == owner
	isMgr := owner != "" && actor == s.managerOf(r.Context(), owner)
	isAdmin := workerHasAnyRole(identity.Roles, "boss", "ceo", "admin", "system_admin", "super_admin")
	deny := func() { writeJSON(w, http.StatusForbidden, map[string]any{"error": "无权操作该计划项"}) }

	if !isOwner && owner != "" {
		if allowed, err := s.companyAllows(r.Context(), workerViewer(identity), owner); err != nil || !allowed {
			writeWorkerCrossCompany(w, "不能操作其他公司的人的计划项")
			return
		}
	}

	switch {
	case action == "" && r.Method == http.MethodPatch:
		if !(isOwner || isMgr || isAdmin) {
			deny()
			return
		}
		s.planItemPatch(w, r, rec, actor, isMgr || isAdmin || s.workerAdminLikeIdentity(r.Context(), identity))
	case action == "" && r.Method == http.MethodDelete:
		if !(isOwner || isMgr || isAdmin) {
			deny()
			return
		}

		if isOwner && !isMgr && !isAdmin && workbenchTaskAutoApprovedMeta(rec.Metadata) {
			if !strings.EqualFold(strings.TrimSpace(rec.Status), "open") {
				writeJSON(w, http.StatusConflict, map[string]any{"error": "已结算或已完成的计划不能删除", "code": "plan_item_not_open"})
				return
			}
			locked, lockErr := s.workbenchHistoryLocked(r.Context(), rec)
			if lockErr != nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "暂无法核对工作台同步记录，请稍后重试"})
				return
			}
			if locked {
				writeJSON(w, http.StatusConflict, map[string]any{"error": workbenchHistoryLockedMessage, "code": "workbench_history_locked"})
				return
			}
		}
		updated, _, _ := s.tasks.Update(r.Context(), id, map[string]any{"status": "cancelled"})
		_ = s.syncPlanRecurringTemplate(r.Context(), updated)
		s.recordTransition(r.Context(), id, actor, "delete", status, "cancelled", "")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "status": "cancelled"})
	case action == "approve" && r.Method == http.MethodPost:
		if !(isMgr || isAdmin) {
			deny()
			return
		}
		s.planItemApprove(w, r, rec, actor)
	case action == "return" && r.Method == http.MethodPost:
		if !(isMgr || isAdmin) {
			deny()
			return
		}
		s.planItemReturn(w, r, rec, actor)
	case action == "retract" && r.Method == http.MethodPost:

		if !(isOwner || isAdmin) {
			deny()
			return
		}
		if status != "plan_pending" {
			writeJSON(w, http.StatusOK, map[string]any{"error": "仅待审计划项可撤回"})
			return
		}
		if _, _, err := s.tasks.Update(r.Context(), id, map[string]any{"metadata": map[string]any{"plan_status": "draft"}}); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		s.recordTransition(r.Context(), id, actor, "retract", "plan_pending", "draft", "")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func planPatchContentChanged(rec TaskRecord, body map[string]any) bool {
	if requested, present := body["workbench_task"]; present &&
		stringFromAny(mapFromAny(requested)["id"]) != stringFromAny(mapFromAny(rec.Metadata["workbench_task"])["id"]) {
		return true
	}
	if requested, present := body["workbench_goal"]; present {
		oldJSON, _ := json.Marshal(rec.Metadata["workbench_goal"])
		var old WorkbenchGoal
		_ = json.Unmarshal(oldJSON, &old)
		ref := mapFromAny(requested)
		if old.ProjectID != stringFromAny(ref["project_id"]) || old.CycleID != stringFromAny(ref["cycle_id"]) {
			return true
		}
	}
	for _, k := range []string{"plan_kind", "value_level", "deliverable_expected", "deliverable_type", "recurrence"} {
		if v := strings.TrimSpace(stringFrom(body, k)); v != "" && v != strings.TrimSpace(stringFromAny(rec.Metadata[k])) {
			return true
		}
	}

	if raw, has := body["deliverable_expected"]; has && strings.TrimSpace(stringFromAny(raw)) == "" && strings.TrimSpace(stringFromAny(rec.Metadata["deliverable_expected"])) != "" {
		return true
	}
	if v := strings.TrimSpace(stringFrom(body, "title")); v != "" && v != strings.TrimSpace(rec.Title) {
		return true
	}
	if dv, has := body["description"]; has && strings.TrimSpace(stringFromAny(dv)) != strings.TrimSpace(rec.Description) {
		return true
	}

	return false
}

func (s *Service) planItemPatch(w http.ResponseWriter, r *http.Request, rec TaskRecord, actor string, adminLike bool) {
	body := readOptionalJSONMap(r)

	historyLocked, lockErr := s.workbenchHistoryLocked(r.Context(), rec)
	if lockErr != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "暂无法核对工作台同步记录，请稍后重试"})
		return
	}
	if historyLocked && workbenchLinkChange(body, rec.Metadata) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": workbenchHistoryLockedMessage, "code": "workbench_history_locked"})
		return
	}

	if requested, present := body["workbench_goal"]; present && rec.Metadata["workbench_goal"] != nil &&
		actor == planItemOwner(rec) && stringFromAny(rec.Metadata["source"]) == "assigned" &&
		firstString(stringFromAny(rec.Metadata["inserted_by"]), rec.Creator) != actor {
		oldJSON, _ := json.Marshal(rec.Metadata["workbench_goal"])
		var old WorkbenchGoal
		_ = json.Unmarshal(oldJSON, &old)
		ref := mapFromAny(requested)
		if old.ProjectID != stringFromAny(ref["project_id"]) || old.CycleID != stringFromAny(ref["cycle_id"]) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "已派发项目任务的目标关联须由派发者或主管调整"})
			return
		}
	}

	if requested, present := body["workbench_task"]; present && rec.Metadata["workbench_task"] != nil &&
		actor == planItemOwner(rec) && stringFromAny(rec.Metadata["source"]) == "assigned" &&
		firstString(stringFromAny(rec.Metadata["inserted_by"]), rec.Creator) != actor &&
		stringFromAny(mapFromAny(requested)["id"]) != stringFromAny(mapFromAny(rec.Metadata["workbench_task"])["id"]) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "已派发项目任务的工作台任务须由派发者或主管调整"})
		return
	}
	meta := map[string]any{}
	wbTask, wbTaskPresent, wbTaskOK := s.resolveWorkbenchTask(w, r, body, planItemOwner(rec), rec.Metadata["workbench_task"])
	if !wbTaskOK {
		return
	}
	if wbTaskPresent {
		meta["workbench_task"] = wbTask
	}
	goal, goalPresent, goalOK := s.resolveWorkbenchGoal(w, r, body, planItemOwner(rec), rec.Metadata["workbench_goal"])
	if !goalOK {
		return
	}
	if goalPresent {
		meta["workbench_goal"] = goal
	}

	if raw, has := body["workbench_refs"]; has {
		refs, err := parseWorkbenchRefs(raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		meta["workbench_refs"] = refs
	}
	for _, k := range []string{"plan_kind", "value_level", "deliverable_expected", "deliverable_type", "recurrence"} {
		if v := strings.TrimSpace(stringFrom(body, k)); v != "" {
			meta[k] = v
		}
	}

	if raw, has := body["deliverable_expected"]; has && strings.TrimSpace(stringFromAny(raw)) == "" {
		meta["deliverable_expected"] = ""
	}
	if weekOf := normalizeWeekOfKey(stringFrom(body, "week_of")); weekOf != "" {
		meta["week_of"] = weekOf
	}

	if v, has := body["plan_date"]; has {
		planDate := strings.TrimSpace(stringFromAny(v))
		meta["plan_date"] = planDate
		if derived := planWeekOfFromPlanDate(planDate); derived != "" {
			meta["week_of"] = derived
		}
	}

	if v := strings.TrimSpace(stringFrom(body, "department")); v != "" && adminLike {
		meta["department"] = v
	}

	if _, has := body["attachments"]; has {
		meta["attachments"] = normalizeAttachments(body["attachments"])
	}
	if _, has := body["estimate_hours"]; has {
		newH := floatFromBody(body, "estimate_hours")
		oldH := numFromAny(rec.Metadata["estimate_hours"])
		meta["estimate_hours"] = newH
		if newH != oldH {

			_ = s.appendTaskComment(map[string]any{
				"task_id":         rec.ID,
				"author_username": actor,
				"author_display":  actor,
				"body":            "【工时调整】预计工时 " + trimNum(oldH) + "h → " + trimNum(newH) + "h" + reasonSuffix(stringFrom(body, "reason")),
			})
		}
	}

	pk := firstString(stringFromAny(meta["plan_kind"]), stringFromAny(rec.Metadata["plan_kind"]))
	vl := firstString(stringFromAny(meta["value_level"]), stringFromAny(rec.Metadata["value_level"]))
	if _, a := meta["plan_kind"]; a {
		meta["quadrant"] = planQuadrant(pk, vl)
	} else if _, b := meta["value_level"]; b {
		meta["quadrant"] = planQuadrant(pk, vl)
	}
	patch := map[string]any{"metadata": meta}
	if v := strings.TrimSpace(stringFrom(body, "title")); v != "" {
		patch["title"] = v
	}
	if dv, has := body["description"]; has {
		patch["description"] = strings.TrimSpace(stringFromAny(dv))
	}

	selfManagerEdit := actor == planItemOwner(rec) && s.isSelfPlanManager(r.Context(), actor, "")

	curPlanStatus := stringFromAny(rec.Metadata["plan_status"])
	hasTaskAfter := rec.Metadata["workbench_task"] != nil
	if wbTaskPresent {
		hasTaskAfter = wbTask != nil
	}
	autoKept := workbenchTaskAutoApprovedMeta(rec.Metadata) && hasTaskAfter
	if workbenchTaskAutoApprovedMeta(rec.Metadata) && !hasTaskAfter {
		meta["auto_approved"] = ""
	}
	reverted := planPatchContentChanged(rec, body) && curPlanStatus == "approved" && !selfManagerEdit && !autoKept

	autoApproved := workbenchTaskAutoApprovable(curPlanStatus, wbTask, wbTaskPresent)
	if autoApproved {
		applyWorkbenchTaskAutoApprove(meta, rec.Metadata, planItemOwner(rec), time.Now())
	}
	if reverted {
		meta["plan_status"] = "plan_pending"
		meta["started_at"] = ""
		meta["started_by"] = ""
		meta["accepted_at"] = ""
		meta["accepted_by"] = ""
		if mgr := s.managerOf(r.Context(), planItemOwner(rec)); mgr != "" {
			s.recordFeed(r.Context(), FeedNotification{
				Recipients: []string{mgr},
				Kind:       feedPlanSubmitted,
				Title:      feedTitleKey(feedPlanSubmitted),
				RefType:    "task",
				RefID:      rec.ID,
				Actor:      actor,
				Payload:    map[string]any{"task_id": rec.ID, "task_title": rec.Title, "actor": actor, "reverted": true, "url": taskFeedURL(rec.ID)},
				DedupeKey:  "plan_reverted:" + rec.ID,
				Push: &PushPayload{
					Title: "计划有更新", Body: rec.Title, Kind: "plan", URL: taskFeedURL(rec.ID),
					Tag: "plan-reverted-" + rec.ID, Sound: "default",
					Data: map[string]any{"kind": "plan_submitted", "task_id": rec.ID, "url": taskFeedURL(rec.ID)},
				},
			})
		}
	}
	updated, _, err := s.tasks.Update(r.Context(), rec.ID, patch)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if reverted {
		s.recordTransition(r.Context(), rec.ID, actor, "edit_resubmit", "approved", "plan_pending", "内容变更,重新待审")
	}
	if autoApproved {
		s.recordTransition(r.Context(), rec.ID, actor, workbenchTaskAutoApproveLabel, firstString(curPlanStatus, "draft"), "approved", workbenchTaskAutoApproveNote)
		s.afterWorkbenchTaskAutoApprove(r.Context(), updated)
	}
	if err := s.syncPlanRecurringTemplate(r.Context(), updated); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item": planItemView(updated)})
}

func appendTransitionList(existing any, ts, actor, action, from, to, note string) []any {
	list := []any{}
	if e, ok := existing.([]any); ok {
		list = append(list, e...)
	}
	entry := map[string]any{"ts": ts, "actor": actor, "action": action}
	if from != "" {
		entry["from_status"] = from
	}
	if to != "" {
		entry["to_status"] = to
	}
	if strings.TrimSpace(note) != "" {
		entry["note"] = note
	}
	return append(list, entry)
}

func (s *Service) recordTransition(ctx context.Context, taskID, actor, action, from, to, note string) {
	if strings.TrimSpace(taskID) == "" {
		return
	}
	rec, found, err := s.tasks.Get(ctx, taskID)
	if err != nil || !found {
		return
	}
	list := appendTransitionList(rec.Metadata["transitions"], time.Now().UTC().Format(time.RFC3339), actor, action, from, to, note)
	_, _, _ = s.tasks.Update(ctx, taskID, map[string]any{"metadata": map[string]any{"transitions": list}})
}

func planApprovePatch(rec TaskRecord, owner string) map[string]any {
	now := time.Now().UTC().Format(time.RFC3339)
	patch := map[string]any{"metadata": map[string]any{"plan_status": "approved"}}
	if stringFromAny(rec.Metadata["accepted_at"]) == "" {
		patch["accepted_at"] = now
		patch["accepted_by"] = owner
	}
	if stringFromAny(rec.Metadata["started_at"]) == "" {
		patch["started_at"] = now
		patch["started_by"] = owner
	}
	return patch
}

func planAutoStartMeta(meta, existing map[string]any, owner string, now time.Time) {
	owner = normalizeUsername(owner)
	if meta == nil || owner == "" || strings.TrimSpace(stringFromAny(meta["plan_status"])) != "approved" {
		return
	}
	ts := now.UTC().Format(time.RFC3339)
	for _, pair := range [][2]string{{"accepted_at", "accepted_by"}, {"started_at", "started_by"}} {
		if stringFromAny(meta[pair[0]]) != "" || stringFromAny(existing[pair[0]]) != "" {
			continue
		}
		meta[pair[0]] = ts
		meta[pair[1]] = owner
	}
}

func (s *Service) planItemApprove(w http.ResponseWriter, r *http.Request, rec TaskRecord, actor string) {
	updated, err := s.planApproveCore(r.Context(), rec, actor)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item": planItemView(updated)})
}

func (s *Service) planApproveCore(ctx context.Context, rec TaskRecord, actor string) (TaskRecord, error) {
	owner := planItemOwner(rec)
	updated, _, err := s.tasks.Update(ctx, rec.ID, planApprovePatch(rec, firstString(owner, actor)))
	if err != nil {
		return updated, err
	}
	s.recordTransition(ctx, rec.ID, actor, "approve", stringFromAny(rec.Metadata["plan_status"]), "approved", "")
	s.settleFeedRef(ctx, "task", rec.ID, []string{feedPlanSubmitted}, nil)
	if err := s.syncPlanRecurringTemplate(ctx, updated); err != nil {
		return updated, err
	}
	if owner != "" {
		s.recordFeed(ctx, FeedNotification{
			Recipients: []string{owner},
			Kind:       feedPlanApproved,
			Title:      feedTitleKey(feedPlanApproved),
			RefType:    "task",
			RefID:      rec.ID,
			Actor:      actor,
			Payload:    map[string]any{"task_id": rec.ID, "task_title": rec.Title, "actor": actor, "url": taskFeedURL(rec.ID)},
			DedupeKey:  "plan_approved:" + rec.ID,
			Push: &PushPayload{
				Title: "周计划已通过", Body: rec.Title, Kind: "plan", URL: taskFeedURL(rec.ID),
				Tag: "plan-approved-" + rec.ID, Sound: "default",
				Data: map[string]any{"kind": "plan_approved", "task_id": rec.ID, "url": taskFeedURL(rec.ID)},
			},
		})
	}

	if owner != "" {
		s.recomputePlanTimeline(ctx, owner, time.Now().UTC(), nil)
	}
	return updated, nil
}

func (s *Service) planItemReturn(w http.ResponseWriter, r *http.Request, rec TaskRecord, actor string) {
	body := readOptionalJSONMap(r)
	reason := strings.TrimSpace(stringFrom(body, "reason"))
	if reason == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "请写打回理由"})
		return
	}
	if err := s.planReturnCore(r.Context(), rec, actor, reason); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) planReturnCore(ctx context.Context, rec TaskRecord, actor string, reason string) error {
	updated, _, err := s.tasks.Update(ctx, rec.ID, map[string]any{"metadata": map[string]any{"plan_status": "returned", "review_note": reason}})
	if err != nil {
		return err
	}
	_ = s.syncPlanRecurringTemplate(ctx, updated)
	s.recordTransition(ctx, rec.ID, actor, "return", stringFromAny(rec.Metadata["plan_status"]), "returned", reason)
	s.settleFeedRef(ctx, "task", rec.ID, []string{feedPlanSubmitted}, nil)
	_ = s.appendTaskComment(map[string]any{"task_id": rec.ID, "author_username": actor, "author_display": actor, "body": "【计划打回】" + reason})
	owner := planItemOwner(rec)
	if owner != "" {
		s.recordFeed(ctx, FeedNotification{
			Recipients: []string{owner},
			Kind:       feedPlanReturned,
			Title:      feedTitleKey(feedPlanReturned),
			RefType:    "task",
			RefID:      rec.ID,
			Actor:      actor,
			Payload:    map[string]any{"task_id": rec.ID, "task_title": rec.Title, "actor": actor, "reason": reason, "url": taskFeedURL(rec.ID)},
			Push: &PushPayload{
				Title: "周计划被打回", Body: rec.Title, Kind: "action-required", URL: taskFeedURL(rec.ID),
				Tag: "plan-returned-" + rec.ID, Sound: "default", HighPriority: true,
				Data: map[string]any{"kind": "plan_returned", "task_id": rec.ID, "url": taskFeedURL(rec.ID)},
			},
		})
	}
	return nil
}

func (s *Service) handlePlanWeek(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	weekOf := normalizeWeekOfKey(firstString(
		r.URL.Query().Get("week_of"),
		isoWeekOf(time.Now().In(workerLocation())),
	))
	actor := normalizeUsername(identity.Username)

	taskOnlySelf := s.taskOnlyRestricted(r.Context(), actor)

	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("scope")), "all") ||
		strings.TrimSpace(r.URL.Query().Get("user")) == "*" {
		allowed := map[string]struct{}{actor: {}}
		if visible, _, verr := s.teamVisibleUsernames(actor); verr == nil {
			for u := range visible {
				allowed[u] = struct{}{}
			}
		}

		audience, aerr := s.taskAudienceFor(r.Context(), actor)
		if aerr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify task audience"})
			return
		}
		for u := range allowed {
			if !audience.allows([]string{u}) {
				delete(allowed, u)
			}
		}

		cacheKey := planWeekCacheKey("all", weekOf, sortedUsernameSetKey(allowed), workerLocalToday(time.Now()), audience.Mode)
		version, served := s.servePlanWeekCached(w, r, cacheKey, weekOf)
		if served {
			return
		}
		all, err := s.planWeekReadItems(r.Context(), "", weekOf, true)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		views := make([]map[string]any, 0, len(all))
		kept := make([]TaskRecord, 0, len(all))
		for _, it := range all {
			if _, ok := allowed[normalizeUsername(planItemOwner(it))]; !ok {
				continue
			}
			if !audience.allowsRecord(it) {
				continue
			}
			views = append(views, planItemView(it))
			kept = append(kept, it)
		}
		s.applyWorkbenchLinkLocks(r.Context(), kept, views)

		s.planWeekRespond(w, r, cacheKey, version, map[string]any{"ok": true, "scope": "all", "week_of": weekOf, "items": views, "count": len(views)})
		return
	}

	user := firstString(normalizeUsername(r.URL.Query().Get("user")), actor)
	if taskOnlySelf {
		user = actor
	}

	if allowed, aerr := s.planWeekReadAllowed(r.Context(), identity, actor, user); aerr != nil {
		log.Printf("plan week: authz check failed (actor=%s target=%s): %v", actor, user, aerr)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "authorization check failed"})
		return
	} else if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "not allowed to view this member's plan"})
		return
	}
	country := s.countryOf(r.Context(), user)
	cacheKey := planWeekCacheKey("user", user, weekOf, country, workerLocalToday(time.Now()))
	version, served := s.servePlanWeekCached(w, r, cacheKey, weekOf)
	if served {
		return
	}
	items, err := s.planWeekReadItems(r.Context(), user, weekOf, false)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	views := make([]map[string]any, 0, len(items))
	for _, it := range items {
		views = append(views, planItemView(it))
	}

	s.applyWorkbenchLinkLocks(r.Context(), items, views)
	days, workingDays, capHours := s.planWeekDays(r.Context(), weekOf, country, items)
	cap, dist := planWeekAgg(items, capHours)
	cap["working_days"] = workingDays
	s.planWeekRespond(w, r, cacheKey, version, map[string]any{"ok": true, "user": user, "week_of": weekOf, "items": views, "capacity": cap, "distribution": dist, "days": days})
}

func (s *Service) handlePlanSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	username := normalizeUsername(identity.Username)
	body := readOptionalJSONMap(r)
	weekOf := normalizeWeekOfKey(stringFrom(body, "week_of"))
	if weekOf == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "week_of 必填"})
		return
	}
	items, err := s.planItemsForUserWeek(r.Context(), username, weekOf)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	selfManager := s.isSelfPlanManager(r.Context(), username, identity.Roles)
	submitted := 0
	for _, it := range items {
		st := stringFromAny(it.Metadata["plan_status"])

		if st != "draft" && st != "returned" {
			continue
		}
		patch := map[string]any{"metadata": map[string]any{"plan_status": "plan_pending"}}
		action, to := "submit", "plan_pending"
		if selfManager {
			patch = planApprovePatch(it, username)
			action, to = "approve", "approved"
		}
		if updated, _, err := s.tasks.Update(r.Context(), it.ID, patch); err == nil {
			submitted++
			_ = s.syncPlanRecurringTemplate(r.Context(), updated)
			note := ""
			if selfManager {
				note = "主管自排直接生效"
			}
			s.recordTransition(r.Context(), it.ID, username, action, st, to, note)
		}
	}
	if submitted > 0 && !selfManager {
		if mgr := s.managerOf(r.Context(), username); mgr != "" {
			s.recordFeed(r.Context(), FeedNotification{
				Recipients: []string{mgr},
				Kind:       feedPlanSubmitted,
				Title:      planWeekTitleKey(feedPlanSubmitted),
				RefType:    "digest",
				RefID:      planWeekRefID(username, weekOf),
				Actor:      username,
				Payload:    map[string]any{"actor": username, "username": username, "week_of": weekOf, "count": submitted, "url": "/workbench-next/?tab=tasks"},

				DedupeKey: "plan_submitted:" + username + ":" + weekOf + ":" + planWeekDedupeBucket(time.Now()),
				Push: &PushPayload{
					Title: "收到周计划", Body: "@" + username + " 提交了 " + weekOf + " 的周计划待审", Kind: "plan",
					URL: "/workbench-next/?tab=tasks", Tag: "plan-submitted-" + username + "-" + weekOf, Sound: "default",
					Data: map[string]any{"kind": "plan_submitted", "week_of": weekOf, "actor": username},
				},
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "week_of": weekOf, "submitted": submitted})
}

func (s *Service) handlePlanReview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	actor := normalizeUsername(identity.Username)
	weekOf := normalizeWeekOfKey(r.URL.Query().Get("week_of"))
	visible, _, err := s.teamVisibleUsernames(actor)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	allItems, err := s.planItemsForUserWeek(r.Context(), "", weekOf)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	itemsByUser := map[string][]TaskRecord{}
	pendingByUser := map[string][]map[string]any{}
	for _, item := range allItems {
		user := planItemOwner(item)
		if user == "" || user == actor {
			continue
		}
		if _, allowed := visible[user]; !allowed {
			continue
		}
		itemsByUser[user] = append(itemsByUser[user], item)
		if stringFromAny(item.Metadata["plan_status"]) == "plan_pending" {
			pendingByUser[user] = append(pendingByUser[user], planItemView(item))
		}
	}
	pendingUsers := make([]string, 0, len(pendingByUser))
	for user := range pendingByUser {
		pendingUsers = append(pendingUsers, user)
	}
	sort.Strings(pendingUsers)
	countries := s.planReviewCountries(r.Context(), pendingUsers)
	holidayCache := map[string]map[string]string{}
	monday, validWeek := mondayOfISOWeek(weekOf)
	subs := make([]map[string]any, 0, len(pendingUsers))
	for _, user := range pendingUsers {
		items := itemsByUser[user]
		country := countries[user]
		holidays, loaded := holidayCache[country]
		if !loaded {
			holidays = map[string]string{}
			if validWeek {
				sunday := monday.AddDate(0, 0, 6)
				holidays = s.holidaysInRange(r.Context(), monday.Format("2006-01-02"), sunday.Format("2006-01-02"), country)
			}
			holidayCache[country] = holidays
		}
		days, workingDays, capHours := planWeekDaysWithHolidays(weekOf, items, holidays)
		cap, dist := planWeekAgg(items, capHours)
		cap["working_days"] = workingDays
		subs = append(subs, map[string]any{"user": user, "items": pendingByUser[user], "capacity": cap, "distribution": dist, "days": days})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "week_of": weekOf, "subordinates": subs})
}

func (s *Service) canManagePlanOf(r *http.Request, actor string, target string) bool {

	return s.newTaskAuthzScope(r, actor).canManagePlanOf(target)
}

func (s *Service) handlePlanInsert(w http.ResponseWriter, r *http.Request) {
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
	idempotencyKey := strings.TrimSpace(stringFrom(body, "idempotency_key"))
	target := normalizeUsername(stringFrom(body, "target_user"))
	title := strings.TrimSpace(stringFrom(body, "title"))
	planDate := strings.TrimSpace(stringFrom(body, "plan_date"))
	requestedWeekOf := normalizeWeekOfKey(stringFrom(body, "week_of"))
	weekOf := normalizePlanWeekOf(requestedWeekOf, planDate)
	if target == "" || title == "" || weekOf == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "target_user / title / week_of 必填"})
		return
	}
	if idempotencyKey != "" {
		if err := validateGovernedPlanInsertInput(body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if _, ok := mondayOfISOWeek(weekOf); !ok {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "week_of must be a valid ISO week or date"})
			return
		}
		if planDate != "" && validPlanDate(planDate) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "plan_date must be YYYY-MM-DD"})
			return
		}
		if planDate != "" && requestedWeekOf != "" && requestedWeekOf != weekOf {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "plan_date must belong to week_of"})
			return
		}
	}

	if !s.canManagePlanOf(r, actor, target) {
		status := http.StatusOK
		if idempotencyKey != "" {
			status = http.StatusForbidden
		}
		writeJSON(w, status, map[string]any{"error": "只能给自己或自己管辖范围内的成员排计划"})
		return
	}
	planKind := normalizePlanKind(stringFrom(body, "plan_kind"))
	valueLevel := firstString(strings.ToLower(strings.TrimSpace(stringFrom(body, "value_level"))), "normal")
	task := TaskRecord{
		Title:       title,
		Description: strings.TrimSpace(stringFrom(body, "description")),
		Status:      "open",
		Priority:    "normal",
		Creator:     actor,
		Assignee:    target,
		DueAt:       strings.TrimSpace(stringFrom(body, "due_at")),
		Metadata: map[string]any{
			"source":               "assigned",
			"assignees":            []any{target},
			"plan_kind":            planKind,
			"value_level":          valueLevel,
			"quadrant":             planQuadrant(planKind, valueLevel),
			"estimate_hours":       floatFromBody(body, "estimate_hours"),
			"week_of":              weekOf,
			"plan_date":            planDate,
			"plan_status":          "approved",
			"deliverable_expected": strings.TrimSpace(stringFrom(body, "deliverable_expected")),
			"deliverable_type":     firstString(strings.TrimSpace(stringFrom(body, "deliverable_type")), "note"),
			"recurrence":           strings.TrimSpace(stringFrom(body, "recurrence")),
			"inserted_by":          actor,
			"insert_reason":        strings.TrimSpace(stringFrom(body, "reason")),
			"attachments":          normalizeAttachments(body["attachments"]),
		},
	}
	var priorGoal any
	if idempotencyKey != "" && body["workbench_goal"] != nil {
		var err error
		priorGoal, err = s.priorPlanInsertGoal(r.Context(), actor, idempotencyKey)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "暂无法核对已派发任务，请稍后重试"})
			return
		}
	}
	wbTask, wbTaskPresent, wbTaskOK := s.resolveWorkbenchTask(w, r, body, target, nil)
	if !wbTaskOK {
		return
	}
	goal, goalPresent, goalOK := s.resolveWorkbenchGoal(w, r, body, target, priorGoal)
	if !goalOK {
		return
	}
	if goalPresent {
		task.Metadata["workbench_goal"] = goal
	}
	if wbTaskPresent {
		task.Metadata["workbench_task"] = wbTask
	}

	if !s.applyContinuesWork(w, r.Context(), body, target, task.Metadata) {
		return
	}
	planAutoStartMeta(task.Metadata, nil, target, time.Now())
	var created TaskRecord
	var replayed bool
	var effectJobID string
	var err error
	if idempotencyKey != "" {
		task.Metadata["transitions"] = appendTransitionList(nil, time.Now().UTC().Format(time.RFC3339), actor, "insert", "", "approved",
			strings.TrimSpace(stringFrom(body, "reason")))
		task = s.stampTaskCreatorAuthority(r.Context(), task, identity.Roles)
		created, replayed, effectJobID, err = s.createPlanInsertIdempotent(r.Context(), actor, idempotencyKey, task)
	} else {
		created, err = s.createTaskWithVoiceReminders(r.Context(), task, identity.Roles)
	}
	if err != nil {
		var conflict *planInsertConflictError
		if errors.As(err, &conflict) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": conflict.Error()})
			return
		}
		if strings.Contains(err.Error(), "idempotency_key must contain") {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if effectJobID != "" {
		if _, effectErr := s.processTaskAssignedEffectJob(r.Context(), effectJobID); effectErr != nil {
			log.Printf("worker plan insert effect deferred job=%s task=%s: %v", effectJobID, created.ID, effectErr)
		}
	}
	if replayed {
		recomputeAt := time.Now().UTC()
		if t, err := time.ParseInLocation("2006-01-02", planDate, workerLocation()); err == nil {
			recomputeAt = t
		}
		s.recomputePlanTimeline(r.Context(), target, recomputeAt, nil)
		items, _ := s.planItemsForUserWeek(r.Context(), target, weekOf)
		_, workingDays, capHours := s.planWeekDays(r.Context(), weekOf, s.countryOf(r.Context(), target), items)
		cap, _ := planWeekAgg(items, capHours)
		cap["working_days"] = workingDays
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item": planItemView(created), "capacity": cap, "deduped": true})
		return
	}
	if err := s.syncPlanRecurringTemplate(r.Context(), created); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if idempotencyKey == "" {
		s.recordTransition(r.Context(), created.ID, actor, "insert", "", "approved", strings.TrimSpace(stringFrom(body, "reason")))
		s.recordFeed(r.Context(), FeedNotification{
			Recipients: []string{target},
			Kind:       feedPlanInserted,
			Title:      feedTitleKey(feedPlanInserted),
			RefType:    "task",
			RefID:      created.ID,
			Actor:      actor,
			Payload:    map[string]any{"task_id": created.ID, "task_title": title, "actor": actor, "url": taskFeedURL(created.ID)},
			Push: &PushPayload{
				Title: "主管给你安排了计划", Body: title, Kind: "task-assigned", URL: taskFeedURL(created.ID),
				Tag: "plan-inserted-" + created.ID, Sound: "default", HighPriority: true,
				Data: map[string]any{"kind": "plan_inserted", "task_id": created.ID, "url": taskFeedURL(created.ID)},
			},
		})
	}

	recomputeAt := time.Now().UTC()
	if t, err := time.ParseInLocation("2006-01-02", planDate, workerLocation()); err == nil {
		recomputeAt = t
	}
	s.recomputePlanTimeline(r.Context(), target, recomputeAt, nil)

	items, _ := s.planItemsForUserWeek(r.Context(), target, weekOf)
	_, workingDays, capHours := s.planWeekDays(r.Context(), weekOf, s.countryOf(r.Context(), target), items)
	cap, _ := planWeekAgg(items, capHours)
	cap["working_days"] = workingDays
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item": planItemView(created), "capacity": cap, "deduped": false})
}

func (s *Service) handlePlanApproveWeek(w http.ResponseWriter, r *http.Request) {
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
	target := normalizeUsername(firstString(stringFrom(body, "user"), stringFrom(body, "target_user")))
	weekOf := normalizeWeekOfKey(stringFrom(body, "week_of"))
	if target == "" || weekOf == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "user / week_of 必填"})
		return
	}

	if !s.canManagePlanOf(r, actor, target) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "只有上级才能通过下属的计划"})
		return
	}
	items, err := s.planItemsForUserWeek(r.Context(), target, weekOf)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	approved := 0
	for _, it := range items {
		st := stringFromAny(it.Metadata["plan_status"])
		if st != "plan_pending" && st != "returned" {
			continue
		}
		if updated, _, err := s.tasks.Update(r.Context(), it.ID, planApprovePatch(it, firstString(planItemOwner(it), target))); err == nil {
			approved++
			_ = s.syncPlanRecurringTemplate(r.Context(), updated)
			s.recordTransition(r.Context(), it.ID, actor, "approve", st, "approved", "整周通过")
		}
	}
	if approved > 0 {
		s.recordFeed(r.Context(), FeedNotification{
			Recipients: []string{target},
			Kind:       feedPlanApproved,
			Title:      planWeekTitleKey(feedPlanApproved),
			RefType:    "digest",
			RefID:      planWeekRefID(target, weekOf),
			Actor:      actor,
			Payload:    map[string]any{"actor": actor, "username": target, "week_of": weekOf, "count": approved, "url": "/workbench-next/?tab=tasks"},
			DedupeKey:  "plan_week_approved:" + target + ":" + weekOf + ":" + planWeekDedupeBucket(time.Now()),
			Push: &PushPayload{
				Title: "周计划已通过", Body: weekOf + " 的周计划已通过", Kind: "plan",
				URL: "/workbench-next/?tab=tasks", Tag: "plan-week-approved-" + target + "-" + weekOf, Sound: "default",
				Data: map[string]any{"kind": "plan_approved", "week_of": weekOf},
			},
		})
	}
	if approved > 0 {

		s.settleFeedRef(r.Context(), "digest", planWeekRefID(target, weekOf), []string{feedPlanSubmitted}, nil)
	}
	if approved > 0 {

		s.recomputePlanTimeline(r.Context(), target, time.Now().UTC(), nil)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "approved": approved, "user": target, "week_of": weekOf})
}

func (s *Service) handlePlanRetro(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	actor := normalizeUsername(identity.Username)
	weekOf := normalizeWeekOfKey(firstString(r.URL.Query().Get("week_of"), isoWeekOf(time.Now().In(workerLocation()))))
	user := firstString(normalizeUsername(r.URL.Query().Get("user")), actor)
	if s.taskOnlyRestricted(r.Context(), actor) && user != actor {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "not allowed to view this member's plan retro"})
		return
	}
	if allowed, authErr := s.planWeekReadAllowed(r.Context(), identity, actor, user); authErr != nil {
		log.Printf("plan retro: authz check failed (actor=%s target=%s): %v", actor, user, authErr)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "authorization check failed"})
		return
	} else if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "not allowed to view this member's plan retro"})
		return
	}
	items, err := s.planItemsForUserWeek(r.Context(), user, weekOf)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	type qd struct {
		planned, done float64
		total, doneN  int
	}
	dist := map[string]*qd{"core": {}, "growth": {}, "chore": {}, "explore": {}}
	plannedHours, doneHours := 0.0, 0.0
	total, done := 0, 0
	deliverables := []map[string]any{}
	for _, it := range items {
		h := planEstimateHours(it.Metadata)
		q := firstString(stringFromAny(it.Metadata["quadrant"]), planQuadrant(stringFromAny(it.Metadata["plan_kind"]), stringFromAny(it.Metadata["value_level"])))
		isDone := strings.EqualFold(it.Status, "done")
		total++
		plannedHours += h
		if d, ok := dist[q]; ok {
			d.total++
			d.planned += h
		}
		if isDone {
			done++
			doneHours += h
			if d, ok := dist[q]; ok {
				d.doneN++
				d.done += h
			}
		}
		deliverables = append(deliverables, map[string]any{
			"task_id":              it.ID,
			"title":                it.Title,
			"quadrant":             q,
			"estimate_hours":       h,
			"done":                 isDone,
			"deliverable_expected": stringFromAny(it.Metadata["deliverable_expected"]),
			"deliverable_type":     stringFromAny(it.Metadata["deliverable_type"]),
			"completion_note":      stringFromAny(it.Metadata["completion_note"]),
		})
	}
	composition := map[string]any{}
	for k, d := range dist {
		composition[k] = map[string]any{
			"planned_hours": round1(d.planned), "done_hours": round1(d.done),
			"total": d.total, "done": d.doneN,
		}
	}
	rate := 0.0
	if total > 0 {
		rate = round1(float64(done) / float64(total) * 100)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "user": user, "week_of": weekOf,
		"summary": map[string]any{
			"total": total, "done": done, "completion_rate": rate,
			"planned_hours": round1(plannedHours), "done_hours": round1(doneHours),
		},
		"composition":  composition,
		"deliverables": deliverables,
	})
}

func trimNum(f float64) string {
	if f == float64(int(f)) {
		return strconv.Itoa(int(f))
	}
	return strconv.FormatFloat(f, 'f', 1, 64)
}

func reasonSuffix(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ""
	}
	return "（" + reason + "）"
}

func (s *Service) planWeekReadAllowed(ctx context.Context, identity requestauth.Identity, actor, target string) (bool, error) {
	actor = normalizeUsername(actor)
	target = normalizeUsername(target)
	if target == "" || actor == target {
		return true, nil
	}

	if audience, err := s.taskAudienceFor(ctx, actor); err != nil {
		return false, err
	} else if !audience.allows([]string{target}) {
		return false, nil
	}

	if allowed, err := s.companyAllows(ctx, workerViewer(identity), target); err != nil {
		return false, err
	} else if !allowed {
		return false, nil
	}
	if platformauthz.HasSessionRole(identity.Roles, "system_admin") || platformauthz.HasSessionRole(identity.Roles, "super_admin") {
		return true, nil
	}

	if visible, _, err := s.teamVisibleUsernames(actor); err == nil && visible != nil {
		if _, ok := visible[target]; ok {
			return true, nil
		}
	}
	if s.db == nil {
		return false, nil
	}

	employees, err := orgscope.Directory(ctx, s.db)
	if err != nil {
		return false, err
	}
	actorRec, aok := employees[actor]
	targetRec, tok := employees[target]
	if !aok || !tok {
		return false, nil
	}
	actorDept := strings.TrimSpace(actorRec.Department)
	targetDept := strings.TrimSpace(targetRec.Department)
	if actorDept == "" || !strings.EqualFold(actorDept, targetDept) {
		return false, nil
	}
	if isManagerRole(actorRec.Role) {
		return true, nil
	}
	allowed, _, err := platformauthz.HasPermission(ctx, s.db, identity.Username, identity.UID, identity.Roles, "worker.plan.dept_view")
	if err != nil {
		return false, err
	}
	return allowed, nil
}

func planPendingOnly(q *TaskQuery) {
	q.MetadataEquals = map[string]string{"plan_status": "plan_pending"}
}

func planDateAround(now time.Time) func(*TaskQuery) {
	return func(q *TaskQuery) {
		day := now.UTC()
		q.PlanDateFrom = day.AddDate(0, 0, -1).Format("2006-01-02")
		q.PlanDateTo = day.AddDate(0, 0, 1).Format("2006-01-02")
	}
}
