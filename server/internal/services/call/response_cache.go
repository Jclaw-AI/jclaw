package call

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

func (s *Service) invalidateIncoming(usernames ...string) {
	if s.incomingCache == nil {
		return
	}
	for _, u := range usernames {
		if u = normalizeUsername(u); u != "" {
			s.incomingCache.invalidate("incoming|" + u)
		}
	}
}

type ttlCacheEntry struct {
	at      time.Time
	payload map[string]any
}

type ttlCache struct {
	mu      sync.Mutex
	ttl     time.Duration
	maxKeys int
	entries map[string]ttlCacheEntry
}

func newTTLCache(ttl time.Duration, maxKeys int) *ttlCache {
	return &ttlCache{ttl: ttl, maxKeys: maxKeys, entries: map[string]ttlCacheEntry{}}
}

func (c *ttlCache) get(key string) (map[string]any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || time.Since(e.at) >= c.ttl {
		return nil, false
	}
	return e.payload, true
}

func (c *ttlCache) invalidate(key string) {
	c.mu.Lock()
	delete(c.entries, key)
	c.mu.Unlock()
}

func (c *ttlCache) set(key string, payload map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(c.entries) >= c.maxKeys {
		for k, e := range c.entries {
			if time.Since(e.at) >= c.ttl {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= c.maxKeys {
			c.entries = map[string]ttlCacheEntry{}
		}
	}
	c.entries[key] = ttlCacheEntry{at: time.Now(), payload: payload}
}

func cacheTTLSeconds(envKey string, defSeconds int) time.Duration {
	if raw := strings.TrimSpace(os.Getenv(envKey)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return time.Duration(defSeconds) * time.Second
}
