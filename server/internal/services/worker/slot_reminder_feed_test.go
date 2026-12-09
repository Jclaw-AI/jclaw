package worker

import (
	"context"
	"testing"
	"time"
)

func TestSlotFeedKindForPhase(t *testing.T) {
	cases := map[string]string{
		"slot-lead":    feedPlanSlotSoon,
		"slot-start":   feedPlanSlotStart,
		"slot-end":     feedPlanSlotDue,
		"slot-postend": feedPlanSlotOverdue,
		"slot-nag":     "",
		"":             "",
	}
	for phase, want := range cases {
		if got := slotFeedKindForPhase(phase); got != want {
			t.Fatalf("slotFeedKindForPhase(%q)=%q want %q", phase, got, want)
		}
	}
}

func TestSlotFeedPushCopyAndPriority(t *testing.T) {

	if _, _, hi := slotFeedPush(feedPlanSlotOverdue, "写周报", "（预计 2H）"); !hi {
		t.Fatal("overdue push should be high priority")
	}
	if _, _, hi := slotFeedPush(feedPlanSlotStart, "写周报", "（预计 2H）"); hi {
		t.Fatal("start push should not be high priority")
	}
	title, body, _ := slotFeedPush(feedPlanSlotStart, "写周报", "（预计 2H）")
	if title == "" || body == "" {
		t.Fatalf("start push copy empty: title=%q body=%q", title, body)
	}

	if !contains(body, "写周报") || !contains(body, "预计 2H") {
		t.Fatalf("start push body missing title/hours: %q", body)
	}
	for _, kind := range []string{feedPlanSlotSoon, feedPlanSlotStart, feedPlanSlotDue, feedPlanSlotOverdue} {
		ti, bo, _ := slotFeedPush(kind, "写周报", "（预计 2H）")
		if hasClockTime(ti + bo) {
			t.Fatalf("kind=%s 文案含钟点: %q %q", kind, ti, bo)
		}
	}
}

func hasClockTime(s string) bool {
	for i := 0; i+4 <= len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' && s[i+1] == ':' && s[i+2] >= '0' && s[i+2] <= '9' {
			return true
		}
		if i+5 <= len(s) && s[i] >= '0' && s[i] <= '9' && s[i+1] >= '0' && s[i+1] <= '9' && s[i+2] == ':' {
			return true
		}
	}
	return false
}

func TestSlotStatusLineNoClock(t *testing.T) {
	for _, phase := range []string{"slot-lead", "slot-start", "slot-end", "slot-postend", "slot-nag"} {
		line := slotStatusLine(slotReminderAction{Phase: phase, PingCount: 1})
		if line == "" || hasClockTime(line) {
			t.Fatalf("phase=%s 状态行为空或含钟点: %q", phase, line)
		}
	}
	if got := slotHoursLabel(map[string]any{"estimate_hours": 2.0}); got != "（预计 2H）" {
		t.Fatalf("hoursLabel=%q want （预计 2H）", got)
	}
	if got := slotHoursLabel(map[string]any{}); got != "" {
		t.Fatalf("无工时应返回空串, got %q", got)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

type fakeWorkerNotifStore struct{ rows []map[string]any }

func (f *fakeWorkerNotifStore) List(_ context.Context) ([]map[string]any, error) { return f.rows, nil }
func (f *fakeWorkerNotifStore) Append(_ context.Context, row map[string]any) error {
	f.rows = append(f.rows, row)
	return nil
}

func TestSlotLeadFiresBeforeStartOnceThenStartAtStart(t *testing.T) {
	store := &fakeWorkerNotifStore{}
	s := &Service{
		config:        Config{SlotReminderEnabled: true, SlotLeadTime: 10 * time.Minute, SlotNagInterval: 30 * time.Minute, SlotPostEndInterval: time.Hour, SlotPostEndWindow: time.Hour},
		notifications: store,
	}
	loc := workerLocalTimeLocation()
	start := time.Date(2026, 7, 16, 10, 0, 0, 0, loc)
	end := start.Add(time.Hour)
	task := map[string]any{
		"id":         "plan-1",
		"plan_kind":  "execute",
		"slot_start": start.UTC().Format(time.RFC3339),
		"slot_end":   end.UTC().Format(time.RFC3339),
	}

	at953 := start.Add(-7 * time.Minute)
	act, ok := s.slotReminderAction(task, at953)
	if !ok || act.Phase != "slot-lead" || act.Kind != "lead-start" {
		t.Fatalf("at start-7m want slot-lead/lead-start, got ok=%v %+v", ok, act)
	}

	_ = store.Append(context.Background(), map[string]any{"task_id": "plan-1", "kind": "lead-start"})
	if _, ok := s.slotReminderAction(task, start.Add(-4*time.Minute)); ok {
		t.Fatal("lead should fire at most once before start")
	}

	if _, ok := s.slotReminderAction(task, start.Add(-20*time.Minute)); ok {
		t.Fatal("should not fire outside the lead window")
	}

	act, ok = s.slotReminderAction(task, start)
	if !ok || act.Phase != "slot-start" {
		t.Fatalf("at start want slot-start, got ok=%v %+v", ok, act)
	}
}

func TestSlotPostEndSkipsItemsCreatedAfterSlotEnd(t *testing.T) {
	s := &Service{
		config:        Config{SlotReminderEnabled: true, SlotNagInterval: 30 * time.Minute, SlotPostEndInterval: time.Hour, SlotPostEndWindow: 2 * time.Hour},
		notifications: &fakeWorkerNotifStore{},
	}
	loc := workerLocalTimeLocation()
	start := time.Date(2026, 10, 14, 10, 0, 0, 0, loc)
	end := start.Add(time.Hour)
	task := func(id string, created time.Time) map[string]any {
		return map[string]any{"id": id, "plan_kind": "execute", "slot_start": start.UTC().Format(time.RFC3339),
			"slot_end": end.UTC().Format(time.RFC3339), "created_at": created.UTC().Format(time.RFC3339)}
	}
	late := task("plan-late", end.Add(5*time.Minute))
	for _, at := range []time.Time{end.Add(10 * time.Minute), end.Add(30 * time.Minute)} {
		if act, ok := s.slotReminderAction(late, at); ok {
			t.Fatalf("时段结束后才建的计划不应发结束 / 超时提醒: %+v", act)
		}
	}
	early := task("plan-early", start.Add(-time.Hour))
	if act, ok := s.slotReminderAction(early, end.Add(30*time.Minute)); !ok || act.Phase != "slot-postend" {
		t.Fatalf("时段前建的计划照常发超时提醒: ok=%v %+v", ok, act)
	}
}
