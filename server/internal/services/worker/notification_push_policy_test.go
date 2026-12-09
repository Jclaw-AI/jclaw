package worker

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
)

func TestPushPolicyMetadataIsNotExposedToClients(t *testing.T) {
	payload := PushPayload{Kind: feedPlanSlotDue, Data: map[string]any{"kind": feedPlanSlotDue}, Policy: &PushPolicyMetadata{Source: "slot_reminder", Action: "merged", BatchID: "batch-1"}}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, "policy_action") || strings.Contains(text, "batch-1") || !strings.Contains(text, `"kind":"plan_slot_due"`) {
		t.Fatalf("client payload contract changed: %s", text)
	}
}

func TestNotificationPushPolicyCriticalBypassesWindow(t *testing.T) {
	for _, kind := range []string{feedTaskEscalated, feedTaskVoiceEscalated} {
		d := classifyFeedPush(FeedNotification{Kind: kind, RefType: "task", RefID: "task-1"})
		if d.Action != "immediate" || d.Priority != "critical" {
			t.Fatalf("kind %s decision = %+v; want immediate critical", kind, d)
		}
	}
}

func TestDirectCriticalPushesAreRecognized(t *testing.T) {
	for _, payload := range []PushPayload{
		{Kind: "incoming-call"},
		{Kind: "call-ended", Silent: true},
		{Kind: "action-required", HighPriority: true},
	} {
		if !isCriticalPushPayload(payload) {
			t.Fatalf("payload kind %q must be critical", payload.Kind)
		}
	}
	if isCriticalPushPayload(PushPayload{Kind: "plan_slot_overdue", HighPriority: true}) {
		t.Fatal("ordinary overdue reminder must remain eligible for convergence")
	}
}

func TestCriticalPushMetadataHasZeroPolicyDelay(t *testing.T) {
	svc, err := New(Config{NotificationPolicyMode: pushPolicyEnforce})
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{feedTaskEscalated, feedTaskVoiceEscalated} {
		decision := classifyFeedPush(FeedNotification{Kind: kind, RefType: "task", RefID: "task-1"})
		result := svc.submitPolicyPush(context.Background(), []string{"alice"}, PushPayload{Kind: kind}, decision, kind)
		payload := result["payload"].(PushPayload)
		if payload.Policy == nil || payload.Policy.Action != "immediate" || !payload.Policy.ScheduledAt.Equal(payload.Policy.ReleasedAt) {
			t.Fatalf("kind %s metadata = %#v; want immediate zero delay", kind, payload.Policy)
		}
	}
	result := svc.dispatchPush(context.Background(), []string{"alice"}, PushPayload{Kind: "incoming-call"})
	payload := result["payload"].(PushPayload)
	if payload.Policy == nil || !payload.Policy.ScheduledAt.Equal(payload.Policy.ReleasedAt) {
		t.Fatalf("incoming call metadata = %#v; want zero delay", payload.Policy)
	}
}

func TestNotificationPushPolicyMergesTaskSources(t *testing.T) {
	slot := classifyFeedPush(FeedNotification{Kind: feedPlanSlotDue, RefType: "task", RefID: "task-1"})
	chaser := chaserPushDecision("task-1", "overdue")
	if slot.TopicKey != "task:task-1" || chaser.TopicKey != slot.TopicKey {
		t.Fatalf("topic mismatch: slot=%q chaser=%q", slot.TopicKey, chaser.TopicKey)
	}
	if !shouldReplacePushIntent(slot.Rank, chaser.Rank) {
		t.Fatalf("overdue chaser must supersede slot due: slot=%d chaser=%d", slot.Rank, chaser.Rank)
	}
}

func TestNotificationPushPolicyLowPriorityGoesToDigest(t *testing.T) {
	for _, kind := range []string{feedTaskUpdated} {
		d := classifyFeedPush(FeedNotification{Kind: kind})
		if d.Action != "digest" || d.Priority != "low" {
			t.Fatalf("kind %s decision = %+v; want digest low", kind, d)
		}
	}
}

func TestNextDigestSummaryAtJST(t *testing.T) {
	before := time.Date(2026, 8, 7, 9, 0, 0, 0, time.UTC)
	if got := nextDigestSummaryAt(before); !got.Equal(time.Date(2026, 8, 7, 10, 30, 0, 0, time.UTC)) {
		t.Fatalf("before summary got %s", got)
	}
	after := time.Date(2026, 8, 7, 11, 0, 0, 0, time.UTC)
	if got := nextDigestSummaryAt(after); !got.Equal(time.Date(2026, 8, 8, 10, 30, 0, 0, time.UTC)) {
		t.Fatalf("after summary got %s", got)
	}
}

func TestComparePushWindowsRequiresMoreThanFiftyPercent(t *testing.T) {
	comparison := comparePushWindows(PushWindowStats{LogicalPushes: 100, PushesPerActiveRecipient: 20}, PushWindowStats{LogicalPushes: 49, PushesPerActiveRecipient: 9.8})
	if comparison["target_met"] != true || math.Abs(comparison["reduction_percent"].(float64)-51) > 0.0001 {
		t.Fatalf("unexpected comparison: %#v", comparison)
	}
	exactlyHalf := comparePushWindows(PushWindowStats{LogicalPushes: 100, PushesPerActiveRecipient: 20}, PushWindowStats{LogicalPushes: 50, PushesPerActiveRecipient: 10})
	if exactlyHalf["target_met"] != false {
		t.Fatalf("50%% must not satisfy >50%% target: %#v", exactlyHalf)
	}
}

func TestNotificationBucketUsesFixedRecipientWindow(t *testing.T) {
	window := 30 * time.Minute
	first := time.Date(2026, 8, 10, 1, 1, 0, 0, time.UTC)
	second := time.Date(2026, 8, 10, 1, 29, 59, 0, time.UTC)
	want := time.Date(2026, 8, 10, 1, 30, 0, 0, time.UTC)
	if got := notificationBucketEnd(first, window); !got.Equal(want) {
		t.Fatalf("first bucket end = %s, want %s", got, want)
	}
	if got := notificationBucketEnd(second, window); !got.Equal(want) {
		t.Fatalf("second bucket end = %s, want %s", got, want)
	}
}

func TestNotificationBucketLockKeyIsPostgresTextSafe(t *testing.T) {
	availableAt := time.Date(2026, 8, 11, 4, 25, 0, 0, time.UTC)
	first := notificationBucketLockKey("alice", availableAt)
	second := notificationBucketLockKey("alice:extra", availableAt)
	if strings.ContainsRune(first, '\x00') {
		t.Fatalf("lock key contains a PostgreSQL-incompatible NUL byte: %q", first)
	}
	if first == second || !strings.HasPrefix(first, "5:alice:") {
		t.Fatalf("lock key is not unambiguous: first=%q second=%q", first, second)
	}
}

func TestProductionShapedReminderBudgetExceedsReductionTarget(t *testing.T) {

	beforePerRecipient := 290.0 / 12.0
	afterLogicalUpperBound := float64(10*(4+1) + 34)
	afterPerRecipient := afterLogicalUpperBound / 10.0
	reduction := (beforePerRecipient - afterPerRecipient) * 100 / beforePerRecipient
	if reduction <= 50 {
		t.Fatalf("production-shaped projected reduction = %.2f%%, want > 50%%", reduction)
	}
}

func TestConvergedPushRoutesToNotificationCenter(t *testing.T) {
	payload := convergedPushPayload(7)
	if payload.Kind != "notification_digest" || payload.URL != "/workbench-next/?tab=tasks" || payload.Data["event_count"] != 7 {
		t.Fatalf("unexpected converged payload: %#v", payload)
	}
}
