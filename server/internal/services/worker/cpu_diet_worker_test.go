package worker

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

type countingTaskStore struct {
	TaskStore
	lists atomic.Int32
}

func (c *countingTaskStore) List(ctx context.Context, filter TaskFilter) ([]TaskRecord, error) {
	c.lists.Add(1)
	return nil, nil
}

func TestReconcileTaskVoiceRemindersSkipsWhenDueSoonDisabled(t *testing.T) {
	store := &countingTaskStore{}
	svc := &Service{tasks: store}
	svc.config.TaskVoiceEnabled = true
	svc.config.DueSoonCallEnabled = false
	if err := svc.reconcileTaskVoiceReminders(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := store.lists.Load(); got != 0 {
		t.Fatalf("task list queried %d times, want 0 when due-soon calls are disabled", got)
	}
	svc.config.DueSoonCallEnabled = true
	if err := svc.reconcileTaskVoiceReminders(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := store.lists.Load(); got != 1 {
		t.Fatalf("enabled path must still scan tasks, lists=%d", got)
	}
}

func TestTaskSnapshotTTLDefaults(t *testing.T) {
	if legacySnapshotTTL != 15*time.Second {
		t.Fatalf("legacySnapshotTTL = %v, want 15s default", legacySnapshotTTL)
	}
	if taskSnapshotFullRebuildMaxAge != 30*time.Minute {
		t.Fatalf("taskSnapshotFullRebuildMaxAge = %v, want 30m default", taskSnapshotFullRebuildMaxAge)
	}
}

func TestLegacyTaskSnapshotReusedWithinTTLUntilGenerationChanges(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := &countingTaskStore{}
	svc := &Service{db: db, tasks: store}
	svc.snap.data = []map[string]any{{"id": "t1"}}
	svc.snap.gen = 7
	svc.snap.seq = 3
	svc.snap.checked = time.Now().Add(-10 * time.Second)
	got, seq, err := svc.legacyTaskSnapshotVersioned(7)
	if err != nil || len(got) != 1 || seq != 3 {
		t.Fatalf("within ttl got %v seq=%d err=%v, want cached snapshot", got, seq, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil || store.lists.Load() != 0 {
		t.Fatalf("within ttl must not touch DB: %v lists=%d", err, store.lists.Load())
	}

	mock.ExpectQuery(`task_snapshot_version`).WillReturnError(errors.New("version query failed"))
	got, seq, err = svc.legacyTaskSnapshotVersioned(8)
	if err != nil {
		t.Fatal(err)
	}
	if store.lists.Load() != 1 || len(got) != 0 || seq != 4 {
		t.Fatalf("generation bump must rebuild: lists=%d len=%d seq=%d", store.lists.Load(), len(got), seq)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
