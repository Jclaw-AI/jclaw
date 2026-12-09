package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var wbTaskTestAssignee = "kimura"

func TestWorkbenchTasksAssignedPickerAndRefs(t *testing.T) {
	svc := newPoolTestService(t)
	svc.config.WorkbenchDepartment = "AI部门"
	svc.config.WorkbenchTokenFile = filepath.Join(t.TempDir(), "token")
	const credential = "synthetic-test-only-credential-1234567890"
	if err := os.WriteFile(svc.config.WorkbenchTokenFile, []byte(credential), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+credential {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/integrations/jclaw/goals":
			_ = json.NewEncoder(w).Encode(workbenchGoalFeed{SchemaVersion: 1, Version: 7, FetchedAt: "2026-10-09T18:00:00+09:00", Goals: []WorkbenchGoal{{ProjectID: "jclaw", ProjectName: "JClaw", CycleID: "cycle1", Title: "本期目标"}}})
		case "/api/integrations/jclaw/work-items":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"schema_version": 1, "version": 12, "fetched_at": "2026-10-09T18:00:00+09:00",
				"tasks": []any{
					map[string]any{"id": "wt-1", "revision": 1, "project_id": "jclaw", "cycle_id": "cycle1", "title": "接口接入", "criteria": "联调通过", "kind": "development",
						"issue": map[string]any{"repository": "api-server", "number": 1771}, "updated_at": "2026-10-09T18:00:00+09:00",
						"assignee": map[string]any{"person_id": "p-1", "github": "someone", "jclaw_username": wbTaskTestAssignee}, "url": "https://workbench.example/?workItem=wt-1"},
					map[string]any{"id": "wt-2", "revision": 3, "project_id": "jclaw", "cycle_id": "cycle1", "title": "别人的任务", "kind": "non_code", "issue": nil,
						"assignee": map[string]any{"person_id": "p-2", "jclaw_username": "zck-zr"}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	transport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = transport }()
	svc.config.WorkbenchGoalsURL = server.URL + "/api/integrations/jclaw/goals"

	got := poolDo(t, svc, "GET", "/api/plan/workbench-tasks", "", "kimura", "member")
	tasks, _ := got["tasks"].([]any)
	if got["available"] != true || len(tasks) != 1 || mapFromAny(tasks[0])["id"] != "wt-1" {
		t.Fatalf("kimura 只应看到分派给自己的 wt-1: %v", got)
	}
	if got := poolDo(t, svc, "GET", "/api/plan/workbench-tasks", "", "carol", "member"); got["enabled"] != false {
		t.Errorf("非 AI 部门不启用: %v", got)
	}
	if got := poolDo(t, svc, "GET", "/api/plan/workbench-tasks?target_user=kimura", "", "carol", "member"); got["error"] == nil {
		t.Errorf("无权的人不能看别人的工作台任务: %v", got)
	}

	created := poolDo(t, svc, "POST", "/api/plan/items", `{"title":"今天做接口","week_of":"2026-W41","plan_date":"2026-10-09","deliverable_expected":"PR","workbench_task":{"id":"wt-1","title":"伪造"}}`, "kimura", "member")
	item := mapFromAny(created["item"])
	snapshot := mapFromAny(item["workbench_task"])
	if snapshot["id"] != "wt-1" || snapshot["title"] != "接口接入" || snapshot["version"] != float64(12) || mapFromAny(snapshot["issue"])["number"] != float64(1771) {
		t.Fatalf("应冻结服务端的任务快照: %v", created)
	}
	if goal := mapFromAny(item["workbench_goal"]); goal["project_id"] != "jclaw" || goal["cycle_id"] != "cycle1" {
		t.Fatalf("目标应由任务带出: %v", item["workbench_goal"])
	}
	id := stringFromAny(item["id"])

	for name, body := range map[string]string{
		"别人的任务": `{"title":"x","week_of":"2026-W41","deliverable_expected":"x","workbench_task":{"id":"wt-2"}}`,
		"不存在":   `{"title":"x","week_of":"2026-W41","deliverable_expected":"x","workbench_task":{"id":"wt-404"}}`,
		"目标不一致": `{"title":"x","week_of":"2026-W41","deliverable_expected":"x","workbench_task":{"id":"wt-1"},"workbench_goal":{"project_id":"other","cycle_id":"cycle1"}}`,
		"格式错":   `{"title":"x","week_of":"2026-W41","deliverable_expected":"x","workbench_task":{"id":"bad id!"}}`,
	} {
		if result := poolDo(t, svc, "POST", "/api/plan/items", body, "kimura", "member"); result["error"] == nil {
			t.Errorf("%s 应被拒: %v", name, result)
		}
	}

	ok := poolDo(t, svc, "PATCH", "/api/plan/items/"+id, `{"workbench_refs":{"issue_refs":[{"repository":"api-server","number":1771},{"repository":"api-server","number":1771}],"evidence":[{"kind":"pr","repository":"api-server","number":1772},{"kind":"commit","repository":"api-server","sha":"0123456789abcdef0123456789abcdef01234567"},{"kind":"document","title":"联调记录","url":"https://docs.example/x"}]}}`, "kimura", "member")
	if ok["error"] != nil {
		t.Fatalf("合规引用应能登记: %v", ok)
	}
	rec, _, _ := svc.tasks.Get(context.Background(), id)
	refs := mapFromAny(rec.Metadata["workbench_refs"])
	if issues, _ := refs["issue_refs"].([]any); len(issues) != 1 {
		t.Errorf("重复的 Issue 引用去重: %v", refs)
	}
	if evidence, _ := refs["evidence"].([]any); len(evidence) != 3 {
		t.Errorf("3 条成果引用都应落库: %v", refs)
	}
	for name, body := range map[string]string{
		"短 SHA":   `{"workbench_refs":{"evidence":[{"kind":"commit","repository":"api-server","sha":"0123456"}]}}`,
		"非 HTTPS": `{"workbench_refs":{"evidence":[{"kind":"document","title":"x","url":"http://docs.example/x"}]}}`,
		"任意组织地址":  `{"workbench_refs":{"issue_refs":[{"repository":"https://api.github.com/repos/x/y","number":1}]}}`,
		"未知类型":    `{"workbench_refs":{"evidence":[{"kind":"screenshot","repository":"api-server","number":1}]}}`,
	} {
		if result := poolDo(t, svc, "PATCH", "/api/plan/items/"+id, body, "kimura", "member"); result["error"] == nil {
			t.Errorf("%s 应被拒: %v", name, result)
		}
	}
	rec, _, _ = svc.tasks.Get(context.Background(), id)
	if evidence, _ := mapFromAny(rec.Metadata["workbench_refs"])["evidence"].([]any); len(evidence) != 3 {
		t.Errorf("被拒的修改不应改动原有引用: %v", rec.Metadata["workbench_refs"])
	}

	rec.Metadata["plan_status"] = "approved"
	_, next, err := preparePlanSettleContinue(rec, []TaskRecord{rec}, planSettleContinueCommand{Actor: "kimura", ExpectedOwner: "kimura", ContinueDate: "2026-10-10", ContinueHours: 1, MaxRollovers: 10, CapRatio: 10}, time.Now())
	if err != nil || mapFromAny(next.Metadata["workbench_task"])["id"] != "wt-1" {
		t.Fatalf("续做应沿用 wt-1: %v %v", next.Metadata["workbench_task"], err)
	}
	if !strings.Contains(stringFromAny(next.Metadata["continues_from"]), id) {
		t.Errorf("续做链应指向原计划: %v", next.Metadata["continues_from"])
	}
}
