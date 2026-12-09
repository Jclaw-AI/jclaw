package call

import (
	"context"
	"testing"
	"time"
)

func TestMemorySweepExpiredMarksAndReturnsOnce(t *testing.T) {
	store := NewMemoryCallStore()
	now := time.Now().UTC()
	ctx := context.Background()

	if _, err := store.Create(ctx, CallInvite{
		CallSessionID: "expired-1", Room: "room-a", Caller: "alice",
		StartedAt: now.Add(-2 * time.Minute), ExpiresAt: now.Add(-30 * time.Second), Status: "ringing",
	}); err != nil {
		t.Fatalf("create expired: %v", err)
	}

	if _, err := store.Create(ctx, CallInvite{
		CallSessionID: "fresh-1", Room: "room-b", Caller: "bob",
		StartedAt: now, ExpiresAt: now.Add(60 * time.Second), Status: "ringing",
	}); err != nil {
		t.Fatalf("create fresh: %v", err)
	}

	swept, err := store.SweepExpired(ctx, now)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if len(swept) != 1 || swept[0].CallSessionID != "expired-1" {
		t.Fatalf("expected only expired-1 swept, got %+v", swept)
	}
	if swept[0].Status != "missed" {
		t.Fatalf("expected swept invite marked missed, got %q", swept[0].Status)
	}
	if swept[0].Caller != "alice" || swept[0].Room != "room-a" {
		t.Fatalf("swept invite missing caller/room for broadcast: %+v", swept[0])
	}

	if again, _ := store.SweepExpired(ctx, now); len(again) != 0 {
		t.Fatalf("expected no re-sweep, got %d", len(again))
	}
}

func TestMemorySweepExpiredEndsStaleAnsweredWithoutMissedReturn(t *testing.T) {
	store := NewMemoryCallStore()
	now := time.Now().UTC()
	ctx := context.Background()
	old := now.Add(-staleAnsweredCallMaxAge - time.Minute)

	if _, err := store.Create(ctx, CallInvite{
		CallSessionID: "answered-old",
		Room:          "room-old",
		ChannelID:     "channel-1",
		Caller:        "alice",
		Participants:  []string{"bob"},
		StartedAt:     old,
		AnsweredAt:    old,
		Status:        "answered",
	}); err != nil {
		t.Fatalf("create stale answered: %v", err)
	}

	swept, err := store.SweepExpired(ctx, now)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if len(swept) != 0 {
		t.Fatalf("stale answered calls should be ended silently, got returned invites: %+v", swept)
	}
	if _, err := store.Create(ctx, CallInvite{
		CallSessionID: "fresh-call",
		Room:          "room-fresh",
		ChannelID:     "channel-1",
		Caller:        "alice",
		Participants:  []string{"bob"},
	}); err != nil {
		t.Fatalf("create after stale answered sweep: %v", err)
	}
}
