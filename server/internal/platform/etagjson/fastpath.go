package etagjson

import (
	"net/http"
	"strings"
	"sync"
	"time"
)

type VersionCache struct {
	mu         sync.Mutex
	entries    map[string]versionEntry
	maxEntries int
	maxAge     time.Duration
	minStable  time.Duration
	now        func() time.Time
}

type versionEntry struct {
	version    string
	etag       string
	storedAt   time.Time
	since      time.Time
	validUntil time.Time
}

func NewVersionCache(maxAge, minStable time.Duration, maxEntries int) *VersionCache {
	if maxEntries <= 0 {
		maxEntries = 4096
	}
	return &VersionCache{entries: map[string]versionEntry{}, maxEntries: maxEntries, maxAge: maxAge, minStable: minStable}
}

func (c *VersionCache) SetClock(now func() time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.now = now
	c.mu.Unlock()
}

func (c *VersionCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *VersionCache) TryNotModified(w http.ResponseWriter, r *http.Request, key, version string) bool {
	if c == nil || version == "" || key == "" {
		return false
	}
	match := strings.TrimSpace(r.Header.Get("If-None-Match"))
	if match == "" || match == "*" {
		return false
	}
	c.mu.Lock()
	entry, ok := c.entries[key]
	now := c.clock()
	c.mu.Unlock()
	if !ok || entry.version != version || entry.etag == "" {
		return false
	}
	if now.Before(entry.storedAt) || (c.maxAge > 0 && now.Sub(entry.storedAt) >= c.maxAge) {
		return false
	}
	if !entry.validUntil.IsZero() && !now.Before(entry.validUntil) {
		return false
	}
	if entry.storedAt.Sub(entry.since) < c.minStable {
		return false
	}
	if !Matches(match, entry.etag) {
		return false
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("ETag", entry.etag)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.WriteHeader(http.StatusNotModified)
	return true
}

func (c *VersionCache) Remember(key, version, etag string, validUntil time.Time) {
	if c == nil || version == "" || key == "" || etag == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock()
	if c.entries == nil {
		c.entries = map[string]versionEntry{}
	}
	prev, exists := c.entries[key]
	if !exists && len(c.entries) >= c.maxEntries {
		for k, e := range c.entries {
			if c.maxAge > 0 && now.Sub(e.storedAt) >= c.maxAge {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= c.maxEntries {
			c.entries = map[string]versionEntry{}
		}
	}
	since := now
	if exists && prev.version == version && !prev.since.After(now) {
		since = prev.since
	}
	c.entries[key] = versionEntry{version: version, etag: etag, storedAt: now, since: since, validUntil: validUntil}
}

func (c *VersionCache) Forget(key string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	delete(c.entries, key)
	c.mu.Unlock()
}

func (c *VersionCache) WriteRemembered(w http.ResponseWriter, r *http.Request, status int, value any, key, version string, validUntil time.Time) {
	body, etag, err := Encode(value)
	if err != nil {
		Write(w, r, status, value)
		return
	}
	c.Remember(key, version, etag, validUntil)
	WriteEncoded(w, r, status, body, etag)
}
