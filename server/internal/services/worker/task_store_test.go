package worker

import (
	"strings"
	"testing"
	"time"
)

func TestApplyTaskPatchAutoCompletedAt(t *testing.T) {

	got := applyTaskPatch(TaskRecord{Metadata: map[string]any{}}, map[string]any{"status": "done"})
	if strings.TrimSpace(got.CompletedAt) == "" {
		t.Fatalf("转 done 未自动补 completed_at")
	}

	const explicit = "2026-01-01T00:00:00Z"
	got2 := applyTaskPatch(TaskRecord{Metadata: map[string]any{}}, map[string]any{"status": "done", "completed_at": explicit})
	if got2.CompletedAt != explicit {
		t.Fatalf("显式 completed_at 被覆盖:got %q want %q", got2.CompletedAt, explicit)
	}

	got3 := applyTaskPatch(TaskRecord{Metadata: map[string]any{}}, map[string]any{"status": "in_progress"})
	if strings.TrimSpace(got3.CompletedAt) != "" {
		t.Fatalf("非 done 不该补 completed_at:%q", got3.CompletedAt)
	}

	got4 := applyTaskPatch(TaskRecord{Status: "done", CompletedAt: explicit, Metadata: map[string]any{}}, map[string]any{"priority": "high"})
	if got4.CompletedAt != explicit {
		t.Fatalf("已完成任务的 completed_at 被改:got %q want %q", got4.CompletedAt, explicit)
	}
}

func TestTaskRecordLegacyConversionKeepsSQLColumnsAuthoritative(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	record := TaskRecord{
		ID: "task-1", Title: "authoritative title", Status: "done", Priority: "high",
		Assignee: "alice", Creator: "manager", CompletedAt: now.Format(time.RFC3339),
		CreatedAt: now, UpdatedAt: now,
		Metadata: map[string]any{
			"status": "open", "completed_at": "", "message": "stale title",
			"priority": "low", "created_by": "stale", "custom": "kept",
		},
	}
	legacy := taskRecordAsLegacy(record)
	if got := stringFromAny(legacy["status"]); got != "done" {
		t.Fatalf("status=%q", got)
	}
	if got := stringFromAny(legacy["completed_at"]); got != record.CompletedAt {
		t.Fatalf("completed_at=%q", got)
	}
	if got := stringFromAny(legacy["message"]); got != record.Title {
		t.Fatalf("message=%q", got)
	}
	if got := stringFromAny(legacy["custom"]); got != "kept" {
		t.Fatalf("custom metadata=%q", got)
	}

	roundTrip := taskRecordFromLegacy(legacy)
	for _, key := range []string{"status", "completed_at", "message", "priority", "created_by"} {
		if _, exists := roundTrip.Metadata[key]; exists {
			t.Fatalf("authoritative key %q leaked into metadata", key)
		}
	}
	if got := stringFromAny(roundTrip.Metadata["custom"]); got != "kept" {
		t.Fatalf("round-trip custom metadata=%q", got)
	}
}

func TestApplyTaskPatchDistinguishesDeadlineClearFromOmission(t *testing.T) {
	original := TaskRecord{ID: "task", Title: "核对合同", Description: "保留说明", DueAt: "2099-12-31T17:00:00+09:00", Metadata: map[string]any{}}
	for _, patch := range []map[string]any{{"due_at": nil}, {"due_at": ""}} {
		got := applyTaskPatch(original, patch)
		if got.DueAt != "" || got.Title != original.Title || got.Description != original.Description {
			t.Fatalf("clear ignored or other fields changed: %+v", got)
		}
	}
	for _, patch := range []map[string]any{{"title": "新标题"}, {"due_at": false}, {"due_at": 17}} {
		got := applyTaskPatch(original, patch)
		if got.DueAt != original.DueAt {
			t.Fatalf("omitted or invalid deadline cleared: %+v", got)
		}
	}
}
