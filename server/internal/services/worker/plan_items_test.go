package worker

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestPlanQuadrant(t *testing.T) {
	cases := []struct{ kind, val, want string }{
		{"routine", "high", "core"},
		{"routine", "normal", "chore"},
		{"initiative", "high", "growth"},
		{"initiative", "normal", "explore"},
		{"计划", "high", "growth"},
	}
	for _, c := range cases {
		if got := planQuadrant(c.kind, c.val); got != c.want {
			t.Fatalf("planQuadrant(%q,%q)=%q want %q", c.kind, c.val, got, c.want)
		}
	}
}

func TestPlanWeekAgg(t *testing.T) {
	items := []TaskRecord{
		{Metadata: map[string]any{"plan_kind": "routine", "value_level": "high", "quadrant": "core", "estimate_hours": 4.0}},
		{Metadata: map[string]any{"plan_kind": "initiative", "value_level": "high", "quadrant": "growth", "estimate_hours": 6.0}},
		{Metadata: map[string]any{"plan_kind": "routine", "value_level": "normal", "quadrant": "chore", "estimate_hours": 2.5}},
	}
	cap, dist := planWeekAgg(items, 36)
	if cap["planned_hours"].(float64) != 12.5 {
		t.Fatalf("planned_hours=%v want 12.5", cap["planned_hours"])
	}
	if cap["over"].(bool) {
		t.Fatalf("12.5h 不该 over 默认 36h 容量")
	}
	growth := dist["growth"].(map[string]any)
	if growth["count"].(int) != 1 || growth["hours"].(float64) != 6.0 {
		t.Fatalf("growth dist wrong: %v", growth)
	}
}

func TestPlanEstimateHoursFallsBackToSlotDuration(t *testing.T) {
	m := map[string]any{
		"plan_kind":  "routine",
		"slot_start": "2026-07-17T13:00:00+08:00",
		"slot_end":   "2026-07-17T14:00:00+08:00",
	}
	if got := planEstimateHours(m); got != 1 {
		t.Fatalf("planEstimateHours slot fallback=%v want 1", got)
	}
	view := planItemView(TaskRecord{ID: "slot-only", Metadata: m})
	if got := view["estimate_hours"].(float64); got != 1 {
		t.Fatalf("planItemView estimate_hours=%v want 1", got)
	}
	m["estimate_hours"] = 0
	if got := planEstimateHours(m); got != 1 {
		t.Fatalf("zero estimate should still fallback to slot duration, got %v", got)
	}
	m["estimate_hours"] = 0.5
	if got := planEstimateHours(m); got != 0.5 {
		t.Fatalf("explicit estimate should win over slot duration, got %v", got)
	}
}

func TestPlanWeekAggUsesSlotDurationForZeroEstimate(t *testing.T) {
	items := []TaskRecord{
		{Metadata: map[string]any{"plan_kind": "routine", "value_level": "normal", "quadrant": "chore", "estimate_hours": 2.0}},
		{Metadata: map[string]any{
			"plan_kind":      "routine",
			"value_level":    "high",
			"quadrant":       "core",
			"estimate_hours": 0,
			"slot_start":     "2026-07-17T13:00:00+08:00",
			"slot_end":       "2026-07-17T14:00:00+08:00",
		}},
	}
	cap, dist := planWeekAgg(items, 36)
	if cap["planned_hours"].(float64) != 3 {
		t.Fatalf("planned_hours=%v want 3", cap["planned_hours"])
	}
	core := dist["core"].(map[string]any)
	if core["hours"].(float64) != 1 {
		t.Fatalf("core hours=%v want 1", core["hours"])
	}
}

func TestMondayOfISOWeek(t *testing.T) {
	cases := []struct{ week, wantMonday string }{
		{"2026-W01", "2025-12-29"},
		{"2026-W27", "2026-06-29"},
		{"2026-W30", "2026-07-20"},
		{"2026-W53", "2026-12-28"},
	}
	for _, c := range cases {
		m, ok := mondayOfISOWeek(c.week)
		if !ok {
			t.Fatalf("mondayOfISOWeek(%q) failed", c.week)
		}
		if got := m.Format("2006-01-02"); got != c.wantMonday {
			t.Fatalf("mondayOfISOWeek(%q)=%s want %s", c.week, got, c.wantMonday)
		}
		if m.Weekday() != 1 {
			t.Fatalf("mondayOfISOWeek(%q) weekday=%v not Monday", c.week, m.Weekday())
		}
	}
	if _, ok := mondayOfISOWeek("garbage"); ok {
		t.Fatalf("garbage week 应解析失败")
	}
}

func TestDailyCapacityHours(t *testing.T) {

	if got := dailyCapacityHours(); got != 8 {
		t.Fatalf("dailyCapacityHours 默认=%v want 8", got)
	}
	t.Setenv("JCLAW_WORKER_DAILY_CAPACITY_HOURS", "6")
	if got := dailyCapacityHours(); got != 6 {
		t.Fatalf("dailyCapacityHours env 覆盖=%v want 6", got)
	}
}

func TestPlanWeekDaysCapacity(t *testing.T) {

	s := &Service{}
	days, working, capHours := s.planWeekDays(context.Background(), "2026-W27", "JP", nil)
	if len(days) != 7 {
		t.Fatalf("days=%d want 7(周一~周日全给出,前端自己弱化休息日)", len(days))
	}
	if working != 5 {
		t.Fatalf("周末没排活 working=%d want 5", working)
	}
	if capHours != 40 {
		t.Fatalf("容量=%v want 40(5×8)", capHours)
	}

	if days[5]["is_weekend"] != true || days[5]["is_rest"] != true || days[5]["weekday"] != "周六" {
		t.Fatalf("周六标记不对:%v", days[5])
	}
	if days[0]["is_weekend"] != false || days[0]["is_rest"] != false || days[0]["weekday"] != "周一" {
		t.Fatalf("周一标记不对:%v", days[0])
	}
}

func TestPlanWeekDaysWeekendCountsWhenScheduled(t *testing.T) {
	s := &Service{}
	saturday := "2026-07-04"
	items := []TaskRecord{{Metadata: map[string]any{"plan_date": saturday}}}
	days, working, capHours := s.planWeekDays(context.Background(), "2026-W27", "JP", items)
	if working != 6 {
		t.Fatalf("周六排了活 working=%d want 6", working)
	}
	if capHours != 48 {
		t.Fatalf("容量=%v want 48(6×8)", capHours)
	}
	if days[5]["date"] != saturday {
		t.Fatalf("days[5] 应是周六 %s, got %v", saturday, days[5]["date"])
	}

	if _, _, cap2 := s.planWeekDays(context.Background(), "2026-W27", "JP", nil); cap2 != 40 {
		t.Fatalf("周末没排活容量=%v want 40", cap2)
	}
}

func TestPlanApprovePatch(t *testing.T) {

	rec := TaskRecord{Metadata: map[string]any{"plan_kind": "routine"}}
	p := planApprovePatch(rec, "alice")
	if meta := p["metadata"].(map[string]any); meta["plan_status"] != "approved" {
		t.Fatalf("plan_status=%v want approved", meta["plan_status"])
	}
	if p["started_at"] == nil || p["accepted_at"] == nil {
		t.Fatalf("应置 started_at+accepted_at:%v", p)
	}
	if p["accepted_by"] != "alice" || p["started_by"] != "alice" {
		t.Fatalf("owner 应为 alice:%v", p)
	}

	rec2 := TaskRecord{Metadata: map[string]any{"plan_kind": "routine", "started_at": "2026-01-01T00:00:00Z", "accepted_at": "2026-01-01T00:00:00Z"}}
	p2 := planApprovePatch(rec2, "alice")
	if _, has := p2["started_at"]; has {
		t.Fatalf("已有 started_at 不该再置:%v", p2)
	}
	if _, has := p2["accepted_at"]; has {
		t.Fatalf("已有 accepted_at 不该再置:%v", p2)
	}
}

func TestIsUnapprovedPlanItem(t *testing.T) {
	cases := []struct {
		name string
		task map[string]any
		want bool
	}{
		{"老任务无plan_kind", map[string]any{}, false},
		{"老任务有status无plan_kind", map[string]any{"plan_status": "draft"}, false},
		{"草稿计划项", map[string]any{"plan_kind": "routine", "plan_status": "draft"}, true},
		{"待审计划项", map[string]any{"plan_kind": "initiative", "plan_status": "plan_pending"}, true},
		{"被打回计划项", map[string]any{"plan_kind": "routine", "plan_status": "returned"}, true},
		{"有plan_kind但status空", map[string]any{"plan_kind": "routine"}, true},
		{"已通过计划项进清单", map[string]any{"plan_kind": "routine", "plan_status": "approved"}, false},
	}
	for _, c := range cases {
		if got := isUnapprovedPlanItem(c.task); got != c.want {
			t.Errorf("%s: isUnapprovedPlanItem=%v want %v", c.name, got, c.want)
		}
	}
}

func TestPlanPatchContentChanged(t *testing.T) {
	rec := TaskRecord{
		Title:       "原标题",
		Description: "原说明",
		Metadata: map[string]any{
			"plan_kind":            "routine",
			"value_level":          "normal",
			"deliverable_expected": "周报",
			"estimate_hours":       4.0,
		},
	}
	cases := []struct {
		name string
		body map[string]any
		want bool
	}{
		{"空patch不算改", map[string]any{}, false},
		{"只改排期week_of不算", map[string]any{"week_of": "2026-W31"}, false},
		{"只改排期plan_date不算", map[string]any{"plan_date": "2026-07-21"}, false},
		{"改标题算", map[string]any{"title": "新标题"}, true},
		{"标题相同不算", map[string]any{"title": "原标题"}, false},
		{"改说明算", map[string]any{"description": "新说明"}, true},
		{"改工时不算(老板拍板:工时变更不回审)", map[string]any{"estimate_hours": 6.0}, false},
		{"工时相同不算", map[string]any{"estimate_hours": 4.0}, false},
		{"改交付物算", map[string]any{"deliverable_expected": "PPT"}, true},
		{"改类型算", map[string]any{"plan_kind": "initiative"}, true},
		{"改价值算", map[string]any{"value_level": "high"}, true},
		{"排期+内容同时改算", map[string]any{"plan_date": "2026-07-21", "title": "新标题"}, true},
	}
	for _, c := range cases {
		if got := planPatchContentChanged(rec, c.body); got != c.want {
			t.Errorf("%s: planPatchContentChanged=%v want %v", c.name, got, c.want)
		}
	}
}

func TestAppendTransitionList(t *testing.T) {

	l1 := appendTransitionList(nil, "2026-06-30T01:00:00Z", "alice", "submit", "draft", "plan_pending", "")
	if len(l1) != 1 {
		t.Fatalf("追加一条后应 len=1,得 %d", len(l1))
	}

	l2 := appendTransitionList(l1, "2026-06-30T02:00:00Z", "boss", "approve", "plan_pending", "approved", "")
	if len(l2) != 2 {
		t.Fatalf("第二条后应 len=2,得 %d", len(l2))
	}
	first := l2[0].(map[string]any)
	if first["action"] != "submit" || first["actor"] != "alice" {
		t.Fatalf("第一条(submit/alice)被改了:%v", first)
	}

	l3 := appendTransitionList(l2, "2026-06-30T03:00:00Z", "alice", "edit_resubmit", "approved", "plan_pending", "内容变更")
	if len(l3) != 3 {
		t.Fatalf("第三条后应 len=3,得 %d", len(l3))
	}
	if l3[1].(map[string]any)["action"] != "approve" {
		t.Fatalf("approve 节点应原样保留在历史里:%v", l3[1])
	}
	last := l3[2].(map[string]any)
	if last["action"] != "edit_resubmit" || last["note"] != "内容变更" {
		t.Fatalf("最后一条应是 edit_resubmit+note:%v", last)
	}

	l4 := appendTransitionList(nil, "2026-06-30T04:00:00Z", "bob", "start", "", "", "")
	e := l4[0].(map[string]any)
	if _, has := e["note"]; has {
		t.Fatalf("空 note 不该写入:%v", e)
	}
	if _, has := e["from_status"]; has {
		t.Fatalf("空 from_status 不该写入:%v", e)
	}
}

func TestPlanSuggestParsers(t *testing.T) {

	for in, want := range map[string]string{"4": "4", "约 4.5 小时": "4.5", "大概3天": "3", "没有数字": ""} {
		if got := firstNumberString(in); got != want {
			t.Errorf("firstNumberString(%q)=%q want %q", in, got, want)
		}
	}

	for in, want := range map[string]string{"core": "core", "我认为是 growth。": "growth", "explore 探索": "explore", "无关": ""} {
		if got := normalizeQuadrantSuggestion(in); got != want {
			t.Errorf("normalizeQuadrantSuggestion(%q)=%q want %q", in, got, want)
		}
	}

	if got := firstNonEmptyLine("\n  「季度复盘报告」 \n第二行", 60); got != "季度复盘报告" {
		t.Errorf("firstNonEmptyLine 去引号取首行错:%q", got)
	}
	if got := firstNonEmptyLine("abcdefghij", 5); got != "abcde" {
		t.Errorf("firstNonEmptyLine 截断错:%q", got)
	}
}

func TestTaskIsPlan(t *testing.T) {
	cases := []struct {
		name string
		task map[string]any
		want bool
	}{
		{"有plan_kind", map[string]any{"plan_kind": "routine"}, true},
		{"有estimate_hours数字", map[string]any{"estimate_hours": 4.0}, true},
		{"有estimate_hours字符串", map[string]any{"estimate_hours": "4"}, true},
		{"普通任务", map[string]any{"title": "x"}, false},
		{"estimate_hours为0不算", map[string]any{"estimate_hours": 0}, false},
	}
	for _, c := range cases {
		if got := taskIsPlan(c.task); got != c.want {
			t.Errorf("%s: taskIsPlan=%v want %v", c.name, got, c.want)
		}
	}
}

func TestPlanReminderEligibilityRequiresApprovedPlanItem(t *testing.T) {
	cases := []struct {
		name string
		meta map[string]any
		want bool
	}{
		{"已批准计划项", map[string]any{"plan_kind": "routine", "plan_status": "approved"}, true},
		{"待审计划项", map[string]any{"plan_kind": "routine", "plan_status": "plan_pending"}, false},
		{"状态缺失", map[string]any{"plan_kind": "routine"}, false},
		{"只有工时", map[string]any{"estimate_hours": 2, "plan_status": "approved"}, false},
		{"普通任务", map[string]any{}, false},
	}
	for _, c := range cases {
		rec := TaskRecord{Metadata: c.meta}
		if got := planReminderEligibleRecord(rec); got != c.want {
			t.Errorf("%s: planReminderEligibleRecord=%v want %v", c.name, got, c.want)
		}
		if got := planReminderEligibleTask(c.meta); got != c.want {
			t.Errorf("%s: planReminderEligibleTask=%v want %v", c.name, got, c.want)
		}
	}
}

func TestNumFromAny(t *testing.T) {
	if numFromAny("3.5") != 3.5 || numFromAny(4) != 4 || numFromAny(2.0) != 2 {
		t.Fatalf("numFromAny parse wrong")
	}

	if numFromAny(json.Number("4")) != 4 || numFromAny(json.Number("2.5")) != 2.5 {
		t.Fatalf("numFromAny 未接住 json.Number")
	}
}

func TestFloatFromBodyMatchesContract(t *testing.T) {

	body := map[string]any{"num": json.Number("4"), "str": "4"}
	if floatFromBody(body, "num") != 4 {
		t.Fatalf("JSON 数字 estimate_hours 入库变 0(回归)")
	}
	if floatFromBody(body, "str") != 4 {
		t.Fatalf("字符串 estimate_hours 应仍兼容")
	}
}

func TestNormalizeWeekOfKey(t *testing.T) {
	cases := map[string]string{
		"2026-07-13": "2026-W29",
		"2026-07-17": "2026-W29",
		"2026-07-12": "2026-W28",
		"2026-W29":   "2026-W29",
		"":           "",
		"garbage":    "garbage",
	}
	for in, want := range cases {
		if got := normalizeWeekOfKey(in); got != want {
			t.Fatalf("normalizeWeekOfKey(%q)=%q want %q", in, got, want)
		}
	}
}

func TestNormalizePlanWeekOfPrefersPlanDate(t *testing.T) {
	if got := normalizePlanWeekOf("2026-W29", "2026-07-24"); got != "2026-W30" {
		t.Fatalf("normalizePlanWeekOf should follow plan_date week, got %q", got)
	}
	if got := normalizePlanWeekOf("2026-07-13", ""); got != "2026-W29" {
		t.Fatalf("normalizePlanWeekOf should still normalize date-form week_of, got %q", got)
	}
}

func TestPlanWeekFilterToleratesDateWeekOf(t *testing.T) {
	rec := TaskRecord{ID: "t1", Status: "open", Assignee: "min", Metadata: map[string]any{
		"plan_kind": "routine", "week_of": "2026-07-13", "plan_date": "2026-07-15", "plan_status": "approved",
	}}
	stored := stringFromAny(rec.Metadata["week_of"])
	weekOf := normalizeWeekOfKey("2026-W29")
	if stored == weekOf {
		t.Fatalf("precondition: stored should be dirty date form")
	}
	if normalizeWeekOfKey(stored) != weekOf {
		t.Fatalf("dirty stored week_of %q should normalize to %q", stored, weekOf)
	}
}

func TestPlanRecurringInitialLastRunUsesFuturePlanDate(t *testing.T) {
	now := time.Date(2026, 7, 15, 9, 0, 0, 0, workerLocation())
	future := TaskRecord{Metadata: map[string]any{"plan_date": "2026-07-17"}}
	if got := planRecurringInitialLastRun(future, now); got != "2026-07-17" {
		t.Fatalf("future plan_date last_run=%q want 2026-07-17", got)
	}
	past := TaskRecord{Metadata: map[string]any{"plan_date": "2026-07-14"}}
	if got := planRecurringInitialLastRun(past, now); got != "2026-07-15" {
		t.Fatalf("past plan_date last_run=%q want today", got)
	}
	unscheduled := TaskRecord{Metadata: map[string]any{}}
	if got := planRecurringInitialLastRun(unscheduled, now); got != "2026-07-15" {
		t.Fatalf("empty plan_date last_run=%q want today", got)
	}
}

func TestRecurringPlanItemTemplateCarriesPlanFieldsToInstance(t *testing.T) {
	loc := workerLocation()
	rec := TaskRecord{
		ID:          "plan-repeat-1",
		Title:       "客户回访复盘",
		Description: "每天整理一次",
		Status:      "open",
		Priority:    "normal",
		Assignee:    "alice",
		Creator:     "alice",
		CreatedAt:   time.Date(2026, 7, 15, 10, 30, 0, 0, loc),
		Metadata: map[string]any{
			"source":               "self",
			"assignees":            []any{"alice"},
			"plan_kind":            "routine",
			"value_level":          "high",
			"quadrant":             "core",
			"estimate_hours":       1.5,
			"plan_status":          "approved",
			"deliverable_expected": "回访纪要",
			"deliverable_type":     "note",
			"recurrence":           "weekdays",
		},
	}
	tpl := recurringTaskFromPlanItem(rec, "weekdays", "2026-07-15")
	if tpl.ID != rec.ID || tpl.Recurrence != "weekdays" || tpl.PlanKind != "routine" {
		t.Fatalf("template basic fields wrong: %#v", tpl)
	}
	if tpl.ValueLevel != "high" || tpl.Quadrant != "core" || tpl.EstimateHours != 1.5 {
		t.Fatalf("template plan fields wrong: %#v", tpl)
	}
	if tpl.DeliverableExpected != "回访纪要" || tpl.DeliverableType != "note" {
		t.Fatalf("template deliverable wrong: %#v", tpl)
	}

	instanceDay := time.Date(2026, 7, 16, 9, 0, 0, 0, loc)
	inst := taskRecordFromRecurring(tpl, instanceDay)
	m := inst.Metadata
	if got := stringFromAny(m["week_of"]); got != "2026-W29" {
		t.Fatalf("instance week_of=%q want 2026-W29", got)
	}
	if got := stringFromAny(m["plan_date"]); got != "2026-07-16" {
		t.Fatalf("instance plan_date=%q want 2026-07-16", got)
	}
	for k, want := range map[string]string{
		"plan_status":          "approved",
		"source":               "self",
		"plan_kind":            "routine",
		"value_level":          "high",
		"quadrant":             "core",
		"deliverable_expected": "回访纪要",
		"deliverable_type":     "note",
		"recurrence":           "weekdays",
		"repeat_rule":          "weekdays",
		"recur_template_id":    "plan-repeat-1",
	} {
		if got := stringFromAny(m[k]); got != want {
			t.Fatalf("metadata[%s]=%q want %q (all=%v)", k, got, want, m)
		}
	}
	if got := numFromAny(m["estimate_hours"]); got != 1.5 {
		t.Fatalf("instance estimate_hours=%v want 1.5", got)
	}
}

func TestSyncPlanRecurringTemplateOnlyActivatesApprovedPlans(t *testing.T) {
	svc := &Service{config: Config{TasksFile: filepath.Join(t.TempDir(), "tasks.json")}}
	ctx := context.Background()
	rec := TaskRecord{
		ID:        "plan-repeat-sync",
		Title:     "每日数据巡检",
		Status:    "open",
		Assignee:  "alice",
		Creator:   "alice",
		CreatedAt: time.Date(2026, 7, 15, 9, 0, 0, 0, workerLocation()),
		Metadata: map[string]any{
			"source":               "self",
			"assignees":            []any{"alice"},
			"plan_kind":            "routine",
			"plan_status":          "draft",
			"estimate_hours":       1.0,
			"deliverable_expected": "巡检记录",
			"deliverable_type":     "note",
			"recurrence":           "daily",
		},
	}
	if err := svc.syncPlanRecurringTemplate(ctx, rec); err != nil {
		t.Fatalf("sync draft: %v", err)
	}
	if list, err := svc.recurringSnapshot(ctx); err != nil || len(list) != 0 {
		t.Fatalf("draft should not create active template, list=%v err=%v", list, err)
	}

	rec.Metadata["plan_status"] = "approved"
	if err := svc.syncPlanRecurringTemplate(ctx, rec); err != nil {
		t.Fatalf("sync approved: %v", err)
	}
	list, err := svc.recurringSnapshot(ctx)
	if err != nil {
		t.Fatalf("snapshot approved: %v", err)
	}

	if len(list) != 1 || list[0].Active || list[0].ID != rec.ID || list[0].Recurrence != "daily" {
		t.Fatalf("approved template should exist but be deactivated (materialize-then-stop): %#v", list)
	}

	rec.Metadata["recurrence"] = "none"
	if err := svc.syncPlanRecurringTemplate(ctx, rec); err != nil {
		t.Fatalf("sync recurrence none: %v", err)
	}
	list, err = svc.recurringSnapshot(ctx)
	if err != nil {
		t.Fatalf("snapshot cancelled: %v", err)
	}
	for _, item := range list {
		if item.ID == rec.ID && item.Active {
			t.Fatalf("recurrence=none should deactivate template: %#v", list)
		}
	}
}
