package worker

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestPlanSettleContinuePostgresConcurrentReplayIsExactlyOnce(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed settle-continue test")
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
	actor := "itest_settle_" + suffix
	var userID string
	if err := db.QueryRowContext(ctx, `
INSERT INTO users (username, display_name, status, source)
VALUES ($1, $1, 'active', 'integration-test')
RETURNING id::text`, actor).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	store := NewSQLTaskStore(db)
	seriesID := "plan-settle-series-" + suffix
	sourceID := "plan-settle-source-" + suffix
	source, err := store.Create(ctx, TaskRecord{
		ID: sourceID, Title: "Postgres 原子续做", Status: "open", Creator: actor, Assignee: actor,
		Metadata: map[string]any{
			"plan_kind": "core", "plan_status": "approved", "plan_date": "2099-01-03",
			"estimate_hours": 2, "series_id": seriesID,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx := context.Background()
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM plan_settle_continue_runs WHERE actor=$1`, actor)
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM tasks WHERE metadata->>'series_id'=$1`, seriesID)
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM users WHERE id=$1::uuid`, userID)
	})

	svc := &Service{db: db, tasks: newGenerationTaskStore(store)}
	cmd := planSettleContinueCommand{
		SourceID: source.ID, Actor: actor, ExpectedOwner: actor,
		IdempotencyKey:  "settle-concurrent-" + suffix,
		ExpectedVersion: source.UpdatedAt.UTC(), ContinueDate: "2099-01-04",
		ContinueHours: 1, ActualHours: 1, MaxRollovers: 1, CapRatio: 1,
	}
	cmd.RequestDigest = planSettleRequestDigest(
		cmd.SourceID, cmd.ExpectedVersion.Format(time.RFC3339Nano), cmd.ContinueDate,
		cmd.ContinueHours, cmd.ActualHours, cmd.PhaseNote, true,
	)

	start := make(chan struct{})
	results := make([]planSettleContinueResult, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			results[index], errs[index] = svc.settleContinueAtomic(ctx, cmd)
		}(i)
	}
	close(start)
	wg.Wait()
	for i, callErr := range errs {
		if callErr != nil {
			t.Fatalf("concurrent call %d: %v", i, callErr)
		}
	}
	if results[0].Next.ID == "" || results[0].Next.ID != results[1].Next.ID {
		t.Fatalf("continuation ids differ: %q and %q", results[0].Next.ID, results[1].Next.ID)
	}
	if results[0].Replayed == results[1].Replayed {
		t.Fatalf("want one commit and one replay: %#v %#v", results[0], results[1])
	}

	var taskCount, receiptCount, settleTransitions, continueTransitions int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE metadata->>'series_id'=$1`, seriesID).Scan(&taskCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM plan_settle_continue_runs WHERE actor=$1 AND idempotency_key=$2 AND committed_at IS NOT NULL`, actor, cmd.IdempotencyKey).Scan(&receiptCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM tasks t, jsonb_array_elements(COALESCE(t.metadata->'transitions','[]'::jsonb)) transition
WHERE t.legacy_id=$1 AND transition->>'action'='settle'`, sourceID).Scan(&settleTransitions); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM tasks t, jsonb_array_elements(COALESCE(t.metadata->'transitions','[]'::jsonb)) transition
WHERE t.legacy_id=$1 AND transition->>'action'='continue'`, results[0].Next.ID).Scan(&continueTransitions); err != nil {
		t.Fatal(err)
	}
	if taskCount != 2 || receiptCount != 1 || settleTransitions != 1 || continueTransitions != 1 {
		t.Fatalf("tasks=%d receipts=%d settle_audit=%d continue_audit=%d", taskCount, receiptCount, settleTransitions, continueTransitions)
	}
}
