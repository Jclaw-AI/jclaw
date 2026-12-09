package orgscope

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/hotcache"
)

func TestDirectoryCacheHitInvalidateAndTTL(t *testing.T) {
	directoryCache.SetTTL(30 * time.Second)
	directoryCache.Clear()
	now := time.Unix(90_000, 0)
	directoryCache.SetClock(func() time.Time { return now })
	calls := 0
	orig := loadDirectory
	loadDirectory = func(ctx context.Context, db *sql.DB) (map[string]Employee, error) {
		calls++
		return map[string]Employee{"alice": {Username: "alice", ReportsTo: "boss", Timezone: string(rune('0' + calls))}}, nil
	}
	t.Cleanup(func() {
		loadDirectory = orig
		directoryCache.SetClock(time.Now)
		directoryCache.SetTTL(0)
		directoryCache.Clear()
	})
	db := &sql.DB{}
	ctx := context.Background()

	first, err := Directory(ctx, db)
	if err != nil || calls != 1 || first["alice"].Timezone != "1" {
		t.Fatalf("first = %+v err=%v calls=%d", first, err, calls)
	}

	first["alice"] = Employee{Username: "alice", ReportsTo: "tampered"}
	delete(first, "alice")
	second, _ := Directory(ctx, db)
	if calls != 1 {
		t.Fatalf("second call should hit cache, calls=%d", calls)
	}
	if second["alice"].ReportsTo != "boss" {
		t.Fatalf("cache polluted by caller mutation: %+v", second)
	}

	hotcache.NotifyLocalWrite()
	if _, _ = Directory(ctx, db); calls != 1 {
		t.Fatalf("local write should not flush directory cache, calls=%d", calls)
	}

	InvalidateDirectory()
	if third, _ := Directory(ctx, db); calls != 2 || third["alice"].Timezone != "2" {
		t.Fatalf("after InvalidateDirectory calls=%d got=%+v, want reload", calls, third)
	}
	directoryCache.Clear()
	if _, _ = Directory(ctx, db); calls != 3 {
		t.Fatalf("after clear calls=%d, want 3", calls)
	}

	now = now.Add(29 * time.Second)
	if _, _ = Directory(ctx, db); calls != 3 {
		t.Fatalf("within ttl calls=%d, want hit", calls)
	}
	now = now.Add(time.Second)
	if _, _ = Directory(ctx, db); calls != 4 {
		t.Fatalf("after ttl calls=%d, want reload", calls)
	}

	if _, _ = Directory(ctx, &sql.DB{}); calls != 5 {
		t.Fatalf("other db calls=%d, want own load", calls)
	}
}

func TestDirectoryCacheOffByDefaultInTestsAndErrorsNotCached(t *testing.T) {
	if directoryCache.TTL() != 0 {
		t.Fatalf("go test 里名册缓存应默认关闭,TTL=%v", directoryCache.TTL())
	}
	directoryCache.SetTTL(30 * time.Second)
	directoryCache.Clear()
	calls := 0
	orig := loadDirectory
	loadDirectory = func(ctx context.Context, db *sql.DB) (map[string]Employee, error) {
		calls++
		if calls == 1 {
			return nil, context.DeadlineExceeded
		}
		return map[string]Employee{}, nil
	}
	t.Cleanup(func() { loadDirectory = orig; directoryCache.SetTTL(0); directoryCache.Clear() })
	db := &sql.DB{}
	if _, err := Directory(context.Background(), db); err == nil {
		t.Fatal("want error")
	}
	if _, err := Directory(context.Background(), db); err != nil || calls != 2 {
		t.Fatalf("error must not be cached: err=%v calls=%d", err, calls)
	}
}
