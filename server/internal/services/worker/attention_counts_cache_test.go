package worker

import (
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/hotcache"
)

func TestCachedAttentionCountsHitInvalidateAndGeneration(t *testing.T) {
	attentionCountsCache.SetTTL(30 * time.Second)
	attentionCountsCache.Clear()
	now := time.Unix(50_000, 0)
	attentionCountsCache.SetClock(func() time.Time { return now })
	calls := 0
	orig := loadAttentionCounts
	loadAttentionCounts = func(s *Service, username string) attentionCounts {
		calls++
		return attentionCounts{Total: calls, Badge: calls}
	}
	t.Cleanup(func() {
		loadAttentionCounts = orig
		attentionCountsCache.SetClock(time.Now)
		attentionCountsCache.SetTTL(0)
		attentionCountsCache.Clear()
	})

	store := &generationTaskStore{}
	svc := &Service{tasks: store}

	if got := svc.cachedAttentionCountsForUser("Alice"); got.Badge != 1 {
		t.Fatalf("first = %d", got.Badge)
	}
	if got := svc.cachedAttentionCountsForUser("alice"); got.Badge != 1 || calls != 1 {
		t.Fatalf("cached = %d calls=%d, want hit", got.Badge, calls)
	}

	hotcache.NotifyLocalWrite()
	if got := svc.cachedAttentionCountsForUser("alice"); got.Badge != 2 {
		t.Fatalf("after local write = %d, want recompute", got.Badge)
	}

	store.gen.Add(1)
	if got := svc.cachedAttentionCountsForUser("alice"); got.Badge != 3 {
		t.Fatalf("after task generation bump = %d, want recompute", got.Badge)
	}

	now = now.Add(30 * time.Second)
	if got := svc.cachedAttentionCountsForUser("alice"); got.Badge != 4 {
		t.Fatalf("after ttl = %d, want recompute", got.Badge)
	}

	if got := svc.cachedAttentionCountsForUser("bob"); got.Badge != 5 {
		t.Fatalf("bob = %d, want own computation", got.Badge)
	}
}
