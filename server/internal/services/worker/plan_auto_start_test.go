package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func assertAutoStarted(t *testing.T, label string, meta map[string]any, owner string) {
	t.Helper()
	for _, k := range []string{"accepted_at", "started_at"} {
		if _, ok := parseWorkerTime(stringFromAny(meta[k])); !ok {
			t.Errorf("%s: %s 应已补(=建项时刻),got %v", label, k, meta[k])
		}
	}
	for _, k := range []string{"accepted_by", "started_by"} {
		if got := stringFromAny(meta[k]); got != owner {
			t.Errorf("%s: %s=%q want %q(被排员工)", label, k, got, owner)
		}
	}
	if got := workbenchDailyStatus("open", meta); got != "in_progress" {
		t.Errorf("%s: 工作台日导出状态=%s want in_progress", label, got)
	}
}

func assertNotStarted(t *testing.T, label string, meta map[string]any) {
	t.Helper()
	for _, k := range []string{"accepted_at", "accepted_by", "started_at", "started_by"} {
		if stringFromAny(meta[k]) != "" {
			t.Errorf("%s: %s 不应补,got %v", label, k, meta[k])
		}
	}
	if got := workbenchDailyStatus("open", meta); got != "planned" {
		t.Errorf("%s: 未审的工作不应以 in_progress 导出,got %s", label, got)
	}
}

func autoStartGet(t *testing.T, svc *Service, id string) map[string]any {
	t.Helper()
	rec, found, err := svc.tasks.Get(context.Background(), id)
	if err != nil || !found {
		t.Fatalf("get %s: found=%v err=%v", id, found, err)
	}
	return rec.Metadata
}

func TestPlanApprovedPathsAutoStart(t *testing.T) {
	svc := newPoolTestService(t)
	ctx := context.Background()

	ins := poolDo(t, svc, http.MethodPost, "/api/plan/insert",
		`{"target_user":"kimura","title":"插单","week_of":"2026-W42","plan_date":"2026-10-14","deliverable_expected":"x","reason":"派活"}`, "tanaka", "manager")
	if ins["ok"] != true {
		t.Fatalf("insert: %v", ins)
	}
	assertAutoStarted(t, "insert", autoStartGet(t, svc, stringFromAny(mapFromAny(ins["item"])["id"])), "kimura")

	batch, _ := json.Marshal(map[string]any{"week_of": "2026-W42", "reason": "导入", "items": []map[string]any{
		{"target_user": "dora", "plan_date": "2026-10-15", "title": "导入项", "estimate_hours": 1},
	}})
	if resp := poolDo(t, svc, http.MethodPost, "/api/plan/insert-batch", string(batch), "tanaka", "manager"); numFromAny(resp["created"]) != 1 {
		t.Fatalf("insert-batch: %v", resp)
	}
	rows, _ := svc.tasks.List(ctx, TaskFilter{Limit: 1000})
	for _, r := range rows {
		if r.Title == "导入项" {
			assertAutoStarted(t, "insert-batch", r.Metadata, "dora")
		}
	}

	draft := poolCreatePlanItem(t, svc, "kimura", "池计划项", "draft")
	disp := poolDo(t, svc, http.MethodPost, "/api/plan/pool/dispatch", `{"id":"`+draft.ID+`","target_user":"dora"}`, "tanaka", "manager")
	if disp["ok"] != true {
		t.Fatalf("pool dispatch: %v", disp)
	}
	assertAutoStarted(t, "pool dispatch copy", autoStartGet(t, svc, stringFromAny(mapFromAny(disp["item"])["id"])), "dora")

	pool := createPoolTask(t, svc, "tanaka", "池任务派")
	if resp := poolDo(t, svc, http.MethodPost, "/api/plan/pool/dispatch", `{"id":"`+pool.ID+`","target_user":"kimura"}`, "tanaka", "manager"); resp["ok"] != true {
		t.Fatalf("pool task dispatch: %v", resp)
	}
	assertAutoStarted(t, "pool task in-place", autoStartGet(t, svc, pool.ID), "kimura")

	pool2 := createPoolTask(t, svc, "tanaka", "池任务领")
	if resp := poolDo(t, svc, http.MethodPost, "/api/tasks/"+pool2.ID+"/receive", "", "dora", "member"); resp["ok"] != true {
		t.Fatalf("receive: %v", resp)
	}
	assertAutoStarted(t, "receive claim", autoStartGet(t, svc, pool2.ID), "dora")

	src := poolCreatePlanItem(t, svc, "kimura", "续做源", "approved")
	cont := poolDo(t, svc, http.MethodPost, "/api/plan/settle-continue", settleContinueBody(src, "auto-start-continue", 1, 1), "kimura", "member")
	if cont["ok"] != true {
		t.Fatalf("settle-continue: %v", cont)
	}
	assertAutoStarted(t, "settle-continue", autoStartGet(t, svc, stringFromAny(mapFromAny(cont["next"])["id"])), "kimura")

	created := poolDo(t, svc, http.MethodPost, "/api/plan/items",
		`{"title":"草稿","week_of":"2026-W42","plan_date":"2026-10-14","deliverable_expected":"x"}`, "kimura", "member")
	draftID := stringFromAny(mapFromAny(created["item"])["id"])
	if draftID == "" {
		t.Fatalf("create draft: %v", created)
	}
	assertNotStarted(t, "draft", autoStartGet(t, svc, draftID))
	if resp := poolDo(t, svc, http.MethodPost, "/api/plan/submit", `{"week_of":"2026-W42"}`, "kimura", "member"); resp["ok"] != true {
		t.Fatalf("submit: %v", resp)
	}
	pending := autoStartGet(t, svc, draftID)
	if stringFromAny(pending["plan_status"]) != "plan_pending" {
		t.Fatalf("员工提交应进 plan_pending: %v", pending["plan_status"])
	}
	assertNotStarted(t, "plan_pending", pending)
}

func TestPlanAutoStartRecurringAndBossAssignment(t *testing.T) {

	inst := taskRecordFromRecurring(RecurringTask{ID: "tpl", Title: "周报", Assignees: []string{"kimura"}, Creator: "tanaka", Recurrence: "daily", Active: true}, time.Now())
	assertAutoStarted(t, "recurring plan instance", inst.Metadata, "kimura")

	ordinary := taskRecordFromRecurring(RecurringTask{ID: "tpl2", Title: "截止任务", Assignees: []string{"kimura"}, Creator: "tanaka", Recurrence: "daily", DueAt: "2026-10-14T18:00:00+09:00", Active: true}, time.Now())
	if ordinary.Metadata["plan_status"] == nil {
		assertNotStarted(t, "recurring ordinary", ordinary.Metadata)
	}

	boss := promoteBossAssignmentToPlan(TaskRecord{Creator: "aki", Assignee: "kimura",
		Metadata: map[string]any{"creator_authority": "boss", "source": "jclaw-worker-go", "assignees": []string{"kimura"}}}, time.Now())
	assertAutoStarted(t, "boss assignment", boss.Metadata, "kimura")
}

func TestPlanAutoStartMetaRules(t *testing.T) {
	now := time.Date(2026, 10, 14, 2, 0, 0, 0, time.UTC)
	for _, status := range []string{"", "draft", "plan_pending", "returned"} {
		meta := map[string]any{"plan_status": status}
		planAutoStartMeta(meta, nil, "kimura", now)
		assertNotStarted(t, "status="+status, meta)
	}

	meta := map[string]any{"plan_status": "approved"}
	planAutoStartMeta(meta, map[string]any{"accepted_at": "2026-10-01T00:00:00Z", "accepted_by": "dora"}, "kimura", now)
	if meta["accepted_at"] != nil || meta["accepted_by"] != nil {
		t.Errorf("原条目已接受,不应覆盖: %v", meta)
	}
	if meta["started_at"] != "2026-10-14T02:00:00Z" || meta["started_by"] != "kimura" {
		t.Errorf("缺的 started 应补: %v", meta)
	}
}

func TestPlanInsertRequestHashIgnoresAutoStartTimes(t *testing.T) {
	base := func(ts string) TaskRecord {
		meta := map[string]any{"plan_status": "approved", "title": "x"}
		planAutoStartMeta(meta, nil, "kimura", time.Now())
		meta["accepted_at"], meta["started_at"] = ts, ts
		return TaskRecord{Title: "x", Assignee: "kimura", Metadata: meta}
	}
	a, err := planInsertRequestHash(base("2026-10-14T02:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := planInsertRequestHash(base("2026-10-14T02:00:09Z"))
	if a != b {
		t.Fatal("重放请求的哈希不应因 accepted_at/started_at 不同而变")
	}
}
