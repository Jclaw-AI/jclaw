package worker

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"sync"
	"time"
)

const (
	taskResultCacheTTL        = 60 * time.Second
	taskResultCacheMaxEntries = 512
)

type taskResultCacheEntry[R any] struct {
	generation uint64
	storedAt   time.Time
	result     R
}

type taskResultCache[R any] struct {
	mu      sync.Mutex
	entries map[[32]byte]taskResultCacheEntry[R]
	now     func() time.Time
}

func taskResultCacheKey(kind string, value any) ([32]byte, bool) {
	body, err := json.Marshal(struct {
		Kind  string
		Value any
	}{kind, value})
	if err != nil {
		return [32]byte{}, false
	}
	return sha256.Sum256(body), true
}

func taskStatsCacheKey(filter taskStatsFilter) ([32]byte, bool) {
	filter.Now = time.Time{}
	return taskResultCacheKey("stats", struct {
		Filter     taskStatsFilter
		VisibleNil bool
		PageNil    bool
	}{filter, filter.VisibleUsernames == nil, filter.Page.VisibleUsernames == nil})
}

func taskPageCacheKey(filter taskPageFilter) ([32]byte, bool) {
	return taskResultCacheKey("page", struct {
		Filter     taskPageFilter
		VisibleNil bool
	}{filter, filter.VisibleUsernames == nil})
}

func (c *taskResultCache[R]) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *taskResultCache[R]) get(ctx context.Context, generation func() uint64, key [32]byte,
	load func(context.Context) (R, error)) (R, error) {
	gen := generation()
	now := c.clock()
	c.mu.Lock()
	if entry, hit := c.entries[key]; hit && entry.generation == gen && now.Sub(entry.storedAt) < taskResultCacheTTL {
		c.mu.Unlock()
		return entry.result, nil
	}
	c.mu.Unlock()

	result, err := load(ctx)
	if err != nil {
		return result, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[[32]byte]taskResultCacheEntry[R]{}
	}
	if len(c.entries) >= taskResultCacheMaxEntries {
		for k, entry := range c.entries {
			if entry.generation != gen || now.Sub(entry.storedAt) >= taskResultCacheTTL {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= taskResultCacheMaxEntries {
			c.entries = map[[32]byte]taskResultCacheEntry[R]{}
		}
	}
	c.entries[key] = taskResultCacheEntry[R]{generation: gen, storedAt: now, result: result}
	return result, nil
}
