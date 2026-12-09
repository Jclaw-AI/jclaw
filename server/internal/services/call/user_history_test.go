package call

import (
	"context"
	"testing"
	"time"
)

func TestMemoryListUserHistory(t *testing.T) {
	store := NewMemoryCallStore()
	ctx := context.Background()
	now := time.Now().UTC()

	if _, err := store.UpsertHistory(ctx, CallHistorySession{
		ID: "c1", ChannelID: "ch1", InitiatorUsername: "alice",
		JoinedUsernames: []string{"alice", "bob"}, StartedAt: now.Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("upsert c1: %v", err)
	}

	if _, err := store.UpsertHistory(ctx, CallHistorySession{
		ID: "c2", ChannelID: "ch2", InitiatorUsername: "carol",
		InvitedUsernames: []string{"bob"}, StartedAt: now.Add(-time.Hour).Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("upsert c2: %v", err)
	}

	bob, total, err := store.ListUserHistory(ctx, "bob", 10)
	if err != nil {
		t.Fatalf("list bob: %v", err)
	}
	if total != 2 || len(bob) != 2 {
		t.Fatalf("bob should see 2 calls, got total=%d len=%d", total, len(bob))
	}

	alice, total, err := store.ListUserHistory(ctx, "alice", 10)
	if err != nil {
		t.Fatalf("list alice: %v", err)
	}
	if total != 1 || len(alice) != 1 || alice[0].ID != "c1" {
		t.Fatalf("alice should see only c1, got %#v", alice)
	}

	dave, total, err := store.ListUserHistory(ctx, "dave", 10)
	if err != nil {
		t.Fatalf("list dave: %v", err)
	}
	if total != 0 || len(dave) != 0 {
		t.Fatalf("dave should see no calls, got %#v", dave)
	}
}
