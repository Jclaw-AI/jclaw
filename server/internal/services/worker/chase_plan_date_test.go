package worker

import (
	"testing"
	"time"
)

func TestChaseRespectsPlanDate(t *testing.T) {
	svc := &Service{config: Config{
		ChaserDueSoon:    10 * time.Minute,
		ChaserStaleAfter: 24 * time.Hour,
		ChaserCooldown:   24 * time.Hour,
	}}
	jst := planTimelineLocation("JP")
	at := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, jst) }
	old := at(2026, 10, 19, 15, 0).Format(time.RFC3339)
	incident := at(2026, 10, 21, 18, 37)

	plan := func(extra map[string]any) map[string]any {
		task := map[string]any{"plan_kind": "routine", "plan_status": "approved", "status": "open",
			"assignee": "aki", "created_at": old, "last_update_at": old}
		for k, v := range extra {
			task[k] = v
		}
		return task
	}
	kindAt := func(task map[string]any, now time.Time) string {
		t.Helper()
		k, _, _, ok := svc.chaseCandidate(task, func(string) *time.Location { return jst }, now)
		if !ok {
			return ""
		}
		return k
	}
	cases := []struct {
		name string
		task map[string]any
		now  time.Time
		want string
	}{
		{"改期到 10-26:计划日前不催长期不动(现场)", plan(map[string]any{"plan_date": "2026-10-26", "week_of": "2026-W44"}), incident, ""},
		{"改期遗留的旧 due_at(早于新 plan_date)不判逾期", plan(map[string]any{"plan_date": "2026-10-26", "due_at": at(2026, 10, 19, 19, 0).Format(time.RFC3339)}), incident, ""},
		{"due_at 晚于 plan_date:明确截止优先,之前不催", plan(map[string]any{"plan_date": "2026-10-26", "due_at": at(2026, 10, 27, 12, 0).Format(time.RFC3339)}), at(2026, 10, 26, 19, 30), ""},
		{"due_at 晚于 plan_date:过了 due_at 逾期", plan(map[string]any{"plan_date": "2026-10-26", "due_at": at(2026, 10, 27, 12, 0).Format(time.RFC3339)}), at(2026, 10, 27, 12, 1), "overdue"},
		{"计划日前的周末不催", plan(map[string]any{"plan_date": "2026-10-26"}), at(2026, 10, 24, 11, 0), ""},
		{"计划日当天下班前不催长期不动", plan(map[string]any{"plan_date": "2026-10-26"}), at(2026, 10, 26, 11, 0), ""},
		{"计划日当天下班前 10 分钟临期照旧", plan(map[string]any{"plan_date": "2026-10-26"}), at(2026, 10, 26, 18, 55), "due-soon"},
		{"计划日下班后逾期照旧", plan(map[string]any{"plan_date": "2026-10-26"}), at(2026, 10, 26, 19, 1), "overdue"},
		{"已过计划日的老计划:逾期(不是长期不动)", plan(map[string]any{"plan_date": "2026-10-20"}), incident, "overdue"},
		{"只有 week_of、那周还没到:不催", plan(map[string]any{"week_of": "2026-W44"}), incident, ""},
		{"只有 week_of(日期形态)、那周还没到:不催", plan(map[string]any{"week_of": "2026-10-26"}), incident, ""},
		{"只有 week_of、已进入那周:长期不动照旧", plan(map[string]any{"week_of": "2026-W44"}), at(2026, 10, 27, 10, 0), "stale"},
		{"只有 week_of、本周:长期不动照旧", plan(map[string]any{"week_of": "2026-W43"}), incident, "stale"},
		{"非计划类(无 plan_date/week_of)、due_at 在后:长期不动照旧", plan(map[string]any{"due_at": at(2026, 10, 30, 12, 0).Format(time.RFC3339)}), incident, "stale"},
		{"非计划类、无截止:长期不动照旧", plan(nil), incident, "stale"},
		{"未审批计划不入选", plan(map[string]any{"plan_status": "draft"}), incident, ""},
	}
	for _, tc := range cases {
		if got := kindAt(tc.task, tc.now); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func TestPlanChaseDeadlineAfterReschedule(t *testing.T) {
	jst := planTimelineLocation("JP")
	cst := planTimelineLocation("CN")
	loc := func(l *time.Location) func(string) *time.Location { return func(string) *time.Location { return l } }

	task := map[string]any{"plan_date": "2026-10-26", "due_at": "2026-10-19T19:00:00+09:00", "assignee": "aki"}
	if d, ok := planChaseDeadline(task, loc(jst)); !ok || !d.Equal(time.Date(2026, 10, 26, 19, 0, 0, 0, jst)) {
		t.Fatalf("JP: %v %v", d, ok)
	}
	if d, ok := planChaseDeadline(task, loc(cst)); !ok || !d.Equal(time.Date(2026, 10, 26, 18, 0, 0, 0, cst)) {
		t.Fatalf("CN: %v %v", d, ok)
	}

	sameDay := map[string]any{"plan_date": "2026-10-26", "due_at": "2026-10-26T15:00:00+09:00"}
	if d, ok := planChaseDeadline(sameDay, loc(jst)); !ok || !d.Equal(time.Date(2026, 10, 26, 15, 0, 0, 0, jst)) {
		t.Fatalf("same day due_at: %v %v", d, ok)
	}

	onlyDue := map[string]any{"due_at": "2026-10-19T19:00:00+09:00"}
	if d, ok := planChaseDeadline(onlyDue, loc(jst)); !ok || !d.Equal(time.Date(2026, 10, 19, 19, 0, 0, 0, jst)) {
		t.Fatalf("only due_at: %v %v", d, ok)
	}
}
