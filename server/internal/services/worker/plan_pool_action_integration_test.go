package worker

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestPlanPoolActionPostgresConcurrencyAndDurableReplay(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed plan-pool action test")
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
	actors := []string{"itest_plan_pool_a_" + suffix, "itest_plan_pool_b_" + suffix}
	userIDs := make([]string, len(actors))
	for i, username := range actors {
		if err := db.QueryRowContext(ctx, `
INSERT INTO users(username,display_name,status,source)
VALUES($1,$1,'active','integration-test') RETURNING id::text`, username).Scan(&userIDs[i]); err != nil {
			t.Fatal(err)
		}
	}
	store := newGenerationTaskStore(NewSQLTaskStore(db))
	svc := &Service{db: db, tasks: store}
	sourceID := "plan-pool-action-source-" + suffix
	if _, err := store.Create(ctx, TaskRecord{
		ID: sourceID, Title: "跨副本原子领取", Status: "open", Creator: actors[0],
		Metadata: map[string]any{
			"plan_kind": "initiative", "plan_status": "draft", "deliverable_expected": "待补全",
			"department": "integration", "estimate_hours": 2.0,
		},
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx := context.Background()
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM plan_pool_action_runs WHERE source_task_id=$1 OR result_task_id IN (SELECT legacy_id FROM tasks WHERE metadata->>'pool_origin'=$1)`, sourceID)
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM tasks WHERE metadata->>'pool_origin'=$1`, sourceID)
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM tasks WHERE legacy_id=$1`, sourceID)
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM users WHERE id=ANY($1::uuid[])`, userIDs)
	})

	start := make(chan struct{})
	results := make([]planPoolTakeResult, 2)
	errs := make([]error, 2)
	keys := []string{"plan-pool-key-a-" + suffix, "plan-pool-key-b-" + suffix}
	var wg sync.WaitGroup
	for i := range actors {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			req := httptest.NewRequest("POST", "/api/plan/pool/claim", nil)
			results[index], errs[index] = svc.poolTakeItemTransactional(req, actors[index], actors[index], map[string]any{
				"id": sourceID, "idempotency_key": keys[index], "plan_date": "2026-08-28",
				"audit_reason": "集成测试确认领取",
			}, "claim_from_pool", true)
		}(i)
	}
	close(start)
	wg.Wait()

	winner := -1
	for i, actionErr := range errs {
		if actionErr == nil {
			if winner != -1 {
				t.Fatalf("both concurrent claims committed: results=%+v", results)
			}
			winner = i
			continue
		}
		var takeErr *planPoolTakeError
		if !errors.As(actionErr, &takeErr) || takeErr.Status != 409 {
			t.Fatalf("loser error=%T %v", actionErr, actionErr)
		}
	}
	if winner == -1 {
		t.Fatalf("no concurrent claim committed: errors=%v", errs)
	}

	replayReq := httptest.NewRequest("POST", "/api/plan/pool/claim", nil)
	replayed, err := svc.poolTakeItemTransactional(replayReq, actors[winner], actors[winner], map[string]any{
		"id": sourceID, "idempotency_key": keys[winner], "plan_date": "2026-08-28",
		"audit_reason": "集成测试确认领取",
	}, "claim_from_pool", true)
	if err != nil || !replayed.Deduped || replayed.Item.ID != results[winner].Item.ID {
		t.Fatalf("durable replay result=%+v err=%v", replayed, err)
	}
	mismatchReq := httptest.NewRequest("POST", "/api/plan/pool/claim", nil)
	_, err = svc.poolTakeItemTransactional(mismatchReq, actors[winner], actors[winner], map[string]any{
		"id": sourceID, "idempotency_key": keys[winner], "plan_date": "2026-08-29",
		"audit_reason": "集成测试确认领取",
	}, "claim_from_pool", true)
	var mismatch *planPoolTakeError
	if !errors.As(err, &mismatch) || mismatch.Status != 409 {
		t.Fatalf("same actor/key different payload error=%T %v", err, err)
	}

	var sourceStatus, sourceTransition, resultTransition string
	var resultCount, receiptCount int
	if err := db.QueryRowContext(ctx, `
SELECT status,COALESCE(metadata->'transitions'->-1->>'action','') FROM tasks WHERE legacy_id=$1`, sourceID).
		Scan(&sourceStatus, &sourceTransition); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `
SELECT count(*),COALESCE(max(metadata->'transitions'->-1->>'action'),'')
FROM tasks WHERE metadata->>'pool_origin'=$1`, sourceID).Scan(&resultCount, &resultTransition); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM plan_pool_action_runs WHERE source_task_id=$1`, sourceID).Scan(&receiptCount); err != nil {
		t.Fatal(err)
	}
	if sourceStatus != "cancelled" || sourceTransition != "pool_claimed" || resultTransition != "claim_from_pool" || resultCount != 1 || receiptCount != 1 {
		t.Fatalf("source=%s/%s result=%d/%s receipts=%d", sourceStatus, sourceTransition, resultCount, resultTransition, receiptCount)
	}
}
