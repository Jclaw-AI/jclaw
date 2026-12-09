package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type PendingIntakeStore interface {
	RecordClick(ctx context.Context, key string, action string, projectID string, actor string) error
}

type SQLPendingIntakeStore struct {
	db *sql.DB
}

func NewSQLPendingIntakeStore(db *sql.DB) *SQLPendingIntakeStore {
	return &SQLPendingIntakeStore{db: db}
}

func (s *SQLPendingIntakeStore) RecordClick(ctx context.Context, key string, action string, projectID string, actor string) error {
	if key == "" {
		return errors.New("pending intake key required")
	}
	payload := map[string]any{}
	var payloadRaw string
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(payload, '{}'::jsonb)::text FROM pending_intakes WHERE key = $1`, key).Scan(&payloadRaw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if payloadRaw != "" {
		if err := json.Unmarshal([]byte(payloadRaw), &payload); err != nil {
			return err
		}
	}
	payload["pending_click_action"] = map[string]any{
		"action":     action,
		"project_id": projectID,
		"actor":      actor,
		"at":         time.Now().UTC().Format(time.RFC3339),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	username := pendingIntakeUsername(key)
	_, err = s.db.ExecContext(ctx, `
INSERT INTO pending_intakes (key, payload, username, action, actor_username, project_id, updated_at, created_at)
VALUES ($1, $2::jsonb, $3, $4, $5, $6, now(), now())
ON CONFLICT (key) DO UPDATE SET
  payload = EXCLUDED.payload,
  username = EXCLUDED.username,
  action = EXCLUDED.action,
  actor_username = EXCLUDED.actor_username,
  project_id = EXCLUDED.project_id,
  updated_at = now()`,
		key, string(body), username, action, normalizeUsername(actor), projectID)
	return err
}

type RecurringTaskStore interface {
	List(ctx context.Context) ([]RecurringTask, error)
	Upsert(ctx context.Context, task RecurringTask) error
	UpdateLastRun(ctx context.Context, lastRunByID map[string]string) error
	Deactivate(ctx context.Context, id string, creator string, reason string) (bool, error)
}

type SQLRecurringTaskStore struct {
	db *sql.DB
}

func NewSQLRecurringTaskStore(db *sql.DB) *SQLRecurringTaskStore {
	return &SQLRecurringTaskStore{db: db}
}

func (s *SQLRecurringTaskStore) List(ctx context.Context) ([]RecurringTask, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, title, description, priority, COALESCE(assignees, '[]'::jsonb)::text, creator_username, recurrence, active, last_run, created_at, COALESCE(payload, '{}'::jsonb)::text
FROM recurring_task_templates
ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RecurringTask{}
	for rows.Next() {
		var task RecurringTask
		var assigneesRaw, createdAtRaw, payloadRaw string
		if err := rows.Scan(&task.ID, &task.Title, &task.Description, &task.Priority, &assigneesRaw, &task.Creator, &task.Recurrence, &task.Active, &task.LastRun, &createdAtRaw, &payloadRaw); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(assigneesRaw), &task.Assignees)
		var payload map[string]any
		_ = json.Unmarshal([]byte(payloadRaw), &payload)
		task = recurringTaskFromPayload(task, payload)
		task.CreatedAt = firstString(task.CreatedAt, createdAtRaw)
		out = append(out, task)
	}
	return out, rows.Err()
}

func (s *SQLRecurringTaskStore) Upsert(ctx context.Context, task RecurringTask) error {
	if task.ID == "" {
		return errors.New("recurring task id required")
	}
	task.Recurrence = normalizeRecurrence(task.Recurrence)
	assignees, _ := json.Marshal(task.Assignees)
	payload, _ := json.Marshal(recurringTaskPayload(task))
	createdAt := firstString(task.CreatedAt, time.Now().UTC().Format(time.RFC3339))
	_, err := s.db.ExecContext(ctx, `
INSERT INTO recurring_task_templates (id, title, description, priority, assignees, creator_username, recurrence, active, last_run, payload, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5::jsonb, $6, $7, $8, $9, $10::jsonb, $11::timestamptz, now())
ON CONFLICT (id) DO UPDATE SET
  title = EXCLUDED.title,
  description = EXCLUDED.description,
  priority = EXCLUDED.priority,
  assignees = EXCLUDED.assignees,
  creator_username = EXCLUDED.creator_username,
  recurrence = EXCLUDED.recurrence,
  active = EXCLUDED.active,
  last_run = EXCLUDED.last_run,
  payload = EXCLUDED.payload,
  updated_at = now()`,
		task.ID, task.Title, task.Description, task.Priority, string(assignees), normalizeUsername(task.Creator), task.Recurrence, task.Active, task.LastRun, string(payload), createdAt)
	return err
}

func (s *SQLRecurringTaskStore) UpdateLastRun(ctx context.Context, lastRunByID map[string]string) error {
	for id, lastRun := range lastRunByID {
		if id == "" || lastRun == "" {
			continue
		}
		_, err := s.db.ExecContext(ctx, `
UPDATE recurring_task_templates
SET last_run = $2,
    payload = jsonb_set(COALESCE(payload, '{}'::jsonb), '{last_run}', to_jsonb($2::text), true),
    updated_at = now()
WHERE id = $1 AND last_run < $2`, id, lastRun)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLRecurringTaskStore) Deactivate(ctx context.Context, id string, creator string, reason string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
UPDATE recurring_task_templates
SET payload = CASE
      WHEN $4 = 'stopped' THEN
        COALESCE(payload, '{}'::jsonb) || jsonb_build_object(
          'active', false,
          'stop_reason', 'stopped',
          -- 用户停止时刻只写一次(重复点停止不覆盖)。
          'stopped_at', COALESCE(payload->'stopped_at', to_jsonb($3::text)))
      WHEN COALESCE(payload->>'stop_reason', '') = '' AND NOT (COALESCE(payload, '{}'::jsonb) ? 'stopped_at') THEN
        COALESCE(payload, '{}'::jsonb) || jsonb_build_object('active', false, 'stop_reason', $4::text)
      ELSE COALESCE(payload, '{}'::jsonb) || jsonb_build_object('active', false)
    END,
    active = false,
    updated_at = now()
WHERE id = $1 AND ($2 = '' OR creator_username = $2)`, id, normalizeUsername(creator), time.Now().UTC().Format(time.RFC3339), reason)
	if err != nil {
		return false, err
	}
	affected, _ := res.RowsAffected()
	return affected > 0, nil
}

type MobileBundleStore interface {
	Get(ctx context.Context, channel string) (map[string]any, error)
}

type SQLMobileBundleStore struct {
	db *sql.DB
}

func NewSQLMobileBundleStore(db *sql.DB) *SQLMobileBundleStore {
	return &SQLMobileBundleStore{db: db}
}

func (s *SQLMobileBundleStore) Get(ctx context.Context, channel string) (map[string]any, error) {
	channel = firstString(normalizeUsername(channel), "production")
	var payloadRaw string
	err := s.db.QueryRowContext(ctx, `
SELECT COALESCE(payload, '{}'::jsonb)::text
FROM mobile_bundle_manifests
WHERE channel = $1`, channel).Scan(&payloadRaw)
	if errors.Is(err, sql.ErrNoRows) && channel != "production" {
		err = s.db.QueryRowContext(ctx, `
SELECT COALESCE(payload, '{}'::jsonb)::text
FROM mobile_bundle_manifests
WHERE channel = 'production'`).Scan(&payloadRaw)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := json.Unmarshal([]byte(payloadRaw), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func pendingIntakeUsername(key string) string {
	for i, ch := range key {
		if ch == ':' && i+1 < len(key) {
			return normalizeUsername(key[i+1:])
		}
	}
	return ""
}

func recurringTaskPayload(task RecurringTask) map[string]any {
	payload := map[string]any{
		"id":                   task.ID,
		"title":                task.Title,
		"description":          task.Description,
		"priority":             task.Priority,
		"assignees":            task.Assignees,
		"creator":              task.Creator,
		"recurrence":           task.Recurrence,
		"due_at":               task.DueAt,
		"source":               task.Source,
		"plan_kind":            task.PlanKind,
		"value_level":          task.ValueLevel,
		"quadrant":             task.Quadrant,
		"estimate_hours":       task.EstimateHours,
		"deliverable_expected": task.DeliverableExpected,
		"deliverable_type":     task.DeliverableType,
		"attachments":          task.Attachments,
		"active":               task.Active,
		"last_run":             task.LastRun,
		"created_at":           task.CreatedAt,
	}
	if task.WorkbenchGoal != nil {
		payload["workbench_goal"] = task.WorkbenchGoal
		payload["workbench_assigned_by"] = task.WorkbenchAssignedBy
	}
	if task.StoppedAt != "" {
		payload["stopped_at"] = task.StoppedAt
	}
	if task.StopReason != "" {
		payload["stop_reason"] = task.StopReason
	}
	if task.WorkbenchTask != nil {
		payload["workbench_task"] = task.WorkbenchTask
		payload["workbench_assigned_by"] = task.WorkbenchAssignedBy
	}
	return payload
}

func recurringTaskFromPayload(task RecurringTask, payload map[string]any) RecurringTask {
	if payload == nil {
		return task
	}
	task.WorkbenchGoal = payload["workbench_goal"]
	task.WorkbenchTask = payload["workbench_task"]
	task.StoppedAt = stringFromAny(payload["stopped_at"])
	task.StopReason = stringFromAny(payload["stop_reason"])
	task.WorkbenchAssignedBy = stringFromAny(payload["workbench_assigned_by"])
	task.Title = firstString(task.Title, stringFromAny(payload["title"]))
	task.Description = firstString(task.Description, stringFromAny(payload["description"]))
	task.Priority = firstString(task.Priority, stringFromAny(payload["priority"]))
	if assignees := anyStrings(payload["assignees"]); len(assignees) > 0 {
		task.Assignees = assignees
	}
	task.Creator = firstString(task.Creator, stringFromAny(payload["creator"]))
	task.Recurrence = firstString(task.Recurrence, stringFromAny(payload["recurrence"]))
	task.DueAt = firstString(task.DueAt, stringFromAny(payload["due_at"]))
	task.Source = firstString(task.Source, stringFromAny(payload["source"]))
	task.PlanKind = firstString(task.PlanKind, stringFromAny(payload["plan_kind"]))
	task.ValueLevel = firstString(task.ValueLevel, stringFromAny(payload["value_level"]))
	task.Quadrant = firstString(task.Quadrant, stringFromAny(payload["quadrant"]))
	if task.EstimateHours == 0 {
		task.EstimateHours = numFromAny(payload["estimate_hours"])
	}
	task.DeliverableExpected = firstString(task.DeliverableExpected, stringFromAny(payload["deliverable_expected"]))
	task.DeliverableType = firstString(task.DeliverableType, stringFromAny(payload["deliverable_type"]))
	if atts := normalizeAttachments(payload["attachments"]); len(atts) > 0 {
		task.Attachments = atts
	}
	task.LastRun = firstString(task.LastRun, stringFromAny(payload["last_run"]))
	task.CreatedAt = firstString(task.CreatedAt, stringFromAny(payload["created_at"]))
	if _, ok := payload["active"]; ok {
		task.Active = boolFromAny(payload["active"])
	}
	return task
}
