package server

import (
	"testing"
	"time"
)

func TestSessionStateCacheValidTTL(t *testing.T) {
	c := newSessionStateCache()
	key := sessionCacheKey("Aki", "ios", "dev-1", "s-1")
	now := time.Now()
	if c.validRecently(key, now) {
		t.Fatal("empty cache must not report valid")
	}
	c.rememberValid(key, now)
	if !c.validRecently(key, now.Add(sessionValidCacheTTL-time.Second)) {
		t.Fatal("a valid session is trusted for the cache TTL")
	}
	if c.validRecently(key, now.Add(sessionValidCacheTTL)) {
		t.Fatal("after the TTL the database must be asked again")
	}
	c.rememberValid(key, now)
	c.forget(key)
	if c.validRecently(key, now) {
		t.Fatal("forget drops the entry")
	}
}

func TestSessionStateCacheTouchThrottle(t *testing.T) {
	c := newSessionStateCache()
	key := sessionCacheKey("aki", "ios", "dev-1", "s-1")
	now := time.Now()
	exp := now.Add(30 * 24 * time.Hour)
	if !c.claimTouch(key, exp, now) {
		t.Fatal("first touch must write")
	}
	if c.claimTouch(key, exp, now) {
		t.Fatal("a touch already in flight is not repeated")
	}
	c.finishTouch(key, exp, now, true)
	if c.claimTouch(key, exp.Add(time.Minute), now.Add(time.Minute)) {
		t.Fatal("within the interval a slightly later expiry is not rewritten")
	}
	if !c.claimTouch(key, exp.Add(sessionTouchInterval+time.Minute), now.Add(time.Minute)) {
		t.Fatal("an expiry far past the written one is written at once")
	}
	c.finishTouch(key, exp, now, false)
	if !c.claimTouch(key, exp, now.Add(sessionTouchInterval)) {
		t.Fatal("after the interval the row is written again")
	}
}
