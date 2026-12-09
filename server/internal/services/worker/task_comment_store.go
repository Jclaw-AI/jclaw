package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type TaskCommentStore interface {
	List(ctx context.Context, taskID string) ([]map[string]any, error)
	Append(ctx context.Context, comment map[string]any) error
}

type SQLTaskCommentStore struct {
	db *sql.DB
}

func NewSQLTaskCommentStore(db *sql.DB) *SQLTaskCommentStore {
	return &SQLTaskCommentStore{db: db}
}

func (s *SQLTaskCommentStore) List(ctx context.Context, taskID string) ([]map[string]any, error) {
	where := "WHERE " + taskRefWhereT
	args := []any{taskID}
	if taskID == "" {
		where, args = "", nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT
  COALESCE(tc.legacy_id, tc.id::text),
  COALESCE(t.legacy_id, t.id::text),
  COALESCE(u.username, ''),
  tc.body,
  tc.source_post_id,
  COALESCE(tc.metadata, '{}'::jsonb)::text,
  tc.created_at::text,
  tc.updated_at::text
FROM task_comments tc
JOIN tasks t ON t.id = tc.task_id
LEFT JOIN users u ON u.id = tc.author_user_id
`+where+`
ORDER BY tc.created_at ASC, tc.id ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		comment, err := scanSQLTaskComment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, comment)
	}
	return out, rows.Err()
}

func (s *SQLTaskCommentStore) Append(ctx context.Context, comment map[string]any) error {
	return appendSQLTaskComment(ctx, s.db, comment)
}

func appendSQLTaskCommentTx(ctx context.Context, tx *sql.Tx, comment map[string]any) error {
	if tx == nil {
		return errors.New("task comment transaction required")
	}
	return appendSQLTaskComment(ctx, tx, comment)
}

func appendSQLTaskComment(ctx context.Context, queryer sqlTaskMutator, comment map[string]any) error {
	taskID := stringFromAny(comment["task_id"])
	if taskID == "" {
		return errors.New("task_id required")
	}
	taskUUID, err := lookupTaskUUIDWith(ctx, queryer, taskID)
	if err != nil {
		return err
	}
	if taskUUID == "" {
		return errors.New("task not found")
	}
	authorID, err := optionalTaskCommentUserWith(ctx, queryer, stringFromAny(comment["author_username"]))
	if err != nil {
		return err
	}
	metadata := cloneMap(comment)
	for _, key := range []string{"id", "task_id", "body", "created_at", "updated_at"} {
		delete(metadata, key)
	}
	metadataBody, _ := json.Marshal(metadata)
	createdAt := firstString(stringFromAny(comment["created_at"]), time.Now().UTC().Format(time.RFC3339))
	updatedAt := firstString(stringFromAny(comment["updated_at"]), createdAt)
	_, err = queryer.ExecContext(ctx, `
INSERT INTO task_comments (legacy_id, task_id, author_user_id, body, source_post_id, metadata, created_at, updated_at)
VALUES ($1, $2::uuid, $3, $4, $5, $6::jsonb, $7::timestamptz, $8::timestamptz)
ON CONFLICT (legacy_id) WHERE legacy_id IS NOT NULL AND legacy_id <> '' DO UPDATE SET
  body = EXCLUDED.body,
  source_post_id = EXCLUDED.source_post_id,
  metadata = EXCLUDED.metadata,
  updated_at = EXCLUDED.updated_at`,
		firstString(stringFromAny(comment["id"]), newTaskID()), taskUUID, authorID, stringFromAny(comment["body"]), stringFromAny(comment["mm_post_id"]), string(metadataBody), createdAt, updatedAt)
	return err
}

func lookupTaskUUIDWith(ctx context.Context, queryer sqlTaskQueryer, taskID string) (string, error) {
	var id string
	err := queryer.QueryRowContext(ctx, `SELECT id::text FROM tasks WHERE `+taskRefWhere+` LIMIT 1`, taskID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func optionalTaskCommentUserWith(ctx context.Context, queryer sqlTaskQueryer, username string) (any, error) {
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

func (s *SQLTaskCommentStore) lookupTaskUUID(ctx context.Context, taskID string) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT id::text FROM tasks WHERE `+taskRefWhere+` LIMIT 1`, taskID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (s *SQLTaskCommentStore) optionalUser(ctx context.Context, username string) (any, error) {
	username = normalizeUsername(username)
	if username == "" {
		return nil, nil
	}
	var id string
	err := s.db.QueryRowContext(ctx, `
INSERT INTO users (username, display_name, status, source)
VALUES ($1, $1, 'active', 'worker')
ON CONFLICT (username) DO UPDATE SET updated_at = now()
RETURNING id`, username).Scan(&id)
	return id, err
}

func scanSQLTaskComment(row interface {
	Scan(dest ...any) error
}) (map[string]any, error) {
	var id, taskID, author, body, sourcePostID, metadataRaw, createdAt, updatedAt string
	if err := row.Scan(&id, &taskID, &author, &body, &sourcePostID, &metadataRaw, &createdAt, &updatedAt); err != nil {
		return nil, err
	}
	comment := map[string]any{
		"id":              id,
		"task_id":         taskID,
		"body":            body,
		"author_username": normalizeUsername(author),
		"author_display":  firstString(normalizeUsername(author), "system"),
		"created_at":      createdAt,
		"updated_at":      updatedAt,
		"updates":         []any{},
	}
	if sourcePostID != "" {
		comment["mm_post_id"] = sourcePostID
	}
	metadata := map[string]any{}
	if err := json.Unmarshal([]byte(metadataRaw), &metadata); err == nil {
		for key, value := range metadata {
			comment[key] = value
		}
	}
	if _, ok := comment["updates"]; !ok {
		comment["updates"] = []any{}
	}
	return comment, nil
}
