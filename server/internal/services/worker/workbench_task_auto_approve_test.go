package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func newAutoApproveTestService(t *testing.T) *Service {
	t.Helper()
	svc := newPoolTestService(t)
	svc.config.WorkbenchDepartment = "AI部门"
	svc.config.WorkbenchTokenFile = filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(svc.config.WorkbenchTokenFile, []byte("synthetic-test-only-credential-1234567890"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/integrations/jclaw/goals":
			_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "version": 1, "fetched_at": "2026-10-14T09:00:00+09:00",
				"goals": []any{map[string]any{"project_id": "jclaw", "project_name": "JClaw", "cycle_id": "c1", "title": "本期"}}})
		case "/api/integrations/jclaw/work-items":
			task := func(id string) map[string]any {
				return map[string]any{"id": id, "revision": 1, "project_id": "jclaw", "cycle_id": "c1", "title": "任务" + id, "kind": "non_code", "issue": nil,
					"assignee": map[string]any{"person_id": "p-kimura", "jclaw_username": "kimura"}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "version": 1, "fetched_at": "2026-10-14T09:00:00+09:00",
				"tasks": []any{task("ws-1"), task("ws-2"), task("ws-3"), task("ws-4"), task("ws-5")}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	transport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = transport })
	svc.workbenchHTTPClient = server.Client()
	svc.config.WorkbenchGoalsURL = server.URL + "/api/integrations/jclaw/goals"
	return svc
}

func autoApproveCreate(t *testing.T, svc *Service, extra string) map[string]any {
	t.Helper()
	got := poolDo(t, svc, http.MethodPost, "/api/plan/items",
		`{"title":"自建","week_of":"2026-W42","plan_date":"2026-10-14","deliverable_expected":"x"`+extra+`}`, "kimura", "member")
	item := mapFromAny(got["item"])
	if stringFromAny(item["id"]) == "" {
		t.Fatalf("create: %v", got)
	}
	return item
}

func hasTransition(meta map[string]any, action, note string) bool {
	for _, raw := range anySlice(meta["transitions"]) {
		m := mapFromAny(raw)
		if stringFromAny(m["action"]) == action && stringFromAny(m["note"]) == note {
			return true
		}
	}
	return false
}

func TestWorkbenchTaskAutoApprove(t *testing.T) {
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

	item := autoApproveCreate(t, svc, `,"workbench_task":{"id":"ws-1"}`)
	if item["plan_status"] != "approved" || item["auto_approved"] != "workbench_task" || item["source"] != "self" {
		t.Fatalf("选工作台任务新建应直接 approved、打标、source=self: %v", item)
	}
	rec := get(stringFromAny(item["id"]))
	assertAutoStarted(t, "选任务新建", rec.Metadata, "kimura")
	if !hasTransition(rec.Metadata, workbenchTaskAutoApproveLabel, workbenchTaskAutoApproveNote) {
		t.Errorf("流转里应有「%s」: %v", workbenchTaskAutoApproveNote, rec.Metadata["transitions"])
	}

	goalOnly := autoApproveCreate(t, svc, `,"workbench_goal":{"project_id":"jclaw","cycle_id":"c1"}`)
	plain := autoApproveCreate(t, svc, ``)
	for label, it := range map[string]map[string]any{"只选目标": goalOnly, "不关联": plain} {
		if it["plan_status"] != "draft" || it["auto_approved"] != "" {
			t.Errorf("%s 新建应仍是草稿: %v", label, it)
		}
		assertNotStarted(t, label, get(stringFromAny(it["id"])).Metadata)
	}

	patch := func(id, body string) map[string]any {
		t.Helper()
		return poolDo(t, svc, http.MethodPatch, "/api/plan/items/"+id, body, "kimura", "member")
	}
	if got := patch(stringFromAny(plain["id"]), `{"workbench_task":{"id":"ws-2"}}`); mapFromAny(got["item"])["plan_status"] != "approved" {
		t.Errorf("草稿补选任务应直接通过: %v", got)
	}
	assertAutoStarted(t, "草稿补选", get(stringFromAny(plain["id"])).Metadata, "kimura")

	if resp := poolDo(t, svc, http.MethodPost, "/api/plan/submit", `{"week_of":"2026-W42"}`, "kimura", "member"); resp["ok"] != true {
		t.Fatalf("submit: %v", resp)
	}
	pendingID := stringFromAny(goalOnly["id"])
	if s := stringFromAny(get(pendingID).Metadata["plan_status"]); s != "plan_pending" {
		t.Fatalf("只选目标的提交后应 plan_pending: %s", s)
	}
	patch(pendingID, `{"workbench_task":{"id":"ws-3"}}`)
	pending := get(pendingID)
	if pending.Metadata["plan_status"] != "approved" || !hasTransition(pending.Metadata, workbenchTaskAutoApproveLabel, workbenchTaskAutoApproveNote) {
		t.Errorf("待审补选任务应直接通过并留痕: %v", pending.Metadata)
	}

	if s := stringFromAny(get(stringFromAny(item["id"])).Metadata["plan_status"]); s != "approved" {
		t.Errorf("周提交不应动已审批条目: %s", s)
	}

	id := stringFromAny(item["id"])
	before := get(id).Metadata["started_at"]
	patch(id, `{"title":"改了标题","estimate_hours":3,"description":"改说明"}`)
	edited := get(id)
	if edited.Metadata["plan_status"] != "approved" || edited.Metadata["started_at"] != before || edited.Title != "改了标题" {
		t.Errorf("免审条目改内容应不退回、不清时间戳: %v", edited.Metadata)
	}
	patch(id, `{"workbench_task":null}`)
	unlinked := get(id)
	if unlinked.Metadata["plan_status"] != "plan_pending" || stringFromAny(unlinked.Metadata["started_at"]) != "" ||
		stringFromAny(unlinked.Metadata["accepted_at"]) != "" || stringFromAny(unlinked.Metadata["auto_approved"]) != "" {
		t.Errorf("解除任务应退回待审、清时间戳、去标记: %v", unlinked.Metadata)
	}

	ins := poolDo(t, svc, http.MethodPost, "/api/plan/insert",
		`{"target_user":"kimura","title":"插单","week_of":"2026-W42","plan_date":"2026-10-14","deliverable_expected":"x","reason":"派活"}`, "tanaka", "manager")
	insID := stringFromAny(mapFromAny(ins["item"])["id"])
	patch(insID, `{"title":"员工改插单标题"}`)
	if s := stringFromAny(get(insID).Metadata["plan_status"]); s != "plan_pending" {
		t.Errorf("不带免审标记的已审批条目改内容应照旧退回: %s", s)
	}

	toDelete := autoApproveCreate(t, svc, `,"workbench_task":{"id":"ws-4"}`)
	if got := poolDo(t, svc, http.MethodDelete, "/api/plan/items/"+stringFromAny(toDelete["id"]), "", "kimura", "member"); got["ok"] != true {
		t.Errorf("员工应能删自己 open 的免审条目: %v", got)
	}
	doneItem := autoApproveCreate(t, svc, `,"workbench_task":{"id":"ws-5"}`)
	doneID := stringFromAny(doneItem["id"])
	if _, _, err := svc.tasks.Update(ctx, doneID, map[string]any{"status": "done"}); err != nil {
		t.Fatal(err)
	}
	if got := poolDo(t, svc, http.MethodDelete, "/api/plan/items/"+doneID, "", "kimura", "member"); got["code"] != "plan_item_not_open" {
		t.Errorf("已完成的免审条目不应能删: %v", got)
	}
	if s := get(doneID).Status; s != "done" {
		t.Errorf("被拒后状态不应变: %s", s)
	}
}
