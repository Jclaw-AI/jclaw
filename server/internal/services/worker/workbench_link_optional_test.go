package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func linkGateResult(resp map[string]any) string {
	raw, _ := json.Marshal(resp)
	text := string(raw)
	switch {
	case strings.Contains(text, "workbench_link_required"):
		return "blocked"
	case resp["error"] != nil && resp["error"] != "":
		return "error: " + stringFromAny(resp["error"])
	}
	return "ok"
}

func linkGateDoJSON(t *testing.T, svc *Service, method, path, body string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	out := map[string]any{}
	_ = json.Unmarshal(res.Body.Bytes(), &out)
	return res.Code, out
}

func linkGateNewService(t *testing.T) *Service {
	t.Helper()
	svc := newPoolTestService(t)
	svc.config.WorkbenchDepartment = "AI部门"
	svc.config.TaskActionSecret = "unit-secret"
	return svc
}

func linkGateRunEntries(t *testing.T, svc *Service, user string) map[string]string {
	t.Helper()
	ctx := context.Background()
	out := map[string]string{}
	planDate := workerLocalToday(time.Now())
	week := planWeekOfFromPlanDate(planDate)
	mkPlan := func(title, status string) TaskRecord {
		rec := poolCreatePlanItem(t, svc, user, title, status)
		updated, _, err := svc.tasks.Update(ctx, rec.ID, map[string]any{"metadata": map[string]any{"plan_date": planDate, "week_of": week}})
		if err != nil {
			t.Fatal(err)
		}
		return updated
	}
	member := func(path, body string) map[string]any {
		return poolDo(t, svc, http.MethodPost, path, body, user, "member")
	}

	out["create"] = linkGateResult(member("/api/plan/items", `{"title":"新建","week_of":"`+week+`","plan_date":"`+planDate+`","deliverable_expected":"x"}`))
	out["insert"] = linkGateResult(member("/api/plan/insert", `{"target_user":"`+user+`","title":"插单","week_of":"`+week+`","plan_date":"`+planDate+`","deliverable_expected":"x","reason":"r"}`))
	batch := poolDo(t, svc, http.MethodPost, "/api/plan/insert-batch", `{"week_of":"`+week+`","reason":"r","items":[{"target_user":"`+user+`","title":"批量","plan_date":"`+planDate+`"}]}`, user, "manager")
	if skipped, _ := batch["skipped"].([]any); len(skipped) > 0 {
		out["insert-batch"] = linkGateResult(mapFromAny(skipped[0]))
	} else {
		out["insert-batch"] = linkGateResult(batch)
	}
	patchTarget := mkPlan("待编辑", "draft")
	out["patch"] = linkGateResult(poolDo(t, svc, http.MethodPatch, "/api/plan/items/"+patchTarget.ID, `{"title":"改标题"}`, user, "member"))
	moveTarget := mkPlan("待改期", "draft")
	nextDay := workerLocalToday(time.Now().AddDate(0, 0, 1))
	out["reschedule"] = linkGateResult(member("/api/plan/reschedule", `{"id":"`+moveTarget.ID+`","plan_date":"`+nextDay+`","reason":"挪到明天"}`))
	contTarget := mkPlan("待续做", "approved")
	out["settle-continue"] = linkGateResult(member("/api/plan/settle-continue", `{"id":"`+contTarget.ID+`","continue_date":"`+nextDay+`","continue_hours":1,"actual_hours":1,"allow_rest_day":true}`))
	poolItem := poolCreatePlanItem(t, svc, user, "池计划项", "draft")
	out["pool-claim-plan-item"] = linkGateResult(member("/api/plan/pool/claim", `{"id":"`+poolItem.ID+`","plan_date":"`+planDate+`"}`))
	poolTask := createPoolTask(t, svc, "tanaka", "池任务-领取")
	out["pool-claim-pool-task"] = linkGateResult(member("/api/plan/pool/claim", `{"id":"`+poolTask.ID+`","plan_date":"`+planDate+`"}`))
	receiveTask := createPoolTask(t, svc, "tanaka", "池任务-接收")
	out["task-receive"] = linkGateResult(member("/api/tasks/"+receiveTask.ID+"/receive", `{}`))
	_, intake := linkGateDoJSON(t, svc, http.MethodPost, "/api/tasks/intake",
		`{"original_text":"给 @`+user+` 安排计划","assignees":["`+user+`"],"metadata":{"plan_kind":"routine","plan_date":"`+planDate+`"}}`,
		map[string]string{"X-JClaw-Service-Token": "unit-secret"})
	out["task-intake"] = linkGateResult(intake)
	out["tasks-create"] = linkGateResult(poolDo(t, svc, http.MethodPost, "/api/tasks",
		`{"title":"派单","assignee":"`+user+`","metadata":{"plan_kind":"routine","plan_date":"`+planDate+`"}}`, "tanaka", "boss"))

	tpl := RecurringTask{ID: "tpl-gate-" + user, Title: "周期", Assignees: []string{user}, Creator: user, Recurrence: "daily", PlanKind: "routine", EstimateHours: 1, Active: true}
	svc.materializeRecurringWeek(ctx, tpl, linkGateRecurringWeekBase)
	if len(recurringInstances(t, svc, tpl.ID)) == 0 {
		out["recurring-week"] = "blocked"
	} else {
		out["recurring-week"] = "ok"
	}
	yesterday := workerLocalToday(time.Now().AddDate(0, 0, -1))

	daily := RecurringTask{ID: "tpl-daily-" + user, Title: "每日", Assignees: []string{user}, Creator: user, Recurrence: "daily", Active: true, LastRun: yesterday}
	svc.upsertRecurringTemplate(daily, yesterday)
	if err := svc.dispatchRecurringTasks(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(recurringInstances(t, svc, daily.ID)) == 0 {
		out["recurring-daily"] = "blocked"
	} else {
		out["recurring-daily"] = "ok"
	}
	return out
}

const linkGateRecurringWeekBase = "2026-07-15"

var linkGateEntries = []string{"create", "insert", "insert-batch", "patch", "reschedule", "settle-continue",
	"pool-claim-plan-item", "pool-claim-pool-task", "task-receive", "task-intake", "tasks-create", "recurring-week", "recurring-daily"}

func TestWorkbenchTokyoWeek(t *testing.T) {
	for now, want := range map[string][2]string{
		"2026-10-09T12:00:00+09:00": {"2026-10-05", "2026-10-11"},
		"2026-10-11T23:59:00+09:00": {"2026-10-05", "2026-10-11"},
		"2026-10-11T15:30:00Z":      {"2026-10-12", "2026-10-18"},
	} {
		at, _ := time.Parse(time.RFC3339, now)
		if mon, sun := workbenchTokyoWeek(at); mon != want[0] || sun != want[1] {
			t.Errorf("%s → %s..%s want %v", now, mon, sun, want)
		}
	}
}

func TestRecurringTemplateCarriesWorkbenchTask(t *testing.T) {
	svc := linkGateNewService(t)
	ctx := context.Background()
	snapshot := map[string]any{"id": "ws-1", "revision": float64(2), "project_id": "jclaw", "cycle_id": "c1", "title": "接口"}
	src := poolCreatePlanItem(t, svc, "kimura", "每日联调", "approved")
	src.Metadata["workbench_task"] = snapshot
	tpl := recurringTaskFromPlanItem(src, "daily", "")
	if tpl.WorkbenchTask == nil {
		t.Fatal("模板应带上计划项的 workbench_task")
	}

	if back := recurringTaskFromPayload(RecurringTask{}, recurringTaskPayload(tpl)); mapFromAny(back.WorkbenchTask)["id"] != "ws-1" {
		t.Fatalf("模板存取往返丢了 workbench_task: %v", back.WorkbenchTask)
	}
	svc.materializeRecurringWeek(ctx, tpl, linkGateRecurringWeekBase)
	inst := recurringInstances(t, svc, tpl.ID)
	if len(inst) == 0 {
		t.Fatal("带任务的模板应照常铺开")
	}
	for date, rec := range inst {
		got := mapFromAny(rec.Metadata["workbench_task"])
		if got["id"] != "ws-1" || got["revision"] != float64(2) || got["cycle_id"] != "c1" {
			t.Errorf("%s 实例的 workbench_task 应与模板一致: %v", date, rec.Metadata["workbench_task"])
		}
	}
}

func TestWorkbenchLinkOptionalEveryEntry(t *testing.T) {
	got := linkGateRunEntries(t, linkGateNewService(t), "kimura")
	for _, entry := range linkGateEntries {
		if got[entry] != "ok" {
			t.Errorf("关联是可选的,%s 不挂任务也应成功,实际 %q", entry, got[entry])
		}
	}
}

func TestWorkbenchExemptInsertRoutesRemoved(t *testing.T) {
	svc := linkGateNewService(t)
	for _, path := range []string{"/api/plan/insert/company-today", "/api/plan/insert/meeting"} {
		if code, _ := linkGateDoJSON(t, svc, http.MethodPost, path, `{"target_user":"kimura","title":"x","week_of":"2026-W41"}`,
			map[string]string{"X-JClaw-Username": "kimura", "X-JClaw-Roles": "manager"}); code != http.StatusNotFound {
			t.Errorf("%s 应已下线(404),实际 %d", path, code)
		}
	}
}
