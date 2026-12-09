package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func TestPresenceAggregatesMultipleSessionsAndExpires(t *testing.T) {
	store := newMemoryPresenceStore()
	p := &presenceService{store: store, ttl: time.Minute, last: map[string]presenceState{}}
	now := time.Now().UTC()
	ctx := context.Background()
	_, _ = store.Put(ctx, presenceSession{Username: "alice", SessionID: "web", State: presenceAway, UpdatedAt: now, ExpiresAt: now.Add(time.Minute)}, time.Minute)
	_, _ = store.Put(ctx, presenceSession{Username: "alice", SessionID: "ios", State: presenceOnline, UpdatedAt: now, ExpiresAt: now.Add(time.Minute)}, time.Minute)
	view, err := p.snapshot(ctx, "Alice")
	if err != nil || view.State != presenceOnline || view.Devices != 2 {
		t.Fatalf("view=%+v err=%v", view, err)
	}
	_, _ = store.Delete(ctx, "alice", "ios")
	view, _ = p.snapshot(ctx, "alice")
	if view.State != presenceAway || view.Devices != 1 {
		t.Fatalf("after ios background view=%+v", view)
	}
	store.mu.Lock()
	session := store.sessions[presenceMemoryKey("alice", "web")]
	session.ExpiresAt = now.Add(-time.Second)
	store.sessions[presenceMemoryKey("alice", "web")] = session
	store.mu.Unlock()
	view, _ = p.snapshot(ctx, "alice")
	if view.State != presenceOffline || view.Devices != 0 {
		t.Fatalf("expired view=%+v", view)
	}
}

func TestPresenceVersionIsMonotonicAcrossClockSkew(t *testing.T) {
	store := newMemoryPresenceStore()
	ctx := context.Background()
	future := time.Now().UTC().Add(time.Hour)
	first, err := store.Put(ctx, presenceSession{Username: "alice", SessionID: "web", State: presenceOnline, UpdatedAt: future, ExpiresAt: future.Add(time.Minute)}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Put(ctx, presenceSession{Username: "alice", SessionID: "web", State: presenceAway, UpdatedAt: future.Add(-2 * time.Hour), ExpiresAt: future.Add(time.Minute)}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if first != 1 || second != 2 {
		t.Fatalf("versions first=%d second=%d, want storage order 1 then 2", first, second)
	}
	p := &presenceService{store: store, ttl: time.Minute, last: map[string]presenceState{}}
	view, err := p.snapshot(ctx, "alice")
	if err != nil || view.Version != second {
		t.Fatalf("snapshot=%+v err=%v, want persisted version %d", view, err, second)
	}
}

func TestPresenceExpiryScannerPublishesOfflineWithoutSnapshotRequest(t *testing.T) {
	received := make(chan map[string]any, 2)
	activity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode event: %v", err)
		}
		received <- body
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))
	defer activity.Close()

	svc := &Service{
		config: Config{EventsURL: activity.URL, InternalEventToken: "token"},
		people: NewFileContactDirectory(""),
	}
	store := newMemoryPresenceStore()
	svc.presence = &presenceService{owner: svc, store: store, ttl: time.Minute, last: map[string]presenceState{}}
	now := time.Now().UTC()
	_, _ = store.Put(context.Background(), presenceSession{
		Username: "alice", SessionID: "web", State: presenceOnline,
		UpdatedAt: now, ExpiresAt: now.Add(time.Minute),
	}, time.Minute)

	svc.presence.sweepExpired(context.Background())
	select {
	case event := <-received:
		t.Fatalf("initial discovery unexpectedly published: %v", event)
	case <-time.After(50 * time.Millisecond):
	}
	store.mu.Lock()
	session := store.sessions[presenceMemoryKey("alice", "web")]
	session.ExpiresAt = now.Add(-time.Second)
	store.sessions[presenceMemoryKey("alice", "web")] = session
	beforeVersion := store.versions["alice"]
	store.mu.Unlock()
	svc.presence.sweepExpired(context.Background())
	select {
	case event := <-received:
		payload, _ := event["payload"].(map[string]any)
		if event["kind"] != "presence.changed" || payload["username"] != "alice" || payload["state"] != string(presenceOffline) {
			t.Fatalf("event=%v", event)
		}
		if version, _ := payload["version"].(float64); int64(version) <= beforeVersion {
			t.Fatalf("expiry version=%v, want greater than %d", payload["version"], beforeVersion)
		}
	case <-time.After(time.Second):
		t.Fatal("expiry scanner did not publish offline")
	}
}

func TestPresenceRedisConfigurationIsDedicated(t *testing.T) {
	t.Setenv("JCLAW_PRESENCE_REDIS_ADDR", "")
	t.Setenv("JCLAW_PRESENCE_REDIS_URL", "")
	t.Setenv("JCLAW_ASSISTANT_CACHE_REDIS_ADDR", "stale-assistant:6379")
	t.Setenv("JCLAW_ASSISTANT_CACHE_REDIS_URL", "redis://stale-assistant:6379/1")
	t.Setenv("REDIS_ADDR", "shared-redis:6379")
	t.Setenv("REDIS_URL", "redis://shared-redis:6379/2")

	config := ConfigFromEnv()
	if config.PresenceRedisAddr != "" || config.PresenceRedisURL != "" {
		t.Fatalf("presence inherited unrelated Redis configuration: addr=%q url=%q", config.PresenceRedisAddr, config.PresenceRedisURL)
	}
	if _, ok := newPresenceService(nil, config).store.(*memoryPresenceStore); !ok {
		t.Fatalf("presence store = %T, want in-memory store without dedicated Redis", newPresenceService(nil, config).store)
	}

	t.Setenv("JCLAW_PRESENCE_REDIS_URL", "redis://presence-redis:6380/3")
	config = ConfigFromEnv()
	service := newPresenceService(nil, config)
	store, ok := service.store.(*redisPresenceStore)
	if !ok {
		t.Fatalf("presence store = %T, want Redis store with dedicated Redis URL", service.store)
	}
	if store.client.addr != "presence-redis:6380" || store.client.db != 3 {
		t.Fatalf("presence Redis client = addr %q db %d, want presence-redis:6380 db 3", store.client.addr, store.client.db)
	}
}

func TestPresenceHeartbeatUsesAuthenticatedUsernameNotBody(t *testing.T) {
	svc := &Service{people: NewFileContactDirectory("")}
	svc.presence = &presenceService{owner: svc, store: newMemoryPresenceStore(), ttl: time.Minute, last: map[string]presenceState{}}
	req := httptest.NewRequest(http.MethodPost, "/api/presence/heartbeat", strings.NewReader(`{"state":"online","username":"bob","device_id":"web-1"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-JClaw-Username", "alice")
	res := httptest.NewRecorder()
	svc.handlePresenceHeartbeat(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	var body map[string]any
	_ = json.Unmarshal(res.Body.Bytes(), &body)
	presence, _ := body["presence"].(map[string]any)
	if presence["username"] != "alice" || presence["state"] != "online" {
		t.Fatalf("presence=%v", presence)
	}
	bob, _ := svc.presence.snapshot(context.Background(), "bob")
	if bob.State != presenceOffline {
		t.Fatalf("spoofed bob state=%s", bob.State)
	}
}

func TestPresenceRejectsInvalidState(t *testing.T) {
	svc := &Service{people: NewFileContactDirectory("")}
	svc.presence = &presenceService{owner: svc, store: newMemoryPresenceStore(), ttl: time.Minute, last: map[string]presenceState{}}
	req := httptest.NewRequest(http.MethodPost, "/api/presence/state", strings.NewReader(`{"state":"busy","device_id":"web-1"}`))
	req.Header.Set("X-JClaw-Username", "alice")
	res := httptest.NewRecorder()
	svc.handlePresenceState(res, req)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestPresenceSessionIDSeparatesClientInstancesWithinLoginSession(t *testing.T) {
	identity := requestauth.Identity{SessionID: "login-session", ClientPlatform: "web"}
	first := presenceSessionID(identity, map[string]any{"device_id": "tab-one"})
	second := presenceSessionID(identity, map[string]any{"device_id": "tab-two"})
	if first == second || first == "" || second == "" {
		t.Fatalf("client instances must have distinct presence sessions: %q %q", first, second)
	}
}
