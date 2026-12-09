package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

const taskAssignedEffectType = "TASK_ASSIGNED"
const taskPlanInsertedEffectType = "PLAN_INSERTED"
const taskCompletedEffectType = "TASK_COMPLETED"

type taskEffectJob struct {
	ID        string
	TaskID    string
	EventType string
	Payload   map[string]any
	Attempts  int
}

func newTaskAssignedEffectJob(task TaskRecord) (taskEffectJob, error) {
	task = normalizeTask(task)
	if strings.TrimSpace(task.ID) == "" {
		return taskEffectJob{}, errors.New("task effect requires task id")
	}
	return taskEffectJob{
		ID:        taskAssignedEffectJobID(task.ID),
		TaskID:    task.ID,
		EventType: taskAssignedEffectType,
		Payload:   map[string]any{"task": task},
	}, nil
}

func taskAssignedEffectJobID(taskID string) string {
	return "task:" + strings.TrimSpace(taskID) + ":task_assigned"
}

func taskPlanInsertedEffectJobID(taskID string) string {
	return "task:" + strings.TrimSpace(taskID) + ":plan_inserted"
}

func taskCompletedEffectJobID(taskID string) string {
	return "task:" + strings.TrimSpace(taskID) + ":task_completed"
}

func enqueueTaskCompletedEffectTx(ctx context.Context, tx *sql.Tx, task TaskRecord, actor, generation string) error {
	if tx == nil {
		return errors.New("task completion effect transaction is required")
	}
	task = normalizeTask(task)
	generation = strings.TrimSpace(generation)
	if task.ID == "" || generation == "" {
		return errors.New("task completion effect requires task id and generation")
	}
	payload := map[string]any{
		"task": task, "actor": normalizeUsername(actor), "completion_generation": generation,
	}
	_, err := tx.ExecContext(ctx, `
INSERT INTO task_effect_jobs
  (id, task_id, event_type, payload, state, attempts, next_attempt_at, last_error)
VALUES ($1, $2, $3, $4::jsonb, 'pending', 0, now(), '')
ON CONFLICT (task_id, event_type) DO UPDATE SET
  payload=EXCLUDED.payload, state='pending', attempts=0, next_attempt_at=now(),
  lease_until=NULL, last_error='', updated_at=now()
WHERE task_effect_jobs.payload #>> '{completion_generation}'
      IS DISTINCT FROM EXCLUDED.payload #>> '{completion_generation}'`,
		taskCompletedEffectJobID(task.ID), task.ID, taskCompletedEffectType, mustJSON(payload))
	return err
}

func (s *Service) enqueueTaskCompletedEffect(ctx context.Context, task TaskRecord, actor string) error {
	if s.db == nil {
		return nil
	}
	task = normalizeTask(task)
	if task.ID == "" {
		return errors.New("task completion effect requires task id")
	}
	payload := map[string]any{"task": task, "actor": normalizeUsername(actor)}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO task_effect_jobs
  (id, task_id, event_type, payload, state, attempts, next_attempt_at, last_error)
VALUES ($1, $2, $3, $4::jsonb, 'pending', 0, now(), '')
ON CONFLICT (task_id, event_type) DO UPDATE SET
  payload=EXCLUDED.payload, state='pending', attempts=0, next_attempt_at=now(),
  lease_until=NULL, last_error='', updated_at=now()
WHERE task_effect_jobs.payload #>> '{task,completed_at}'
      IS DISTINCT FROM EXCLUDED.payload #>> '{task,completed_at}'`,
		taskCompletedEffectJobID(task.ID), task.ID, taskCompletedEffectType, mustJSON(payload))
	return err
}

func (s *Service) enqueueTaskPlanInsertedEffectTx(ctx context.Context, tx *sql.Tx, task TaskRecord) (string, error) {
	if tx == nil {
		return "", errors.New("task effect transaction is required")
	}
	jobID := taskPlanInsertedEffectJobID(task.ID)
	if _, err := tx.ExecContext(ctx, `
INSERT INTO task_effect_jobs
  (id, task_id, event_type, payload, state, attempts, next_attempt_at, last_error)
VALUES ($1, $2, $3, $4::jsonb, 'pending', 0, now(), '')
ON CONFLICT (task_id, event_type) DO NOTHING`, jobID, task.ID, taskPlanInsertedEffectType, mustJSON(map[string]any{"task": task})); err != nil {
		return "", err
	}
	return jobID, nil
}

func (s *Service) enqueueTaskAssignedEffectTx(ctx context.Context, tx *sql.Tx, task TaskRecord) (string, error) {
	if tx == nil {
		return "", errors.New("task effect transaction is required")
	}
	job, err := newTaskAssignedEffectJob(task)
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO task_effect_jobs
  (id, task_id, event_type, payload, state, attempts, next_attempt_at, last_error)
VALUES ($1, $2, $3, $4::jsonb, 'pending', 0, now(), '')
ON CONFLICT (task_id, event_type) DO NOTHING`,
		job.ID, job.TaskID, job.EventType, mustJSON(job.Payload)); err != nil {
		return "", err
	}
	return job.ID, nil
}

func (s *Service) processTaskAssignedEffectJob(ctx context.Context, id string) (string, error) {
	if s.db == nil {
		return "done", nil
	}
	job, found, err := s.claimTaskEffectJob(ctx, id)
	if err != nil {
		return "pending", err
	}
	if !found {
		var state string
		if err := s.db.QueryRowContext(ctx, `SELECT state FROM task_effect_jobs WHERE id=$1`, id).Scan(&state); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "pending", errors.New("task effect job not found")
			}
			return "pending", err
		}
		return state, nil
	}
	if err := s.executeTaskEffectJob(ctx, job); err != nil {
		state, markErr := s.markTaskEffectFailure(ctx, job, err)
		if markErr != nil {
			return "pending", fmt.Errorf("task effect failed: %v; persist retry: %w", err, markErr)
		}
		return state, err
	}
	if err := s.markTaskEffectDone(ctx, job); err != nil {
		return "pending", err
	}
	return "done", nil
}

func (s *Service) claimTaskEffectJob(ctx context.Context, id string) (taskEffectJob, bool, error) {
	if s.db == nil {
		return taskEffectJob{}, false, nil
	}
	var job taskEffectJob
	var payloadRaw string
	err := s.db.QueryRowContext(ctx, `
WITH candidate AS (
  SELECT id FROM task_effect_jobs
  WHERE ($1='' OR id=$1)
    AND ((state='pending' AND next_attempt_at<=now()) OR (state='processing' AND lease_until<now()))
  ORDER BY next_attempt_at, created_at
  LIMIT 1
  FOR UPDATE SKIP LOCKED
)
UPDATE task_effect_jobs j
SET state='processing', attempts=j.attempts+1, lease_until=now()+interval '2 minutes', updated_at=now()
FROM candidate c
WHERE j.id=c.id
RETURNING j.id,j.task_id,j.event_type,j.payload::text,j.attempts`, id).
		Scan(&job.ID, &job.TaskID, &job.EventType, &payloadRaw, &job.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return taskEffectJob{}, false, nil
	}
	if err != nil {
		return taskEffectJob{}, false, err
	}
	if err := json.Unmarshal([]byte(payloadRaw), &job.Payload); err != nil {
		return taskEffectJob{}, false, err
	}
	return job, true, nil
}

func (s *Service) drainTaskEffectJobs(ctx context.Context, limit int) error {
	if s.db == nil {
		return nil
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	for i := 0; i < limit; i++ {
		job, found, err := s.claimTaskEffectJob(ctx, "")
		if err != nil {
			return err
		}
		if !found {
			return nil
		}
		if err := s.executeTaskEffectJob(ctx, job); err != nil {
			state, markErr := s.markTaskEffectFailure(ctx, job, err)
			if markErr != nil {
				return markErr
			}
			if state == "failed" {
				log.Printf("[worker] task effect dead-letter job=%s task=%s attempts=%d error=%s", job.ID, job.TaskID, job.Attempts, truncateRunes(err.Error(), 1000))
			}
			continue
		}
		if err := s.markTaskEffectDone(ctx, job); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) markTaskEffectFailure(ctx context.Context, job taskEffectJob, effectErr error) (string, error) {
	state := taskEffectFailureState(job.Attempts)
	next := time.Now().UTC().Add(taskEffectRetryDelay(job.Attempts))
	result, err := s.db.ExecContext(ctx, `
UPDATE task_effect_jobs
SET state=$2, next_attempt_at=$3, lease_until=NULL, last_error=$4, updated_at=now()
WHERE id=$1 AND state='processing' AND attempts=$5`,
		job.ID, state, next, truncateRunes(effectErr.Error(), 1000), job.Attempts)
	if err != nil {
		return "pending", err
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return "pending", errors.New("task effect lease was lost")
	}
	return state, nil
}

func (s *Service) markTaskEffectDone(ctx context.Context, job taskEffectJob) error {
	result, err := s.db.ExecContext(ctx, `
UPDATE task_effect_jobs
SET state='done', lease_until=NULL, last_error='', updated_at=now()
WHERE id=$1 AND state='processing' AND attempts=$2`, job.ID, job.Attempts)
	if err != nil {
		return err
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return errors.New("task effect lease was lost")
	}
	return nil
}

func taskEffectRetryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 6 {
		attempt = 6
	}
	return time.Duration(1<<(attempt-1)) * 15 * time.Second
}

func taskEffectFailureState(attempt int) string {
	if attempt >= 12 {
		return "failed"
	}
	return "pending"
}

func taskEffectClaimOwns(state string, currentAttempts, claimedAttempts int) bool {
	return state == "processing" && claimedAttempts > 0 && currentAttempts == claimedAttempts
}

func (s *Service) executeTaskEffectJob(ctx context.Context, job taskEffectJob) error {
	if strings.HasPrefix(job.EventType, "TASK_AGENT_ACTION:") {
		return s.executeTaskAgentEffect(ctx, job)
	}
	if job.EventType != taskAssignedEffectType && job.EventType != taskPlanInsertedEffectType && job.EventType != taskCompletedEffectType {
		return fmt.Errorf("unsupported task effect event %q", job.EventType)
	}
	if s.feed == nil && job.EventType != taskCompletedEffectType {
		return errors.New("notification feed unavailable")
	}
	var task TaskRecord
	raw, err := json.Marshal(job.Payload["task"])
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &task); err != nil {
		return err
	}
	task = normalizeTask(task)
	if task.ID == "" || task.ID != job.TaskID {
		return errors.New("task effect payload mismatch")
	}
	if job.EventType == taskCompletedEffectType {
		s.cancelTaskReminderIntents(ctx, task.ID)
		actor := normalizeUsername(stringFromAny(job.Payload["actor"]))
		creator := normalizeUsername(task.Creator)
		if creator == "" || creator == actor || s.feed == nil {
			return nil
		}
		title := firstString(task.Title, stringFromAny(task.Metadata["message"]))
		generation := strings.TrimSpace(stringFromAny(job.Payload["completion_generation"]))
		dedupeKey := "task_completed:" + task.ID
		if generation != "" {
			dedupeKey += ":" + generation
		}
		pushTag := "task-completed-" + task.ID
		if generation != "" {
			pushTag += "-" + generation
		}
		return s.recordFeedDurable(ctx, FeedNotification{
			Recipients: []string{creator}, Kind: feedTaskCompleted, Title: feedTitleKey(feedTaskCompleted),
			RefType: "task", RefID: task.ID, Actor: actor,
			Payload:   map[string]any{"task_id": task.ID, "task_title": title, "actor": actor, "completion_generation": generation},
			DedupeKey: dedupeKey,
			Push: &PushPayload{
				Title: "任务已完成", Body: "@" + actor + "：" + title, Kind: "task-completed",
				URL: taskFeedURL(task.ID), Tag: pushTag, Sound: "default",
				Data: map[string]any{"kind": "task_completed", "task_id": task.ID, "completion_generation": generation, "url": taskFeedURL(task.ID)},
			},
		})
	}
	if job.EventType == taskPlanInsertedEffectType {
		if err := s.scheduleTaskVoiceReminders(ctx, task, time.Now().UTC()); err != nil {
			return err
		}
	}
	creator := normalizeUsername(task.Creator)
	recipients := []string{}
	for _, assignee := range taskDedupAssignees(task) {
		if assignee != "" && assignee != creator {
			recipients = append(recipients, assignee)
		}
	}
	if len(recipients) == 0 {
		return nil
	}
	title := firstString(task.Title, stringFromAny(task.Metadata["message"]))
	if job.EventType == taskPlanInsertedEffectType {
		return s.recordFeedDurable(ctx, FeedNotification{
			Recipients: recipients,
			Kind:       feedPlanInserted,
			Title:      feedTitleKey(feedPlanInserted),
			RefType:    "task",
			RefID:      task.ID,
			Actor:      creator,
			Payload:    map[string]any{"task_id": task.ID, "task_title": title, "actor": creator, "url": taskFeedURL(task.ID)},
			DedupeKey:  "plan_inserted:" + task.ID,
			Push: &PushPayload{
				Title: "主管给你安排了计划", Body: title, Kind: "task-assigned", URL: taskFeedURL(task.ID),
				Tag: "plan-inserted-" + task.ID, Sound: "default", HighPriority: true,
				Data: map[string]any{"kind": "plan_inserted", "task_id": task.ID, "url": taskFeedURL(task.ID)},
			},
		})
	}
	return s.recordFeedDurable(ctx, FeedNotification{
		Recipients: recipients,
		Kind:       feedTaskAssigned,
		Title:      feedTitleKey(feedTaskAssigned),
		RefType:    "task",
		RefID:      task.ID,
		Actor:      creator,
		Payload:    map[string]any{"task_id": task.ID, "task_title": title, "actor": creator},
		DedupeKey:  "task_assigned:" + task.ID,
		Push: &PushPayload{
			Title:        "新任务",
			Body:         title,
			Kind:         "task-assigned",
			URL:          taskFeedURL(task.ID),
			Tag:          "task-assigned-" + task.ID,
			Sound:        "default",
			HighPriority: true,
			Data:         map[string]any{"kind": "task-assigned", "task_id": task.ID, "url": taskFeedURL(task.ID)},
		},
	})
}
