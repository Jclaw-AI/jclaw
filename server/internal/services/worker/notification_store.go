package worker

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"
	"strings"
	"time"
)

type WorkerNotificationStore interface {
	List(ctx context.Context) ([]map[string]any, error)
	Append(ctx context.Context, row map[string]any) error
}

type SQLWorkerNotificationStore struct {
	db *sql.DB
}

func NewSQLWorkerNotificationStore(db *sql.DB) *SQLWorkerNotificationStore {
	return &SQLWorkerNotificationStore{db: db}
}

func (s *SQLWorkerNotificationStore) List(ctx context.Context) ([]map[string]any, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id::text, task_id, kind, source, created_at::text
FROM worker_notifications
ORDER BY created_at ASC
LIMIT 10000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	notificationIDs := []string{}
	for rows.Next() {
		var id, taskID, kind, source, createdAt string
		if err := rows.Scan(&id, &taskID, &kind, &source, &createdAt); err != nil {
			return nil, err
		}
		row := map[string]any{
			"id":      id,
			"task_id": taskID,
			"kind":    kind,
			"source":  source,
			"at":      createdAt,
		}
		out = append(out, row)
		notificationIDs = append(notificationIDs, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	targets, err := s.listTargets(ctx, notificationIDs)
	if err != nil {
		return nil, err
	}
	attrs, err := s.listAttributes(ctx, notificationIDs)
	if err != nil {
		return nil, err
	}
	for index, notificationID := range notificationIDs {
		if targets := targets[notificationID]; len(targets) > 0 {
			out[index]["target"] = strings.Join(targets, ",")
		}
		if values := attrs[notificationID]; len(values) > 0 {
			for key, value := range values {
				if _, exists := out[index][key]; !exists {
					out[index][key] = value
				}
			}
		}
	}
	return out, nil
}

func (s *SQLWorkerNotificationStore) Append(ctx context.Context, row map[string]any) error {
	createdAt := firstString(stringFromAny(row["at"]), stringFromAny(row["created_at"]), time.Now().UTC().Format(time.RFC3339))
	targets := normalizeWorkerUsernames(anyStrings(row["targets"]))
	if len(targets) == 0 {
		targets = normalizeWorkerUsernames(anyStrings(row["target"]))
	}
	if len(targets) == 0 {
		if target := normalizeUsername(stringFromAny(row["target"])); target != "" {
			targets = []string{target}
		}
	}
	if len(targets) == 0 {
		return errors.New("worker notification requires target")
	}
	attrs := cloneMap(row)
	for _, key := range []string{"task_id", "kind", "target", "targets", "source", "at", "created_at"} {
		delete(attrs, key)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	var notificationID string
	legacyKey := firstString(stringFromAny(row["id"]), stringFromAny(row["legacy_key"]))
	if legacyKey != "" {
		err = tx.QueryRowContext(ctx, `
INSERT INTO worker_notifications (task_id, kind, source, legacy_key, created_at)
VALUES ($1, $2, $3, $4, $5::timestamptz)
ON CONFLICT (legacy_key) WHERE legacy_key <> '' DO UPDATE SET
  task_id = EXCLUDED.task_id,
  kind = EXCLUDED.kind,
  source = EXCLUDED.source,
  created_at = EXCLUDED.created_at
RETURNING id::text`,
			stringFromAny(row["task_id"]),
			stringFromAny(row["kind"]),
			stringFromAny(row["source"]),
			legacyKey,
			createdAt,
		).Scan(&notificationID)
	} else {
		err = tx.QueryRowContext(ctx, `
INSERT INTO worker_notifications (task_id, kind, source, legacy_key, created_at)
VALUES ($1, $2, $3, '', $4::timestamptz)
RETURNING id::text`,
			stringFromAny(row["task_id"]),
			stringFromAny(row["kind"]),
			stringFromAny(row["source"]),
			createdAt,
		).Scan(&notificationID)
	}
	if err != nil {
		return err
	}
	if err := replaceWorkerNotificationTargets(ctx, tx, notificationID, targets); err != nil {
		return err
	}
	if err := replaceWorkerNotificationAttrs(ctx, tx, notificationID, attrs); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

var workerNotificationIDsIn = sqlref.UUIDInCSV("notification_id", "$1")

func (s *SQLWorkerNotificationStore) listTargets(ctx context.Context, notificationIDs []string) (map[string][]string, error) {
	out := map[string][]string{}
	if len(notificationIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT notification_id::text, target
FROM worker_notification_targets
WHERE `+workerNotificationIDsIn+`
ORDER BY notification_id, ordinal`, strings.Join(notificationIDs, ","))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, target string
		if err := rows.Scan(&id, &target); err != nil {
			return nil, err
		}
		out[id] = append(out[id], target)
	}
	return out, rows.Err()
}

func (s *SQLWorkerNotificationStore) listAttributes(ctx context.Context, notificationIDs []string) (map[string]map[string]any, error) {
	out := map[string]map[string]any{}
	if len(notificationIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT notification_id::text, attr_key, attr_value
FROM worker_notification_attributes
WHERE `+workerNotificationIDsIn+`
ORDER BY notification_id, attr_key`, strings.Join(notificationIDs, ","))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, key, value string
		if err := rows.Scan(&id, &key, &value); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[string]any{}
		}
		out[id][key] = value
	}
	return out, rows.Err()
}

func replaceWorkerNotificationTargets(ctx context.Context, tx *sql.Tx, notificationID string, targets []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM worker_notification_targets WHERE notification_id = $1::uuid`, notificationID); err != nil {
		return err
	}
	for index, target := range targets {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO worker_notification_targets (notification_id, ordinal, target)
VALUES ($1::uuid, $2, $3)`, notificationID, index, normalizeUsername(target)); err != nil {
			return err
		}
	}
	return nil
}

func replaceWorkerNotificationAttrs(ctx context.Context, tx *sql.Tx, notificationID string, attrs map[string]any) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM worker_notification_attributes WHERE notification_id = $1::uuid`, notificationID); err != nil {
		return err
	}
	for key, value := range attrs {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO worker_notification_attributes (notification_id, attr_key, attr_value)
VALUES ($1::uuid, $2, $3)`, notificationID, key, stringifyWorkerNotificationValue(value)); err != nil {
			return err
		}
	}
	return nil
}

func stringifyWorkerNotificationValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(typed)
	case []any:
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			if text := stringifyWorkerNotificationValue(item); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, ",")
	case []string:
		return strings.Join(typed, ",")
	case bool:
		if typed {
			return "true"
		}
		return "false"
	default:
		return strings.TrimSpace(fmt.Sprint(typed))
	}
}

type workerNotifyCount struct {
	Slot, Stale, Due, Other, Total int
	LastAt                         string
}

func (s *SQLWorkerNotificationStore) CountsByTask(ctx context.Context, taskIDs []string) (map[string]workerNotifyCount, error) {
	ids := make([]string, 0, len(taskIDs))
	seen := make(map[string]struct{}, len(taskIDs))
	for _, id := range taskIDs {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	out := map[string]workerNotifyCount{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT task_id,
       count(*) FILTER (WHERE lower(btrim(kind)) LIKE 'slot-%'),
       count(*) FILTER (WHERE lower(btrim(kind)) IN ('stale', 'chase')),
       count(*) FILTER (WHERE lower(btrim(kind)) IN ('due-soon', 'overdue')),
       count(*),
       max(created_at)::text
FROM worker_notifications
WHERE task_id = ANY($1::text[])
GROUP BY task_id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var taskID string
		var c workerNotifyCount
		if err := rows.Scan(&taskID, &c.Slot, &c.Stale, &c.Due, &c.Total, &c.LastAt); err != nil {
			return nil, err
		}
		c.Other = c.Total - c.Slot - c.Stale - c.Due
		out[taskID] = c
	}
	return out, rows.Err()
}
