package worker

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

var errTaskCompletionForbidden = errors.New("task completion forbidden")

type taskCompletionRequest struct {
	TaskID string
	Actor  string

	Manager        bool
	CompletionNote string
	Files          []map[string]any
	ActualHours    float64
}

type taskCompletionResult struct {
	Found               bool
	Already             bool
	CompletedAt         string
	CollapsedCount      int
	LookupDuration      time.Duration
	DescendantsDuration time.Duration
	MutationDuration    time.Duration
	SideEffectsDuration time.Duration
}

func (s *Service) completeTaskSQL(ctx context.Context, input taskCompletionRequest) (result taskCompletionResult, err error) {
	store, ok := unwrapSQLTaskStore(s.tasks)
	if !ok || s.db == nil {
		return result, errors.New("transactional task completion is unavailable")
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	lookupAt := time.Now()
	task, found, err := store.GetForUpdateTx(ctx, tx, strings.TrimSpace(input.TaskID))
	result.LookupDuration = time.Since(lookupAt)
	if err != nil {
		return result, err
	}
	if !found || hardDeletedTask(taskRecordAsLegacy(task)) {
		_ = tx.Rollback()
		return result, nil
	}
	result.Found = true
	rootTaskID := strings.TrimSpace(task.ID)
	if rootTaskID == "" {
		rootTaskID = strings.TrimSpace(input.TaskID)
	}
	if !input.Manager && !containsWorkerUsername(taskDedupAssignees(task), normalizeUsername(input.Actor)) {
		return result, errTaskCompletionForbidden
	}

	descendantsAt := time.Now()
	descendants, err := store.ListOpenRescheduleDescendantsTx(ctx, tx, rootTaskID)
	result.DescendantsDuration = time.Since(descendantsAt)
	if err != nil {
		return result, err
	}
	if strings.EqualFold(task.Status, "done") && len(descendants) == 0 {
		result.Already = true
		result.CompletedAt = task.CompletedAt
		_ = tx.Rollback()
		return result, nil
	}

	mutationAt := time.Now()
	rootAlreadyCompleted := strings.EqualFold(task.Status, "done")
	operationAt := time.Now().UTC().Format(time.RFC3339Nano)
	completedAt := operationAt
	if rootAlreadyCompleted {
		completedAt = task.CompletedAt
	}
	generation := strings.TrimSpace(stringFromAny(task.Metadata["completion_generation"]))
	if !rootAlreadyCompleted {
		generation = newTaskID()
	}
	patch := map[string]any{
		"status":                "done",
		"completed_at":          completedAt,
		"completed_by":          normalizeUsername(input.Actor),
		"completion_note":       input.CompletionNote,
		"completion_files":      input.Files,
		"completion_generation": generation,
		"note":                  "completed by @" + normalizeUsername(input.Actor) + ": " + truncateRunes(input.CompletionNote, 80),
	}
	if input.ActualHours > 0 {
		patch["actual_hours"] = input.ActualHours
		patch["settled_at"] = completedAt
	}
	if !rootAlreadyCompleted {
		patch["transitions"] = appendTransitionList(task.Metadata["transitions"], completedAt, normalizeUsername(input.Actor), "complete", task.Status, "done", input.CompletionNote)
		updated, updatedOK, updateErr := store.UpdateCompletionTx(ctx, tx, task, patch)
		if updateErr != nil {
			return result, updateErr
		}
		if !updatedOK {
			return result, errors.New("task disappeared during completion")
		}
		task = updated
	}
	for _, descendant := range descendants {
		childPatch := taskCompletionDescendantPatch(patch, rootTaskID, input.Actor)
		if rootAlreadyCompleted {
			childPatch["completed_at"] = operationAt
			childPatch["completion_generation"] = newTaskID()
		}
		if _, updatedOK, updateErr := store.UpdateCompletionTx(ctx, tx, descendant, childPatch); updateErr != nil {
			return result, updateErr
		} else if !updatedOK {
			return result, fmt.Errorf("rescheduled descendant %s disappeared during completion", descendant.ID)
		}
	}
	result.MutationDuration = time.Since(mutationAt)

	sideEffectsAt := time.Now()
	if !rootAlreadyCompleted {
		commentBody := "【任务完成】\n" + input.CompletionNote
		if len(input.Files) > 0 {
			names := make([]string, 0, len(input.Files))
			for _, file := range input.Files {
				names = append(names, firstString(stringFromAny(file["name"]), stringFromAny(file["id"])))
			}
			commentBody += "\n\n附件（" + strconv.Itoa(len(input.Files)) + " 个）：" + strings.Join(names, "、")
		}
		comment := map[string]any{
			"id":                  "task-completion:" + rootTaskID + ":" + generation,
			"task_id":             rootTaskID,
			"body":                commentBody,
			"author_username":     normalizeUsername(input.Actor),
			"author_display":      normalizeUsername(input.Actor),
			"source":              "task-workflow",
			"source_channel_id":   stringFromAny(task.Metadata["source_channel_id"]),
			"source_root_post_id": stringFromAny(task.Metadata["source_post_id"]),
			"mm_sync_status":      "skipped",
			"mm_sync_error":       "mattermost mirror not yet migrated",
			"created_at":          completedAt,
			"updated_at":          completedAt,
			"updates":             []any{},
		}
		if err = appendSQLTaskCommentTx(ctx, tx, comment); err != nil {
			return result, err
		}
		if err = enqueueTaskCompletedEffectTx(ctx, tx, task, input.Actor, generation); err != nil {
			return result, err
		}
	}
	completedTaskIDs := make([]string, 0, len(descendants)+1)
	completedTaskIDs = append(completedTaskIDs, rootTaskID)
	for _, descendant := range descendants {
		completedTaskIDs = append(completedTaskIDs, descendant.ID)
	}
	if err = cancelTaskRemindersTx(ctx, tx, completedTaskIDs); err != nil {
		return result, err
	}
	result.SideEffectsDuration = time.Since(sideEffectsAt)
	if err = tx.Commit(); err != nil {
		return result, err
	}
	recordCommittedTaskStoreWrite(s.tasks)
	result.CompletedAt = completedAt
	result.CollapsedCount = len(descendants)
	return result, nil
}

func taskCompletionDescendantPatch(rootPatch map[string]any, rootTaskID, actor string) map[string]any {
	childPatch := cloneMap(rootPatch)

	delete(childPatch, "transitions")
	childPatch["completed_via_task_id"] = rootTaskID
	childPatch["note"] = "collapsed descendant after completing " + rootTaskID + " by @" + normalizeUsername(actor)
	return childPatch
}

func unwrapSQLTaskStore(store TaskStore) (*SQLTaskStore, bool) {
	if generation, ok := store.(*generationTaskStore); ok {
		store = generation.TaskStore
	}
	sqlStore, ok := store.(*SQLTaskStore)
	return sqlStore, ok
}

func cancelTaskRemindersTx(ctx context.Context, tx *sql.Tx, taskIDs []string) error {
	ids := normalizeTaskCompletionIDs(taskIDs)
	if len(ids) == 0 {
		return nil
	}
	idsJSON := mustJSON(ids)
	if _, err := tx.ExecContext(ctx, `
WITH target_ids AS (SELECT jsonb_array_elements_text($1::jsonb) AS task_id)
UPDATE notification_push_intents
SET state='cancelled', updated_at=now()
WHERE topic_key IN (SELECT 'task:' || task_id FROM target_ids)
  AND state='pending' AND policy_action='window'
  AND kind IN ('task_reminder','plan_slot_soon','plan_slot_start','plan_slot_due','plan_slot_overdue')`, idsJSON); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
WITH target_ids AS (SELECT jsonb_array_elements_text($1::jsonb) AS task_id)
UPDATE task_voice_reminders r
SET status='cancelled', last_error='task completed', updated_at=now()
FROM tasks t
WHERE r.task_id=t.id
  AND COALESCE(t.legacy_id,t.id::text) IN (SELECT task_id FROM target_ids)
  AND r.status IN ('queued','claimed')`, idsJSON); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
WITH target_ids AS (SELECT jsonb_array_elements_text($1::jsonb) AS task_id)
UPDATE reminders r
SET status='cancelled', updated_at=now()
FROM tasks t
WHERE r.task_id=t.id
  AND COALESCE(t.legacy_id,t.id::text) IN (SELECT task_id FROM target_ids)
  AND r.status='scheduled'`, idsJSON)
	return err
}

func normalizeTaskCompletionIDs(taskIDs []string) []string {
	seen := make(map[string]struct{}, len(taskIDs))
	ids := make([]string, 0, len(taskIDs))
	for _, taskID := range taskIDs {
		taskID = strings.TrimSpace(taskID)
		if taskID == "" {
			continue
		}
		if _, exists := seen[taskID]; exists {
			continue
		}
		seen[taskID] = struct{}{}
		ids = append(ids, taskID)
	}
	return ids
}
