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

func TestWorkbenchGoalsNarrowedToParticipants(t *testing.T) {
	svc := newPoolTestService(t)
	svc.config.WorkbenchDepartment = "AI部门"
	svc.config.WorkbenchTokenFile = filepath.Join(t.TempDir(), "token")
	const credential = "synthetic-test-only-credential-1234567890"
	if err := os.WriteFile(svc.config.WorkbenchTokenFile, []byte(credential), 0o600); err != nil {
		t.Fatal(err)
	}
	supported := true
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/integrations/jclaw/goals":
			goal := func(cycle string, people ...string) map[string]any {
				ps := []any{}
				for _, p := range people {
					ps = append(ps, map[string]any{"person_id": "p-" + p, "jclaw_username": p})
				}
				row := map[string]any{"project_id": "jclaw", "project_name": "JClaw", "cycle_id": cycle, "title": "目标" + cycle}
				if supported {
					row["participants"] = ps
				}
				return row
			}
			feed := map[string]any{"schema_version": 1, "version": 3, "fetched_at": "2026-10-14T09:00:00+09:00",
				"goals": []any{goal("G1", "kimura"), goal("G2"), goal("G3", "dora")}}
			if supported {
				feed["participants_supported"] = true
			}
			_ = json.NewEncoder(w).Encode(feed)
		case "/api/integrations/jclaw/work-items":
			_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "version": 1, "fetched_at": "2026-10-14T09:00:00+09:00", "tasks": []any{
				map[string]any{"id": "ws-2", "revision": 1, "project_id": "jclaw", "cycle_id": "G2", "title": "G2 的任务", "kind": "non_code", "issue": nil,
					"assignee": map[string]any{"person_id": "p-kimura", "jclaw_username": "kimura"}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	transport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = transport }()
	svc.workbenchHTTPClient = server.Client()
	svc.config.WorkbenchGoalsURL = server.URL + "/api/integrations/jclaw/goals"

	cycles := func(resp map[string]any) map[string]bool {
		out := map[string]bool{}
		goals, _ := resp["goals"].([]any)
		for _, g := range goals {
			out[stringFromAny(mapFromAny(g)["cycle_id"])] = true
		}
		return out
	}

	got := poolDo(t, svc, http.MethodGet, "/api/plan/workbench-goals", "", "kimura", "member")
	if c := cycles(got); got["scope"] != "participants" || !c["G1"] || !c["G2"] || c["G3"] || len(c) != 2 {
		t.Fatalf("kimura 应只看到 G1(参与人)和 G2(被派任务),scope=participants: %v", got)
	}
	if c := cycles(poolDo(t, svc, http.MethodGet, "/api/plan/workbench-goals", "", "dora", "member")); !c["G3"] || len(c) != 1 {
		t.Errorf("dora 应只看到 G3: %v", c)
	}

	if c := cycles(poolDo(t, svc, http.MethodGet, "/api/plan/workbench-goals?target_user=dora", "", "tanaka", "manager")); !c["G3"] || len(c) != 1 {
		t.Errorf("主管给 dora 排计划时应按 dora 判定: %v", c)
	}

	week, date := "2026-W42", "2026-10-14"
	create := func(user, cycle string) map[string]any {
		return poolDo(t, svc, http.MethodPost, "/api/plan/items", `{"title":"x","week_of":"`+week+`","plan_date":"`+date+`","deliverable_expected":"x","workbench_goal":{"project_id":"jclaw","cycle_id":"`+cycle+`"}}`, user, "member")
	}
	if got := create("kimura", "G1"); got["error"] != nil {
		t.Errorf("参与人保存应成功: %v", got)
	}
	if got := create("kimura", "G2"); got["error"] != nil {
		t.Errorf("被派任务所属目标保存应成功: %v", got)
	}
	if got := create("kimura", "G3"); got["error"] != workbenchGoalNotParticipant || got["code"] != "workbench_goal_not_participant" {
		t.Errorf("非参与人保存应 403 + 文案: %v", got)
	}
	insert := poolDo(t, svc, http.MethodPost, "/api/plan/insert", `{"target_user":"kimura","title":"x","week_of":"`+week+`","plan_date":"`+date+`","deliverable_expected":"x","reason":"派活","workbench_goal":{"project_id":"jclaw","cycle_id":"G3"}}`, "tanaka", "manager")
	if insert["error"] != workbenchGoalNotParticipant {
		t.Errorf("主管代排给非参与人选目标应 403: %v", insert)
	}

	old := poolCreatePlanItem(t, svc, "kimura", "历史关联", "draft")
	if _, _, err := svc.tasks.Update(context.Background(), old.ID, map[string]any{"metadata": map[string]any{"workbench_goal": map[string]any{"project_id": "jclaw", "cycle_id": "G3", "title": "旧快照"}}}); err != nil {
		t.Fatal(err)
	}
	if got := poolDo(t, svc, http.MethodPatch, "/api/plan/items/"+old.ID, `{"title":"改标题","workbench_goal":{"project_id":"jclaw","cycle_id":"G3"}}`, "kimura", "member"); got["error"] != nil {
		t.Errorf("已冻结的旧关联不应被重校验: %v", got)
	}

	supported = false
	got = poolDo(t, svc, http.MethodGet, "/api/plan/workbench-goals", "", "kimura", "member")
	if c := cycles(got); got["scope"] != "department" || len(c) != 3 {
		t.Errorf("旧工作台应部门全量 + scope=department: %v", got)
	}
	if got := create("kimura", "G3"); got["error"] != nil {
		t.Errorf("旧工作台保存不收窄: %v", got)
	}
}

func TestWorkbenchScopeIssue1771Scenario(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	emp := `{"tanaka":{"role":"Manager","department":"AI部门","active":true},
	  "kimura":{"role":"member","department":"AI部门","reports_to":"tanaka","active":true},
	  "zck-zr":{"role":"member","department":"AI部门","reports_to":"tanaka","active":true}}`
	if err := os.WriteFile(filepath.Join(dir, "data", "employees.json"), []byte(emp), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{HarnessDir: dir, TasksFile: filepath.Join(dir, "tasks.json"), WorkbenchDepartment: "AI部门", WorkbenchTokenFile: filepath.Join(dir, "token")})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(svc.config.WorkbenchTokenFile, []byte("synthetic-test-only-credential-1234567890"), 0o600); err != nil {
		t.Fatal(err)
	}
	three := []any{map[string]any{"jclaw_username": "kimura"}, map[string]any{"jclaw_username": "zck-zr"}, map[string]any{"jclaw_username": "tanaka"}}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/integrations/jclaw/goals":
			_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "version": 1, "fetched_at": "2026-10-14T09:00:00+09:00", "participants_supported": true,
				"goals": []any{
					map[string]any{"project_id": "jclaw", "cycle_id": "g-a", "title": "目标A", "participants": three},
					map[string]any{"project_id": "jclaw", "cycle_id": "g-b", "title": "目标B", "participants": three},
				}})
		case "/api/integrations/jclaw/work-items":
			_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "version": 1, "fetched_at": "2026-10-14T09:00:00+09:00", "tasks": []any{
				map[string]any{"id": "ws-shake", "revision": 1, "project_id": "jclaw", "cycle_id": "g-a", "title": "摇一摇", "kind": "non_code", "issue": nil,
					"assignee": map[string]any{"person_id": "p-tanaka", "jclaw_username": "tanaka"}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	transport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = transport }()
	svc.workbenchHTTPClient = server.Client()
	svc.config.WorkbenchGoalsURL = server.URL + "/api/integrations/jclaw/goals"

	for _, user := range []string{"kimura", "zck-zr", "tanaka"} {
		got := poolDo(t, svc, http.MethodGet, "/api/plan/workbench-goals", "", user, "member")
		if goals, _ := got["goals"].([]any); len(goals) != 2 || got["scope"] != "participants" {
			t.Errorf("%s 应看到两个目标(继承默认参与人): %v", user, got)
		}
	}
	taskIDs := func(user string) []string {
		got := poolDo(t, svc, http.MethodGet, "/api/plan/workbench-tasks", "", user, "member")
		out := []string{}
		tasks, _ := got["tasks"].([]any)
		for _, task := range tasks {
			out = append(out, stringFromAny(mapFromAny(task)["id"]))
		}
		return out
	}
	if got := taskIDs("kimura"); len(got) != 0 {
		t.Errorf("「摇一摇」派给 tanaka,kimura 不应看到: %v", got)
	}
	if got := taskIDs("tanaka"); len(got) != 1 || got[0] != "ws-shake" {
		t.Errorf("tanaka 应看到自己的「摇一摇」: %v", got)
	}

	created := poolDo(t, svc, http.MethodPost, "/api/plan/items", `{"title":"自建","week_of":"2026-W42","plan_date":"2026-10-14","deliverable_expected":"x","workbench_goal":{"project_id":"jclaw","cycle_id":"g-a"}}`, "kimura", "member")
	if created["error"] != nil {
		t.Errorf("kimura 应能选目标直接自建计划: %v", created)
	}
}
