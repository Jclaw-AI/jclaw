package worker

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

type slotNotifyStats struct {
	SlotCount  int
	LastSlotAt time.Time
	HasKind    bool
}

type workerNotificationDedupeStore interface {
	SlotNotifyStats(ctx context.Context, taskID, kind string) (slotNotifyStats, error)
	HasKindWithAttr(ctx context.Context, kind, attrKey, attrValue string) (bool, error)
}

func (s *SQLWorkerNotificationStore) SlotNotifyStats(ctx context.Context, taskID, kind string) (slotNotifyStats, error) {
	var out slotNotifyStats
	var last sql.NullTime
	err := s.db.QueryRowContext(ctx, `
SELECT
  count(*) FILTER (WHERE kind LIKE 'slot-%'),
  max(created_at) FILTER (WHERE kind LIKE 'slot-%'),
  COALESCE(bool_or(kind = $2), false)
FROM worker_notifications
WHERE task_id = $1`, taskID, kind).Scan(&out.SlotCount, &last, &out.HasKind)
	if err != nil {
		return slotNotifyStats{}, err
	}
	if last.Valid {
		out.LastSlotAt = last.Time
	}
	return out, nil
}

func (s *SQLWorkerNotificationStore) HasKindWithAttr(ctx context.Context, kind, attrKey, attrValue string) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, `
SELECT EXISTS (
  SELECT 1
  FROM worker_notifications wn
  JOIN worker_notification_attributes a ON a.notification_id = wn.id AND a.attr_key = $2
  WHERE wn.kind = $1 AND a.attr_value = $3
)`, kind, attrKey, attrValue).Scan(&exists)
	return exists, err
}

func (s *Service) slotNotifyStatsFor(taskID, kind string) (slotNotifyStats, bool) {
	if store, isDedupe := s.notifications.(workerNotificationDedupeStore); isDedupe && s.notifications != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		stats, err := store.SlotNotifyStats(ctx, taskID, kind)
		return stats, err == nil
	}
	var out slotNotifyStats
	for _, row := range s.readNotificationRows() {
		if stringFromAny(row["task_id"]) != taskID {
			continue
		}
		rowKind := stringFromAny(row["kind"])
		if kind != "" && rowKind == kind {
			out.HasKind = true
		}
		if !strings.HasPrefix(rowKind, "slot-") {
			continue
		}
		out.SlotCount++
		if ts, ok := parseWorkerTime(firstString(stringFromAny(row["at"]), stringFromAny(row["created_at"]))); ok {
			if out.LastSlotAt.IsZero() || ts.After(out.LastSlotAt) {
				out.LastSlotAt = ts
			}
		}
	}
	return out, true
}
