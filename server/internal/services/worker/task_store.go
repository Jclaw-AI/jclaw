package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"
)

type TaskStore interface {
	List(ctx context.Context, filter TaskFilter) ([]TaskRecord, error)
	Get(ctx context.Context, id string) (TaskRecord, bool, error)
	Create(ctx context.Context, task TaskRecord) (TaskRecord, error)
	ClaimAvailable(ctx context.Context, id string, username string) (TaskRecord, bool, error)
	Update(ctx context.Context, id string, patch map[string]any) (TaskRecord, bool, error)
	MarkDone(ctx context.Context, id string) (TaskRecord, bool, error)
}

type TaskFilter struct {
	Status string
	Limit  int
}

type taskRescheduleDescendantStore interface {
	ListOpenRescheduleDescendants(ctx context.Context, id string) ([]TaskRecord, error)
}

type TaskRecord struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	Status      string         `json:"status"`
	Priority    string         `json:"priority"`
	Assignee    string         `json:"assignee,omitempty"`
	Creator     string         `json:"creator,omitempty"`
	DueAt       string         `json:"due_at,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
	CompletedAt string         `json:"completed_at,omitempty"`
}

type FileTaskStore struct {
	path string
	mu   sync.Mutex
}

func NewFileTaskStore(path string) *FileTaskStore {
	return &FileTaskStore{path: path}
}

func (s *FileTaskStore) List(_ context.Context, filter TaskFilter) ([]TaskRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	out := make([]TaskRecord, 0, len(db))
	for _, task := range db {
		if filter.Status != "" && task.Status != filter.Status {
			continue
		}
		out = append(out, normalizeTask(task))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (s *FileTaskStore) Get(_ context.Context, id string) (TaskRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return TaskRecord{}, false, err
	}
	task, ok := db[id]
	return normalizeTask(task), ok, nil
}

func (s *FileTaskStore) Create(_ context.Context, task TaskRecord) (TaskRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return TaskRecord{}, err
	}
	now := time.Now().UTC()
	task = normalizeTask(task)
	if task.ID == "" {
		task.ID = newTaskID()
	}
	if task.CreatedAt.IsZero() {
		task.CreatedAt = now
	}
	task.UpdatedAt = now
	db[task.ID] = task
	if err := s.saveLocked(db); err != nil {
		return TaskRecord{}, err
	}
	return task, nil
}

func (s *FileTaskStore) ClaimAvailable(_ context.Context, id string, username string) (TaskRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	username = normalizeUsername(username)
	if username == "" {
		return TaskRecord{}, false, errors.New("task pool claim requires username")
	}
	db, err := s.loadLocked()
	if err != nil {
		return TaskRecord{}, false, err
	}
	task, ok := db[id]
	if !ok {
		return TaskRecord{}, false, nil
	}
	task = normalizeTask(task)
	if task.Assignee != "" || !strings.EqualFold(stringFromAny(task.Metadata["pool_status"]), "available") {
		return TaskRecord{}, false, nil
	}
	task.Assignee = username
	task.Metadata["pool_status"] = "claimed"
	task.UpdatedAt = time.Now().UTC()
	db[id] = task
	if err := s.saveLocked(db); err != nil {
		return TaskRecord{}, false, err
	}
	return task, true, nil
}

func (s *FileTaskStore) Update(_ context.Context, id string, patch map[string]any) (TaskRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return TaskRecord{}, false, err
	}
	task, ok := db[id]
	if !ok {
		return TaskRecord{}, false, nil
	}
	task = applyTaskPatch(task, patch)
	task.UpdatedAt = time.Now().UTC()
	db[id] = task
	if err := s.saveLocked(db); err != nil {
		return TaskRecord{}, false, err
	}
	return normalizeTask(task), true, nil
}

func (s *FileTaskStore) MarkDone(ctx context.Context, id string) (TaskRecord, bool, error) {
	return s.Update(ctx, id, map[string]any{"status": "done", "completed_at": time.Now().UTC().Format(time.RFC3339)})
}

func (s *FileTaskStore) loadLocked() (map[string]TaskRecord, error) {
	if s.path == "" {
		return map[string]TaskRecord{}, nil
	}
	body, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]TaskRecord{}, nil
		}
		return nil, err
	}
	var db map[string]TaskRecord
	if err := json.Unmarshal(body, &db); err != nil {
		return nil, err
	}
	return db, nil
}

func (s *FileTaskStore) saveLocked(db map[string]TaskRecord) error {
	if s.path == "" {
		return errors.New("task file path is not configured")
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(db, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return os.WriteFile(s.path, body, 0o600)
}

type SQLTaskStore struct {
	db *sql.DB
}

type sqlTaskQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type sqlTaskMutator interface {
	sqlTaskQueryer
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

var (
	taskRefWhere  = sqlref.IDOrLegacy("id", "legacy_id", "$1")
	taskRefWhereT = sqlref.IDOrLegacy("t.id", "t.legacy_id", "$1")
)

func NewSQLTaskStore(db *sql.DB) *SQLTaskStore {
	return &SQLTaskStore{db: db}
}

func (s *SQLTaskStore) List(ctx context.Context, filter TaskFilter) ([]TaskRecord, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 5000 {
		limit = 5000
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT t.legacy_id, t.title, t.description, t.status, t.priority, COALESCE(assignee.username, ''), COALESCE(creator.username, ''), COALESCE(t.due_at::text, ''), COALESCE(t.metadata, '{}'::jsonb)::text, t.created_at, t.updated_at, COALESCE(t.completed_at::text, '')
FROM tasks t
LEFT JOIN users assignee ON assignee.id = t.assignee_user_id
LEFT JOIN users creator ON creator.id = t.creator_user_id
WHERE ($1 = '' OR t.status = $1)
ORDER BY t.created_at DESC
LIMIT $2`, filter.Status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskRecord{}
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, task)
	}
	return out, rows.Err()
}

func (s *SQLTaskStore) Get(ctx context.Context, id string) (TaskRecord, bool, error) {
	return s.get(ctx, s.db, id)
}

func (s *SQLTaskStore) ListOpenRescheduleDescendants(ctx context.Context, id string) ([]TaskRecord, error) {
	return s.listOpenRescheduleDescendants(ctx, s.db, id, false)
}

func (s *SQLTaskStore) ListOpenRescheduleDescendantsTx(ctx context.Context, tx *sql.Tx, id string) ([]TaskRecord, error) {
	if tx == nil {
		return nil, errors.New("task transaction required")
	}
	return s.listOpenRescheduleDescendants(ctx, tx, id, true)
}

type sqlTaskRowsQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (s *SQLTaskStore) listOpenRescheduleDescendants(ctx context.Context, queryer sqlTaskRowsQueryer, id string, lock bool) ([]TaskRecord, error) {
	lockClause := ""
	if lock {
		lockClause = " FOR UPDATE OF t"
	}
	rows, err := queryer.QueryContext(ctx, `
WITH RECURSIVE descendants(id, task_id, path) AS (
  SELECT t.id, COALESCE(t.legacy_id, t.id::text), ARRAY[$1::text, COALESCE(t.legacy_id, t.id::text)]
  FROM tasks t
  WHERE t.metadata ? 'rescheduled_from'
    AND t.metadata->>'rescheduled_from' = $1
  UNION ALL
  SELECT child.id, COALESCE(child.legacy_id, child.id::text),
         descendants.path || COALESCE(child.legacy_id, child.id::text)
  FROM tasks child
  JOIN descendants ON child.metadata->>'rescheduled_from' = descendants.task_id
  WHERE child.metadata ? 'rescheduled_from'
    AND NOT COALESCE(child.legacy_id, child.id::text) = ANY(descendants.path)
)
SELECT t.legacy_id, t.title, t.description, t.status, t.priority,
       COALESCE(assignee.username, ''), COALESCE(creator.username, ''),
       COALESCE(t.due_at::text, ''), COALESCE(t.metadata, '{}'::jsonb)::text,
       t.created_at, t.updated_at, COALESCE(t.completed_at::text, '')
FROM descendants
JOIN tasks t ON t.id = descendants.id
LEFT JOIN users assignee ON assignee.id = t.assignee_user_id
LEFT JOIN users creator ON creator.id = t.creator_user_id
WHERE t.status = 'open'
  AND LOWER(COALESCE(t.metadata->>'reason', '')) = 'replanner-rescheduled'
  AND LOWER(COALESCE(t.metadata->>'hard_deleted', 'false')) NOT IN ('true', '1')
  AND LOWER(COALESCE(t.metadata->>'deleted_mode', '')) <> 'hard'
ORDER BY t.created_at, COALESCE(t.legacy_id, t.id::text)`+lockClause, strings.TrimSpace(id))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskRecord{}
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, task)
	}
	return out, rows.Err()
}

func (s *SQLTaskStore) GetForUpdateTx(ctx context.Context, tx *sql.Tx, id string) (TaskRecord, bool, error) {
	if tx == nil {
		return TaskRecord{}, false, errors.New("task transaction required")
	}
	row := tx.QueryRowContext(ctx, `
SELECT t.legacy_id, t.title, t.description, t.status, t.priority, COALESCE(assignee.username, ''), COALESCE(creator.username, ''), COALESCE(t.due_at::text, ''), COALESCE(t.metadata, '{}'::jsonb)::text, t.created_at, t.updated_at, COALESCE(t.completed_at::text, '')
FROM tasks t
LEFT JOIN users assignee ON assignee.id = t.assignee_user_id
LEFT JOIN users creator ON creator.id = t.creator_user_id
WHERE `+taskRefWhereT+`
LIMIT 1
FOR UPDATE OF t`, id)
	task, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskRecord{}, false, nil
	}
	return task, err == nil, err
}

func (s *SQLTaskStore) get(ctx context.Context, queryer sqlTaskQueryer, id string) (TaskRecord, bool, error) {
	row := queryer.QueryRowContext(ctx, `
SELECT t.legacy_id, t.title, t.description, t.status, t.priority, COALESCE(assignee.username, ''), COALESCE(creator.username, ''), COALESCE(t.due_at::text, ''), COALESCE(t.metadata, '{}'::jsonb)::text, t.created_at, t.updated_at, COALESCE(t.completed_at::text, '')
FROM tasks t
LEFT JOIN users assignee ON assignee.id = t.assignee_user_id
LEFT JOIN users creator ON creator.id = t.creator_user_id
WHERE `+taskRefWhereT+`
LIMIT 1`, id)
	task, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskRecord{}, false, nil
	}
	return task, err == nil, err
}

func (s *SQLTaskStore) Create(ctx context.Context, task TaskRecord) (TaskRecord, error) {
	return s.create(ctx, s.db, task)
}

func (s *SQLTaskStore) CreateTx(ctx context.Context, tx *sql.Tx, task TaskRecord) (TaskRecord, error) {
	if tx == nil {
		return TaskRecord{}, errors.New("task transaction required")
	}
	return s.create(ctx, tx, task)
}

func (s *SQLTaskStore) ClaimAvailable(ctx context.Context, id string, username string) (TaskRecord, bool, error) {
	username = normalizeUsername(username)
	if username == "" {
		return TaskRecord{}, false, errors.New("task pool claim requires username")
	}
	assigneeID, err := s.optionalUser(ctx, username)
	if err != nil {
		return TaskRecord{}, false, err
	}
	var claimedID string
	err = s.db.QueryRowContext(ctx, `
UPDATE tasks
SET assignee_user_id = $2,
    metadata = COALESCE(metadata, '{}'::jsonb) || '{"pool_status":"claimed"}'::jsonb,
    updated_at = now()
WHERE `+taskRefWhere+`
  AND assignee_user_id IS NULL
  AND metadata->>'pool_status' = 'available'
RETURNING legacy_id`, id, assigneeID).Scan(&claimedID)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskRecord{}, false, nil
	}
	if err != nil {
		return TaskRecord{}, false, err
	}
	claimed, found, err := s.Get(ctx, claimedID)
	return claimed, found, err
}

func (s *SQLTaskStore) create(ctx context.Context, queryer sqlTaskQueryer, task TaskRecord) (TaskRecord, error) {
	task = normalizeTask(task)
	if task.ID == "" {
		task.ID = newTaskID()
	}
	creatorID, err := s.optionalUserWith(ctx, queryer, task.Creator)
	if err != nil {
		return TaskRecord{}, err
	}
	assigneeID, err := s.optionalUserWith(ctx, queryer, task.Assignee)
	if err != nil {
		return TaskRecord{}, err
	}
	metadataBody, _ := json.Marshal(task.Metadata)
	createdAt := task.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	updatedAt := task.UpdatedAt
	if updatedAt.IsZero() {

		updatedAt = createdAt
		if now := time.Now().UTC(); updatedAt.Before(now) {
			updatedAt = now
		}
	}
	var id string
	err = queryer.QueryRowContext(ctx, `
INSERT INTO tasks (legacy_id, title, description, status, priority, creator_user_id, assignee_user_id, due_at, metadata, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, '')::timestamptz, $9::jsonb, $10::timestamptz, $11::timestamptz)
RETURNING legacy_id`, task.ID, task.Title, task.Description, task.Status, task.Priority, creatorID, assigneeID, task.DueAt, string(metadataBody), createdAt.Format(time.RFC3339Nano), updatedAt.Format(time.RFC3339Nano)).Scan(&id)
	if err != nil {
		return TaskRecord{}, err
	}
	created, _, err := s.get(ctx, queryer, id)
	return created, err
}

func (s *SQLTaskStore) Update(ctx context.Context, id string, patch map[string]any) (TaskRecord, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TaskRecord{}, false, err
	}
	defer tx.Rollback()
	updated, found, err := s.updateWith(ctx, tx, id, patch)
	if err != nil || !found {
		return updated, found, err
	}
	if err = tx.Commit(); err != nil {
		return TaskRecord{}, false, err
	}
	return updated, true, nil
}

func (s *SQLTaskStore) UpdateTx(ctx context.Context, tx *sql.Tx, id string, patch map[string]any) (TaskRecord, bool, error) {
	if tx == nil {
		return TaskRecord{}, false, errors.New("task transaction required")
	}
	return s.updateWith(ctx, tx, id, patch)
}

func (s *SQLTaskStore) UpdateCompletionTx(ctx context.Context, tx *sql.Tx, current TaskRecord, patch map[string]any) (TaskRecord, bool, error) {
	if tx == nil {
		return TaskRecord{}, false, errors.New("task transaction required")
	}
	current = applyTaskPatch(current, patch)
	metadataBody, err := json.Marshal(current.Metadata)
	if err != nil {
		return TaskRecord{}, false, err
	}
	var updatedAt time.Time
	err = tx.QueryRowContext(ctx, `
UPDATE tasks
SET status=$2, completed_at=NULLIF($3,'')::timestamptz, metadata=$4::jsonb, updated_at=now()
WHERE `+taskRefWhere+`
RETURNING updated_at`, current.ID, current.Status, current.CompletedAt, string(metadataBody)).Scan(&updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskRecord{}, false, nil
	}
	if err != nil {
		return TaskRecord{}, false, err
	}
	current.UpdatedAt = updatedAt
	return normalizeTask(current), true, nil
}

func (s *SQLTaskStore) updateWith(ctx context.Context, queryer *sql.Tx, id string, patch map[string]any) (TaskRecord, bool, error) {

	current, ok, err := s.GetForUpdateTx(ctx, queryer, id)
	if err != nil || !ok {
		return TaskRecord{}, ok, err
	}
	current = applyTaskPatch(current, patch)
	assigneeID, err := s.optionalUserWith(ctx, queryer, current.Assignee)
	if err != nil {
		return TaskRecord{}, false, err
	}
	metadataBody, _ := json.Marshal(current.Metadata)
	result, err := queryer.ExecContext(ctx, `
UPDATE tasks SET
  title = $2,
  description = $3,
  status = $4,
  priority = $5,
  assignee_user_id = $6,
  due_at = NULLIF($7, '')::timestamptz,
  completed_at = NULLIF($8, '')::timestamptz,
  metadata = $9::jsonb,
  updated_at = now()
WHERE `+taskRefWhere, id, current.Title, current.Description, current.Status, current.Priority, assigneeID, current.DueAt, current.CompletedAt, string(metadataBody))
	if err != nil {
		return TaskRecord{}, false, err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return TaskRecord{}, false, nil
	}
	updated, _, err := s.get(ctx, queryer, id)
	return updated, true, err
}

func (s *SQLTaskStore) MarkDone(ctx context.Context, id string) (TaskRecord, bool, error) {
	return s.Update(ctx, id, map[string]any{"status": "done", "completed_at": time.Now().UTC().Format(time.RFC3339)})
}

func (s *SQLTaskStore) optionalUser(ctx context.Context, username string) (any, error) {
	return s.optionalUserWith(ctx, s.db, username)
}

func (s *SQLTaskStore) optionalUserWith(ctx context.Context, queryer sqlTaskQueryer, username string) (any, error) {
	username = normalizeUsername(username)
	if username == "" {
		return nil, nil
	}
	var id string
	err := queryer.QueryRowContext(ctx, `
INSERT INTO users (username, display_name, status, source)
VALUES ($1, $1, 'active', 'worker')
ON CONFLICT (username) DO UPDATE SET updated_at = now()
RETURNING id`, username).Scan(&id)
	return id, err
}

func scanTask(row interface {
	Scan(dest ...any) error
}) (TaskRecord, error) {
	var task TaskRecord
	var metadata string
	if err := row.Scan(&task.ID, &task.Title, &task.Description, &task.Status, &task.Priority, &task.Assignee, &task.Creator, &task.DueAt, &metadata, &task.CreatedAt, &task.UpdatedAt, &task.CompletedAt); err != nil {
		return TaskRecord{}, err
	}
	_ = json.Unmarshal([]byte(metadata), &task.Metadata)
	return normalizeTask(task), nil
}

func normalizeTask(task TaskRecord) TaskRecord {
	task.ID = strings.TrimSpace(task.ID)
	task.Title = strings.TrimSpace(task.Title)
	if task.Title == "" {
		task.Title = strings.TrimSpace(task.Description)
	}
	task.Status = normalizeTaskStatus(firstString(task.Status, "open"))
	task.Priority = normalizeTaskPriority(firstString(task.Priority, "normal"))
	task.Assignee = normalizeUsername(task.Assignee)
	task.Creator = normalizeUsername(task.Creator)
	if task.Metadata == nil {
		task.Metadata = map[string]any{}
	}
	return task
}

func applyTaskPatch(task TaskRecord, patch map[string]any) TaskRecord {
	if task.Metadata == nil {
		task.Metadata = map[string]any{}
	}
	if value := strings.TrimSpace(stringFrom(patch, "title")); value != "" {
		task.Title = value
	}
	if value := strings.TrimSpace(stringFrom(patch, "message")); value != "" {
		task.Title = value
	}
	if value := strings.TrimSpace(stringFrom(patch, "description")); value != "" {
		task.Description = value
	}
	if value := strings.TrimSpace(stringFrom(patch, "details")); value != "" {
		task.Description = value
	}
	if value := strings.TrimSpace(stringFrom(patch, "status")); value != "" {
		task.Status = normalizeTaskStatus(value)
	}
	if value := strings.TrimSpace(stringFrom(patch, "priority")); value != "" {
		task.Priority = normalizeTaskPriority(value)
	}
	if value := strings.TrimSpace(firstString(stringFrom(patch, "assignee"), stringFrom(patch, "assignee_username"))); value != "" {
		task.Assignee = normalizeUsername(value)
	}
	if assignees := anyStrings(patch["assignees"]); len(assignees) > 0 {
		task.Assignee = normalizeUsername(assignees[0])
		task.Metadata["assignees"] = assignees
	}
	if value, supplied := patch["due_at"]; supplied {
		if value == nil {
			task.DueAt = ""
		} else if text, ok := value.(string); ok {
			task.DueAt = strings.TrimSpace(text)
		}
	}
	if value := strings.TrimSpace(stringFrom(patch, "completed_at")); value != "" {
		task.CompletedAt = value
	}

	if task.Status == "done" && strings.TrimSpace(task.CompletedAt) == "" {
		task.CompletedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if metadata := mapFromAny(patch["metadata"]); len(metadata) > 0 {
		for key, value := range metadata {
			task.Metadata[key] = value
		}
	}
	for key, value := range patch {
		if shouldKeepTaskPatchMetadata(key) {
			task.Metadata[key] = value
		}
	}
	return normalizeTask(task)
}

func shouldKeepTaskPatchMetadata(key string) bool {
	key = strings.TrimSpace(key)
	if key == "" {
		return false
	}
	switch key {
	case "id", "_update_for", "title", "message", "description", "details", "status", "priority", "assignee", "assignee_username", "due_at", "completed_at", "metadata":
		return false
	default:
		return true
	}
}

func normalizeTaskStatus(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "accepted", "declined", "in_progress", "done", "cancelled":
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return "open"
	}
}

func normalizeTaskPriority(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "low", "high", "urgent":
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return "normal"
	}
}

func newTaskID() string {
	return "task-" + strings.ReplaceAll(time.Now().UTC().Format("20060102-150405.000000000"), ".", "-")
}
