package kv

import (
	"context"
	"testing"
	"time"
)

func TestMemoryLimiter(t *testing.T) {
	m := NewMemory()
	now := time.Unix(1000, 0)
	m.now = func() time.Time { return now }
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if ok, _ := m.Allow(ctx, "k", 3, time.Minute); !ok {
			t.Fatalf("attempt %d blocked", i+1)
		}
	}
	if ok, _ := m.Allow(ctx, "k", 3, time.Minute); ok {
		t.Fatal("4th attempt allowed")
	}
	now = now.Add(61 * time.Second)
	if ok, _ := m.Allow(ctx, "k", 3, time.Minute); !ok {
		t.Fatal("window did not reset")
	}
	_ = m.Reset(ctx, "k")
	if len(m.entries) != 0 {
		t.Fatal("reset failed")
	}
}
