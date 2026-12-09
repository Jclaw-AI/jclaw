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

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestWorkbenchTaskAutoApproveDeletePostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed auto-approve delete test")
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
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	cleanup := func() {
		for _, stmt := range []string{
			`DELETE FROM workbench_daily_export_revisions WHERE task_id LIKE 'waa-%'`,
			`DELETE FROM tasks WHERE legacy_id LIKE 'waa-%'`,
			`DELETE FROM users WHERE username LIKE 'waa_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	prevNow := workbenchLinkNow
	workbenchLinkNow = func() time.Time { return time.Date(2026, 10, 14, 12, 0, 0, 0, workbenchDailyTokyo) }
	t.Cleanup(func() { workbenchLinkNow = prevNow })

	exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ('waa_zck', 'WAA', 'active', 'employee')`)
	add := func(id, planDate string, exported bool) {
		t.Helper()
		meta := map[string]any{"plan_kind": "routine", "plan_date": planDate, "plan_status": "approved", "source": "self",
			"assignees": []any{"waa_zck"}, "auto_approved": workbenchTaskAutoApproved, "workbench_task": map[string]any{"id": "ws-1"},
			"accepted_at": "2026-10-01T00:00:00Z", "started_at": "2026-10-01T00:00:00Z"}
		raw, _ := json.Marshal(meta)
		exec(`INSERT INTO tasks (legacy_id, title, status, assignee_user_id, metadata) SELECT $1, $1, 'open', u.id, $2::jsonb FROM users u WHERE u.username = 'waa_zck'`, id, string(raw))
		if exported {
			exec(`INSERT INTO workbench_daily_export_revisions (export_id, task_id, employee_id, username, work_date, revision, content_hash, payload)
				SELECT $1 || '.' || $2, $1, u.id::text, u.username, $2::date, 1, 'h', '{}'::jsonb FROM users u WHERE u.username = 'waa_zck'`, id, planDate)
		}
	}
	add("waa-last-week", "2026-10-07", true)
	add("waa-this-week", "2026-10-14", false)

	svc := &Service{db: db, tasks: NewSQLTaskStore(db)}
	del := func(id string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodDelete, "/api/plan/items/"+id, nil)
		req.Header.Set("X-JClaw-Username", "waa_zck")
		req.Header.Set("X-JClaw-Roles", "member")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		out := map[string]any{}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		return res.Code, out
	}
	status := func(id string) string {
		t.Helper()
		rec, _, err := svc.tasks.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return rec.Status
	}
	if code, body := del("waa-last-week"); code != http.StatusConflict || body["code"] != "workbench_history_locked" {
		t.Errorf("已同步且不在本周的免审条目不能删: %d %v", code, body)
	}
	if s := status("waa-last-week"); s != "open" {
		t.Errorf("被拒后状态不应变: %s", s)
	}
	if code, body := del("waa-this-week"); code != http.StatusOK || body["ok"] != true {
		t.Errorf("本周没同步过的免审条目应能删: %d %v", code, body)
	}
	if s := status("waa-this-week"); s != "cancelled" {
		t.Errorf("删除后应 cancelled: %s", s)
	}
}
