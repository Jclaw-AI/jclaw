package worker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkbenchStageTasksContract(t *testing.T) {
	svc := newPoolTestService(t)
	svc.config.WorkbenchDepartment = "AI部门"
	svc.config.WorkbenchTokenFile = filepath.Join(t.TempDir(), "token")
	const credential = "synthetic-test-only-credential-1234567890"
	if err := os.WriteFile(svc.config.WorkbenchTokenFile, []byte(credential), 0600); err != nil {
		t.Fatal(err)
	}
	badIssue := false
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+credential {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/integrations/jclaw/goals":
			_ = json.NewEncoder(w).Encode(workbenchGoalFeed{SchemaVersion: 1, Version: 7, FetchedAt: "2026-10-10T18:00:00+09:00",
				Goals: []WorkbenchGoal{{ProjectID: "jclaw", ProjectName: "JClaw", CycleID: "goal-bugfix", Title: "年底 Bug 修复与运行维护"}}})
		case "/api/integrations/jclaw/work-items":
			tasks := []any{map[string]any{"id": "wt-old", "revision": 1, "project_id": "jclaw", "cycle_id": "goal-bugfix", "title": "旧任务", "kind": "non_code",
				"assignee": map[string]any{"person_id": "p-1", "jclaw_username": "kimura"}}}

			if r.Header.Get("X-JClaw-Task-Contract") == "stage-tasks-v1" {
				tasks = append(tasks, map[string]any{"id": "wt-login", "revision": 2, "project_id": "jclaw", "cycle_id": "goal-bugfix",
					"title": "修复人员登录报错", "criteria": "登录不再报错", "kind": "development", "issue": nil,
					"scope": "stage", "start_at": "2026-10-13", "due_at": "2026-10-16",
					"assignee": map[string]any{"person_id": "p-1", "jclaw_username": "kimura"}, "url": "https://workbench.example/?workItem=wt-login"})
			}
			if badIssue {
				tasks = append(tasks, map[string]any{"id": "wt-bad", "project_id": "jclaw", "cycle_id": "goal-bugfix", "title": "坏 Issue", "kind": "development",
					"issue": map[string]any{"repository": "https://evil/x", "number": 1}, "assignee": map[string]any{"jclaw_username": "kimura"}})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "version": 21, "fetched_at": "2026-10-10T18:00:00+09:00", "tasks": tasks})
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
	var login map[string]any
	for _, x := range tasks {
		if m := mapFromAny(x); m["id"] == "wt-login" {
			login = m
		}
	}
	if got["available"] != true || login == nil {
		t.Fatalf("无 Issue 的开发任务应出现在员工下拉里(需带契约头、且不因 Issue 为空整包拒绝): %v", got)
	}
	if login["issue"] != nil || login["scope"] != "stage" || login["start_at"] != "2026-10-13" || login["due_at"] != "2026-10-16" {
		t.Fatalf("应保留 kind=development、issue=null 和任务自己的 scope/start_at/due_at: %v", login)
	}

	var ids []string
	for _, day := range []struct{ date, title string }{{"2026-10-13", "排查登录报错原因"}, {"2026-10-14", "修改登录代码"}} {
		body := `{"title":"` + day.title + `","week_of":"2026-W42","plan_date":"` + day.date + `","deliverable_expected":"结论","workbench_task":{"id":"wt-login"}}`
		created := poolDo(t, svc, "POST", "/api/plan/items", body, "kimura", "member")
		item := mapFromAny(created["item"])
		snap, goal := mapFromAny(item["workbench_task"]), mapFromAny(item["workbench_goal"])
		if created["error"] != nil || snap["id"] != "wt-login" || snap["due_at"] != "2026-10-16" || goal["project_id"] != "jclaw" || goal["cycle_id"] != "goal-bugfix" {
			t.Fatalf("%s 应能选同一任务建计划,快照与目标一致: %v", day.date, created)
		}
		if item["title"] != day.title {
			t.Fatalf("计划标题应是当天要做的事,不被任务名覆盖: %v", item["title"])
		}
		ids = append(ids, stringFromAny(item["id"]))
	}
	if ids[0] == "" || ids[0] == ids[1] {
		t.Fatalf("两天的计划应各有独立 ID: %v", ids)
	}

	badIssue = true
	if got := poolDo(t, svc, "GET", "/api/plan/workbench-tasks", "", "kimura", "member"); got["available"] != false {
		t.Fatalf("Issue 不合规的开发任务应让目录不可用(有 Issue 时校验不放宽): %v", got)
	}
}

func TestWorkbenchTaskScopeAndDate(t *testing.T) {
	for in, want := range map[string]string{"stage": "stage", "ongoing": "ongoing", "cycle": "cycle", "": "", "evil": "", " stage ": "stage"} {
		if got := workbenchTaskScope(in); got != want {
			t.Errorf("scope %q → %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"2026-10-16": "2026-10-16", "2026-10-16T18:00:00+09:00": "2026-10-16T18:00:00+09:00", "10/16": "", "": "", "2026-13-01": ""} {
		if got := workbenchTaskDate(in); got != want {
			t.Errorf("date %q → %q, want %q", in, got, want)
		}
	}
}
