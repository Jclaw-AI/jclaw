package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"
)

const (
	planWeekCacheMaxAge     = 60 * time.Second
	planWeekCacheMaxEntries = 512
)

type planWeekCacheEntry struct {
	version string
	body    []byte
	etag    string
	at      time.Time
}

type planWeekResponseCache struct {
	mu      sync.Mutex
	entries map[string]planWeekCacheEntry
}

func (c *planWeekResponseCache) get(key, version string, now time.Time) (planWeekCacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok || entry.version != version || now.Sub(entry.at) >= planWeekCacheMaxAge || now.Before(entry.at) {
		return planWeekCacheEntry{}, false
	}
	return entry, true
}

func (c *planWeekResponseCache) put(key string, entry planWeekCacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]planWeekCacheEntry{}
	}
	if len(c.entries) >= planWeekCacheMaxEntries {

		for k, e := range c.entries {
			if entry.at.Sub(e.at) >= planWeekCacheMaxAge {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= planWeekCacheMaxEntries {
			c.entries = map[string]planWeekCacheEntry{}
		}
	}
	c.entries[key] = entry
}

func planWeekCacheKey(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
	return hex.EncodeToString(sum[:])
}

func sortedUsernameSetKey(set map[string]struct{}) string {
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

func (s *Service) planWeekDataVersion(ctx context.Context, weekOf string) (string, error) {
	where, args := taskQuerySQL(TaskQuery{PlanOnly: true, PlanWeek: weekOf})
	holidays := "''"
	if monday, next, ok := planWeekBounds(weekOf); ok {
		args = append(args, monday, next)
		holidays = `COALESCE((SELECT md5(string_agg(h.holiday_date::text || '|' || h.country || '|' || h.status || '|' || h.name || '|' || h.updated_at::text, ',' ORDER BY h.holiday_date, h.country))
     FROM admin_holidays h WHERE h.holiday_date >= ` + placeholder(len(args)-1) + `::date AND h.holiday_date < ` + placeholder(len(args)) + `::date), '')`
	}
	var count, exported int64
	var fingerprint, holidayPrint string
	err := s.db.QueryRowContext(ctx, `
WITH w AS (
  SELECT t.legacy_id, t.updated_at
  FROM tasks t
  `+where+`
)
SELECT
  (SELECT count(*) FROM w),
  COALESCE((SELECT md5(string_agg(COALESCE(w.legacy_id, '') || '@' || w.updated_at::text, ',' ORDER BY w.legacy_id, w.updated_at)) FROM w), ''),
  (SELECT count(*) FROM workbench_daily_export_revisions r WHERE r.task_id IN (SELECT w.legacy_id FROM w)),
  `+holidays, args...).Scan(&count, &fingerprint, &exported, &holidayPrint)
	if err != nil {
		return "", err
	}
	return strings.Join([]string{itoa(int(count)), fingerprint, itoa(int(exported)), holidayPrint}, "/"), nil
}

func placeholder(n int) string { return "$" + itoa(n) }

func (s *Service) servePlanWeekCached(w http.ResponseWriter, r *http.Request, key, weekOf string) (version string, served bool) {
	if s.db == nil {
		return "", false
	}
	version, err := s.planWeekDataVersion(r.Context(), weekOf)
	if err != nil {
		return "", false
	}
	if entry, ok := s.planWeekCache.get(key, version, time.Now()); ok {
		etagjson.WriteEncoded(w, r, http.StatusOK, entry.body, entry.etag)
		return version, true
	}
	return version, false
}

func (s *Service) planWeekRespond(w http.ResponseWriter, r *http.Request, key, version string, payload map[string]any) {
	body, etag, err := etagjson.Encode(payload)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if version != "" {
		s.planWeekCache.put(key, planWeekCacheEntry{version: version, body: body, etag: etag, at: time.Now()})
	}
	etagjson.WriteEncoded(w, r, http.StatusOK, body, etag)
}
