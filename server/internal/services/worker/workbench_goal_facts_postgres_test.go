package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestWorkbenchGoalFactsCandidatesPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed goal facts test")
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
	if err := platformauthz.SeedDefaults(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	cleanup := func() {
		for _, stmt := range []string{
			`DELETE FROM workbench_daily_export_revisions WHERE task_id LIKE 'gf-%'`,
			`DELETE FROM tasks WHERE legacy_id LIKE 'gf-%'`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'gf_%')`,
			`DELETE FROM users WHERE username LIKE 'gf_%'`,
			`DELETE FROM departments WHERE key LIKE 'gf_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	exec(`INSERT INTO departments (key, name) VALUES ('gf_ai', 'gf_AI部')`)
	exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ('gf_zck', 'ZCK', 'active', 'employee')`)
	exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible, timezone)
		SELECT u.id, d.id, d.name, true, true, 'Asia/Tokyo' FROM users u, departments d WHERE u.username = 'gf_zck' AND d.key = 'gf_ai'`)
	var zckID string
	if err := db.QueryRowContext(ctx, `SELECT id::text FROM users WHERE username = 'gf_zck'`).Scan(&zckID); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(map[string]any{"plan_kind": "routine", "plan_date": "2026-10-14", "assignees": []any{"gf_zck"}, "series_id": "gf-root",
		"workbench_goal": map[string]any{"project_id": "jclaw", "cycle_id": "c1", "title": "目标"}})
	exec(`INSERT INTO tasks (legacy_id, title, status, assignee_user_id, metadata) SELECT 'gf-goal', '整理手册', 'open', u.id, $1::jsonb FROM users u WHERE u.username = 'gf_zck'`, string(meta))
	exec(`INSERT INTO workbench_daily_export_revisions (export_id, task_id, employee_id, username, work_date, revision, content_hash, payload)
		VALUES ('gf-goal.2026-10-14', 'gf-goal', $1, 'gf_zck', '2026-10-14', 1, 'h', '{}'::jsonb)`, zckID)

	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("synthetic-test-only-credential-1234567890"), 0o600); err != nil {
		t.Fatal(err)
	}

	freshMeta, _ := json.Marshal(map[string]any{"plan_kind": "routine", "plan_date": "2026-10-14", "assignees": []any{"gf_zck"},
		"workbench_goal": map[string]any{"project_id": "jclaw", "cycle_id": "c1", "title": "目标"}})
	exec(`INSERT INTO tasks (legacy_id, title, status, assignee_user_id, metadata) SELECT 'gf-fresh', '刚保存', 'open', u.id, $1::jsonb FROM users u WHERE u.username = 'gf_zck'`, string(freshMeta))

	contMeta, _ := json.Marshal(map[string]any{"plan_kind": "routine", "plan_date": "2026-10-15", "assignees": []any{"gf_zck"}, "series_id": "gf-goal",
		"continues_from": "gf-goal", "workbench_goal": map[string]any{"project_id": "jclaw", "cycle_id": "c1", "title": "目标"}})
	exec(`INSERT INTO tasks (legacy_id, title, status, assignee_user_id, metadata) SELECT 'gf-cont', '续做', 'open', u.id, $1::jsonb FROM users u WHERE u.username = 'gf_zck'`, string(contMeta))

	mode := "ok"
	var gotQuery url.Values
	var queries []url.Values
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		queries = append(queries, gotQuery)
		if mode == "404-selectors" {

			if gotQuery.Has("root_work_id") || gotQuery.Has("daily_item_id") {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			mode = "ok"
			defer func() { mode = "404-selectors" }()
		}
		switch mode {
		case "404":
			w.WriteHeader(http.StatusNotFound)
			return
		case "403":
			w.WriteHeader(http.StatusForbidden)
			return
		case "409":
			w.WriteHeader(http.StatusConflict)
			return
		case "500":
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		prs := []any{}
		if mode == "ok" {
			prs = append(prs, map[string]any{"repository": "api-server", "number": 1809, "url": "https://github.com/example-org/github.com/Jclaw-AI/jclaw/server/pull/1809",
				"title": "自建工作的 PR", "merged_at": "2026-10-14T10:00:00+09:00"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "employee_id": zckID, "project_id": "jclaw", "cycle_id": "c1",
			"snapshot_id": "gsnap-1", "fetched_at": "2026-10-14T11:00:00+09:00", "facts_as_of": "2026-10-14T10:45:00+09:00",
			"repository_sources": []any{}, "prs": prs, "commits": []any{}, "deployments": []any{}, "unresolved_refs": []any{},
			"activity_candidates": []any{}, "next_cursor": nil})
	}))
	defer server.Close()
	svc := &Service{config: Config{WorkbenchDepartment: "gf_AI部", WorkbenchTokenFile: tokenFile}, db: db, tasks: NewSQLTaskStore(db), workbenchHTTPClient: server.Client()}
	getItem := func(id string) map[string]any {
		t.Helper()
		queries = nil
		req := httptest.NewRequest(http.MethodGet, "/api/plan/workbench-candidates?item_id="+id, nil)
		req.Header.Set("X-JClaw-Username", "gf_zck")
		req.Header.Set("X-JClaw-Roles", "member")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		out := map[string]any{}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		return out
	}
	get := func() map[string]any { return getItem("gf-goal") }

	if body := get(); body["available"] != false || body["message"] != "该计划未关联工作台任务，没有可列的采集记录" || body["reason"] != "not_configured" {
		t.Fatalf("未配置时应沿用原文案: %v", body)
	}

	svc.config.WorkbenchGoalFactsURL = server.URL + "/api/integrations/jclaw/goal-facts"
	body := get()
	cands, _ := body["candidates"].([]any)
	if body["available"] != true || len(cands) != 1 || mapFromAny(cands[0])["number"] != float64(1809) || body["version"] != "gsnap-1" {
		t.Fatalf("目标计划应列出候选: %v", body)
	}
	for _, key := range []string{"activity_candidates", "activity_supported", "fetched_at", "facts_as_of"} {
		if _, has := body[key]; !has {
			t.Errorf("响应应与任务计划同一结构,缺 %s: %v", key, body)
		}
	}
	if gotQuery.Get("employee_id") != zckID || gotQuery.Get("project_id") != "jclaw" || gotQuery.Get("cycle_id") != "c1" ||
		gotQuery.Get("root_work_id") != "gf-root" || gotQuery.Get("daily_item_id") != "gf-goal.2026-10-14" || gotQuery.Has("task_id") {
		t.Errorf("goal-facts 参数不对(不得伪造 task_id): %v", gotQuery)
	}

	mode = "empty"
	if body := get(); body["available"] != true || len(body["candidates"].([]any)) != 0 {
		t.Errorf("空目录应 available:true + 空数组: %v", body)
	}

	for m, want := range map[string][2]string{
		"404": {workbenchGoalFactsGoalNotFound, "not_found"},
		"403": {workbenchGoalFactsForbidden, "forbidden"},
		"409": {workbenchFactsUnbound, "binding_unconfirmed"},
	} {
		mode = m
		body := get()
		if body["available"] != false || body["message"] != want[0] || body["reason"] != want[1] || body["candidates"] != nil {
			t.Errorf("上游 %s 应 %q / reason=%s: %v", m, want[0], want[1], body)
		}
		if m != "404" && len(queries) != 1 {
			t.Errorf("上游 %s 不应回退重查(不绕过权限),请求了 %d 次", m, len(queries))
		}
	}
	mode = "500"
	if body := get(); body["reason"] != "unavailable" || body["retryable"] != true {
		t.Errorf("读取失败应 reason=unavailable + retryable: %v", body)
	}

	mode = "ok"
	if body := getItem("gf-fresh"); body["available"] != true {
		t.Errorf("刚保存的计划应立刻可取候选: %v", body)
	}
	if len(queries) != 1 || queries[0].Has("root_work_id") || queries[0].Has("daily_item_id") || queries[0].Get("employee_id") != zckID {
		t.Errorf("没导出过的计划不应带 root / day: %v", queries)
	}

	getItem("gf-cont")
	if len(queries) != 1 || queries[0].Get("root_work_id") != "gf-goal" || queries[0].Has("daily_item_id") {
		t.Errorf("续做段应带同根 root、不带 day: %v", queries)
	}

	mode = "404-selectors"
	body = get()
	if body["available"] != true || len(queries) != 2 || queries[1].Has("root_work_id") || queries[1].Has("daily_item_id") ||
		queries[1].Get("project_id") != "jclaw" || queries[1].Get("cycle_id") != "c1" || queries[1].Get("employee_id") != zckID {
		t.Errorf("选择器 404 应退回无选择器重查: %v / %v", body, queries)
	}
}
