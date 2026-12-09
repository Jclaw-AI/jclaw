package worker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestTaskPoolPostgresConcurrentClaim(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed task-pool test")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.Config{
		Driver: "pgx", URL: url, MaxOpenConns: 8, MaxIdleConns: 4, PingTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	items, err := migrations.List()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Apply(ctx, db, items); err != nil {
		t.Fatal(err)
	}

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	claimants := []string{"itest_pool_alice_" + suffix, "itest_pool_bob_" + suffix}
	userIDs := make([]string, len(claimants))
	for i, username := range claimants {
		if err := db.QueryRowContext(ctx, `
INSERT INTO users (username, display_name, status, source)
VALUES ($1, $1, 'active', 'integration-test')
RETURNING id::text`, username).Scan(&userIDs[i]); err != nil {
			t.Fatal(err)
		}
	}
	store := NewSQLTaskStore(db)
	taskID := "task-pool-itest-" + suffix
	if _, err := store.Create(ctx, TaskRecord{
		ID: taskID, Title: "并发领取测试", Status: "open", Creator: claimants[0], Metadata: map[string]any{"pool_status": "available"},
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx := context.Background()
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM tasks WHERE legacy_id = $1`, taskID)
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM users WHERE id = ANY($1::uuid[])`, userIDs)
	})

	svc := &Service{config: Config{SessionSecret: "test-secret"}, db: db, tasks: store}
	handler := svc.Routes()
	start := make(chan struct{})
	codes := make([]int, len(claimants))
	var wg sync.WaitGroup
	for i, username := range claimants {
		wg.Add(1)
		go func(index int, actor string) {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodPost, "/api/tasks/"+taskID+"/receive", nil)
			addWorkerWebSession(t, req, actor, "")
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			codes[index] = res.Code
		}(i, username)
	}
	close(start)
	wg.Wait()
	sort.Ints(codes)
	if codes[0] != http.StatusOK || codes[1] != http.StatusConflict {
		t.Fatalf("concurrent claim status codes=%v", codes)
	}

	var assignee, poolStatus string
	if err := db.QueryRowContext(ctx, `
SELECT COALESCE(u.username, ''), COALESCE(t.metadata->>'pool_status', '')
FROM tasks t
LEFT JOIN users u ON u.id = t.assignee_user_id
WHERE t.legacy_id = $1`, taskID).Scan(&assignee, &poolStatus); err != nil {
		t.Fatal(err)
	}
	if (assignee != claimants[0] && assignee != claimants[1]) || poolStatus != "claimed" {
		t.Fatalf("assignee=%q pool_status=%q", assignee, poolStatus)
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/tasks?pool=available", nil)
	addWorkerWebSession(t, listReq, assignee, "")
	listRes := httptest.NewRecorder()
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK || strings.Contains(listRes.Body.String(), taskID) {
		t.Fatalf("claimed task remained in pool status=%d body=%s", listRes.Code, listRes.Body.String())
	}
}
