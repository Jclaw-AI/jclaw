package worker

import (
	"context"
	"database/sql"
	"errors"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"
	"sort"
	"strings"
	"sync"
	"time"
)

type TaskVoiceReminder struct {
	ID            string    `json:"id"`
	TaskID        string    `json:"task_id"`
	Target        string    `json:"target_username"`
	TriggerType   string    `json:"trigger_type"`
	ScheduleKey   string    `json:"schedule_key"`
	ScheduledAt   time.Time `json:"scheduled_at"`
	Status        string    `json:"status"`
	Attempt       int       `json:"attempt"`
	CallSessionID string    `json:"call_session_id,omitempty"`
	Outcome       string    `json:"outcome,omitempty"`
	Summary       string    `json:"summary,omitempty"`
	LastError     string    `json:"last_error,omitempty"`
	DedupeKey     string    `json:"-"`
	Acknowledged  string    `json:"acknowledged_at,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type TaskVoiceReminderStore interface {
	Create(context.Context, TaskVoiceReminder) (TaskVoiceReminder, bool, error)
	ClaimDue(context.Context, time.Time, int) ([]TaskVoiceReminder, error)
	Get(context.Context, string) (TaskVoiceReminder, bool, error)
	ListTask(context.Context, string) ([]TaskVoiceReminder, error)
	Mark(context.Context, string, string, string, string, string, string) error
	Reschedule(context.Context, string, time.Time) error
	CancelPending(context.Context, string, string, string) error
}

type memoryTaskVoiceReminderStore struct {
	mu   sync.Mutex
	rows map[string]TaskVoiceReminder
}

func newMemoryTaskVoiceReminderStore() *memoryTaskVoiceReminderStore {
	return &memoryTaskVoiceReminderStore{rows: map[string]TaskVoiceReminder{}}
}

func taskVoiceCancelledReminderCanRequeue(triggerType, lastError string) bool {
	return !(strings.TrimSpace(triggerType) == voiceTriggerBossAssigned &&
		strings.TrimSpace(lastError) == taskVoiceCancelTargetNotAllowlisted)
}

func (s *memoryTaskVoiceReminderStore) Create(_ context.Context, row TaskVoiceReminder) (TaskVoiceReminder, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.rows {
		if existing.DedupeKey == row.DedupeKey {
			if existing.Status == "cancelled" && taskVoiceCancelledReminderCanRequeue(existing.TriggerType, existing.LastError) {
				existing.Status, existing.ScheduledAt, existing.LastError = "queued", row.ScheduledAt, ""
				existing.UpdatedAt = time.Now().UTC()
				s.rows[existing.ID] = existing
			}
			return existing, false, nil
		}
	}
	now := time.Now().UTC()
	for {
		row.ID = newTaskID()
		if _, exists := s.rows[row.ID]; !exists {
			break
		}
	}
	row.CreatedAt = now
	row.UpdatedAt = now
	if row.Status == "" {
		row.Status = "queued"
	}
	s.rows[row.ID] = row
	return row, true, nil
}

func (s *memoryTaskVoiceReminderStore) ClaimDue(_ context.Context, now time.Time, limit int) ([]TaskVoiceReminder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := make([]TaskVoiceReminder, 0)
	for id, row := range s.rows {
		claimable := row.Status == "queued" || (row.Status == "claimed" && row.UpdatedAt.Before(now.Add(-2*time.Minute)))
		if !claimable || row.ScheduledAt.After(now) {
			continue
		}
		row.Status = "claimed"
		row.UpdatedAt = time.Now().UTC()
		s.rows[id] = row
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ScheduledAt.Before(rows[j].ScheduledAt) })
	if limit > 0 && len(rows) > limit {
		for _, row := range rows[limit:] {
			row.Status = "queued"
			s.rows[row.ID] = row
		}
		rows = rows[:limit]
	}
	return rows, nil
}

func (s *memoryTaskVoiceReminderStore) Get(_ context.Context, id string) (TaskVoiceReminder, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.rows[id]
	return row, ok, nil
}

func (s *memoryTaskVoiceReminderStore) ListTask(_ context.Context, taskID string) ([]TaskVoiceReminder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := []TaskVoiceReminder{}
	for _, row := range s.rows {
		if row.TaskID == taskID {
			rows = append(rows, row)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].CreatedAt.After(rows[j].CreatedAt) })
	return rows, nil
}

func (s *memoryTaskVoiceReminderStore) Mark(_ context.Context, id, status, callSessionID, outcome, summary, lastError string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.rows[id]
	if !ok {
		return sql.ErrNoRows
	}
	row.Status, row.CallSessionID, row.Outcome = status, callSessionID, outcome
	row.Summary, row.LastError, row.UpdatedAt = summary, lastError, time.Now().UTC()
	if status == "acknowledged" {
		row.Acknowledged = row.UpdatedAt.Format(time.RFC3339)
	}
	s.rows[id] = row
	return nil
}

func (s *memoryTaskVoiceReminderStore) Reschedule(_ context.Context, id string, when time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.rows[id]
	if !ok {
		return sql.ErrNoRows
	}
	row.Status, row.ScheduledAt, row.UpdatedAt = "queued", when, time.Now().UTC()
	s.rows[id] = row
	return nil
}

func (s *memoryTaskVoiceReminderStore) CancelPending(_ context.Context, taskID, triggerType, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, row := range s.rows {
		if row.TaskID == taskID && (triggerType == "" || row.TriggerType == triggerType) && (row.Status == "queued" || row.Status == "claimed") {
			row.Status, row.LastError, row.UpdatedAt = "cancelled", reason, time.Now().UTC()
			s.rows[id] = row
		}
	}
	return nil
}

type sqlTaskVoiceReminderStore struct{ db *sql.DB }

func newSQLTaskVoiceReminderStore(db *sql.DB) *sqlTaskVoiceReminderStore {
	return &sqlTaskVoiceReminderStore{db: db}
}

const taskVoiceReminderSelect = `
SELECT r.id::text, COALESCE(t.legacy_id, t.id::text), u.username, r.trigger_type,
       r.schedule_key, r.scheduled_at, r.status, r.attempt, r.call_session_id,
       r.outcome, r.summary, r.last_error, r.dedupe_key,
       COALESCE(r.acknowledged_at::text, ''), r.created_at, r.updated_at
FROM task_voice_reminders r
JOIN tasks t ON t.id = r.task_id
JOIN users u ON u.id = r.target_user_id`

func scanTaskVoiceReminder(row interface{ Scan(...any) error }) (TaskVoiceReminder, error) {
	var out TaskVoiceReminder
	err := row.Scan(&out.ID, &out.TaskID, &out.Target, &out.TriggerType, &out.ScheduleKey,
		&out.ScheduledAt, &out.Status, &out.Attempt, &out.CallSessionID, &out.Outcome,
		&out.Summary, &out.LastError, &out.DedupeKey, &out.Acknowledged, &out.CreatedAt, &out.UpdatedAt)
	return out, err
}

func (s *sqlTaskVoiceReminderStore) Create(ctx context.Context, row TaskVoiceReminder) (TaskVoiceReminder, bool, error) {
	if row.Status == "" {
		row.Status = "queued"
	}
	var id string
	err := s.db.QueryRowContext(ctx, `
INSERT INTO task_voice_reminders (
  task_id, target_user_id, trigger_type, schedule_key, scheduled_at, status, attempt, dedupe_key
)
SELECT t.id, u.id, $3, $4, $5, $6, $7, $8
FROM tasks t, users u
WHERE `+taskRefWhereT+` AND lower(u.username) = lower($2)
ON CONFLICT (dedupe_key) DO NOTHING
RETURNING id::text`, row.TaskID, normalizeUsername(row.Target), row.TriggerType, row.ScheduleKey,
		row.ScheduledAt, row.Status, row.Attempt, row.DedupeKey).Scan(&id)
	created := true
	if errors.Is(err, sql.ErrNoRows) {
		created = false
		err = s.db.QueryRowContext(ctx, `
UPDATE task_voice_reminders
SET status = CASE WHEN status = 'cancelled' AND NOT (trigger_type = $3 AND COALESCE(btrim(last_error), '') = $4) THEN 'queued' ELSE status END,
    scheduled_at = CASE WHEN status = 'cancelled' AND NOT (trigger_type = $3 AND COALESCE(btrim(last_error), '') = $4) THEN $2 ELSE scheduled_at END,
    last_error = CASE WHEN status = 'cancelled' AND NOT (trigger_type = $3 AND COALESCE(btrim(last_error), '') = $4) THEN '' ELSE last_error END,
    updated_at = CASE WHEN status = 'cancelled' AND NOT (trigger_type = $3 AND COALESCE(btrim(last_error), '') = $4) THEN now() ELSE updated_at END
WHERE dedupe_key = $1 RETURNING id::text`, row.DedupeKey, row.ScheduledAt, voiceTriggerBossAssigned, taskVoiceCancelTargetNotAllowlisted).Scan(&id)
	}
	if err != nil {
		return TaskVoiceReminder{}, false, err
	}
	out, ok, err := s.Get(ctx, id)
	return out, created && ok, err
}

func (s *sqlTaskVoiceReminderStore) ClaimDue(ctx context.Context, now time.Time, limit int) ([]TaskVoiceReminder, error) {
	if limit <= 0 {
		limit = 10
	}
	staleBefore := taskVoiceClaimStaleBefore(now)
	rows, err := s.db.QueryContext(ctx, `
SELECT id::text FROM task_voice_reminders
WHERE (status = 'queued' OR (status = 'claimed' AND updated_at < $2)) AND scheduled_at <= $1
ORDER BY scheduled_at, created_at
LIMIT $3`, now, staleBefore, limit*2)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	out := []TaskVoiceReminder{}
	for _, id := range ids {
		var claimed string
		err := s.db.QueryRowContext(ctx, `
UPDATE task_voice_reminders SET status = 'claimed', updated_at = now()
WHERE `+sqlref.UUIDEq("id", "$1")+` AND (status = 'queued' OR (status = 'claimed' AND updated_at < $2))
RETURNING id::text`, id, staleBefore).Scan(&claimed)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		row, ok, err := s.Get(ctx, claimed)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, row)
		}
		if len(out) >= limit {
			break
		}
	}
	return out, rows.Err()
}

func taskVoiceClaimStaleBefore(now time.Time) time.Time {
	return now.Add(-2 * time.Minute)
}

func (s *sqlTaskVoiceReminderStore) Get(ctx context.Context, id string) (TaskVoiceReminder, bool, error) {
	out, err := scanTaskVoiceReminder(s.db.QueryRowContext(ctx, taskVoiceReminderSelect+` WHERE `+sqlref.UUIDEq("r.id", "$1"), id))
	if errors.Is(err, sql.ErrNoRows) {
		return TaskVoiceReminder{}, false, nil
	}
	return out, err == nil, err
}

func (s *sqlTaskVoiceReminderStore) ListTask(ctx context.Context, taskID string) ([]TaskVoiceReminder, error) {
	rows, err := s.db.QueryContext(ctx, taskVoiceReminderSelect+`
 WHERE `+taskRefWhereT+` ORDER BY r.created_at DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskVoiceReminder{}
	for rows.Next() {
		row, err := scanTaskVoiceReminder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *sqlTaskVoiceReminderStore) Mark(ctx context.Context, id, status, callSessionID, outcome, summary, lastError string) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE task_voice_reminders
SET status = $2, call_session_id = CASE WHEN $3 = '' THEN call_session_id ELSE $3 END,
    outcome = $4, summary = $5, last_error = $6,
    acknowledged_at = CASE WHEN $2 = 'acknowledged' THEN now() ELSE acknowledged_at END,
    updated_at = now()
WHERE `+sqlref.UUIDEq("id", "$1"), id, status, callSessionID, outcome, summary, lastError)
	return err
}

func (s *sqlTaskVoiceReminderStore) Reschedule(ctx context.Context, id string, when time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE task_voice_reminders SET status = 'queued', scheduled_at = $2, updated_at = now() WHERE `+sqlref.UUIDEq("id", "$1"), id, when)
	return err
}

func (s *sqlTaskVoiceReminderStore) CancelPending(ctx context.Context, taskID, triggerType, reason string) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE task_voice_reminders r SET status = 'cancelled', last_error = $2, updated_at = now()
FROM tasks t
WHERE r.task_id = t.id AND `+taskRefWhereT+`
  AND ($3 = '' OR r.trigger_type = $3) AND r.status IN ('queued', 'claimed')`, taskID, strings.TrimSpace(reason), triggerType)
	return err
}
