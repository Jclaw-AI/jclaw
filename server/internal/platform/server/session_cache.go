package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/sessionstate"
)

const (
	sessionValidCacheTTL = 15 * time.Second
	sessionTouchInterval = 5 * time.Minute
	sessionTouchTimeout  = 3 * time.Second
)

type sessionValidEntry struct {
	at time.Time
}

type sessionTouchEntry struct {
	at        time.Time
	expiresAt time.Time
}

type sessionStateCache struct {
	mu       sync.Mutex
	valid    map[string]sessionValidEntry
	touched  map[string]sessionTouchEntry
	inFlight map[string]bool
}

func newSessionStateCache() *sessionStateCache {
	return &sessionStateCache{
		valid:    map[string]sessionValidEntry{},
		touched:  map[string]sessionTouchEntry{},
		inFlight: map[string]bool{},
	}
}

func sessionCacheKey(username, platform, deviceID, sessionID string) string {
	return strings.Join([]string{strings.ToLower(strings.TrimSpace(username)), strings.TrimSpace(platform), strings.TrimSpace(deviceID), strings.TrimSpace(sessionID)}, "\x00")
}

func (c *sessionStateCache) validRecently(key string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.valid[key]
	return ok && now.Sub(entry.at) < sessionValidCacheTTL
}

func (c *sessionStateCache) rememberValid(key string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.valid) > 20000 {
		for k, v := range c.valid {
			if now.Sub(v.at) >= sessionValidCacheTTL {
				delete(c.valid, k)
			}
		}
	}
	c.valid[key] = sessionValidEntry{at: now}
}

func (c *sessionStateCache) forget(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.valid, key)
}

func (c *sessionStateCache) claimTouch(key string, expiresAt, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inFlight[key] {
		return false
	}
	if entry, ok := c.touched[key]; ok && now.Sub(entry.at) < sessionTouchInterval && !expiresAt.After(entry.expiresAt.Add(sessionTouchInterval)) {
		return false
	}
	c.inFlight[key] = true
	return true
}

func (c *sessionStateCache) finishTouch(key string, expiresAt, now time.Time, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.inFlight, key)
	if !ok {
		return
	}
	if len(c.touched) > 20000 {
		for k, v := range c.touched {
			if now.Sub(v.at) >= sessionTouchInterval {
				delete(c.touched, k)
			}
		}
	}
	c.touched[key] = sessionTouchEntry{at: now, expiresAt: expiresAt}
}

func (s *Server) sessionCache() *sessionStateCache {
	s.sessionCacheOnce.Do(func() { s.sessionStates = newSessionStateCache() })
	return s.sessionStates
}

func (s *Server) touchSessionAsync(username, platform, deviceID, sessionID string, expiresAt time.Time) {
	if s.authzDB == nil {
		return
	}
	cache := s.sessionCache()
	key := sessionCacheKey(username, platform, deviceID, sessionID)
	if !cache.claimTouch(key, expiresAt, time.Now()) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sessionTouchTimeout)
		defer cancel()
		err := sessionstate.Touch(ctx, s.authzDB, username, platform, deviceID, sessionID, expiresAt)
		if err != nil {
			log.Printf("[core-session] touch user=%s: %v", strings.ToLower(strings.TrimSpace(username)), err)
		}
		cache.finishTouch(key, expiresAt, time.Now(), err == nil)
	}()
}

func addServerTiming(w http.ResponseWriter, name string, d time.Duration) {
	w.Header().Add("Server-Timing", fmt.Sprintf("%s;dur=%.1f", name, float64(d.Microseconds())/1000))
}
