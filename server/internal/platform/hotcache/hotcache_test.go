package hotcache

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGetOrLoadHitsUntilTTLExpires(t *testing.T) {
	now := time.Unix(1000, 0)
	c := New[string, int](10*time.Second, 0)
	c.SetClock(func() time.Time { return now })
	calls := 0
	load := func() (int, error) { calls++; return calls, nil }
	if v, _ := c.GetOrLoad("k", "k", load); v != 1 {
		t.Fatalf("first load = %d", v)
	}
	now = now.Add(9 * time.Second)
	if v, _ := c.GetOrLoad("k", "k", load); v != 1 || calls != 1 {
		t.Fatalf("within ttl got %d calls=%d, want cached 1", v, calls)
	}
	now = now.Add(2 * time.Second)
	if v, _ := c.GetOrLoad("k", "k", load); v != 2 || calls != 2 {
		t.Fatalf("after ttl got %d calls=%d, want reload", v, calls)
	}
}

func TestDeleteAndClearForceReload(t *testing.T) {
	c := New[string, int](time.Minute, 0)
	calls := 0
	load := func() (int, error) { calls++; return calls, nil }
	_, _ = c.GetOrLoad("k", "k", load)
	c.Delete("k")
	if v, _ := c.GetOrLoad("k", "k", load); v != 2 {
		t.Fatalf("after delete = %d, want 2", v)
	}
	c.Clear()
	if v, _ := c.GetOrLoad("k", "k", load); v != 3 {
		t.Fatalf("after clear = %d, want 3", v)
	}
}

func TestZeroTTLDisablesCache(t *testing.T) {
	c := New[string, int](0, 0)
	calls := 0
	for i := 0; i < 3; i++ {
		_, _ = c.GetOrLoad("k", "k", func() (int, error) { calls++; return calls, nil })
	}
	if calls != 3 {
		t.Fatalf("calls = %d, want 3 with ttl=0", calls)
	}
}

func TestErrorsAreNotCached(t *testing.T) {
	c := New[string, int](time.Minute, 0)
	boom := errors.New("boom")
	if _, err := c.GetOrLoad("k", "k", func() (int, error) { return 0, boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if v, err := c.GetOrLoad("k", "k", func() (int, error) { return 7, nil }); err != nil || v != 7 {
		t.Fatalf("after error got %d %v, want fresh 7", v, err)
	}
}

func TestConcurrentLoadsShareOneCall(t *testing.T) {
	c := New[string, int](time.Minute, 0)
	var calls atomic.Int32
	release := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = c.GetOrLoad("k", "k", func() (int, error) {
				calls.Add(1)
				<-release
				return 1, nil
			})
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
}

func TestInvalidateDuringLoadDoesNotStoreStaleValue(t *testing.T) {
	c := New[string, int](time.Minute, 0)
	_, _ = c.GetOrLoad("k", "k", func() (int, error) {
		c.Clear()
		return 1, nil
	})
	if _, ok := c.Get("k"); ok {
		t.Fatal("value loaded before invalidation must not be cached")
	}
}

func TestEnvDuration(t *testing.T) {
	t.Setenv("HOTCACHE_TEST_MS", "1500")
	if got := EnvDuration("HOTCACHE_TEST_MS", time.Second); got != 1500*time.Millisecond {
		t.Fatalf("got %v", got)
	}
	t.Setenv("HOTCACHE_TEST_MS", "0")
	if got := EnvDuration("HOTCACHE_TEST_MS", time.Second); got != 0 {
		t.Fatalf("got %v, want 0", got)
	}
	t.Setenv("HOTCACHE_TEST_MS", "bad")
	if got := EnvDuration("HOTCACHE_TEST_MS", time.Second); got != time.Second {
		t.Fatalf("got %v, want default", got)
	}
}

func TestCacheTTLOffInTestsUnlessEnvSet(t *testing.T) {
	t.Setenv("HOTCACHE_TTL_TEST_MS", "")
	if got := CacheTTL("HOTCACHE_TTL_TEST_MS", time.Second); got != 0 {
		t.Fatalf("got %v, want 0 inside go test", got)
	}
	t.Setenv("HOTCACHE_TTL_TEST_MS", "2500")
	if got := CacheTTL("HOTCACHE_TTL_TEST_MS", time.Second); got != 2500*time.Millisecond {
		t.Fatalf("got %v, want explicit env", got)
	}
}
