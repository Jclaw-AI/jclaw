package worker

import (
	"context"
	"path/filepath"
	"testing"
)

func TestOrdinaryAssignmentDedupePreservesModeAndRequestedFields(t *testing.T) {
	for _, tc := range []struct {
		name       string
		metadata   map[string]any
		title, due string
		duplicate  bool
	}{
		{"old plan", map[string]any{"plan_kind": "initiative"}, "new task", "2099-12-31T09:00:00+09:00", false},
		{"different title", map[string]any{"task_mode": "ordinary"}, "other task", "2099-12-31T09:00:00+09:00", false},
		{"different deadline", map[string]any{"task_mode": "ordinary"}, "new task", "2099-12-30T09:00:00+09:00", false},
		{"same instant different offset", map[string]any{"task_mode": "ordinary"}, "new task", "2099-12-31T00:00:00Z", true},
		{"same ordinary request", map[string]any{"task_mode": "ordinary"}, "new task", "2099-12-31T09:00:00+09:00", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewFileTaskStore(filepath.Join(t.TempDir(), "tasks.json"))
			_, err := store.Create(context.Background(), TaskRecord{Title: tc.title, Description: "same description", Creator: "boss", Assignee: "alice", DueAt: tc.due, Metadata: tc.metadata})
			if err != nil {
				t.Fatal(err)
			}
			svc := &Service{tasks: store}
			_, got := svc.findRecentDuplicateTask(context.Background(), TaskRecord{Title: "new task", Description: "same description", Creator: "boss", Assignee: "alice", DueAt: "2099-12-31T09:00:00+09:00", Metadata: map[string]any{"task_mode": "ordinary"}})
			if got != tc.duplicate {
				t.Fatalf("duplicate=%t want=%t", got, tc.duplicate)
			}
		})
	}
}

func TestAssignmentDedupeSeparatesExplicitModesAndMCPRequests(t *testing.T) {
	for _, tc := range []struct {
		name                string
		existing, requested map[string]any
		duplicate           bool
	}{
		{"ordinary then plan without keys", map[string]any{"task_mode": "ordinary"}, map[string]any{"plan_kind": "initiative"}, false},
		{"ordinary then plan with distinct keys", map[string]any{"task_mode": "ordinary", "mcp_idempotency_key": "first"}, map[string]any{"plan_kind": "initiative", "mcp_idempotency_key": "second"}, false},
		{"plan with distinct keys", map[string]any{"plan_kind": "initiative", "mcp_idempotency_key": "first"}, map[string]any{"plan_kind": "initiative", "mcp_idempotency_key": "second"}, false},
		{"plan replay same key", map[string]any{"plan_kind": "initiative", "mcp_idempotency_key": "first"}, map[string]any{"plan_kind": "initiative", "mcp_idempotency_key": "first"}, true},
		{"legacy no key retry", map[string]any{"plan_kind": "initiative"}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewFileTaskStore(filepath.Join(t.TempDir(), "tasks.json"))
			task := TaskRecord{Title: "same task", Description: "same description", Creator: "boss", Assignee: "alice", DueAt: "2099-12-31T09:00:00+09:00", Metadata: tc.existing}
			if _, err := store.Create(context.Background(), task); err != nil {
				t.Fatal(err)
			}
			task.Metadata = tc.requested
			svc := &Service{tasks: store}
			if _, got := svc.findRecentDuplicateTask(context.Background(), task); got != tc.duplicate {
				t.Fatalf("duplicate=%t want=%t", got, tc.duplicate)
			}
		})
	}
}
