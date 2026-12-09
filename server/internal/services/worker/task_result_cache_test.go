package worker

import (
	"context"
	"errors"
	"testing"
	"time"
)

type countingStatsStore struct {
	TaskStore
	calls int
	err   error
}

func (c *countingStatsStore) AggregateStats(_ context.Context, filter taskStatsFilter) (taskStatsResult, error) {
	c.calls++
	if c.err != nil {
		return taskStatsResult{}, c.err
	}
	return taskStatsResult{Total: c.calls, People: []taskPersonStats{{Username: filter.Username}}}, nil
}

func TestTaskStatsCacheHitsUntilWriteOrTTL(t *testing.T) {
	inner := &countingStatsStore{}
	store := newGenerationTaskStore(inner)
	clock := time.Date(2026, 10, 22, 3, 0, 0, 0, time.UTC)
	store.stats.now = func() time.Time { return clock }
	ctx := context.Background()
	filter := taskStatsFilter{Username: "bob", VisibleUsernames: []string{"bob"}, Now: clock}

	first, err := store.AggregateStats(ctx, filter)
	if err != nil || first.Total != 1 {
		t.Fatalf("first = %+v, %v", first, err)
	}

	filter.Now = clock.Add(5 * time.Second)
	if got, _ := store.AggregateStats(ctx, filter); got.Total != 1 || inner.calls != 1 {
		t.Fatalf("expected cache hit, got total=%d calls=%d", got.Total, inner.calls)
	}

	other := filter
	other.VisibleUsernames = []string{"bob", "carol"}
	if got, _ := store.AggregateStats(ctx, other); got.Total != 2 {
		t.Fatalf("different visibility must miss, got %d", got.Total)
	}

	nilScope, emptyScope := filter, filter
	nilScope.VisibleUsernames, emptyScope.VisibleUsernames = nil, []string{}
	a, _ := store.AggregateStats(ctx, nilScope)
	b, _ := store.AggregateStats(ctx, emptyScope)
	if a.Total == b.Total {
		t.Fatalf("nil and empty visibility shared a cache entry")
	}

	calls := inner.calls
	recordCommittedTaskStoreWrite(store)
	if got, _ := store.AggregateStats(ctx, filter); inner.calls != calls+1 || got.Total != calls+1 {
		t.Fatalf("write must invalidate, calls=%d got=%d", inner.calls, got.Total)
	}

	calls = inner.calls
	clock = clock.Add(taskResultCacheTTL)
	if _, _ = store.AggregateStats(ctx, filter); inner.calls != calls+1 {
		t.Fatalf("TTL must expire the entry, calls=%d", inner.calls)
	}
}

func TestTaskStatsCacheDoesNotCacheErrors(t *testing.T) {
	inner := &countingStatsStore{err: errors.New("boom")}
	store := newGenerationTaskStore(inner)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, err := store.AggregateStats(ctx, taskStatsFilter{Username: "bob"}); err == nil {
			t.Fatal("expected error")
		}
	}
	if inner.calls != 2 {
		t.Fatalf("errors must not be cached, calls=%d", inner.calls)
	}
}

func TestTaskStatsCacheBoundsEntries(t *testing.T) {
	inner := &countingStatsStore{}
	store := newGenerationTaskStore(inner)
	ctx := context.Background()
	for i := 0; i < taskResultCacheMaxEntries+10; i++ {
		_, _ = store.AggregateStats(ctx, taskStatsFilter{Username: "u", PlanDate: time.Unix(int64(i), 0).UTC().Format(time.RFC3339)})
	}
	if n := len(store.stats.entries); n > taskResultCacheMaxEntries {
		t.Fatalf("cache grew to %d entries", n)
	}
}

type countingPageStore struct {
	TaskStore
	calls int
}

func (c *countingPageStore) ListPage(_ context.Context, filter taskPageFilter) (taskPageResult, error) {
	c.calls++
	return taskPageResult{Records: []TaskRecord{{ID: filter.Assignee}}, NextCursor: time.Unix(int64(c.calls), 0).String()}, nil
}

func TestTaskPageCacheHitsUntilWriteAndSeparatesFilters(t *testing.T) {
	inner := &countingPageStore{}
	store := newGenerationTaskStore(inner)
	ctx := context.Background()
	filter := taskPageFilter{Limit: 50, Participants: []string{"bob"}, VisibleUsernames: []string{"bob", "carol"}}
	first, _ := store.ListPage(ctx, filter)
	second, _ := store.ListPage(ctx, filter)
	if inner.calls != 1 || first.NextCursor != second.NextCursor {
		t.Fatalf("expected cache hit, calls=%d", inner.calls)
	}
	for _, other := range []taskPageFilter{
		{Limit: 50, Participants: []string{"bob"}, VisibleUsernames: []string{"bob"}},
		{Limit: 50, Participants: []string{"bob"}, VisibleUsernames: []string{"bob", "carol"}, VisibleUnowned: true},
		{Limit: 50, Participants: []string{"bob"}, VisibleUsernames: []string{"bob", "carol"}, Cursor: taskPageCursor{ID: "x", UpdatedAt: time.Unix(1, 0)}},
		{Limit: 20, Participants: []string{"bob"}, VisibleUsernames: []string{"bob", "carol"}},
		{Limit: 50, Participants: []string{"bob"}},
	} {
		calls := inner.calls
		if _, _ = store.ListPage(ctx, other); inner.calls != calls+1 {
			t.Fatalf("filter %+v must not share the cache entry", other)
		}
	}
	calls := inner.calls
	recordCommittedTaskStoreWrite(store)
	if _, _ = store.ListPage(ctx, filter); inner.calls != calls+1 {
		t.Fatalf("a task write must invalidate the page cache, calls=%d", inner.calls)
	}
}
