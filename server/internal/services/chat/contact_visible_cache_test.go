package chat

import (
	"context"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/hotcache"
)

func TestVisibleContactsCacheHitInvalidateAndTTL(t *testing.T) {
	visibleContactsCache.SetTTL(30 * time.Second)
	visibleContactsCache.Clear()
	now := time.Unix(70_000, 0)
	visibleContactsCache.SetClock(func() time.Time { return now })
	calls := map[string]int{}
	orig := loadVisibleContacts
	loadVisibleContacts = func(ctx context.Context, d *SQLContactDirectory, viewer string) ([]ContactRecord, error) {
		calls[viewer]++
		return []ContactRecord{{Username: "alice", DisplayName: viewer}, {Username: "bob"}}, nil
	}
	t.Cleanup(func() {
		loadVisibleContacts = orig
		visibleContactsCache.SetClock(time.Now)
		visibleContactsCache.SetTTL(0)
		visibleContactsCache.Clear()
	})
	d := &SQLContactDirectory{}
	ctx := context.Background()

	first, err := d.ListVisibleTo(ctx, " Viewer ")
	if err != nil || len(first) != 2 || calls["viewer"] != 1 {
		t.Fatalf("first = %+v err=%v calls=%v", first, err, calls)
	}

	first[0].DisplayName = "tampered"
	first = first[:1]
	second, _ := d.ListVisibleTo(ctx, "viewer")
	if calls["viewer"] != 1 || len(second) != 2 || second[0].DisplayName != "viewer" {
		t.Fatalf("second = %+v calls=%v, want clean cache hit", second, calls)
	}

	if c, ok, _ := d.GetVisibleTo(ctx, "viewer", "bob"); !ok || c.Username != "bob" || calls["viewer"] != 1 {
		t.Fatalf("GetVisibleTo = %+v ok=%v calls=%v", c, ok, calls)
	}

	if _, _ = d.ListVisibleTo(ctx, "other"); calls["other"] != 1 {
		t.Fatalf("other viewer calls=%v", calls)
	}

	hotcache.NotifyLocalWrite()
	if _, _ = d.ListVisibleTo(ctx, "viewer"); calls["viewer"] != 1 {
		t.Fatalf("local write should not flush visible contacts, calls=%v", calls)
	}

	d.InvalidateScopeUsers()
	if _, _ = d.ListVisibleTo(ctx, "viewer"); calls["viewer"] != 2 {
		t.Fatalf("after InvalidateScopeUsers calls=%v, want reload", calls)
	}
	visibleContactsCache.Clear()
	if _, _ = d.ListVisibleTo(ctx, "viewer"); calls["viewer"] != 3 {
		t.Fatalf("after clear calls=%v, want reload", calls)
	}

	now = now.Add(29 * time.Second)
	if _, _ = d.ListVisibleTo(ctx, "viewer"); calls["viewer"] != 3 {
		t.Fatalf("within ttl calls=%v, want hit", calls)
	}
	now = now.Add(time.Second)
	if _, _ = d.ListVisibleTo(ctx, "viewer"); calls["viewer"] != 4 {
		t.Fatalf("after ttl calls=%v, want reload", calls)
	}

	if got, _ := d.ListVisibleTo(ctx, "  "); len(got) != 0 || len(calls) != 2 {
		t.Fatalf("empty viewer got=%v calls=%v", got, calls)
	}
}

func TestVisibleContactsCacheOffByDefaultInTests(t *testing.T) {
	if visibleContactsCache.TTL() != 0 {
		t.Fatalf("go test 里可见同事缓存应默认关闭,TTL=%v", visibleContactsCache.TTL())
	}
}
