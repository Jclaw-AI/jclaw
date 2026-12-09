package worker

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestLegacyTaskSnapshotCacheInvalidatesOnWrite(t *testing.T) {
	ctx := context.Background()
	fakeDB, err := sql.Open("postgres", "postgres://placeholder/never-dialed")
	if err != nil {
		t.Skipf("postgres driver unavailable: %v", err)
	}
	defer fakeDB.Close()
	store := newGenerationTaskStore(NewFileTaskStore(filepath.Join(t.TempDir(), "tasks.json")))
	s := &Service{tasks: store, db: fakeDB}

	rec, err := store.Create(ctx, TaskRecord{Title: "t1", Status: "open", Assignee: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	snap1, err := s.legacyTaskSnapshot()
	if err != nil || len(snap1) != 1 {
		t.Fatalf("snap1 len=%d err=%v want 1", len(snap1), err)
	}

	snap2, _ := s.legacyTaskSnapshot()
	if &snap1[0] != &snap2[0] {
		t.Fatalf("TTL 内应命中缓存(返回同一快照)")
	}

	if _, _, err := store.Update(ctx, rec.ID, map[string]any{"status": "done"}); err != nil {
		t.Fatal(err)
	}
	snap3, err := s.legacyTaskSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if got := stringFromAny(snap3[0]["status"]); got != "done" {
		t.Fatalf("写后读 status=%q want done(缓存未失效!)", got)
	}

	if _, err := store.Create(ctx, TaskRecord{Title: "t2", Status: "open", Assignee: "bob"}); err != nil {
		t.Fatal(err)
	}
	snap4, _ := s.legacyTaskSnapshot()
	if len(snap4) != 2 {
		t.Fatalf("新建后 len=%d want 2", len(snap4))
	}
}

func TestLegacyTaskSnapshotUncachedForPlainStore(t *testing.T) {
	ctx := context.Background()
	store := NewFileTaskStore(filepath.Join(t.TempDir(), "tasks.json"))
	s := &Service{tasks: store}
	if _, err := store.Create(ctx, TaskRecord{Title: "x", Status: "open"}); err != nil {
		t.Fatal(err)
	}
	a, _ := s.legacyTaskSnapshot()
	if _, err := store.Create(ctx, TaskRecord{Title: "y", Status: "open"}); err != nil {
		t.Fatal(err)
	}
	b, _ := s.legacyTaskSnapshot()
	if len(a) != 1 || len(b) != 2 {
		t.Fatalf("裸 store 不该缓存: a=%d b=%d want 1,2", len(a), len(b))
	}
}
