package worker

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type gatedListStore struct {
	TaskStore
	calls atomic.Int64
	gate  chan struct{}
}

func (g *gatedListStore) List(ctx context.Context, f TaskFilter) ([]TaskRecord, error) {
	g.calls.Add(1)
	select {
	case <-g.gate:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return g.TaskStore.List(ctx, f)
}

func TestPlanWeekReadItemsCoalescesConcurrentFullTableReads(t *testing.T) {
	svc := newPoolTestService(t)
	poolCreatePlanItem(t, svc, "kimura", "kimura item", "approved")
	poolCreatePlanItem(t, svc, "dora", "dora item", "approved")
	all, err := svc.planItemsForUserWeekEx(context.Background(), "", "", true)
	if err != nil || len(all) < 2 {
		t.Fatalf("fixture: %v %d", err, len(all))
	}
	week := stringFromAny(all[0].Metadata["week_of"])
	if pd := planWeekOfFromPlanDate(stringFromAny(all[0].Metadata["plan_date"])); pd != "" {
		week = pd
	}

	store := &gatedListStore{TaskStore: svc.tasks, gate: make(chan struct{})}
	svc.tasks = store

	users := []string{"kimura", "dora", "carol", "tanaka"}
	const perUser = 5
	var wg sync.WaitGroup
	results := make([][]TaskRecord, len(users)*perUser)
	errs := make([]error, len(users)*perUser)

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	for i := range results {
		wg.Add(1)
		ctx := context.Background()
		if i == 0 {
			ctx = leaderCtx
		}
		go func(i int, ctx context.Context) {
			defer wg.Done()
			results[i], errs[i] = svc.planWeekReadItems(ctx, users[i%len(users)], week, false)
		}(i, ctx)
		if i == 0 {

			deadline := time.Now().Add(2 * time.Second)
			for store.calls.Load() == 0 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
		}
	}
	time.Sleep(50 * time.Millisecond)
	cancelLeader()
	close(store.gate)
	wg.Wait()

	if got := store.calls.Load(); got != int64(len(users)) {
		t.Fatalf("4 人 × 5 个并发读取触发了 %d 次查询;want %d(同人同周合并成一次)", got, len(users))
	}
	for i, e := range errs {
		if e != nil {
			t.Fatalf("request %d failed: %v", i, e)
		}
	}
	for i, recs := range results {
		u := users[i%len(users)]
		for _, r := range recs {
			if planItemOwner(r) != u {
				t.Fatalf("request for %s got item owned by %s", u, planItemOwner(r))
			}
		}
		if (u == "kimura" || u == "dora") && len(recs) != 1 {
			t.Fatalf("request for %s got %d items; want 1", u, len(recs))
		}
	}

	if _, err := svc.planWeekReadItems(context.Background(), "kimura", week, false); err != nil {
		t.Fatal(err)
	}
	if got := store.calls.Load(); got != int64(len(users))+1 {
		t.Fatalf("顺序第二次读取应重新查询;calls=%d want %d", got, len(users)+1)
	}
}
