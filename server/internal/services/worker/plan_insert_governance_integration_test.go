package worker

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestPlanInsertPostgresIdempotencyIsActorScopedAndConcurrent(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if databaseURL == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the durable plan insert test")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.Config{
		Driver: "pgx", URL: databaseURL, MaxOpenConns: 8, MaxIdleConns: 4, PingTimeout: 5 * time.Second,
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
	actor := "itest_plan_actor_" + suffix
	target := "itest_plan_target_" + suffix
	for _, username := range []string{actor, target} {
		if _, err := db.ExecContext(ctx, `
INSERT INTO users(username,display_name,status,source)
VALUES ($1,$1,'active','integration-test')`, username); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		cleanup := context.Background()
		_, _ = db.ExecContext(cleanup, `DELETE FROM agent_plan_insert_requests WHERE actor_username=$1`, actor)
		_, _ = db.ExecContext(cleanup, `DELETE FROM tasks WHERE creator_user_id=(SELECT id FROM users WHERE username=$1)`, actor)
		_, _ = db.ExecContext(cleanup, `DELETE FROM users WHERE username=ANY($1::text[])`, []string{actor, target})
	})

	svc := &Service{db: db, tasks: newGenerationTaskStore(NewSQLTaskStore(db))}
	task := TaskRecord{
		Title: "确认客户合同", Status: "open", Priority: "normal", Creator: actor, Assignee: target,
		Metadata: map[string]any{
			"source": "assigned", "assignees": []any{target}, "plan_kind": "routine",
			"value_level": "high", "week_of": "2026-W36", "plan_date": "2026-09-02",
			"plan_status": "approved", "estimate_hours": 2.0, "inserted_by": actor,
		},
	}
	key := "plan-insert-" + suffix
	type result struct {
		task     TaskRecord
		replayed bool
		err      error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			created, replayed, _, err := svc.createPlanInsertIdempotent(ctx, actor, key, task)
			results <- result{task: created, replayed: replayed, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	seenIDs := map[string]bool{}
	replayCount := 0
	for got := range results {
		if got.err != nil {
			t.Fatal(got.err)
		}
		seenIDs[got.task.ID] = true
		if got.replayed {
			replayCount++
		}
	}
	if len(seenIDs) != 1 || replayCount != 1 {
		t.Fatalf("concurrent results ids=%v replay_count=%d", seenIDs, replayCount)
	}
	var taskCount, reservationCount, effectCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE creator_user_id=(SELECT id FROM users WHERE username=$1) AND metadata->>'plan_status'='approved'`, actor).Scan(&taskCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM agent_plan_insert_requests WHERE actor_username=$1 AND idempotency_key=$2`, actor, key).Scan(&reservationCount); err != nil {
		t.Fatal(err)
	}
	for id := range seenIDs {
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM task_effect_jobs WHERE task_id=$1 AND event_type=$2`, id, taskPlanInsertedEffectType).Scan(&effectCount); err != nil {
			t.Fatal(err)
		}
	}
	if taskCount != 1 || reservationCount != 1 || effectCount != 1 {
		t.Fatalf("tasks=%d reservations=%d effects=%d", taskCount, reservationCount, effectCount)
	}

	changed := task
	changed.Title = "另一个计划"
	if _, _, _, err := svc.createPlanInsertIdempotent(ctx, actor, key, changed); err == nil {
		t.Fatal("idempotency key reuse with different input succeeded")
	} else {
		var conflict *planInsertConflictError
		if !errors.As(err, &conflict) {
			t.Fatalf("key conflict error=%T %v", err, err)
		}
	}
}
