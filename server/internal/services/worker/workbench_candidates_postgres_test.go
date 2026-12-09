package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestWorkbenchCandidatesPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed workbench candidates test")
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
			`DELETE FROM tasks WHERE legacy_id LIKE 'wcand-%'`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'wcand_%')`,
			`DELETE FROM users WHERE username LIKE 'wcand_%'`,
			`DELETE FROM departments WHERE key LIKE 'wcand_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	exec(`INSERT INTO departments (key, name) VALUES ('wcand_ai', 'wcand_AI部'), ('wcand_misc', 'wcand_其它部')`)
	for _, u := range [][2]string{{"wcand_zck", "wcand_ai"}, {"wcand_peer", "wcand_ai"}, {"wcand_misc", "wcand_misc"}} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, upper($1), 'active', 'employee')`, u[0])
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible, timezone)
			SELECT u.id, d.id, d.name, true, true, 'Asia/Tokyo' FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u[0], u[1])
	}
	var zckID string
	if err := db.QueryRowContext(ctx, `SELECT id::text FROM users WHERE username = 'wcand_zck'`).Scan(&zckID); err != nil {
		t.Fatal(err)
	}
	addPlan := func(id, owner string, meta map[string]any) {
		meta["plan_kind"], meta["plan_date"], meta["assignees"] = "routine", "2026-10-09", []any{owner}
		raw, _ := json.Marshal(meta)
		exec(`INSERT INTO tasks (legacy_id, title, status, assignee_user_id, metadata) SELECT $1, $1, 'open', u.id, $3::jsonb FROM users u WHERE u.username = $2`, id, owner, string(raw))
	}
	addPlan("wcand-linked", "wcand_zck", map[string]any{"workbench_task": map[string]any{"id": "ws-1"}})
	addPlan("wcand-unlinked", "wcand_zck", map[string]any{})
	addPlan("wcand-misc", "wcand_misc", map[string]any{"workbench_task": map[string]any{"id": "ws-9"}})

	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("synthetic-test-only-credential-1234567890"), 0o600); err != nil {
		t.Fatal(err)
	}

	mode := "ok"
	var queries []string
	sha := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	page := func(snapshot string, next any, prs, commits, deployments []any, sources []any) map[string]any {
		return map[string]any{"schema_version": 1, "task_id": "ws-1", "employee_id": zckID, "project_id": "jclaw", "cycle_id": "c1",
			"snapshot_id": snapshot, "fetched_at": "2026-10-09T19:00:00+09:00", "facts_as_of": "2026-10-09T18:45:00+09:00",
			"repository_sources": sources, "prs": prs, "commits": commits, "deployments": deployments,
			"unresolved_refs": []any{map[string]any{"kind": "pr", "repository": "api-server", "number": 999, "reason": "not_collected"}},
			"next_cursor":     next}
	}
	fresh := []any{map[string]any{"repository": "api-server", "collected_at": "2026-10-09T18:45:00+09:00", "stale": false}}
	stale := []any{map[string]any{"repository": "api-server", "collected_at": "2026-10-08T18:45:00+09:00", "stale": true}}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		second := r.URL.Query().Get("cursor") == "c2"
		switch {
		case mode == "404":
			w.WriteHeader(http.StatusNotFound)
			return
		case mode == "409" && !second:
			w.WriteHeader(http.StatusConflict)
			return
		case mode == "cursor409" && second:
			w.WriteHeader(http.StatusConflict)
			return
		case mode == "503":
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		case mode == "legacy":
			_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "version": 5, "facts": []any{}})
			return
		}
		if !second {
			_ = json.NewEncoder(w).Encode(page("snap-1", "c2", []any{
				map[string]any{"repository": "api-server", "number": 123, "url": "https://github.com/example-org/github.com/Jclaw-AI/jclaw/server/pull/123",
					"title": "修复任务对应问题", "author": "zckzr-sudo", "state": "closed", "head_sha": strings.Repeat("a", 40), "merged_commit_sha": sha,
					"merged_at": "2026-10-09T18:30:00+09:00", "checks_status": "passed", "association": []any{map[string]any{"kind": "task_issue", "repository": "api-server", "number": 100}}},
				map[string]any{"repository": "api-server", "number": 124, "url": "https://github.com/example-org/github.com/Jclaw-AI/jclaw/server/pull/124",
					"title": "未合并", "merged_at": nil, "merged_commit_sha": nil},
				map[string]any{"repository": "https://api.github.com/repos/x/y", "number": 1, "url": "https://x", "title": "任意组织"},
			}, []any{}, []any{}, fresh))
			return
		}
		snapshot := "snap-1"
		if mode == "shift" {
			snapshot = "snap-2"
		}
		sources := fresh
		if mode == "stale" {
			sources = stale
		}
		_ = json.NewEncoder(w).Encode(page(snapshot, nil, []any{}, []any{
			map[string]any{"repository": "api-server", "sha": sha, "url": "https://github.com/example-org/github.com/Jclaw-AI/jclaw/server/commit/" + sha,
				"title": "Merge task fix", "committed_at": "2026-10-09T09:30:00Z"},
			map[string]any{"repository": "api-server", "sha": "0123456", "url": "https://x", "title": "短 SHA"},
		}, []any{
			map[string]any{"repository": "api-server", "id": 456, "url": "https://github.com/example-org/github.com/Jclaw-AI/jclaw/server/deployments",
				"sha": sha, "environment": "production", "state": "success", "created_at": "2026-10-09T18:40:00+09:00", "updated_at": "2026-10-09T18:42:00+09:00", "runtime_verified": false},
		}, sources))
	}))
	defer server.Close()
	svc := &Service{config: Config{WorkbenchDepartment: "wcand_AI部", WorkbenchTokenFile: tokenFile}, db: db, tasks: NewSQLTaskStore(db), workbenchHTTPClient: server.Client()}
	get := func(user, query string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/plan/workbench-candidates?"+query, nil)
		if user != "" {
			req.Header.Set("X-JClaw-Username", user)
			req.Header.Set("X-JClaw-Roles", "member")
		}
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		out := map[string]any{}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		return res.Code, out
	}

	code, body := get("wcand_zck", "item_id=wcand-linked")
	if code != 200 || body["enabled"] != true || body["available"] != false || body["message"] != "工作台未提供采集记录" {
		t.Fatalf("工作台未提供时应 available:false + 文案: %d %v", code, body)
	}
	if _, has := body["candidates"]; has {
		t.Errorf("不可用时不该带 candidates: %v", body)
	}

	svc.config.WorkbenchFactsURL = server.URL + "/api/integrations/jclaw/task-facts"
	queries = nil
	code, body = get("wcand_zck", "item_id=wcand-linked")
	cands, _ := body["candidates"].([]any)
	if code != 200 || body["available"] != true || len(cands) != 4 || body["version"] != "snap-1" || body["stale"] != nil {
		t.Fatalf("两页拼接应得 4 条合规候选(2 PR + 1 commit + 1 部署): %d %v", code, body)
	}
	if len(queries) != 2 || !strings.Contains(queries[0], "task_id=ws-1") || !strings.Contains(queries[0], "employee_id="+zckID) || strings.Contains(queries[0], "cursor=") || !strings.Contains(queries[1], "cursor=c2") {
		t.Errorf("应先不带游标、再带 next_cursor 翻页: %v", queries)
	}
	byKind := map[string]map[string]any{}
	for _, c := range cands {
		m := mapFromAny(c)
		key := stringFromAny(m["kind"]) + "-" + stringFromAny(m["sha"])
		if n, ok := m["number"].(float64); ok {
			key = stringFromAny(m["kind"]) + "-" + fmt.Sprint(int64(n))
		}
		byKind[key] = m
	}
	if pr := byKind["pr-123"]; pr == nil || pr["at"] != "2026-10-09T18:30:00+09:00" {
		t.Errorf("已合并 PR 的 at 取 merged_at: %v", byKind)
	}
	if pr := byKind["pr-124"]; pr == nil || pr["at"] != "" {
		t.Errorf("未合并 PR 的 at 为空,不编造: %v", byKind)
	}
	if cm := byKind["commit-"+sha]; cm == nil || cm["at"] != "2026-10-09T18:30:00+09:00" {
		t.Errorf("commit 的 at 取 committed_at 并转东京: %v", byKind)
	}
	if dp := byKind["deployment-456"]; dp == nil || dp["at"] != "2026-10-09T18:42:00+09:00" || dp["title"] != "production · success" {
		t.Errorf("部署用契约 id 填 number、at 取 updated_at: %v", byKind)
	}
	if strings.Contains(fmt.Sprint(body), "999") {
		t.Errorf("unresolved_refs 不该进候选: %v", body)
	}

	mode = "stale"
	if _, body := get("wcand_zck", "item_id=wcand-linked"); body["available"] != true || body["stale"] != true {
		t.Errorf("有仓过期应带 stale:true 且照给候选: %v", body)
	}

	for m, want := range map[string]string{
		"404":       "工作台没有这条任务的采集记录",
		"409":       "工作台人员绑定未确认",
		"cursor409": "工作台采集记录暂不可用，请稍后重试",
		"503":       "工作台采集记录暂不可用，请稍后重试",
		"shift":     "工作台采集记录暂不可用，请稍后重试",
		"legacy":    "工作台采集记录暂不可用，请稍后重试",
	} {
		mode = m
		if _, body := get("wcand_zck", "item_id=wcand-linked"); body["available"] != false || body["message"] != want || body["candidates"] != nil {
			t.Errorf("%s 应 available:false + %q 且不带候选: %v", m, want, body)
		}
	}
	mode = "ok"

	if _, body := get("wcand_zck", "item_id=wcand-unlinked"); body["available"] != false || body["candidates"] != nil {
		t.Errorf("未关联任务应 available:false: %v", body)
	}

	secured := &Service{config: svc.config, db: db, tasks: svc.tasks, workbenchHTTPClient: server.Client()}
	secured.config.SessionSecret = "test-secret"
	unauth := httptest.NewRecorder()
	secured.Routes().ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "/api/plan/workbench-candidates?item_id=wcand-linked", nil))
	if !strings.Contains(unauth.Body.String(), `"no session"`) || strings.Contains(unauth.Body.String(), "candidates") || strings.Contains(unauth.Body.String(), "available") {
		t.Errorf("未登录应被拒且不带数据: %d %s", unauth.Code, unauth.Body)
	}
	if _, body := get("wcand_misc", "item_id=wcand-misc"); body["enabled"] != false {
		t.Errorf("部门外应 enabled:false: %v", body)
	}
	if code, _ := get("wcand_peer", "target_user=wcand_zck&item_id=wcand-linked"); code != http.StatusForbidden {
		t.Errorf("同事看别人应 403: %d", code)
	}
	if code, _ := get("wcand_peer", "item_id=wcand-linked"); code != http.StatusNotFound {
		t.Errorf("拿别人的计划项当自己的应 404: %d", code)
	}
}
