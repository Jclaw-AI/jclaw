package worker

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
)

const (
	digestPlanMinute    = 10*60 + 0
	digestSummaryMinute = 19*60 + 30
	digestListLimit     = 6
)

type digestBucket struct {
	dueToday   []map[string]any
	completed  []map[string]any
	overdue    []map[string]any
	inProgress int
}

func (s *Service) dispatchDailyDigest(ctx context.Context, now time.Time) error {
	if !s.config.DigestEnabled || s.db == nil {
		return nil
	}
	loc := workerLocation()
	local := now.In(loc)
	mins := local.Hour()*60 + local.Minute()
	var phase string
	switch {
	case mins >= digestSummaryMinute:
		phase = "summary"
	case mins >= digestPlanMinute:
		phase = "plan"
	default:
		return nil
	}
	date := local.Format("2006-01-02")
	dayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	dayEnd := dayStart.Add(24 * time.Hour)

	if (digestIsWeekend(local) && !s.calendarIsMakeupWorkday(ctx, date, "CN")) || s.digestIsHoliday(ctx, date) {
		return nil
	}

	kind := feedDailyPlan
	if phase == "summary" {
		kind = feedDailySummary
	}

	if s.digestAlreadySentToday(ctx, kind, dayStart) {
		return nil
	}

	employees, err := orgscope.Directory(ctx, s.db)
	if err != nil {
		return err
	}
	if len(employees) == 0 {
		return nil
	}

	result, err := s.queryTasksReported(ctx, "daily-digest", TaskQuery{})
	if err != nil {
		return err
	}
	records := result.Records

	buckets := buildDigestBuckets(records, now, dayStart, dayEnd, date)

	for _, emp := range employees {
		if !emp.Active {
			continue
		}
		role := digestRole(emp, employees)
		scope := s.digestScopeForCompany(ctx, emp, employees, role)
		payload, push, hasContent := s.buildDigestPayload(phase, role, emp, scope, buckets, employees, date)
		digestIntentCount := 0
		if phase == "summary" && s.pushIntents != nil && s.config.NotificationPolicyMode == pushPolicyEnforce {
			digestIntentCount, _ = s.pushIntents.DigestCount(ctx, emp.Username, now)
			if digestIntentCount > 0 {
				payload["converged_notification_count"] = digestIntentCount
				push.Body += " · 另有 " + itoa(digestIntentCount) + " 条动态"
				push.Policy = &PushPolicyMetadata{Source: "daily_digest", Action: "digest", Priority: "normal", BatchID: "daily-summary:" + date + ":" + emp.Username}
				hasContent = true
			}
		}

		if !hasContent {
			continue
		}
		s.recordFeed(ctx, FeedNotification{
			Recipients: []string{emp.Username},
			Kind:       kind,
			Title:      feedTitleKey(kind),
			Body:       "notif.kind." + kind + ".body",
			RefType:    "digest",
			RefID:      phase + ":" + date,
			Payload:    payload,
			DedupeKey:  kind + ":" + date,
			Push:       push,
		})
		if digestIntentCount > 0 {
			batchID := "daily-summary:" + date + ":" + emp.Username
			_ = s.pushIntents.ReleaseDigest(ctx, emp.Username, now, batchID)
		}
	}
	return nil
}

func (s *Service) digestAlreadySentToday(ctx context.Context, kind string, since time.Time) bool {
	if s.db == nil {
		return false
	}
	var exists bool
	if err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM notifications WHERE kind = $1 AND created_at >= $2)`,
		kind, since).Scan(&exists); err != nil {
		return false
	}
	return exists
}

func digestIsWeekend(local time.Time) bool {
	wd := local.Weekday()
	return wd == time.Saturday || wd == time.Sunday
}

func (s *Service) digestIsHoliday(ctx context.Context, date string) bool {
	if s.db == nil {
		return false
	}
	var exists bool
	if err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM admin_holidays
		   WHERE holiday_date::text = $1
		     AND upper(country) IN ('CN','JP')
		     AND lower(COALESCE(metadata->>'holiday_type','public')) <> 'makeup_workday'
		     AND (status IS NULL OR lower(trim(status)) IN ('', 'approved', 'confirmed')))`,
		date).Scan(&exists); err != nil {
		return false
	}
	return exists
}

func digestRole(emp orgscope.Employee, all map[string]orgscope.Employee) string {
	if roleHasBoss(emp.Role) {
		return "boss"
	}
	hasReports := false
	for _, e := range all {
		if e.Active && e.ReportsTo == emp.Username {
			hasReports = true
			break
		}
	}
	if !hasReports {
		return "staff"
	}
	if emp.ReportsTo == "" {
		return "boss"
	}
	return "manager"
}

func roleHasBoss(role string) bool {
	for _, tok := range strings.Fields(strings.ToLower(role)) {
		switch tok {
		case "ceo", "boss", "president", "founder", "owner":
			return true
		}
	}
	return false
}

func digestScope(emp orgscope.Employee, all map[string]orgscope.Employee, role string) map[string]struct{} {
	out := map[string]struct{}{emp.Username: {}}
	switch role {
	case "staff":
		return out
	case "boss":
		for u, e := range all {
			if e.Active {
				out[u] = struct{}{}
			}
		}
		return out
	default:
		stack := []string{emp.Username}
		seen := map[string]struct{}{}
		for len(stack) > 0 {
			cur := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if _, ok := seen[cur]; ok {
				continue
			}
			seen[cur] = struct{}{}
			for u, e := range all {
				if e.Active && e.ReportsTo == cur {
					out[u] = struct{}{}
					stack = append(stack, u)
				}
			}
		}
		return out
	}
}

func buildDigestBuckets(records []TaskRecord, now, dayStart, dayEnd time.Time, today string) map[string]*digestBucket {
	buckets := map[string]*digestBucket{}
	bucketFor := func(user string) *digestBucket {
		b := buckets[user]
		if b == nil {
			b = &digestBucket{}
			buckets[user] = b
		}
		return b
	}
	for _, rec := range records {
		legacy := taskRecordAsLegacy(rec)
		if boolFromAny(legacy["is_parent"]) || boolFromAny(legacy["is_project"]) {
			continue
		}
		if !planReminderEligibleRecord(rec) {
			continue
		}
		assignees := normalizeWorkerUsernames(anyStrings(legacy["assignees"]))
		if len(assignees) == 0 && rec.Assignee != "" {
			assignees = []string{normalizeUsername(rec.Assignee)}
		}
		if len(assignees) == 0 {
			continue
		}
		status := strings.TrimSpace(strings.ToLower(rec.Status))
		item := map[string]any{"id": rec.ID, "title": taskTitleForChase(legacy), "due_at": rec.DueAt}

		planDate := strings.TrimSpace(stringFromAny(rec.Metadata["plan_date"]))
		for _, u := range assignees {
			b := bucketFor(u)
			switch status {
			case "done":
				if comp, ok := parseWorkerTime(rec.CompletedAt); ok && !comp.Before(dayStart) && comp.Before(dayEnd) {
					b.completed = append(b.completed, item)
				}
			case "open", "accepted", "in_progress", "":
				switch {
				case planDate == "":
					b.inProgress++
				case planDate < today:
					b.overdue = append(b.overdue, item)
				case planDate == today:
					b.dueToday = append(b.dueToday, item)
				}
			}
		}
	}
	return buckets
}

func (s *Service) buildDigestPayload(phase, role string, emp orgscope.Employee, scope map[string]struct{}, buckets map[string]*digestBucket, all map[string]orgscope.Employee, date string) (map[string]any, *PushPayload, bool) {
	payload := map[string]any{"role": role, "date": date, "url": "/workbench-next/?tab=tasks"}

	dueCount, doneCount, overdueCount, inProgress := 0, 0, 0, 0
	var dueList, doneList, overdueList []map[string]any
	for u := range scope {
		b := buckets[u]
		if b == nil {
			continue
		}
		dueCount += len(b.dueToday)
		doneCount += len(b.completed)
		overdueCount += len(b.overdue)
		inProgress += b.inProgress
		dueList = appendScoped(dueList, b.dueToday, u, all)
		doneList = appendScoped(doneList, b.completed, u, all)
		overdueList = appendScoped(overdueList, b.overdue, u, all)
	}

	hasContent := dueCount > 0 || doneCount > 0 || overdueCount > 0 || inProgress > 0

	if phase == "plan" {
		payload["due_today_count"] = dueCount
		payload["in_progress_count"] = inProgress
		payload["overdue_count"] = overdueCount
		payload["due_today"] = limitList(dueList, digestListLimit)
		body := "今天到期 " + itoa(dueCount) + " 件"
		if overdueCount > 0 {
			body += " · 逾期 " + itoa(overdueCount) + " 件"
		}
		if role != "staff" {
			payload["headcount"] = len(scope)
			payload["by_department"] = digestByDepartment(scope, buckets, all)
		}
		return payload, s.digestPush(emp.Username, "今日计划", body), hasContent
	}

	total := dueCount + doneCount + overdueCount
	rate := 0
	if done := doneCount; done+overdueCount > 0 {
		rate = int(float64(done) * 100.0 / float64(done+overdueCount))
	}
	payload["completed_count"] = doneCount
	payload["overdue_count"] = overdueCount
	payload["total_count"] = total
	payload["completion_rate"] = rate
	payload["unfinished"] = limitList(overdueList, digestListLimit)
	body := "今日完成 " + itoa(doneCount) + " 件"
	if overdueCount > 0 {
		body += " · 未完成 " + itoa(overdueCount) + " 件"
	}
	if role != "staff" {
		payload["headcount"] = len(scope)
		payload["by_department"] = digestByDepartment(scope, buckets, all)
		body = "完成率 " + itoa(rate) + "% · 完成 " + itoa(doneCount) + "/" + itoa(total)
	}
	return payload, s.digestPush(emp.Username, "今日总结", body), hasContent
}

func (s *Service) digestPush(username, title, body string) *PushPayload {
	return &PushPayload{
		Title: title,
		Body:  body,
		Kind:  "daily_digest",
		Tag:   "digest-" + username,
		Sound: "default",
		Data:  map[string]any{"url": "/workbench-next/?tab=tasks"},
	}
}

func appendScoped(dst []map[string]any, items []map[string]any, user string, all map[string]orgscope.Employee) []map[string]any {
	name := user
	if e, ok := all[user]; ok && e.DisplayName != "" {
		name = e.DisplayName
	}
	for _, it := range items {
		row := map[string]any{"id": it["id"], "title": it["title"], "due_at": it["due_at"], "assignee": user, "assignee_name": name}
		dst = append(dst, row)
	}
	return dst
}

func digestByDepartment(scope map[string]struct{}, buckets map[string]*digestBucket, all map[string]orgscope.Employee) []map[string]any {
	type agg struct{ done, overdue, due int }
	byDept := map[string]*agg{}
	for u := range scope {
		dept := "未分组"
		if e, ok := all[u]; ok && strings.TrimSpace(e.Department) != "" {
			dept = e.Department
		}
		a := byDept[dept]
		if a == nil {
			a = &agg{}
			byDept[dept] = a
		}
		if b := buckets[u]; b != nil {
			a.done += len(b.completed)
			a.overdue += len(b.overdue)
			a.due += len(b.dueToday)
		}
	}
	out := make([]map[string]any, 0, len(byDept))
	for dept, a := range byDept {
		rate := 0
		if a.done+a.overdue > 0 {
			rate = int(float64(a.done) * 100.0 / float64(a.done+a.overdue))
		}
		out = append(out, map[string]any{"department": dept, "completed": a.done, "overdue": a.overdue, "due_today": a.due, "completion_rate": rate})
	}
	sort.Slice(out, func(i, j int) bool {
		return intFromAny(out[i]["completion_rate"], 0) > intFromAny(out[j]["completion_rate"], 0)
	})
	return out
}

func limitList(list []map[string]any, max int) []map[string]any {
	if len(list) <= max {
		return list
	}
	return list[:max]
}

func itoa(n int) string {
	return strconv.Itoa(n)
}

func (s *Service) digestScopeForCompany(ctx context.Context, emp orgscope.Employee, employees map[string]orgscope.Employee, role string) map[string]struct{} {
	scope := digestScope(emp, employees, role)
	company, err := s.companyVisible(ctx, orgboundaryViewerFor(emp.Username))
	if err != nil {
		return map[string]struct{}{emp.Username: {}}
	}
	return intersectCompanySet(scope, company)
}
