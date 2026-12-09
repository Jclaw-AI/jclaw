package worker

import (
	"context"
	"log"
	"sort"
	"strings"
	"time"
)

func (s *Service) createTaskDeduped(ctx context.Context, task TaskRecord, trustedRoles ...string) (TaskRecord, bool, error) {
	task = s.stampTaskCreatorAuthority(ctx, task, firstString(trustedRoles...))
	if duplicate, ok := s.findRecentDuplicateTask(ctx, task); ok {
		return duplicate, true, nil
	}
	created, err := s.tasks.Create(ctx, task)
	if err == nil {
		s.scheduleTaskVoiceRemindersBestEffort(ctx, created)
	}
	return created, false, err
}

func (s *Service) createTaskWithVoiceReminders(ctx context.Context, task TaskRecord, trustedRoles ...string) (TaskRecord, error) {
	task = s.stampTaskCreatorAuthority(ctx, task, firstString(trustedRoles...))
	created, err := s.tasks.Create(ctx, task)
	if err == nil {
		s.scheduleTaskVoiceRemindersBestEffort(ctx, created)
	}
	return created, err
}

func (s *Service) scheduleTaskVoiceRemindersBestEffort(ctx context.Context, task TaskRecord) {
	if scheduleErr := s.scheduleTaskVoiceReminders(ctx, task, time.Now().UTC()); scheduleErr != nil {
		log.Printf("worker schedule task voice reminders failed task=%s: %v", task.ID, scheduleErr)
	}
}

func (s *Service) findRecentDuplicateTask(ctx context.Context, task TaskRecord) (TaskRecord, bool) {
	window := s.config.TaskDedupWindow
	if window <= 0 {
		window = 120 * time.Second
	}
	key := taskDedupKey(task)
	if key == "" {
		return TaskRecord{}, false
	}
	creator := normalizeUsername(task.Creator)
	assignees := taskDedupAssignees(task)
	now := time.Now().UTC()

	result, err := s.queryTasksReported(ctx, "task-dedupe", TaskQuery{CreatedFrom: now.Add(-window)})
	if err != nil {
		return TaskRecord{}, false
	}
	tasks := result.Records
	for _, existing := range tasks {
		if existing.ID == "" || taskDeletedForDedupe(existing) {
			continue
		}
		if !existing.CreatedAt.IsZero() {
			age := now.Sub(existing.CreatedAt)
			if age < 0 {
				age = 0
			}
			if age > window {
				continue
			}
		}
		if normalizeUsername(existing.Creator) != creator {
			continue
		}
		if strings.Join(taskDedupAssignees(existing), ",") != strings.Join(assignees, ",") {
			continue
		}
		requestedOrdinary := strings.EqualFold(strings.TrimSpace(stringFromAny(task.Metadata["task_mode"])), "ordinary")
		existingOrdinary := strings.EqualFold(strings.TrimSpace(stringFromAny(existing.Metadata["task_mode"])), "ordinary")
		if existingOrdinary && strings.TrimSpace(stringFromAny(task.Metadata["plan_kind"])) != "" {
			continue
		}
		if requestedKey := strings.TrimSpace(stringFromAny(task.Metadata["mcp_idempotency_key"])); requestedKey != "" && requestedKey != strings.TrimSpace(stringFromAny(existing.Metadata["mcp_idempotency_key"])) {
			continue
		}
		if requestedOrdinary {
			if stringFromAny(existing.Metadata["plan_kind"]) != "" || existing.Title != task.Title || !sameTaskDedupDeadline(existing.DueAt, task.DueAt) {
				continue
			}
		}
		if taskDedupKey(existing) == key {
			return existing, true
		}
	}
	return TaskRecord{}, false
}

func sameTaskDedupDeadline(left, right string) bool {
	if left == right {
		return true
	}
	leftTime, leftOK := parseWorkerTime(left)
	rightTime, rightOK := parseWorkerTime(right)
	return leftOK && rightOK && leftTime.Equal(rightTime)
}

func taskDedupKey(task TaskRecord) string {
	for _, value := range []string{
		stringFromAny(task.Metadata["original_text"]),
		stringFromAny(task.Metadata["authoritative_body"]),
		stringFromAny(task.Metadata["message"]),
		task.Description,
		task.Title,
	} {
		if key := normalizeTaskDedupKey(value); key != "" {
			return key
		}
	}
	return ""
}

func normalizeTaskDedupKey(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range value {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\u3000' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func taskDedupAssignees(task TaskRecord) []string {
	raw := anyStrings(task.Metadata["assignees"])
	if len(raw) == 0 && task.Assignee != "" {
		raw = []string{task.Assignee}
	}
	seen := map[string]struct{}{}
	out := []string{}
	for _, item := range raw {
		username := normalizeUsername(item)
		if username == "" {
			continue
		}
		if _, ok := seen[username]; ok {
			continue
		}
		seen[username] = struct{}{}
		out = append(out, username)
	}
	sort.Strings(out)
	return out
}

func taskDeletedForDedupe(task TaskRecord) bool {
	if strings.EqualFold(task.Status, "deleted") {
		return true
	}
	if boolFromAny(task.Metadata["deleted"]) || boolFromAny(task.Metadata["hard_deleted"]) {
		return true
	}
	if strings.TrimSpace(stringFromAny(task.Metadata["_update_for"])) != "" {
		return true
	}
	return false
}
