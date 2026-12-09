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

func TestTaskActionAuthzPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed task action authz test")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.Config{Driver: "pgx", URL: url, MaxOpenConns: 4, MaxIdleConns: 2, PingTimeout: 5 * time.Second})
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
			`DELETE FROM task_effect_jobs WHERE task_id IN (SELECT legacy_id FROM tasks WHERE title LIKE 'tka_%')`,
			`DELETE FROM tasks WHERE title LIKE 'tka_%'`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'tka_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'tka_%')`,
			`DELETE FROM users WHERE username LIKE 'tka_%'`,
			`DELETE FROM departments WHERE name LIKE 'tka_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	exec(`INSERT INTO departments (key, name) VALUES ('tka_a', 'tka_a'), ('tka_b', 'tka_b')`)
	for _, u := range []struct{ name, dept, role string }{
		{"tka_mgr_a", "tka_a", "manager"}, {"tka_member_a", "tka_a", "member"}, {"tka_peer_a", "tka_a", "member"},
		{"tka_mgr_b", "tka_b", "manager"}, {"tka_creator", "tka_b", "member"}, {"tka_boss", "tka_a", "boss"},
	} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u.name, u.dept)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}
	exec(`UPDATE employee_profiles SET reports_to_user_id = (SELECT id FROM users WHERE username = 'tka_mgr_a')
		WHERE user_id = (SELECT id FROM users WHERE username = 'tka_member_a')`)

	svc := &Service{config: Config{SessionSecret: "test-secret"}, db: db, tasks: NewSQLTaskStore(db)}
	newTask := func() TaskRecord {
		t.Helper()
		rec, err := svc.tasks.Create(ctx, TaskRecord{
			Title: "tka_任务", Status: "open", Priority: "normal", Creator: "tka_creator", Assignee: "tka_member_a",
			Metadata: map[string]any{"assignees": []any{"tka_member_a"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	do := func(method, path, body, user string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		addWorkerWebSession(t, req, user, "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		return res.Code, res.Body.String()
	}
	status := func(id string) string {
		t.Helper()
		rec, ok, err := svc.tasks.Get(ctx, id)
		if err != nil || !ok {
			t.Fatalf("get %s: %v %v", id, ok, err)
		}
		return rec.Status
	}

	const note = `{"completion_note":"已经核对完成交付"}`
	for _, user := range []string{"tka_mgr_b", "tka_peer_a", "tka_creator"} {
		rec := newTask()
		if code, body := do(http.MethodPost, "/api/tasks/"+rec.ID+"/complete", note, user); code != http.StatusForbidden {
			t.Errorf("A:%s 完成别人的任务应 403, got %d %s", user, code, body)
		}
		if got := status(rec.ID); got != "open" {
			t.Errorf("A:%s 被拒后任务应仍 open, got %s", user, got)
		}
		if code, body := do(http.MethodPost, "/api/tasks/"+rec.ID+"/complete", note, "tka_mgr_a"); code != http.StatusOK || !strings.Contains(body, `"ok":true`) {
			t.Errorf("A 对照:本部门部长完成下属任务应放行, got %d %s", code, body)
		}
		if got := status(rec.ID); got != "done" {
			t.Errorf("A 对照:部长完成后应 done, got %s", got)
		}
	}

	for _, user := range []string{"tka_member_a", "tka_boss"} {
		rec := newTask()
		if code, body := do(http.MethodPost, "/api/tasks/"+rec.ID+"/complete", note, user); code != http.StatusOK || !strings.Contains(body, `"ok":true`) {
			t.Errorf("A:%s 完成应放行, got %d %s", user, code, body)
		}
	}

	for _, tc := range []struct{ method, action, body string }{
		{http.MethodPatch, "/patch", `{"title":"tka_改过"}`},
		{http.MethodPost, "/done", `{}`},
		{http.MethodDelete, "", `{}`},
	} {
		rec := newTask()
		path := "/api/tasks/" + rec.ID + tc.action
		if code, body := do(tc.method, path, tc.body, "tka_mgr_b"); code != http.StatusForbidden || !strings.Contains(body, `"error"`) {
			t.Errorf("B:%s 别部门部长应 403, got %d %s", tc.action, code, body)
		}
		if got := status(rec.ID); got != "open" {
			t.Errorf("B:%s 被拒后应仍 open, got %s", tc.action, got)
		}
		if _, body := do(tc.method, path, tc.body, "tka_mgr_a"); strings.Contains(body, `"error"`) {
			t.Errorf("B 对照:%s 本部门部长应放行, got %s", tc.action, body)
		}
	}

	rec := newTask()
	for _, tc := range []struct {
		user           string
		edit, complete bool
	}{
		{"tka_mgr_b", false, false}, {"tka_peer_a", false, false}, {"tka_creator", true, false},
		{"tka_member_a", true, true}, {"tka_mgr_a", true, true}, {"tka_boss", true, true},
	} {
		for _, path := range []string{"/api/tasks/" + rec.ID, "/api/tasks/page?scope=all&limit=200"} {
			code, body := do(http.MethodGet, path, "", tc.user)
			if code != http.StatusOK {
				t.Fatalf("C:%s GET %s got %d %s", tc.user, path, code, body)
			}
			var doc struct {
				Task  map[string]any   `json:"task"`
				Tasks []map[string]any `json:"tasks"`
			}
			if err := json.Unmarshal([]byte(body), &doc); err != nil {
				t.Fatalf("C: bad json %s", body)
			}
			task := doc.Task
			for _, item := range doc.Tasks {
				if stringFromAny(item["id"]) == rec.ID {
					task = item
				}
			}
			actions, _ := task["viewer_actions"].(map[string]any)
			if actions == nil {
				t.Errorf("C:%s GET %s 缺 viewer_actions: %s", tc.user, path, body)
				continue
			}
			if actions["edit"] != tc.edit || actions["complete"] != tc.complete {
				t.Errorf("C:%s GET %s viewer_actions edit=%v complete=%v, want %v/%v", tc.user, path, actions["edit"], actions["complete"], tc.edit, tc.complete)
			}
		}
	}
}
