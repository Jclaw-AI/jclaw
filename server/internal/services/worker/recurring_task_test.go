package worker

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestNormalizeRecurrence(t *testing.T) {
	cases := map[string]string{
		"daily": "daily", "Every-Day": "daily", "weekdays": "weekdays",
		"workdays": "weekdays", "weekly": "", "": "", "nonsense": "",
	}
	for in, want := range cases {
		if got := normalizeRecurrence(in); got != want {
			t.Fatalf("normalizeRecurrence(%q)=%q want %q", in, got, want)
		}
	}
}

func TestShouldRunRecurringOn(t *testing.T) {
	loc := workerLocation()
	sat := time.Date(2026, 6, 13, 9, 0, 0, 0, loc)
	mon := time.Date(2026, 6, 15, 9, 0, 0, 0, loc)
	if !shouldRunRecurringOn(sat, "daily") {
		t.Fatal("daily should run on Saturday")
	}
	if shouldRunRecurringOn(sat, "weekdays") {
		t.Fatal("weekdays should NOT run on Saturday")
	}
	if !shouldRunRecurringOn(mon, "weekdays") {
		t.Fatal("weekdays should run on Monday")
	}
	if shouldRunRecurringOn(mon, "weekly") {
		t.Fatal("unknown recurrence should not run")
	}
}

func TestRecurringDueAtForDayPreservesOriginalTimeOfDay(t *testing.T) {
	loc := workerLocation()
	templateDueAt := time.Date(2026, 6, 24, 15, 37, 0, 0, loc).UTC().Format(time.RFC3339)
	targetDay := time.Date(2026, 6, 25, 8, 0, 0, 0, loc)
	got := recurringDueAtForDay(templateDueAt, targetDay)
	want := time.Date(2026, 6, 25, 15, 37, 0, 0, loc).UTC().Format(time.RFC3339)
	if got != want {
		t.Fatalf("recurringDueAtForDay() = %q, want %q", got, want)
	}
}

func TestTaskRecordFromRecurringCarriesDueAtTimeOfDay(t *testing.T) {
	loc := workerLocation()
	templateDueAt := time.Date(2026, 6, 24, 15, 37, 0, 0, loc).UTC().Format(time.RFC3339)
	targetDay := time.Date(2026, 6, 25, 8, 0, 0, 0, loc)
	record := taskRecordFromRecurring(RecurringTask{
		ID:         "recur-1",
		Title:      "repeat",
		Assignees:  []string{"alice"},
		Creator:    "manager",
		Recurrence: "daily",
		DueAt:      templateDueAt,
	}, targetDay)
	if record.DueAt == "" {
		t.Fatal("taskRecordFromRecurring() due_at is empty")
	}
	got, err := time.Parse(time.RFC3339, record.DueAt)
	if err != nil {
		t.Fatalf("parse due_at: %v", err)
	}
	local := got.In(loc)
	if local.Hour() != 15 || local.Minute() != 37 {
		t.Fatalf("due_at local time = %02d:%02d, want 15:37", local.Hour(), local.Minute())
	}
	if local.Hour() == 0 && local.Minute() == 0 {
		t.Fatal("due_at drifted to local midnight")
	}
}

func TestTaskRecordFromRecurringDatelessSchedulesToFireDay(t *testing.T) {
	loc := workerLocation()
	targetDay := time.Date(2026, 6, 25, 8, 0, 0, 0, loc)
	record := taskRecordFromRecurring(RecurringTask{
		ID:            "recur-plan",
		Title:         "四端功能的并行测试",
		Assignees:     []string{"alice"},
		Creator:       "manager",
		Recurrence:    "daily",
		PlanKind:      "execute",
		EstimateHours: 2,
	}, targetDay)
	if record.DueAt != "" {
		t.Fatalf("dateless recurring should not carry due_at, got %q", record.DueAt)
	}
	if got := stringFromAny(record.Metadata["plan_date"]); got != "2026-06-25" {
		t.Fatalf("plan_date = %q, want 2026-06-25", got)
	}
	if got := stringFromAny(record.Metadata["plan_status"]); got != "approved" {
		t.Fatalf("plan_status = %q, want approved", got)
	}
	if got := stringFromAny(record.Metadata["plan_kind"]); got != "execute" {
		t.Fatalf("plan_kind = %q, want execute", got)
	}
	if got := numFromAny(record.Metadata["estimate_hours"]); got != 2 {
		t.Fatalf("estimate_hours = %v, want 2", got)
	}
}

func TestTaskRecordFromRecurringWithDueAtSkipsPlanFields(t *testing.T) {
	loc := workerLocation()
	templateDueAt := time.Date(2026, 6, 24, 15, 37, 0, 0, loc).UTC().Format(time.RFC3339)
	targetDay := time.Date(2026, 6, 25, 8, 0, 0, 0, loc)
	record := taskRecordFromRecurring(RecurringTask{
		ID:         "recur-due",
		Title:      "repeat",
		Assignees:  []string{"alice"},
		Creator:    "manager",
		Recurrence: "daily",
		DueAt:      templateDueAt,
	}, targetDay)
	if _, ok := record.Metadata["plan_date"]; ok {
		t.Fatal("recurring with hard due_at should not add plan_date")
	}
	if _, ok := record.Metadata["plan_status"]; ok {
		t.Fatal("recurring with hard due_at should not add plan_status")
	}
}

func TestRecurringTaskPayloadRoundTripPreservesPlanFields(t *testing.T) {
	task := RecurringTask{
		ID:            "recur-plan",
		Title:         "repeat",
		Assignees:     []string{"alice"},
		Creator:       "manager",
		Recurrence:    "daily",
		PlanKind:      "execute",
		EstimateHours: 3.5,
	}
	roundTrip := recurringTaskFromPayload(RecurringTask{}, recurringTaskPayload(task))
	if roundTrip.PlanKind != "execute" {
		t.Fatalf("roundTrip plan_kind = %q, want execute", roundTrip.PlanKind)
	}
	if roundTrip.EstimateHours != 3.5 {
		t.Fatalf("roundTrip estimate_hours = %v, want 3.5", roundTrip.EstimateHours)
	}
}

func newRecurringTestService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	return &Service{
		config: Config{TasksFile: filepath.Join(dir, "tasks.json")},
		tasks:  NewFileTaskStore(filepath.Join(dir, "tasks.json")),
	}
}

func recurringInstances(t *testing.T, svc *Service, templateID string) map[string]TaskRecord {
	t.Helper()
	recs, err := svc.tasks.List(context.Background(), TaskFilter{Limit: 1000})
	if err != nil {
		t.Fatalf("list tasks: %v", err)
	}
	out := map[string]TaskRecord{}
	for _, r := range recs {
		if stringFromAny(r.Metadata["recur_template_id"]) == templateID {
			out[stringFromAny(r.Metadata["plan_date"])] = r
		}
	}
	return out
}

func TestMaterializeRecurringWeekWeekdays(t *testing.T) {
	svc := newRecurringTestService(t)
	ctx := context.Background()
	tpl := RecurringTask{
		ID: "tpl-weekdays", Title: "每日巡检", Assignees: []string{"alice"}, Creator: "alice",
		Recurrence: "weekdays", PlanKind: "routine", EstimateHours: 1, Active: true,
	}
	last := svc.materializeRecurringWeek(ctx, tpl, "2026-07-15")
	if last != "2026-07-17" {
		t.Fatalf("materialize last=%q want 2026-07-17", last)
	}
	inst := recurringInstances(t, svc, tpl.ID)
	if len(inst) != 2 {
		t.Fatalf("want 2 instances (Thu/Fri), got %d: %v", len(inst), inst)
	}
	for _, date := range []string{"2026-07-16", "2026-07-17"} {
		r, ok := inst[date]
		if !ok {
			t.Fatalf("missing instance for %s: %v", date, inst)
		}
		if r.Status != "open" || stringFromAny(r.Metadata["plan_status"]) != "approved" {
			t.Fatalf("instance %s should be open+approved: %#v", date, r)
		}
	}

	if again := svc.materializeRecurringWeek(ctx, tpl, "2026-07-15"); again != "2026-07-17" {
		t.Fatalf("re-materialize last=%q want 2026-07-17", again)
	}
	if inst := recurringInstances(t, svc, tpl.ID); len(inst) != 2 {
		t.Fatalf("re-materialize should be idempotent, got %d instances", len(inst))
	}
}

func TestMaterializeRecurringWeekDailyIncludesWeekend(t *testing.T) {
	svc := newRecurringTestService(t)
	tpl := RecurringTask{
		ID: "tpl-daily", Title: "每天都做", Assignees: []string{"alice"}, Creator: "alice",
		Recurrence: "daily", PlanKind: "routine", Active: true,
	}
	last := svc.materializeRecurringWeek(context.Background(), tpl, "2026-07-15")
	if last != "2026-07-19" {
		t.Fatalf("materialize last=%q want 2026-07-19 (Sunday)", last)
	}
	inst := recurringInstances(t, svc, tpl.ID)
	if len(inst) != 4 {
		t.Fatalf("daily from Wednesday should create Thu..Sun = 4 instances, got %d: %v", len(inst), inst)
	}
}

func TestSyncPlanRecurringTemplateMaterializesWeekThenStops(t *testing.T) {
	svc := newRecurringTestService(t)
	ctx := context.Background()
	loc := workerLocation()

	wed := time.Now().In(loc).AddDate(0, 0, 7)
	for wed.Weekday() != time.Wednesday {
		wed = wed.AddDate(0, 0, 1)
	}
	rec := TaskRecord{
		ID: "plan-mat-1", Title: "晨会纪要", Status: "open", Assignee: "alice", Creator: "alice",
		Metadata: map[string]any{
			"source": "self", "assignees": []any{"alice"},
			"plan_kind": "routine", "plan_status": "approved",
			"recurrence": "weekdays", "plan_date": wed.Format("2006-01-02"),
			"week_of": isoWeekOf(wed), "estimate_hours": 1.0,
		},
	}
	if err := svc.syncPlanRecurringTemplate(ctx, rec); err != nil {
		t.Fatalf("sync: %v", err)
	}
	thu := wed.AddDate(0, 0, 1).Format("2006-01-02")
	fri := wed.AddDate(0, 0, 2).Format("2006-01-02")
	inst := recurringInstances(t, svc, rec.ID)
	if len(inst) != 2 {
		t.Fatalf("Wednesday activation should create Thu+Fri, got %d: %v", len(inst), inst)
	}
	for _, date := range []string{thu, fri} {
		if _, ok := inst[date]; !ok {
			t.Fatalf("missing instance for %s: %v", date, inst)
		}
	}

	list, err := svc.recurringSnapshot(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("snapshot: %v %v", list, err)
	}
	if list[0].Active {
		t.Fatalf("plan template should be deactivated after materializing: %#v", list[0])
	}
	if list[0].LastRun != fri {
		t.Fatalf("last_run=%q want %q", list[0].LastRun, fri)
	}

	for _, now := range []time.Time{
		wed.AddDate(0, 0, 1).Add(10 * time.Hour),
		wed.AddDate(0, 0, 5).Add(10 * time.Hour),
	} {
		if err := svc.dispatchRecurringTasks(ctx, now); err != nil {
			t.Fatalf("dispatch: %v", err)
		}
		if got := recurringInstances(t, svc, rec.ID); len(got) != 2 {
			t.Fatalf("dispatch at %s should not add instances, got %d", now, len(got))
		}
	}

	if err := svc.syncPlanRecurringTemplate(ctx, rec); err != nil {
		t.Fatalf("re-sync: %v", err)
	}
	if got := recurringInstances(t, svc, rec.ID); len(got) != 2 {
		t.Fatalf("re-activation should be idempotent, got %d instances", len(got))
	}
}

func TestDispatchRecurringTasksStillServesNonPlanTemplates(t *testing.T) {
	svc := newRecurringTestService(t)
	ctx := context.Background()
	now := time.Now()
	yesterday := workerLocalToday(now.AddDate(0, 0, -1))
	svc.upsertRecurringTemplate(RecurringTask{
		ID: "recur-plain", Title: "普通重复任务", Assignees: []string{"bob"}, Creator: "bob",
		Recurrence: "daily", Active: true, LastRun: yesterday,
	}, yesterday)
	if err := svc.dispatchRecurringTasks(ctx, now); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	inst := recurringInstances(t, svc, "recur-plain")
	if len(inst) != 1 {
		t.Fatalf("plain recurring template should still dispatch daily, got %d instances", len(inst))
	}
	list, err := svc.recurringSnapshot(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("snapshot: %v %v", list, err)
	}
	if !list[0].Active || list[0].LastRun != workerLocalToday(now) {
		t.Fatalf("plain template should stay active with last_run=today: %#v", list[0])
	}
}

func TestHandleRecurringTasksDeleteCancelsFutureInstances(t *testing.T) {
	svc := newRecurringTestService(t)
	ctx := context.Background()
	loc := workerLocation()
	today := workerLocalToday(time.Now())
	tomorrow := time.Now().In(loc).AddDate(0, 0, 1).Format("2006-01-02")
	dayAfter := time.Now().In(loc).AddDate(0, 0, 2).Format("2006-01-02")
	mk := func(id, status, planDate, tpl string) {
		if _, err := svc.tasks.Create(ctx, TaskRecord{
			ID: id, Title: "巡检 " + planDate, Status: status, Assignee: "alice", Creator: "alice",
			Metadata: map[string]any{"plan_kind": "routine", "plan_status": "approved",
				"plan_date": planDate, "recur_template_id": tpl, "recurring": true},
		}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}
	mk("inst-today", "open", today, "tpl-stop")
	mk("inst-tomorrow", "open", tomorrow, "tpl-stop")
	mk("inst-done", "done", dayAfter, "tpl-stop")
	mk("inst-future2", "open", dayAfter, "tpl-stop")
	mk("inst-other", "open", tomorrow, "tpl-keep")
	svc.upsertRecurringTemplate(RecurringTask{
		ID: "tpl-stop", Title: "巡检", Assignees: []string{"alice"}, Creator: "alice",
		Recurrence: "daily", Active: true, LastRun: today,
	}, today)

	req := httptest.NewRequest("DELETE", "/api/tasks/recurring/tpl-stop", nil)
	rr := httptest.NewRecorder()
	svc.handleRecurringTasks(rr, req, []string{"recurring", "tpl-stop"})
	if rr.Code != 200 {
		t.Fatalf("DELETE status=%d body=%s", rr.Code, rr.Body.String())
	}

	want := map[string]string{
		"inst-today":    "open",
		"inst-tomorrow": "cancelled",
		"inst-done":     "done",
		"inst-future2":  "cancelled",
		"inst-other":    "open",
	}
	for id, wantStatus := range want {
		rec, found, err := svc.tasks.Get(ctx, id)
		if err != nil || !found {
			t.Fatalf("get %s: found=%v err=%v", id, found, err)
		}
		if rec.Status != wantStatus {
			t.Fatalf("%s status=%q want %q", id, rec.Status, wantStatus)
		}
		if wantStatus == "cancelled" {
			trans, _ := rec.Metadata["transitions"].([]any)
			found := false
			for _, item := range trans {
				if m, ok := item.(map[string]any); ok && stringFromAny(m["action"]) == "recurring_stopped" {
					found = true
				}
			}
			if !found {
				t.Fatalf("%s should carry recurring_stopped transition: %v", id, rec.Metadata["transitions"])
			}
		}
	}

	list, err := svc.recurringSnapshot(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("snapshot: %v %v", list, err)
	}
	if list[0].Active {
		t.Fatalf("template should be deactivated: %#v", list[0])
	}
}

func TestRecurringTaskPayloadRoundTripPreservesDueAt(t *testing.T) {
	task := RecurringTask{
		ID:         "recur-1",
		Title:      "repeat",
		Assignees:  []string{"alice"},
		Creator:    "manager",
		Recurrence: "daily",
		DueAt:      "2026-06-24T06:37:00Z",
		Active:     true,
		LastRun:    "2026-06-24",
		CreatedAt:  "2026-06-24T01:00:00Z",
	}
	roundTrip := recurringTaskFromPayload(RecurringTask{}, recurringTaskPayload(task))
	if roundTrip.DueAt != task.DueAt {
		t.Fatalf("roundTrip due_at = %q, want %q", roundTrip.DueAt, task.DueAt)
	}
}
