package worker

import (
	"testing"
	"time"
)

func TestPromoteBossAssignmentToPlan(t *testing.T) {
	now := time.Date(2026, 9, 10, 3, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		task     TaskRecord
		wantPlan bool
		wantDate string
	}{
		{
			name: "cross-user assignment uses due date",
			task: TaskRecord{
				Creator: "aki", Assignee: "kimura", DueAt: "2026-09-12T18:00:00+09:00",
				Metadata: map[string]any{"creator_authority": "boss", "source": "jclaw-worker-go", "assignees": []string{"kimura"}},
			},
			wantPlan: true,
			wantDate: "2026-09-12",
		},
		{
			name: "cross-user assignment without due date uses today",
			task: TaskRecord{
				Creator: "aki", Assignee: "kimura",
				Metadata: map[string]any{"creator_authority": "boss", "source": "jclaw-worker-go", "assignees": []string{"kimura"}},
			},
			wantPlan: true,
			wantDate: "2026-09-10",
		},
		{
			name: "explicit ordinary assignment never becomes a plan",
			task: TaskRecord{Creator: "aki", Assignee: "kimura", DueAt: "2099-12-31T09:00:00+09:00",
				Metadata: map[string]any{"creator_authority": "boss", "task_mode": "ordinary", "source": "boss-mcp", "assignees": []string{"kimura"}}},
		},

		{
			name: "self assignment stays ordinary",
			task: TaskRecord{
				Creator: "aki", Assignee: "aki",
				Metadata: map[string]any{"creator_authority": "boss", "source": "jclaw-worker-go", "assignees": []string{"aki"}},
			},
		},
		{
			name: "ordinary manager assignment stays ordinary",
			task: TaskRecord{
				Creator: "manager", Assignee: "kimura",
				Metadata: map[string]any{"creator_authority": "normal", "source": "jclaw-worker-go", "assignees": []string{"kimura"}},
			},
		},
		{
			name: "explicit plan metadata is preserved",
			task: TaskRecord{
				Creator: "aki", Assignee: "kimura",
				Metadata: map[string]any{
					"creator_authority": "boss", "source": "self", "assignees": []string{"kimura"},
					"plan_kind": "routine", "plan_status": "draft", "plan_date": "2026-09-15",
				},
			},
			wantPlan: true,
			wantDate: "2026-09-15",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := promoteBossAssignmentToPlan(test.task, now)
			planKind := stringFromAny(got.Metadata["plan_kind"])
			if test.wantPlan && planKind == "" {
				t.Fatalf("plan_kind is empty: %#v", got.Metadata)
			}
			if !test.wantPlan && planKind != "" {
				t.Fatalf("plan_kind=%q, want ordinary task", planKind)
			}
			if test.wantDate != "" && stringFromAny(got.Metadata["plan_date"]) != test.wantDate {
				t.Fatalf("plan_date=%q, want %q", stringFromAny(got.Metadata["plan_date"]), test.wantDate)
			}
		})
	}
}
