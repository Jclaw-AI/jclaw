package worker

import (
	"context"
	"database/sql"
	"errors"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/hotcache"
	"sync/atomic"
	"time"
)

var legacySnapshotTTL = hotcache.EnvDuration("JCLAW_WORKER_TASK_SNAPSHOT_TTL_MS", 15*time.Second)

var (
	_ taskPageStore        = (*generationTaskStore)(nil)
	_ taskStatsStore       = (*generationTaskStore)(nil)
	_ callSummaryTaskStore = (*generationTaskStore)(nil)
)

type generationTaskStore struct {
	TaskStore
	gen atomic.Uint64

	stats taskResultCache[taskStatsResult]
	pages taskResultCache[taskPageResult]
}

func newGenerationTaskStore(inner TaskStore) *generationTaskStore {
	return &generationTaskStore{TaskStore: inner}
}

func (g *generationTaskStore) Generation() uint64 { return g.gen.Load() }

func (g *generationTaskStore) Create(ctx context.Context, task TaskRecord) (TaskRecord, error) {
	rec, err := g.TaskStore.Create(ctx, task)
	g.gen.Add(1)
	return rec, err
}

func (g *generationTaskStore) ClaimAvailable(ctx context.Context, id string, username string) (TaskRecord, bool, error) {
	rec, ok, err := g.TaskStore.ClaimAvailable(ctx, id, username)
	g.gen.Add(1)
	return rec, ok, err
}

func (g *generationTaskStore) Update(ctx context.Context, id string, patch map[string]any) (TaskRecord, bool, error) {
	rec, ok, err := g.TaskStore.Update(ctx, id, patch)
	g.gen.Add(1)
	return rec, ok, err
}

func (g *generationTaskStore) MarkDone(ctx context.Context, id string) (TaskRecord, bool, error) {
	rec, ok, err := g.TaskStore.MarkDone(ctx, id)
	g.gen.Add(1)
	return rec, ok, err
}

func (g *generationTaskStore) CreateTx(ctx context.Context, tx *sql.Tx, task TaskRecord) (TaskRecord, error) {
	inner, ok := g.TaskStore.(callSummaryTaskStore)
	if !ok {
		return TaskRecord{}, errors.New("task store does not support transactions")
	}
	return inner.CreateTx(ctx, tx, task)
}

func (g *generationTaskStore) get(ctx context.Context, queryer sqlTaskQueryer, id string) (TaskRecord, bool, error) {
	inner, ok := g.TaskStore.(callSummaryTaskStore)
	if !ok {
		return TaskRecord{}, false, errors.New("task store does not support transactional reads")
	}
	return inner.get(ctx, queryer, id)
}

func (g *generationTaskStore) GetForUpdateTx(ctx context.Context, tx *sql.Tx, id string) (TaskRecord, bool, error) {
	inner, ok := g.TaskStore.(interface {
		GetForUpdateTx(context.Context, *sql.Tx, string) (TaskRecord, bool, error)
	})
	if !ok {
		return TaskRecord{}, false, errors.New("task store does not support transactional locks")
	}
	return inner.GetForUpdateTx(ctx, tx, id)
}

func (g *generationTaskStore) UpdateTx(ctx context.Context, tx *sql.Tx, id string, patch map[string]any) (TaskRecord, bool, error) {
	inner, ok := g.TaskStore.(interface {
		UpdateTx(context.Context, *sql.Tx, string, map[string]any) (TaskRecord, bool, error)
	})
	if !ok {
		return TaskRecord{}, false, errors.New("task store does not support transactional updates")
	}
	return inner.UpdateTx(ctx, tx, id, patch)
}

func recordCommittedTaskStoreWrite(store TaskStore) {
	if g, ok := store.(*generationTaskStore); ok {
		g.gen.Add(1)
	}
}

func (g *generationTaskStore) ListPage(ctx context.Context, filter taskPageFilter) (taskPageResult, error) {
	if inner, ok := g.TaskStore.(taskPageStore); ok {
		key, keyed := taskPageCacheKey(filter)
		if !keyed {
			return inner.ListPage(ctx, filter)
		}
		return g.pages.get(ctx, g.Generation, key, func(ctx context.Context) (taskPageResult, error) {
			return inner.ListPage(ctx, filter)
		})
	}
	return taskPageResult{}, errors.New("task store does not support pagination")
}

func (g *generationTaskStore) AggregateStats(ctx context.Context, filter taskStatsFilter) (taskStatsResult, error) {
	if inner, ok := g.TaskStore.(taskStatsStore); ok {
		key, keyed := taskStatsCacheKey(filter)
		if !keyed {
			return inner.AggregateStats(ctx, filter)
		}
		return g.stats.get(ctx, g.Generation, key, func(ctx context.Context) (taskStatsResult, error) {
			return inner.AggregateStats(ctx, filter)
		})
	}
	return taskStatsResult{}, errors.New("task store does not support stats")
}

func (g *generationTaskStore) ListOpenRescheduleDescendants(ctx context.Context, id string) ([]TaskRecord, error) {
	if inner, ok := g.TaskStore.(taskRescheduleDescendantStore); ok {
		return inner.ListOpenRescheduleDescendants(ctx, id)
	}
	return nil, errors.New("task store does not support reschedule descendant lookup")
}

func taskStoreGeneration(store TaskStore) (uint64, bool) {
	if g, ok := store.(interface{ Generation() uint64 }); ok {
		return g.Generation(), true
	}
	return 0, false
}
