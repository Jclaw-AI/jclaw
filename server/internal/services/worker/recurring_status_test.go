package worker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func recurringViewOf(t *testing.T, svc *Service, templateID string) map[string]any {
	t.Helper()
	inst := recurringInstances(t, svc, templateID)
	for _, rec := range inst {
		return taskRecordAsLegacy(rec)
	}
	t.Fatalf("模板 %s 没有实例", templateID)
	return nil
}

func TestRecurringStatusVisibleOnTaskView(t *testing.T) {
	svc := newRecurringTestService(t)
	ctx := context.Background()
	now := time.Now()
	yesterday := workerLocalToday(now.AddDate(0, 0, -1))
	svc.upsertRecurringTemplate(RecurringTask{ID: "recur-vis", Title: "每日巡检", Assignees: []string{"bob"}, Creator: "bob", Recurrence: "daily", Active: true, LastRun: yesterday}, yesterday)
	if err := svc.dispatchRecurringTasks(ctx, now); err != nil {
		t.Fatal(err)
	}

	view := recurringViewOf(t, svc, "recur-vis")
	today, tomorrow := workerLocalToday(now), workerLocalToday(now.AddDate(0, 0, 1))

	next, _ := view["recur_next_at"].(string)
	if view["recur_active"] != true || view["recur_stopped_at"] != nil || view["recur_rule_label"] != "daily" || (next != today && next != tomorrow) || view["recur_state"] != "active" {
		t.Fatalf("停前视图不对: active=%v stopped=%v rule=%v next=%v state=%v", view["recur_active"], view["recur_stopped_at"], view["recur_rule_label"], view["recur_next_at"], view["recur_state"])
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/tasks/recurring/recur-vis", nil)
	req.Header.Set("X-JClaw-Username", "bob")
	req.Header.Set("X-JClaw-Roles", "member")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("停止: %d %s", res.Code, res.Body)
	}
	view = recurringViewOf(t, svc, "recur-vis")
	stopped, _ := view["recur_stopped_at"].(string)
	if view["recur_active"] != false || !strings.HasSuffix(stopped, "+09:00") || view["recur_next_at"] != nil || view["recur_state"] != "stopped" {
		t.Fatalf("停后应 active:false、stopped_at 为东京时间、next 为 null: active=%v stopped=%v next=%v state=%v", view["recur_active"], view["recur_stopped_at"], view["recur_next_at"], view["recur_state"])
	}

	time.Sleep(1100 * time.Millisecond)
	if err := svc.deactivateRecurringTemplate(ctx, "recur-vis", "bob"); err != nil {
		t.Fatal(err)
	}
	if again := recurringViewOf(t, svc, "recur-vis")["recur_stopped_at"]; again != stopped {
		t.Errorf("重复停止不应覆盖 stopped_at: %v → %v", stopped, again)
	}

	view = taskRecordAsLegacy(TaskRecord{ID: "x", Metadata: map[string]any{"recur_template_id": "recur-missing", "recur_kind": "weekdays"}})
	if view["recur_active"] != false || view["recur_rule_label"] != "weekdays" || view["recur_next_at"] != nil {
		t.Errorf("模板找不到应 active:false、规则退回实例的 recur_kind: %v", view)
	}

	if plain := taskRecordAsLegacy(TaskRecord{ID: "y", Metadata: map[string]any{}}); plain["recur_active"] != nil {
		t.Errorf("非重复任务不该带 recur_* 字段: %v", plain)
	}
}

func TestRecurringStatusPlanTemplateWeekDone(t *testing.T) {
	svc := newRecurringTestService(t)
	ctx := context.Background()
	loc := workerLocation()
	wed := time.Now().In(loc).AddDate(0, 0, 7)
	for wed.Weekday() != time.Wednesday {
		wed = wed.AddDate(0, 0, 1)
	}
	rec := TaskRecord{ID: "plan-vis-1", Title: "晨会", Status: "open", Assignee: "alice", Creator: "alice", Metadata: map[string]any{
		"source": "self", "assignees": []any{"alice"}, "plan_kind": "routine", "plan_status": "approved",
		"recurrence": "weekdays", "plan_date": wed.Format("2006-01-02"), "week_of": isoWeekOf(wed), "estimate_hours": 1.0,
	}}
	if err := svc.syncPlanRecurringTemplate(ctx, rec); err != nil {
		t.Fatal(err)
	}
	var inst TaskRecord
	for _, r := range recurringInstances(t, svc, rec.ID) {
		inst = r
	}
	view := planItemView(inst)
	if view["recur_template_id"] != rec.ID || view["recur_active"] != false || view["recur_stopped_at"] != nil || view["recur_state"] != "week_done" || view["recur_rule_label"] != "weekdays" {
		t.Fatalf("铺完即止应 week_done 且不写 stopped_at: id=%v active=%v stopped=%v state=%v rule=%v", view["recur_template_id"], view["recur_active"], view["recur_stopped_at"], view["recur_state"], view["recur_rule_label"])
	}

	if err := svc.deactivateRecurringTemplate(ctx, rec.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	if view = planItemView(inst); view["recur_state"] != "stopped" || view["recur_stopped_at"] == nil {
		t.Errorf("用户停止后应 stopped 且有 stopped_at: %v", view)
	}
}

func TestNextRecurringRun(t *testing.T) {
	loc := workerLocation()
	fri := time.Date(2026, 10, 9, 10, 0, 0, 0, loc)
	for name, c := range map[string]struct {
		tpl  RecurringTask
		want string
	}{
		"每天,今天已派":       {RecurringTask{Recurrence: "daily", LastRun: "2026-10-09"}, "2026-10-10"},
		"每天,今天未派":       {RecurringTask{Recurrence: "daily", LastRun: "2026-10-08"}, "2026-10-09"},
		"工作日,周五已派 → 周一": {RecurringTask{Recurrence: "weekdays", LastRun: "2026-10-09"}, "2026-10-12"},
		"计划模板铺到下周五":     {RecurringTask{Recurrence: "weekdays", LastRun: "2026-10-16"}, "2026-10-19"},
		"规则无效":          {RecurringTask{Recurrence: "monthly"}, ""},
	} {
		if got := nextRecurringRun(c.tpl, fri); got != c.want {
			t.Errorf("%s: got %q want %q", name, got, c.want)
		}
	}
}

func TestRecurringStoreStoppedAtPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed recurring store test")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.Config{Driver: "pgx", URL: dsn, MaxOpenConns: 4, MaxIdleConns: 2, PingTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	items, err := migrations.List()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Apply(ctx, db, items); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM recurring_task_templates WHERE id LIKE 'rsql-%'`) })
	store := NewSQLRecurringTaskStore(db)
	get := func(id string) RecurringTask {
		t.Helper()
		list, err := store.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range list {
			if x.ID == id {
				return x
			}
		}
		t.Fatalf("模板 %s 不存在", id)
		return RecurringTask{}
	}
	for _, id := range []string{"rsql-user", "rsql-week"} {
		if err := store.Upsert(ctx, RecurringTask{ID: id, Title: id, Creator: "bob", Recurrence: "daily", Active: true, LastRun: "2026-10-09"}); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := store.Deactivate(ctx, "rsql-user", "bob", recurringStopByUser); err != nil {
		t.Fatal(err)
	}
	first := get("rsql-user")
	if first.Active || first.StoppedAt == "" || first.StopReason != "stopped" {
		t.Fatalf("用户停止应写 stopped_at: %+v", first)
	}
	time.Sleep(1100 * time.Millisecond)
	_, _ = store.Deactivate(ctx, "rsql-user", "bob", recurringStopByUser)
	if again := get("rsql-user"); again.StoppedAt != first.StoppedAt {
		t.Errorf("重复停止不应覆盖: %s → %s", first.StoppedAt, again.StoppedAt)
	}

	_, _ = store.Deactivate(ctx, "rsql-week", "bob", recurringStopWeekEnd)
	if wk := get("rsql-week"); wk.Active || wk.StoppedAt != "" || wk.StopReason != "week_done" {
		t.Fatalf("铺完即止不应写 stopped_at: %+v", wk)
	}
	_, _ = store.Deactivate(ctx, "rsql-week", "bob", recurringStopByUser)
	if wk := get("rsql-week"); wk.StoppedAt == "" || wk.StopReason != "stopped" {
		t.Errorf("之后用户停止应写 stopped_at: %+v", wk)
	}

	_ = store.Upsert(ctx, RecurringTask{ID: "rsql-other", Title: "o", Creator: "carol", Recurrence: "daily", Active: true})
	t.Cleanup(func() {})
	if changed, _ := store.Deactivate(ctx, "rsql-other", "bob", recurringStopByUser); changed {
		t.Errorf("非创建者不应能停止")
	}

	re := get("rsql-user")
	re.Active, re.StoppedAt, re.StopReason = true, "", ""
	if err := store.Upsert(ctx, re); err != nil {
		t.Fatal(err)
	}
	if back := get("rsql-user"); !back.Active || back.StoppedAt != "" || back.StopReason != "" {
		t.Errorf("重新启用应清空停止信息: %+v", back)
	}
}
