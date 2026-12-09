package call

import (
	"context"
	"testing"
	"time"
)

func TestTTLCacheHitExpireInvalidate(t *testing.T) {
	c := newTTLCache(50*time.Millisecond, 8)
	if _, hit := c.get("k"); hit {
		t.Fatal("空缓存不该命中")
	}
	c.set("k", map[string]any{"v": 1})
	if p, hit := c.get("k"); !hit || p["v"] != 1 {
		t.Fatalf("应命中: hit=%v p=%v", hit, p)
	}

	c.invalidate("k")
	if _, hit := c.get("k"); hit {
		t.Fatal("invalidate 后不该命中")
	}

	c.set("k", map[string]any{"v": 2})
	time.Sleep(60 * time.Millisecond)
	if _, hit := c.get("k"); hit {
		t.Fatal("过期后不该命中")
	}
}

func TestTTLCacheCapacityGuard(t *testing.T) {
	c := newTTLCache(time.Minute, 4)
	for _, k := range []string{"a", "b", "c", "d", "e", "f"} {
		c.set(k, map[string]any{"k": k})
	}

	if n := len(c.entries); n > 4 {
		t.Fatalf("容量保护失效: %d > 4", n)
	}
}

func TestInvalidateIncoming(t *testing.T) {
	s := &Service{}
	s.invalidateIncoming("alice")
	s.incomingCache = newTTLCache(time.Minute, 8)
	s.incomingCache.set("incoming|alice", map[string]any{"calls": []any{}})
	s.invalidateIncoming("Alice")
	if _, hit := s.incomingCache.get("incoming|alice"); hit {
		t.Fatal("invalidateIncoming 后不该命中")
	}
}

func TestDispatchPwaCallEventInvalidatesRecipientsIncomingCache(t *testing.T) {
	s := &Service{incomingCache: newTTLCache(time.Minute, 8)}
	s.incomingCache.set("incoming|zhouwen", map[string]any{"calls": []any{map[string]any{"call_session_id": "c1"}}})
	s.incomingCache.set("incoming|other", map[string]any{"calls": []any{}})
	s.dispatchPwaCallEvent(context.Background(), []string{"kimura", "ZhouWen"}, map[string]any{"kind": "call-ended", "call_session_id": "c1"})
	if _, hit := s.incomingCache.get("incoming|zhouwen"); hit {
		t.Fatal("call-ended must invalidate the recipient's cached incoming list")
	}
	if _, hit := s.incomingCache.get("incoming|other"); !hit {
		t.Fatal("non-recipients must keep their cache")
	}
}
