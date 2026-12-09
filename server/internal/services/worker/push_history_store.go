package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

type PushHistoryStore interface {
	Append(ctx context.Context, entry map[string]any) error
	List(ctx context.Context, filter PushHistoryFilter) ([]map[string]any, error)
}

type SQLPushHistoryStore struct {
	db *sql.DB
}

func NewSQLPushHistoryStore(db *sql.DB) *SQLPushHistoryStore {
	return &SQLPushHistoryStore{db: db}
}

func (s *SQLPushHistoryStore) Append(ctx context.Context, entry map[string]any) error {
	now := time.Now().UTC()
	id := firstString(stringFromAny(entry["id"]), "push-"+now.Format("20060102T150405.000000000"))
	at := firstString(stringFromAny(entry["at"]), now.Format(time.RFC3339Nano))
	entry = cloneMap(entry)
	entry["id"] = id
	entry["at"] = at
	recipients, _ := json.Marshal(stringSliceFromAny(entry["recipients"]))
	payload, _ := json.Marshal(entry)
	_, err := s.db.ExecContext(ctx, `
INSERT INTO push_history_events (id, scope, event, status, username, kind, provider, platform, recipients, payload, created_at,
  source,event_id,topic_key,policy_action,batch_id,priority,scheduled_at,released_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10::jsonb,$11::timestamptz,$12,$13,$14,$15,$16,$17,$18::timestamptz,$19::timestamptz)
ON CONFLICT (id) DO UPDATE SET
  scope = EXCLUDED.scope,
  event = EXCLUDED.event,
  status = EXCLUDED.status,
  username = EXCLUDED.username,
  kind = EXCLUDED.kind,
  provider = EXCLUDED.provider,
  platform = EXCLUDED.platform,
  recipients = EXCLUDED.recipients,
  payload = EXCLUDED.payload,
  created_at = EXCLUDED.created_at,
  source=EXCLUDED.source,event_id=EXCLUDED.event_id,topic_key=EXCLUDED.topic_key,
  policy_action=EXCLUDED.policy_action,batch_id=EXCLUDED.batch_id,priority=EXCLUDED.priority,
  scheduled_at=EXCLUDED.scheduled_at,released_at=EXCLUDED.released_at`,
		id,
		normalizeUsername(stringFromAny(entry["scope"])),
		normalizeUsername(stringFromAny(entry["event"])),
		normalizeUsername(stringFromAny(entry["status"])),
		normalizeUsername(stringFromAny(entry["username"])),
		normalizeUsername(stringFromAny(entry["kind"])),
		normalizeUsername(stringFromAny(entry["provider"])),
		normalizeUsername(stringFromAny(entry["platform"])),
		string(recipients),
		string(payload),
		at,
		stringFromAny(entry["source"]), stringFromAny(entry["event_id"]), stringFromAny(entry["topic_key"]),
		stringFromAny(entry["policy_action"]), stringFromAny(entry["batch_id"]), stringFromAny(entry["priority"]),
		nullTimeString(entry["scheduled_at"]), nullTimeString(entry["released_at"]),
	)
	return err
}

func nullTimeString(value any) any {
	if typed, ok := value.(time.Time); ok {
		if typed.IsZero() {
			return nil
		}
		return typed.UTC().Format(time.RFC3339Nano)
	}
	text := strings.TrimSpace(stringFromAny(value))
	if text == "" {
		return nil
	}
	return text
}

func (s *SQLPushHistoryStore) List(ctx context.Context, filter PushHistoryFilter) ([]map[string]any, error) {
	filter = normalizePushHistoryFilter(filter)
	rows, err := s.db.QueryContext(ctx, `
SELECT payload::text
FROM push_history_events
WHERE ($1 = '' OR scope = $1)
  AND ($2 = '' OR status = $2)
  AND ($3 = '' OR username = $3 OR recipients ? $3)
  AND ($4 = '' OR lower(payload::text) LIKE '%' || $4 || '%')
ORDER BY created_at DESC
LIMIT $5`, filter.Scope, filter.Status, filter.Username, filter.Query, filter.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var payloadRaw string
		if err := rows.Scan(&payloadRaw); err != nil {
			return nil, err
		}
		row := map[string]any{}
		if err := json.Unmarshal([]byte(payloadRaw), &row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func normalizePushHistoryFilter(filter PushHistoryFilter) PushHistoryFilter {
	filter.Scope = normalizeUsername(filter.Scope)
	filter.Status = normalizeUsername(filter.Status)
	filter.Username = normalizeUsername(filter.Username)
	filter.Query = strings.ToLower(strings.TrimSpace(filter.Query))
	if filter.Limit <= 0 {
		filter.Limit = 100
	}
	if filter.Limit > 1000 {
		filter.Limit = 1000
	}
	return filter
}
