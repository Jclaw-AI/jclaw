package etagjson

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func fastpathRequest(etag string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/api/x", nil)
	if etag != "" {
		r.Header.Set("If-None-Match", etag)
	}
	return r
}

func TestVersionCacheFastPath(t *testing.T) {
	now := time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC)
	c := NewVersionCache(10*time.Minute, 0, 16)
	c.SetClock(func() time.Time { return now })

	first := httptest.NewRecorder()
	c.WriteRemembered(first, fastpathRequest(""), http.StatusOK, map[string]any{"a": 1}, "k|alice", "v1", time.Time{})
	if first.Code != http.StatusOK {
		t.Fatalf("first=%d", first.Code)
	}
	etag := first.Header().Get("ETag")

	if _, want, _ := Encode(map[string]any{"a": 1}); etag != want {
		t.Fatalf("etag %q != Encode %q", etag, want)
	}

	w := httptest.NewRecorder()
	if !c.TryNotModified(w, fastpathRequest(etag), "k|alice", "v1") || w.Code != http.StatusNotModified || w.Header().Get("ETag") != etag || w.Body.Len() != 0 {
		t.Fatalf("expected 304 fast path, code=%d", w.Code)
	}

	if c.TryNotModified(httptest.NewRecorder(), fastpathRequest(etag), "k|alice", "v2") {
		t.Fatal("version changed must not 304")
	}

	if c.TryNotModified(httptest.NewRecorder(), fastpathRequest(etag), "k|bob", "v1") {
		t.Fatal("other viewer must not hit")
	}

	for _, inm := range []string{"", `"other"`, "*"} {
		if c.TryNotModified(httptest.NewRecorder(), fastpathRequest(inm), "k|alice", "v1") {
			t.Fatalf("inm %q must not hit", inm)
		}
	}

	if c.TryNotModified(httptest.NewRecorder(), fastpathRequest(etag), "k|alice", "") {
		t.Fatal("empty version must not hit")
	}

	now = now.Add(10 * time.Minute)
	if c.TryNotModified(httptest.NewRecorder(), fastpathRequest(etag), "k|alice", "v1") {
		t.Fatal("expired entry must not hit")
	}
}

func TestVersionCacheValidUntil(t *testing.T) {
	now := time.Date(2026, 10, 26, 8, 59, 0, 0, time.UTC)
	c := NewVersionCache(10*time.Minute, 0, 16)
	c.SetClock(func() time.Time { return now })
	flip := now.Add(time.Minute)
	c.Remember("k", "v", `"e"`, flip)
	if !c.TryNotModified(httptest.NewRecorder(), fastpathRequest(`"e"`), "k", "v") {
		t.Fatal("before flip should hit")
	}
	now = flip
	if c.TryNotModified(httptest.NewRecorder(), fastpathRequest(`"e"`), "k", "v") {
		t.Fatal("at/after flip must recompute")
	}
}

func TestVersionCacheEvictsAtCapacity(t *testing.T) {
	c := NewVersionCache(time.Minute, 0, 2)
	c.Remember("a", "v", `"a"`, time.Time{})
	c.Remember("b", "v", `"b"`, time.Time{})
	c.Remember("c", "v", `"c"`, time.Time{})
	if len(c.entries) > 2 {
		t.Fatalf("entries=%d exceeds cap", len(c.entries))
	}
	if !c.TryNotModified(httptest.NewRecorder(), fastpathRequest(`"c"`), "c", "v") {
		t.Fatal("newest entry must be kept")
	}
}

func TestVersionCacheNilSafe(t *testing.T) {
	var c *VersionCache
	if c.TryNotModified(httptest.NewRecorder(), fastpathRequest(`"e"`), "k", "v") {
		t.Fatal("nil cache must not hit")
	}
	c.Remember("k", "v", `"e"`, time.Time{})
	w := httptest.NewRecorder()
	c.WriteRemembered(w, fastpathRequest(""), http.StatusOK, map[string]any{"x": 1}, "k", "v", time.Time{})
	if w.Code != http.StatusOK {
		t.Fatalf("nil cache write=%d", w.Code)
	}
}

func TestVersionCacheMinStable(t *testing.T) {
	now := time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC)
	c := NewVersionCache(10*time.Minute, time.Minute, 16)
	c.SetClock(func() time.Time { return now })
	c.Remember("k", "v2", `"old"`, time.Time{})
	if c.TryNotModified(httptest.NewRecorder(), fastpathRequest(`"old"`), "k", "v2") {
		t.Fatal("body computed right after version change must not be trusted")
	}
	now = now.Add(30 * time.Second)
	c.Remember("k", "v2", `"old"`, time.Time{})
	if c.TryNotModified(httptest.NewRecorder(), fastpathRequest(`"old"`), "k", "v2") {
		t.Fatal("still inside minStable window")
	}
	now = now.Add(31 * time.Second)
	c.Remember("k", "v2", `"new"`, time.Time{})
	if c.TryNotModified(httptest.NewRecorder(), fastpathRequest(`"old"`), "k", "v2") {
		t.Fatal("stale etag must not hit")
	}
	if !c.TryNotModified(httptest.NewRecorder(), fastpathRequest(`"new"`), "k", "v2") {
		t.Fatal("stable version should hit")
	}

	c.Remember("k", "v3", `"new"`, time.Time{})
	if c.TryNotModified(httptest.NewRecorder(), fastpathRequest(`"new"`), "k", "v3") {
		t.Fatal("version change resets stability window")
	}
}
