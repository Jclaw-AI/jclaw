package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

type countingQueryStore struct {
	*SQLTaskStore
	queries atomic.Int64
}

func (c *countingQueryStore) Query(ctx context.Context, q TaskQuery) (TaskQueryResult, error) {
	c.queries.Add(1)
	return c.SQLTaskStore.Query(ctx, q)
}

func TestPlanWeekVersionCacheAndOldItemsPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed plan week cache test")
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
			`DELETE FROM tasks WHERE legacy_id LIKE 'pwc_%'`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'pwc_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'pwc_%')`,
			`DELETE FROM users WHERE username LIKE 'pwc_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ('pwc_alice', 'pwc_alice', 'active', 'employee')`)
	exec(`INSERT INTO employee_profiles (user_id, department, active, directory_visible) SELECT id, 'pwc_dept', true, true FROM users WHERE username = 'pwc_alice'`)
	exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = 'pwc_alice' AND r.key = 'member'`)

	const week = "2026-W43"

	exec(`INSERT INTO tasks (legacy_id, title, status, assignee_user_id, metadata, created_at, updated_at)
		SELECT 'pwc_old_plan', 'old plan', 'open', id, '{"plan_kind":"goal","plan_status":"approved","plan_date":"2026-10-20","week_of":"2026-W43","estimate_hours":2}'::jsonb,
		       now() - interval '400 days', now() - interval '400 days'
		FROM users WHERE username = 'pwc_alice'`)
	exec(`INSERT INTO tasks (legacy_id, title, status, metadata, created_at, updated_at)
		SELECT 'pwc_filler_' || g, 'filler', 'open', '{}'::jsonb, now() - interval '1 day' + g * interval '1 second', now()
		FROM generate_series(1, 3100) g`)
	exec(`INSERT INTO tasks (legacy_id, title, status, assignee_user_id, metadata, created_at, updated_at)
		SELECT 'pwc_new_plan', 'new plan', 'open', id, '{"plan_kind":"goal","plan_status":"approved","plan_date":"2026-10-21","week_of":"2026-W43","estimate_hours":1}'::jsonb,
		       now(), now()
		FROM users WHERE username = 'pwc_alice'`)

	store := &countingQueryStore{SQLTaskStore: NewSQLTaskStore(db)}
	svc := &Service{config: Config{SessionSecret: "test-secret"}, db: db, tasks: newGenerationTaskStore(store)}
	get := func(etag string) (int, string, []string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/plan/week?week_of="+week, nil)
		addWorkerWebSession(t, r, "pwc_alice", "member")
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		ids := []string{}
		if res.Code == http.StatusOK {
			var body struct {
				Items []map[string]any `json:"items"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode: %v %s", err, res.Body.String())
			}
			for _, it := range body.Items {
				ids = append(ids, fmt.Sprint(it["id"]))
			}
		}
		return res.Code, res.Header().Get("ETag"), ids
	}

	code, etag, ids := get("")
	if code != http.StatusOK || etag == "" {
		t.Fatalf("first GET: %d etag=%q", code, etag)
	}
	if strings.Join(ids, ",") != "pwc_new_plan,pwc_old_plan" {
		t.Fatalf("both plan items expected (the old one is older than the newest 3000 tasks): %v", ids)
	}

	legacy, err := store.List(ctx, TaskFilter{Limit: 3000})
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range legacy {
		if rec.ID == "pwc_old_plan" {
			t.Fatal("fixture should make List(Limit 3000) miss the old plan item")
		}
	}

	before := store.queries.Load()
	if code, again, _ := get(etag); code != http.StatusNotModified || again != etag {
		t.Fatalf("unchanged data must 304 from the version cache: %d %q", code, again)
	}
	if code, again, ids := get(""); code != http.StatusOK || again != etag || len(ids) != 2 {
		t.Fatalf("unchanged data without If-None-Match must serve the cached body: %d %q %v", code, again, ids)
	}
	if got := store.queries.Load(); got != before {
		t.Fatalf("version hit must skip the full computation: %d plan queries ran", got-before)
	}

	if _, _, err := svc.tasks.Update(ctx, "pwc_new_plan", map[string]any{"title": "renamed"}); err != nil {
		t.Fatal(err)
	}
	code, etag2, _ := get(etag)
	if code != http.StatusOK || etag2 == etag {
		t.Fatalf("after an in-process write the response must change: %d %q", code, etag2)
	}

	exec(`UPDATE tasks SET metadata = metadata || '{"estimate_hours":5}'::jsonb, updated_at = now() WHERE legacy_id = 'pwc_old_plan'`)
	code, etag3, _ := get(etag2)
	if code != http.StatusOK || etag3 == etag2 {
		t.Fatalf("after an external write the response must change: %d %q", code, etag3)
	}

	exec(`DELETE FROM tasks WHERE legacy_id = 'pwc_new_plan'`)
	if code, _, ids := get(etag3); code != http.StatusOK || strings.Join(ids, ",") != "pwc_old_plan" {
		t.Fatalf("after an external delete: %d %v", code, ids)
	}
}
