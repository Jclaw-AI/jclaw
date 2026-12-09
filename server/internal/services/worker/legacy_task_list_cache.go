package worker

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	legacyTaskListCacheMaxAge     = 10 * time.Minute
	legacyTaskListCacheMaxEntries = 256
)

type legacyTaskListCacheEntry struct {
	version string
	body    []byte
	etag    string
	at      time.Time
}

type legacyTaskListResponseCache struct {
	mu      sync.Mutex
	entries map[string]legacyTaskListCacheEntry
	hits    uint64
}

func (c *legacyTaskListResponseCache) get(key, version string, now time.Time) (legacyTaskListCacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok || entry.version != version || now.Sub(entry.at) >= legacyTaskListCacheMaxAge || now.Before(entry.at) {
		return legacyTaskListCacheEntry{}, false
	}
	c.hits++
	return entry, true
}

func (c *legacyTaskListResponseCache) put(key string, entry legacyTaskListCacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]legacyTaskListCacheEntry{}
	}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= legacyTaskListCacheMaxEntries {
		for k, e := range c.entries {
			if entry.at.Sub(e.at) >= legacyTaskListCacheMaxAge {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= legacyTaskListCacheMaxEntries {
			c.entries = map[string]legacyTaskListCacheEntry{}
		}
	}
	c.entries[key] = entry
}

func legacyTaskListCacheKey(username string, isAdmin bool, audienceMode string, rawQuery string) string {
	return normalizeUsername(username) + "\x1f" + strconv.FormatBool(isAdmin) + "\x1f" + audienceMode + "\x1f" + rawQuery
}

func legacyTaskListVersion(snapSeq uint64, taskIDs []string, viewerActions []any, notifyCounts map[string]any, attention attentionCounts, limitReduced, limitTruncated bool) string {
	h := sha256.New()
	_, _ = h.Write([]byte(strings.Join(taskIDs, "\x1f")))
	_, _ = h.Write([]byte{0})
	actions, _ := json.Marshal(viewerActions)
	_, _ = h.Write(actions)
	counts, _ := json.Marshal(notifyCounts)
	_, _ = h.Write(counts)
	att, _ := json.Marshal(attention.asMap())
	_, _ = h.Write(att)
	return strconv.FormatUint(snapSeq, 10) + "/" + strconv.FormatBool(limitReduced) + strconv.FormatBool(limitTruncated) + "/" + hex.EncodeToString(h.Sum(nil))
}
