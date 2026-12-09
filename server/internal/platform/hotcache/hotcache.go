package hotcache

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sync/singleflight"
)

func EnvDuration(name string, def time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	ms, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || ms < 0 {
		return def
	}
	return time.Duration(ms) * time.Millisecond
}

func CacheTTL(name string, def time.Duration) time.Duration {
	if testing.Testing() && strings.TrimSpace(os.Getenv(name)) == "" {
		return 0
	}
	return EnvDuration(name, def)
}

type entry[V any] struct {
	value   V
	expires time.Time
}

type Cache[K comparable, V any] struct {
	mu      sync.Mutex
	ttl     time.Duration
	items   map[K]entry[V]
	group   singleflight.Group
	now     func() time.Time
	gen     uint64
	maxSize int
}

func New[K comparable, V any](ttl time.Duration, maxSize int) *Cache[K, V] {
	return &Cache[K, V]{ttl: ttl, items: map[K]entry[V]{}, now: time.Now, maxSize: maxSize}
}

func (c *Cache[K, V]) SetClock(now func() time.Time) {
	c.mu.Lock()
	c.now = now
	c.mu.Unlock()
}

func (c *Cache[K, V]) SetTTL(ttl time.Duration) {
	c.mu.Lock()
	c.ttl = ttl
	c.mu.Unlock()
}

func (c *Cache[K, V]) TTL() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ttl
}

func (c *Cache[K, V]) Get(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var zero V
	if c.ttl <= 0 {
		return zero, false
	}
	e, ok := c.items[key]
	if !ok || !c.now().Before(e.expires) {
		return zero, false
	}
	return e.value, true
}

func (c *Cache[K, V]) Set(key K, value V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.setLocked(key, value)
}

func (c *Cache[K, V]) setLocked(key K, value V) {
	if c.ttl <= 0 {
		return
	}
	if c.maxSize > 0 && len(c.items) >= c.maxSize {
		if _, exists := c.items[key]; !exists {
			c.items = map[K]entry[V]{}
		}
	}
	c.items[key] = entry[V]{value: value, expires: c.now().Add(c.ttl)}
}

func (c *Cache[K, V]) Delete(key K) {
	c.mu.Lock()
	delete(c.items, key)
	c.gen++
	c.mu.Unlock()
}

func (c *Cache[K, V]) Clear() {
	c.mu.Lock()
	c.items = map[K]entry[V]{}
	c.gen++
	c.mu.Unlock()
}

func (c *Cache[K, V]) GetOrLoad(key K, sfKey string, load func() (V, error)) (V, error) {
	if v, ok := c.Get(key); ok {
		return v, nil
	}
	if c.TTL() <= 0 {
		return load()
	}
	c.mu.Lock()
	startGen := c.gen
	c.mu.Unlock()
	res, err, _ := c.group.Do(sfKey, func() (any, error) {
		v, err := load()
		if err != nil {
			return v, err
		}
		c.mu.Lock()
		if c.gen == startGen {
			c.setLocked(key, v)
		}
		c.mu.Unlock()
		return v, nil
	})
	if err != nil {
		var zero V
		if v, ok := res.(V); ok {
			return v, err
		}
		return zero, err
	}
	return res.(V), nil
}

var (
	writeInvalidatorsMu sync.Mutex
	writeInvalidators   []func()
)

func OnLocalWrite(fn func()) {
	if fn == nil {
		return
	}
	writeInvalidatorsMu.Lock()
	writeInvalidators = append(writeInvalidators, fn)
	writeInvalidatorsMu.Unlock()
}

func NotifyLocalWrite() {
	writeInvalidatorsMu.Lock()
	fns := append([]func(){}, writeInvalidators...)
	writeInvalidatorsMu.Unlock()
	for _, fn := range fns {
		fn()
	}
}
