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

func TestPlanLinkWorkbenchBypassesHistoryLockPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed link-workbench test")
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
			`DELETE FROM workbench_daily_export_revisions WHERE task_id LIKE 'plw-%'`,
			`DELETE FROM task_comments WHERE task_id LIKE 'plw-%'`,
			`DELETE FROM tasks WHERE legacy_id LIKE 'plw-%'`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'plw_%')`,
			`DELETE FROM users WHERE username LIKE 'plw_%'`,
			`DELETE FROM departments WHERE key LIKE 'plw_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	prevNow := workbenchLinkNow
	workbenchLinkNow = func() time.Time { return time.Date(2026, 10, 19, 12, 0, 0, 0, workbenchDailyTokyo) }
	t.Cleanup(func() { workbenchLinkNow = prevNow })

	exec(`INSERT INTO departments (key, name) VALUES ('plw_ai', 'plw_AI部')`)
	exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ('plw_zck', 'PLW', 'active', 'employee')`)
	exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible, timezone)
		SELECT u.id, d.id, d.name, true, true, 'Asia/Tokyo' FROM users u, departments d WHERE u.username = 'plw_zck' AND d.key = 'plw_ai'`)
	meta, _ := json.Marshal(map[string]any{"plan_kind": "routine", "plan_date": "2026-10-07", "plan_status": "approved", "source": "assigned", "assignees": []any{"plw_zck"}})
	exec(`INSERT INTO tasks (legacy_id, title, status, assignee_user_id, metadata) SELECT 'plw-done', '上周已完成', 'done', u.id, $1::jsonb FROM users u WHERE u.username = 'plw_zck'`, string(meta))
	exec(`INSERT INTO workbench_daily_export_revisions (export_id, task_id, employee_id, username, work_date, revision, content_hash, payload)
		SELECT 'plw-done.2026-10-07', 'plw-done', u.id::text, u.username, '2026-10-07', 1, 'h', '{}'::jsonb FROM users u WHERE u.username = 'plw_zck'`)

	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("synthetic-test-only-credential-1234567890"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/integrations/jclaw/goals":
			_ = json.NewEncoder(w).Encode(workbenchGoalFeed{SchemaVersion: 1, Version: 1, FetchedAt: "2026-10-19T12:00:00+09:00", Goals: []WorkbenchGoal{{ProjectID: "jclaw", ProjectName: "JClaw", CycleID: "c1", Title: "本期"}}})
		case "/api/integrations/jclaw/work-items":
			_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "version": 3, "fetched_at": "2026-10-19T12:00:00+09:00", "tasks": []any{
				map[string]any{"id": "ws-1", "revision": 1, "project_id": "jclaw", "cycle_id": "c1", "title": "接口", "kind": "non_code", "issue": nil,
					"assignee": map[string]any{"person_id": "p1", "jclaw_username": "plw_zck"}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	svc := &Service{config: Config{WorkbenchDepartment: "plw_AI部", WorkbenchGoalsURL: server.URL + "/api/integrations/jclaw/goals", WorkbenchTokenFile: tokenFile},
		db: db, tasks: NewSQLTaskStore(db), workbenchHTTPClient: server.Client()}
	transport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = transport }()

	call := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-JClaw-Username", "plw_zck")
		req.Header.Set("X-JClaw-Roles", "member")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		out := map[string]any{}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		return res.Code, out
	}

	if code, body := call(http.MethodPatch, "/api/plan/items/plw-done", `{"workbench_task":{"id":"ws-1"}}`); code != http.StatusConflict || body["code"] != "workbench_history_locked" {
		t.Fatalf("员工 PATCH 应仍被历史锁拒: %d %v", code, body)
	}

	code, body := call(http.MethodPost, "/api/plan/link-workbench", `{"id":"plw-done","reason":"10月补录回填","workbench_task":{"id":"ws-1"}}`)
	if code != http.StatusOK || body["ok"] != true {
		t.Fatalf("回填应越过历史锁: %d %v", code, body)
	}
	rec, _, err := svc.tasks.Get(ctx, "plw-done")
	if err != nil {
		t.Fatal(err)
	}
	if mapFromAny(rec.Metadata["workbench_task"])["id"] != "ws-1" || rec.Status != "done" || rec.Metadata["plan_status"] != "approved" {
		t.Errorf("关联应写上、status 仍 done、plan_status 不变: %s %v", rec.Status, rec.Metadata)
	}
}
