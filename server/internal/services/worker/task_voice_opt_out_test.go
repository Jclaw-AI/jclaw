package worker

import (
	"context"
	"testing"
	"time"
)

func TestTaskVoiceRemindersDisabledFlag(t *testing.T) {
	cases := []struct {
		name string
		meta map[string]any
		want bool
	}{
		{"nil metadata", nil, false},
		{"absent", map[string]any{"source": "web"}, false},
		{"true bool", map[string]any{"voice_reminders_disabled": true}, true},
		{"true string", map[string]any{"voice_reminders_disabled": "true"}, true},
		{"false bool", map[string]any{"voice_reminders_disabled": false}, false},
		{"false string", map[string]any{"voice_reminders_disabled": "false"}, false},
	}
	for _, c := range cases {
		got := taskVoiceRemindersDisabled(TaskRecord{Metadata: c.meta})
		if got != c.want {
			t.Errorf("%s: taskVoiceRemindersDisabled = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestScheduleTaskVoiceRemindersHonorsOptOut(t *testing.T) {
	svc := &Service{}
	svc.config.TaskVoiceEnabled = true
	svc.config.DueSoonCallEnabled = true
	svc.config.DueSoonCallBefore = 5 * time.Minute
	store := newMemoryTaskVoiceReminderStore()
	svc.voiceReminders = store

	now := time.Now().UTC()
	planTask := TaskRecord{
		ID:       "task-plan-1",
		Status:   "open",
		Creator:  "aki",
		Assignee: "han",
		DueAt:    now.Add(time.Hour).Format(time.RFC3339),
		Metadata: map[string]any{
			"assignees":   []any{"han"},
			"plan_kind":   "initiative",
			"plan_status": "approved",
		},
	}

	if err := svc.scheduleTaskVoiceReminders(context.Background(), planTask, now); err != nil {
		t.Fatalf("baseline schedule: %v", err)
	}
	if len(store.rows) == 0 {
		t.Fatal("baseline: approved plan item should have scheduled a due_soon reminder (否则本测试无意义)")
	}

	store.rows = map[string]TaskVoiceReminder{}
	planTask.Metadata["voice_reminders_disabled"] = true
	if err := svc.scheduleTaskVoiceReminders(context.Background(), planTask, now); err != nil {
		t.Fatalf("opt-out schedule: %v", err)
	}
	if len(store.rows) != 0 {
		t.Fatalf("voice_reminders_disabled=true 时不该排任何外呼, got %d", len(store.rows))
	}
}
