package worker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

type fastPathCountingPageStore struct {
	*SQLTaskStore
	pages atomic.Int64
}

func (c *fastPathCountingPageStore) ListPage(ctx context.Context, filter taskPageFilter) (taskPageResult, error) {
	c.pages.Add(1)
	return c.SQLTaskStore.ListPage(ctx, filter)
}

func TestTaskPageFastPathPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the tasks/page 304 fast-path integration test")
	}
	t.Setenv("JCLAW_WORKER_LIST_ETAG", "1")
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
			`DELETE FROM tasks WHERE title LIKE 'tfp_%'`,
			`DELETE FROM chat_user_restrictions WHERE username LIKE 'tfp_%'`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'tfp_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'tfp_%')`,
			`DELETE FROM users WHERE username LIKE 'tfp_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	defer cleanup()
	for _, name := range []string{"tfp_alice", "tfp_bob"} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, name)
		exec(`INSERT INTO employee_profiles (user_id, active, directory_visible) SELECT id, true, true FROM users WHERE username = $1`, name)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = 'member'`, name)
	}
	sqlStore := NewSQLTaskStore(db)
	create := func(title, creator, assignee string) TaskRecord {
		t.Helper()
		rec, err := sqlStore.Create(ctx, TaskRecord{Title: title, Status: "open", Priority: "normal", Creator: creator, Assignee: assignee,
			Metadata: map[string]any{"created_by": creator, "assignees": []any{assignee}}})
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	task := create("tfp_任务一", "tfp_alice", "tfp_alice")
	create("tfp_任务二", "tfp_bob", "tfp_alice")

	store := &fastPathCountingPageStore{SQLTaskStore: sqlStore}
	cache := etagjson.NewVersionCache(taskPageFastMaxAge, taskPageFastMinStable, 64)
	now := time.Now()
	cache.SetClock(func() time.Time { return now })
	svc := &Service{config: Config{SessionSecret: "test-secret"}, db: db, tasks: store, pageFastOverride: cache}

	do := func(t *testing.T, user, roles, query, inm string) *httptest.ResponseRecorder {
		t.Helper()
		svc.boundary = nil
		r := httptest.NewRequest(http.MethodGet, "/api/tasks/page?"+query, nil)
		addWorkerWebSession(t, r, user, roles)
		if inm != "" {
			r.Header.Set("If-None-Match", inm)
		}
		res := httptest.NewRecorder()
		svc.handleTasksPage(res, r)
		return res
	}
	arm := func(t *testing.T, user, roles, query string) string {
		t.Helper()
		first := do(t, user, roles, query, "")
		if first.Code != http.StatusOK || first.Header().Get("ETag") == "" {
			t.Fatalf("arm: status=%d body=%s", first.Code, first.Body.String())
		}
		etag := first.Header().Get("ETag")
		now = now.Add(taskPageFastMinStable + time.Second)
		if res := do(t, user, roles, query, etag); res.Code != http.StatusNotModified {
			t.Fatalf("arm second: status=%d", res.Code)
		}
		before := store.pages.Load()
		if res := do(t, user, roles, query, etag); res.Code != http.StatusNotModified || store.pages.Load() != before {
			t.Fatalf("armed request must be a fast-path 304 without ListPage: status=%d", res.Code)
		}
		return etag
	}
	expectRecompute := func(t *testing.T, user, roles, query, etag string, bodyChanges bool) {
		t.Helper()
		before := store.pages.Load()
		res := do(t, user, roles, query, etag)
		if store.pages.Load() == before {
			t.Fatalf("input changed but fast path still answered (status=%d)", res.Code)
		}
		if bodyChanges && (res.Code != http.StatusOK || res.Header().Get("ETag") == etag) {
			t.Fatalf("changed body must be 200 with a new ETag: status=%d", res.Code)
		}
	}

	const query = "limit=50&scope=received"
	etag := arm(t, "tfp_alice", "member", query)
	expectRecompute(t, "tfp_bob", "member", query, etag, false)
	expectRecompute(t, "tfp_alice", "system_admin", query, etag, false)
	expectRecompute(t, "tfp_alice", "member", "limit=49&scope=received", etag, false)

	exec(`UPDATE users SET updated_at = now() WHERE username = 'tfp_bob'`)
	before := store.pages.Load()
	if res := do(t, "tfp_alice", "member", query, etag); res.Code != http.StatusNotModified || store.pages.Load() != before {
		t.Fatalf("updated_at-only touch should keep the fast path: status=%d", res.Code)
	}

	steps := []struct {
		name        string
		mutate      func()
		bodyChanges bool
	}{
		{"title changed without updated_at", func() { exec(`UPDATE tasks SET title = title || '!' WHERE legacy_id = $1 OR id::text = $1`, task.ID) }, true},
		{"metadata changed without updated_at", func() {
			exec(`UPDATE tasks SET metadata = metadata || '{"progress_state":"blocked"}'::jsonb WHERE legacy_id = $1 OR id::text = $1`, task.ID)
		}, true},
		{"new task", func() { create("tfp_任务三", "tfp_bob", "tfp_alice") }, true},
		{"task deleted", func() { exec(`DELETE FROM tasks WHERE title = 'tfp_任务三'`) }, true},
		{"assignee renamed", func() { exec(`UPDATE users SET display_name = display_name || '!' WHERE username = 'tfp_bob'`) }, false},
		{"task-only mode", func() {
			exec(`INSERT INTO chat_user_restrictions (username, task_only) VALUES ('tfp_alice', true) ON CONFLICT (username) DO UPDATE SET task_only = NOT chat_user_restrictions.task_only`)
		}, false},
		{"role changed", func() {
			exec(`UPDATE user_roles SET role_id = (SELECT id FROM roles WHERE key = 'boss') WHERE user_id = (SELECT id FROM users WHERE username = 'tfp_alice')`)
		}, false},
		{"profile changed", func() {
			exec(`UPDATE employee_profiles SET directory_visible = NOT directory_visible WHERE user_id = (SELECT id FROM users WHERE username = 'tfp_bob')`)
		}, false},
	}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			step.mutate()
			expectRecompute(t, "tfp_alice", "member", query, etag, step.bodyChanges)
			etag = arm(t, "tfp_alice", "member", query)
		})
	}

	jst := workerLocation()
	before23 := time.Date(2026, 10, 26, 23, 59, 30, 0, jst)
	v1, until := svc.taskPageVersion(ctx, before23)
	if want := time.Date(2026, 10, 27, 0, 0, 0, 0, jst); !until.Equal(want) {
		t.Fatalf("validUntil=%v want %v", until, want)
	}
	if v2, _ := svc.taskPageVersion(ctx, before23.Add(time.Minute)); v1 == "" || v1 == v2 {
		t.Fatalf("version must change across JST midnight: %q vs %q", v1, v2)
	}
}
