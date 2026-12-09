package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestWorkbenchDailyIDPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed workbench daily id test")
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
			`DELETE FROM workbench_daily_export_revisions WHERE task_id LIKE 'wdid-%'`,
			`DELETE FROM tasks WHERE legacy_id LIKE 'wdid-%'`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'wdid_%')`,
			`DELETE FROM users WHERE username LIKE 'wdid_%'`,
			`DELETE FROM departments WHERE key LIKE 'wdid_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	exec(`INSERT INTO departments (key, name) VALUES ('wdid_ai', 'wdid_AI部')`)
	for _, name := range []string{"wdid_kimura", "wdid_peer"} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, upper($1), 'active', 'employee')`, name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible, timezone)
			SELECT u.id, d.id, d.name, true, true, 'Asia/Tokyo' FROM users u, departments d WHERE u.username = $1 AND d.key = 'wdid_ai'`, name)
	}
	add := func(id, planDate string, linked bool) {
		t.Helper()
		meta := map[string]any{"plan_kind": "routine", "plan_date": planDate, "plan_status": "draft", "source": "self", "assignees": []any{"wdid_kimura"}}
		if linked {
			meta["workbench_task"] = map[string]any{"id": "22bbc228-5124-4841-a360-087209e777ac", "title": "联调任务"}
		}
		raw, _ := json.Marshal(meta)
		exec(`INSERT INTO tasks (legacy_id, title, status, assignee_user_id, metadata) SELECT $1, $1, 'open', u.id, $2::jsonb FROM users u WHERE u.username = 'wdid_kimura'`, id, string(raw))
	}
	exported := func(exportID, taskID, workDate string) {
		t.Helper()
		exec(`INSERT INTO workbench_daily_export_revisions (export_id, task_id, employee_id, username, work_date, revision, content_hash, payload)
			SELECT $1, $2, u.id::text, u.username, $3::date, 1, 'h', '{}'::jsonb FROM users u WHERE u.username = 'wdid_kimura'`, exportID, taskID, workDate)
	}

	add("wdid-synced", "2026-10-14", true)
	exported("wdid-synced.2026-10-14", "wdid-synced", "2026-10-14")

	add("wdid-collided", "2026-10-15", true)
	exported("wdid-collided.2026-10-15.abcdef12", "wdid-collided", "2026-10-15")

	add("wdid-moved", "2026-10-16", true)
	exported("wdid-moved.2026-10-13", "wdid-moved", "2026-10-13")

	add("wdid-new", "2026-10-17", true)

	add("wdid-plain", "2026-10-14", false)

	svc := &Service{config: Config{WorkbenchDepartment: "wdid_AI部"}, db: db, tasks: NewSQLTaskStore(db)}
	get := func(user, id string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/plan/workbench-daily-id?item_id="+id, nil)
		req.Header.Set("X-JClaw-Username", user)
		req.Header.Set("X-JClaw-Roles", "member")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		out := map[string]any{}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		return res.Code, out
	}

	if code, body := get("wdid_kimura", "wdid-synced"); code != 200 || body["available"] != true || body["daily_item_id"] != "wdid-synced.2026-10-14" ||
		body["work_date"] != "2026-10-14" || body["workspace_task_id"] != "22bbc228-5124-4841-a360-087209e777ac" {
		t.Fatalf("已同步应逐字返回导出 ID(不是计划 ID): %d %v", code, body)
	}
	if _, body := get("wdid_kimura", "wdid-collided"); body["daily_item_id"] != "wdid-collided.2026-10-15.abcdef12" {
		t.Fatalf("碰撞后缀应以导出表为准: %v", body)
	}
	for _, id := range []string{"wdid-moved", "wdid-new"} {
		if code, body := get("wdid_kimura", id); code != 200 || body["available"] != false || body["reason"] != "not_synced" || body["daily_item_id"] != nil {
			t.Errorf("%s 改期未重新同步 / 从没同步 → not_synced,不给 ID: %d %v", id, code, body)
		}
	}
	if _, body := get("wdid_kimura", "wdid-moved"); body["work_date"] != "2026-10-16" {
		t.Errorf("not_synced 时仍告诉前端按哪天算: %v", body)
	}
	if _, body := get("wdid_kimura", "wdid-plain"); body["available"] != false || body["reason"] != "not_linked" {
		t.Errorf("没关联任务 → not_linked: %v", body)
	}
	if code, _ := get("wdid_peer", "wdid-synced"); code != http.StatusForbidden {
		t.Errorf("非本人非主管应 403: %d", code)
	}
	if code, _ := get("wdid_kimura", "wdid-nope"); code != http.StatusNotFound {
		t.Errorf("不存在的计划应 404: %d", code)
	}
}
