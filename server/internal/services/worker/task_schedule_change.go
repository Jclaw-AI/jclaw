package worker

import (
	"context"
	"fmt"
	"strings"
	"time"
)

func (s *Service) applyTaskScheduleChange(ctx context.Context, kind, taskID string, form map[string]any, username string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	patch := map[string]any{}
	setIf := func(field string, value any) {
		if strings.TrimSpace(stringFromAny(value)) != "" {
			patch[field] = value
		}
	}
	setIf("plan_date", form["plan_date"])
	setIf("estimate_hours", form["estimate_hours"])
	label := stringFromAny(form["schedule_label"])
	var comment string
	switch kind {
	case "reschedule":
		setIf("due_at", form["target_date"])
		comment = "【改期】原因：" + stringFromAny(form["reason"]) + label
	case "delayed", "blocked":
		setIf("due_at", form["eta"])
		setIf("progress_expected_at", form["eta"])
		patch["progress_state"] = kind
		patch["progress_state_note"] = stringFromAny(form["note"])
		patch["progress_state_at"] = now
		patch["progress_state_by"] = username
		if kind == "delayed" {
			comment = "【延期】" + stringFromAny(form["note"]) + label
		} else {
			comment = "【卡住】" + stringFromAny(form["note"]) + label
		}
	default:
		return fmt.Errorf("unknown schedule change %q", kind)
	}
	patch["note"] = kind + " by @" + username
	if _, found, err := s.updateTaskCompat(ctx, taskID, patch); err != nil {
		return err
	} else if !found {
		return fmt.Errorf("task %s not found", taskID)
	}
	_ = s.appendTaskComment(map[string]any{
		"id":              newTaskID(),
		"task_id":         taskID,
		"author_username": username,
		"body":            comment,
		"source":          "task-workflow",
		"created_at":      now,
		"updated_at":      now,
		"updates":         []any{},
	})
	return nil
}
