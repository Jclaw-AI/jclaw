package worker

import (
	"context"
	"net/http"
	"testing"
)

func TestPlanLinkWorkbench(t *testing.T) {
	svc := newAutoApproveTestService(t)
	ctx := context.Background()
	get := func(id string) TaskRecord {
		t.Helper()
		rec, found, err := svc.tasks.Get(ctx, id)
		if err != nil || !found {
			t.Fatalf("get %s: %v %v", id, found, err)
		}
		return rec
	}
	link := func(user, id, extra string) map[string]any {
		t.Helper()
		return poolDo(t, svc, http.MethodPost, "/api/plan/link-workbench", `{"id":"`+id+`","reason":"补录回填"`+extra+`}`, user, "manager")
	}

	done := poolCreatePlanItem(t, svc, "kimura", "10/1 补录", "approved")
	if _, _, err := svc.tasks.Update(ctx, done.ID, map[string]any{"status": "done", "metadata": map[string]any{
		"plan_date": "2026-10-01", "actual_hours": 3.0,
		"workbench_refs": map[string]any{"evidence": []any{map[string]any{"kind": "pr", "repository": "api-server", "number": 1}}}}}); err != nil {
		t.Fatal(err)
	}
	before := get(done.ID)

	got := link("tanaka", done.ID, `,"workbench_task":{"id":"ws-1"}`)
	if got["ok"] != true || got["unchanged"] != false {
		t.Fatalf("done 项补关联应成功: %v", got)
	}
	after := get(done.ID)
	if mapFromAny(after.Metadata["workbench_task"])["id"] != "ws-1" {
		t.Errorf("任务关联应写上: %v", after.Metadata["workbench_task"])
	}
	if p, c := workbenchGoalIDs(after.Metadata["workbench_goal"]); p != "jclaw" || c != "c1" {
		t.Errorf("目标应随任务推出: %v", after.Metadata["workbench_goal"])
	}
	if after.Status != "done" || after.Metadata["plan_status"] != before.Metadata["plan_status"] ||
		numFromAny(after.Metadata["actual_hours"]) != 3 || mustJSON(after.Metadata["workbench_refs"]) != mustJSON(before.Metadata["workbench_refs"]) {
		t.Errorf("只改关联字段,status / plan_status / 工时 / 成果不动: %v", after.Metadata)
	}
	if !hasTransition(after.Metadata, "workbench_link", planLinkWorkbenchNote(after.Metadata["workbench_goal"], after.Metadata["workbench_task"], "补录回填")) {
		t.Errorf("应写 workbench_link 流转: %v", after.Metadata["transitions"])
	}
	if after.Metadata["workbench_linked_by"] != "tanaka" {
		t.Errorf("应记下回填人: %v", after.Metadata["workbench_linked_by"])
	}

	count := len(anySlice(after.Metadata["transitions"]))
	if got := link("tanaka", done.ID, `,"workbench_task":{"id":"ws-1"}`); got["unchanged"] != true {
		t.Errorf("同值重复调用应 unchanged: %v", got)
	}
	if n := len(anySlice(get(done.ID).Metadata["transitions"])); n != count {
		t.Errorf("unchanged 不应追加流转: %d → %d", count, n)
	}

	if got := link("tanaka", done.ID, `,"workbench_task":{"id":"ws-2"}`); got["code"] != "workbench_link_exists" {
		t.Errorf("已有不同关联应拒绝: %v", got)
	}
	if mapFromAny(get(done.ID).Metadata["workbench_task"])["id"] != "ws-1" {
		t.Errorf("被拒后关联不应变")
	}

	draft := poolCreatePlanItem(t, svc, "kimura", "草稿", "draft")
	if got := link("kimura", draft.ID, `,"workbench_task":{"id":"ws-2"}`); got["ok"] != true {
		t.Fatalf("本人补关联应成功: %v", got)
	}
	if s := get(draft.ID).Metadata["plan_status"]; s != "draft" {
		t.Errorf("回填不应顺带审批通过: %v", s)
	}

	goalOnly := poolCreatePlanItem(t, svc, "kimura", "只补目标", "approved")
	if got := link("tanaka", goalOnly.ID, `,"workbench_goal":{"project_id":"jclaw","cycle_id":"c1"}`); got["ok"] != true {
		t.Errorf("只补目标应成功: %v", got)
	}

	peer := poolCreatePlanItem(t, svc, "kimura", "同事动不了", "approved")
	if got := poolDo(t, svc, http.MethodPost, "/api/plan/link-workbench", `{"id":"`+peer.ID+`","reason":"x回填","workbench_task":{"id":"ws-3"}}`, "dora", "member"); got["error"] == nil {
		t.Errorf("非本人非管辖应拒绝: %v", got)
	}
	doraItem := poolCreatePlanItem(t, svc, "dora", "dora 的计划", "approved")
	if got := link("tanaka", doraItem.ID, `,"workbench_task":{"id":"ws-3"}`); got["error"] == nil {
		t.Errorf("派给 kimura 的任务不能挂到 dora 的计划上: %v", got)
	}
	if got := link("tanaka", peer.ID, `,"workbench_task":null`); got["error"] == nil {
		t.Errorf("这里不能清除关联: %v", got)
	}
	if got := poolDo(t, svc, http.MethodPost, "/api/plan/link-workbench", `{"id":"`+peer.ID+`","workbench_task":{"id":"ws-3"}}`, "tanaka", "manager"); got["error"] == nil {
		t.Errorf("缺 reason 应拒绝: %v", got)
	}
}
