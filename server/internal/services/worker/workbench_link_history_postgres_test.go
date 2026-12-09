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

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestWorkbenchHistoryRelinkPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed workbench relink test")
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
			`DELETE FROM workbench_daily_export_revisions WHERE task_id LIKE 'wlh-%'`,
			`DELETE FROM tasks WHERE legacy_id LIKE 'wlh-%'`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'wlh_%')`,
			`DELETE FROM users WHERE username LIKE 'wlh_%'`,
			`DELETE FROM departments WHERE key LIKE 'wlh_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	prevNow := workbenchLinkNow
	workbenchLinkNow = func() time.Time { return time.Date(2026, 10, 9, 12, 0, 0, 0, workbenchDailyTokyo) }
	t.Cleanup(func() { workbenchLinkNow = prevNow })

	exec(`INSERT INTO departments (key, name) VALUES ('wlh_ai', 'wlh_AI部')`)
	for _, name := range []string{"wlh_zck", "wlh_peer"} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, upper($1), 'active', 'employee')`, name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible, timezone)
			SELECT u.id, d.id, d.name, true, true, 'Asia/Tokyo' FROM users u, departments d WHERE u.username = $1 AND d.key = 'wlh_ai'`, name)
	}
	add := func(id, status, planDate string, extra map[string]any, exported bool) {
		t.Helper()
		meta := map[string]any{"plan_kind": "routine", "plan_date": planDate, "plan_status": "approved", "source": "self", "assignees": []any{"wlh_zck"}}
		for k, v := range extra {
			meta[k] = v
		}
		raw, _ := json.Marshal(meta)
		exec(`INSERT INTO tasks (legacy_id, title, status, assignee_user_id, metadata) SELECT $1, $1, $2, u.id, $3::jsonb FROM users u WHERE u.username = 'wlh_zck'`, id, status, string(raw))
		if exported {
			exec(`INSERT INTO workbench_daily_export_revisions (export_id, task_id, employee_id, username, work_date, revision, content_hash, payload)
				SELECT $1 || '.' || $2, $1, u.id::text, u.username, $2::date, 1, 'h', '{}'::jsonb FROM users u WHERE u.username = 'wlh_zck'`, id, planDate)
		}
	}
	add("wlh-this-week-doing", "open", "2026-10-08", map[string]any{"started_at": "2026-10-08T10:00:00+09:00"}, true)
	add("wlh-last-week", "open", "2026-10-02", nil, true)
	add("wlh-this-week-done", "done", "2026-10-07", nil, true)
	add("wlh-this-week-cancelled", "cancelled", "2026-10-07", nil, true)
	add("wlh-never-exported", "open", "2026-09-28", nil, false)

	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("synthetic-test-only-credential-1234567890"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/integrations/jclaw/goals":
			_ = json.NewEncoder(w).Encode(workbenchGoalFeed{SchemaVersion: 1, Version: 1, FetchedAt: "2026-10-09T12:00:00+09:00", Goals: []WorkbenchGoal{{ProjectID: "jclaw", ProjectName: "JClaw", CycleID: "c1", Title: "本期"}}})
		case "/api/integrations/jclaw/work-items":
			_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "version": 3, "fetched_at": "2026-10-09T12:00:00+09:00", "tasks": []any{
				map[string]any{"id": "ws-1", "revision": 1, "project_id": "jclaw", "cycle_id": "c1", "title": "接口", "kind": "non_code", "issue": nil,
					"assignee": map[string]any{"person_id": "p1", "jclaw_username": "wlh_zck"}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	svc := &Service{config: Config{WorkbenchDepartment: "wlh_AI部", WorkbenchGoalsURL: server.URL + "/api/integrations/jclaw/goals", WorkbenchTokenFile: tokenFile},
		db: db, tasks: NewSQLTaskStore(db), workbenchHTTPClient: server.Client()}
	transport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = transport }()

	patch := func(user, id, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPatch, "/api/plan/items/"+id, strings.NewReader(body))
		req.Header.Set("X-JClaw-Username", user)
		req.Header.Set("X-JClaw-Roles", "member")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		out := map[string]any{}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		return res.Code, out
	}
	linkBody := `{"workbench_task":{"id":"ws-1"}}`
	stored := func(id string) map[string]any {
		rec, _, err := svc.tasks.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return rec.Metadata
	}

	if code, body := patch("wlh_zck", "wlh-this-week-doing", linkBody); code != 200 || body["error"] != nil {
		t.Fatalf("本周进行中应允许补关联: %d %v", code, body)
	}
	if mapFromAny(stored("wlh-this-week-doing")["workbench_task"])["id"] != "ws-1" {
		t.Fatalf("补关联应落库")
	}

	for _, id := range []string{"wlh-last-week", "wlh-this-week-done", "wlh-this-week-cancelled"} {
		code, body := patch("wlh_zck", id, linkBody)
		if code != http.StatusConflict || body["code"] != "workbench_history_locked" || !strings.Contains(stringFromAny(body["error"]), "不能事后补选") {
			t.Errorf("%s 应 409 明确拒绝(不是 200 静默丢字段): %d %v", id, code, body)
		}
		if stored(id)["workbench_task"] != nil {
			t.Errorf("%s 被拒后不该写入关联", id)
		}
	}

	if code, body := patch("wlh_zck", "wlh-last-week", `{"title":"改个标题"}`); code != 200 || body["error"] != nil {
		t.Errorf("历史条目改非关联字段应照常: %d %v", code, body)
	}

	if code, body := patch("wlh_zck", "wlh-never-exported", linkBody); code != 200 || body["error"] != nil {
		t.Errorf("没导出过的应允许关联: %d %v", code, body)
	}

	add("wlh-peer-target", "open", "2026-10-08", nil, true)
	if code, _ := patch("wlh_peer", "wlh-peer-target", linkBody); code != http.StatusForbidden {
		t.Errorf("非本人非主管应 403: %d", code)
	}
}
