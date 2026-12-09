package worker

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestLegacyTaskListVersionCachePostgres(t *testing.T) {
	raw := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if raw == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed /api/tasks cache test")
	}
	ctx := context.Background()
	db, err := sql.Open("pgx", raw)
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
			`DELETE FROM worker_notifications WHERE task_id LIKE 'tlc-%'`,
			`DELETE FROM tasks WHERE legacy_id LIKE 'tlc-%'`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'tlc_%')`,
			`DELETE FROM users WHERE username LIKE 'tlc_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	defer cleanup()
	for _, u := range []string{"tlc_alice", "tlc_bob"} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, u)
		exec(`INSERT INTO employee_profiles (user_id, active) SELECT id, true FROM users WHERE username=$1`, u)
	}
	base := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	for i := 0; i < 40; i++ {
		owner := []string{"tlc_alice", "tlc_bob"}[i%2]
		status := []string{"open", "in_progress", "done", "cancelled"}[i%4]
		meta := map[string]any{"assignees": []string{owner}}
		if i%5 == 0 {
			meta["supervisor_rating"] = 4
		}
		body, _ := json.Marshal(meta)
		exec(`INSERT INTO tasks (legacy_id, title, status, assignee_user_id, creator_user_id, metadata, created_at, updated_at)
			VALUES ($1, $2, $3, (SELECT id FROM users WHERE username=$4), (SELECT id FROM users WHERE username='tlc_bob'), $5::jsonb, $6, $6)`,
			fmt.Sprintf("tlc-%03d", i), fmt.Sprintf("task %d", i), status, owner, string(body), base.Add(time.Duration(i)*time.Minute))
	}
	notifications := NewSQLWorkerNotificationStore(db)
	addNotify := func(task, kind string) {
		t.Helper()
		if err := notifications.Append(ctx, map[string]any{"id": fmt.Sprintf("tlc-n-%d", time.Now().UnixNano()), "task_id": task, "kind": kind, "target": "tlc_alice", "at": time.Now().UTC().Format(time.RFC3339)}); err != nil {
			t.Fatal(err)
		}
	}
	for i, kind := range []string{"slot-start", "stale", "due-soon", "misc"} {
		addNotify(fmt.Sprintf("tlc-%03d", 39-i), kind)
		addNotify(fmt.Sprintf("tlc-%03d", i), kind)
	}

	newSvc := func() *Service {
		return &Service{config: Config{SessionSecret: "test-secret", HarnessDir: t.TempDir()}, db: db,
			tasks: newGenerationTaskStore(NewSQLTaskStore(db)), notifications: notifications}
	}

	oldSvc := func() *Service {
		return &Service{config: Config{SessionSecret: "test-secret", HarnessDir: t.TempDir()}, db: db,
			tasks: NewSQLTaskStore(db), notifications: legacyNotificationStore{notifications}}
	}
	svc := newSvc()
	get := func(s *Service, user, query, etag string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/tasks"+query, nil)
		addWorkerWebSession(t, r, user, "member")
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		res := httptest.NewRecorder()
		s.Routes().ServeHTTP(res, r)
		if res.Code != http.StatusOK && res.Code != http.StatusNotModified {
			t.Fatalf("GET /api/tasks%s as %s: %d %s", query, user, res.Code, res.Body.String())
		}
		return res
	}
	decode := func(res *httptest.ResponseRecorder) map[string]any {
		t.Helper()
		var out map[string]any
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return out
	}
	hits := func() uint64 {
		svc.legacyTaskListCache.mu.Lock()
		defer svc.legacyTaskListCache.mu.Unlock()
		return svc.legacyTaskListCache.hits
	}

	agree := func(label string, res *httptest.ResponseRecorder, user, query string) {
		t.Helper()
		fresh := get(newSvc(), user, query, "")
		if !bytes.Equal(res.Body.Bytes(), fresh.Body.Bytes()) || res.Header().Get("ETag") != fresh.Header().Get("ETag") {
			t.Fatalf("%s: cached response differs from a cache-free service", label)
		}
		old := decode(get(oldSvc(), user, query, ""))
		if !reflect.DeepEqual(decode(res), old) {
			t.Fatalf("%s: response differs from the pre-change read path:\nnew %s\nold %v", label, res.Body.String()[:400], old)
		}
	}
	const q = "?limit=10"

	first := get(svc, "tlc_alice", q, "")
	etag := first.Header().Get("ETag")
	if first.Code != http.StatusOK || etag == "" {
		t.Fatalf("first GET: %d %q", first.Code, etag)
	}
	agree("first", first, "tlc_alice", q)
	payload := decode(first)
	listed := map[string]bool{}
	for _, task := range payload["tasks"].([]any) {
		listed[stringFromAny(task.(map[string]any)["id"])] = true
		if _, leaked := task.(map[string]any)["supervisor_rating"]; leaked {
			t.Fatal("rating must be stripped for a non-creator member")
		}
	}

	counts := payload["notify_counts"].(map[string]any)
	keys := []string{}
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if k != "_attention" && !listed[k] {
			t.Fatalf("notify_counts has %s which is not in the list: %v", k, keys)
		}
	}
	if strings.Join(keys, ",") != "_attention,tlc-036,tlc-037,tlc-038,tlc-039" {
		t.Fatalf("notify_counts keys = %v", keys)
	}
	if c := counts["tlc-039"].(map[string]any); fmt.Sprint(c["slot"], c["total"]) != "1 1" {
		t.Fatalf("tlc-039 counts = %v", c)
	}

	h0 := hits()
	if res := get(svc, "tlc_alice", q, etag); res.Code != http.StatusNotModified || res.Header().Get("ETag") != etag {
		t.Fatalf("unchanged: %d %q", res.Code, res.Header().Get("ETag"))
	}
	again := get(svc, "tlc_alice", q, "")
	if !bytes.Equal(again.Body.Bytes(), first.Body.Bytes()) {
		t.Fatal("unchanged: body differs")
	}
	if hits() != h0+2 {
		t.Fatalf("unchanged requests must be served from the encoded-response cache: hits %d -> %d", h0, hits())
	}

	bob := get(svc, "tlc_bob", q, etag)
	if bob.Code != http.StatusOK {
		t.Fatalf("another user with alice's ETag: %d", bob.Code)
	}
	agree("bob", bob, "tlc_bob", q)

	if _, _, err := svc.tasks.Update(ctx, "tlc-038", map[string]any{"title": "renamed"}); err != nil {
		t.Fatal(err)
	}
	res := get(svc, "tlc_alice", q, etag)
	if res.Code != http.StatusOK || res.Header().Get("ETag") == etag || !strings.Contains(res.Body.String(), "renamed") {
		t.Fatalf("after an in-process write: %d", res.Code)
	}
	agree("in-process write", res, "tlc_alice", q)
	etag = res.Header().Get("ETag")

	exec(`UPDATE tasks SET title = 'external', updated_at = now() WHERE legacy_id = 'tlc-037'`)
	svc.snapMu.Lock()
	svc.snap.checked = time.Time{}
	svc.snapMu.Unlock()
	res = get(svc, "tlc_alice", q, etag)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"external"`) {
		t.Fatalf("after an external write: %d", res.Code)
	}
	agree("external write", res, "tlc_alice", q)
	etag = res.Header().Get("ETag")

	addNotify("tlc-039", "overdue")
	res = get(svc, "tlc_alice", q, etag)
	if res.Code != http.StatusOK || res.Header().Get("ETag") == etag {
		t.Fatalf("after a new notification: %d", res.Code)
	}
	agree("new notification", res, "tlc_alice", q)

	etag = res.Header().Get("ETag")
	exec(`UPDATE employee_profiles SET reports_to_user_id = (SELECT id FROM users WHERE username = 'tlc_alice')
		WHERE user_id = (SELECT id FROM users WHERE username = 'tlc_bob')`)
	res = get(svc, "tlc_alice", q, etag)
	if res.Code != http.StatusOK || res.Header().Get("ETag") == etag {
		t.Fatalf("after a reporting-line change (viewer_actions): %d", res.Code)
	}
	agree("reporting line", res, "tlc_alice", q)

	exec(`INSERT INTO tasks (legacy_id, title, status, metadata, created_at, updated_at)
		SELECT 'tlc-filler-' || g, 'filler', 'open', '{}'::jsonb, $1::timestamptz - g * interval '1 second', $1::timestamptz - g * interval '1 second'
		FROM generate_series(1, 2100) g`, base)
	svc.snapMu.Lock()
	svc.snap.checked = time.Time{}
	svc.snapMu.Unlock()
	for round := 0; round < 2; round++ {
		res = get(svc, "tlc_alice", "?limit=5000", "")
		body := decode(res)
		if body["limit_capped"] != true || fmt.Sprint(body["limit_max"]) != "2000" || len(body["tasks"].([]any)) != 2000 {
			t.Fatalf("round %d: limit_capped=%v limit_max=%v n=%d", round, body["limit_capped"], body["limit_max"], len(body["tasks"].([]any)))
		}
		if !strings.Contains(res.Header().Get("Warning"), "truncated") {
			t.Fatalf("round %d: Warning header missing on a truncated response", round)
		}
	}
	agree("truncated", res, "tlc_alice", "?limit=5000")
}
