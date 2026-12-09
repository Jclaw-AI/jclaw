package worker

import (
	"context"
	"database/sql"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestPushIntentStoreConcurrentTaskMerge(t *testing.T) {
	databaseURL := os.Getenv("JCLAW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the push convergence integration test")
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	defer db.Close()
	ctx := context.Background()
	items, err := migrations.List()
	if err != nil {
		t.Fatalf("list migrations: %v", err)
	}
	if _, err := migrations.Apply(ctx, db, items); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	recipient := "push-policy-test-" + uuid.NewString()
	topic := "task:" + uuid.NewString()
	otherTopic := "task:" + uuid.NewString()
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM notification_push_intents WHERE recipient=$1`, recipient)
	})
	store := NewSQLPushIntentStore(db)
	now := time.Now().UTC()
	intents := []pushIntent{
		{EventID: uuid.NewString(), Recipient: recipient, Source: "slot_reminder", Kind: feedPlanSlotDue, Priority: "normal", TopicKey: topic, Action: "window", DedupeKey: uuid.NewString(), Payload: PushPayload{Kind: feedPlanSlotDue, Data: map[string]any{"task_id": topic}}, EventIDs: nil, AvailableAt: now.Add(time.Minute)},
		{EventID: uuid.NewString(), Recipient: recipient, Source: "task_chaser", Kind: "task_reminder", Priority: "normal", TopicKey: otherTopic, Action: "window", DedupeKey: uuid.NewString(), Payload: PushPayload{Kind: "task_reminder", Data: map[string]any{"task_id": otherTopic}}, EventIDs: nil, AvailableAt: now.Add(time.Minute)},
	}
	for i := range intents {
		intents[i].EventIDs = []string{intents[i].EventID}
	}
	var wg sync.WaitGroup
	errs := make(chan error, len(intents))
	for i, in := range intents {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- store.Upsert(ctx, in, 50+i*10) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("upsert: %v", err)
		}
	}
	var pending, eventCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*),COALESCE(max(jsonb_array_length(event_ids)),0) FROM notification_push_intents WHERE recipient=$1 AND state='pending'`, recipient).Scan(&pending, &eventCount); err != nil {
		t.Fatalf("query merged intent: %v", err)
	}
	if pending != 1 || eventCount != 2 {
		t.Fatalf("pending=%d event_ids=%d; want 1 cross-task intent with 2 events", pending, eventCount)
	}
	var folded int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM notification_push_intents WHERE recipient=$1 AND state='cancelled' AND policy_action='folded'`, recipient).Scan(&folded); err != nil || folded != 1 {
		t.Fatalf("folded audit rows=%d err=%v; want 1", folded, err)
	}
}
