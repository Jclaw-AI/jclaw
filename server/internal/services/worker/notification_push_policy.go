package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	pushPolicyLegacy  = "legacy"
	pushPolicyShadow  = "shadow"
	pushPolicyEnforce = "enforce"
)

type PushPolicyMetadata struct {
	EventID     string    `json:"event_id,omitempty"`
	Source      string    `json:"source,omitempty"`
	TopicKey    string    `json:"topic_key,omitempty"`
	Action      string    `json:"policy_action,omitempty"`
	Priority    string    `json:"priority,omitempty"`
	BatchID     string    `json:"batch_id,omitempty"`
	ScheduledAt time.Time `json:"scheduled_at,omitempty"`
	ReleasedAt  time.Time `json:"released_at,omitempty"`
}

type pushPolicyDecision struct {
	Action   string
	Priority string
	Source   string
	TopicKey string
	Rank     int
}

type pushIntent struct {
	ID          string
	EventID     string
	Recipient   string
	Source      string
	Kind        string
	Priority    string
	TopicKey    string
	Action      string
	DedupeKey   string
	Payload     PushPayload
	EventIDs    []string
	AvailableAt time.Time
	CreatedAt   time.Time
	Attempts    int
}

func classifyFeedPush(n FeedNotification) pushPolicyDecision {
	d := pushPolicyDecision{Action: "window", Priority: "normal", Source: "notification_feed", Rank: 20}
	if n.RefType == "task" && strings.TrimSpace(n.RefID) != "" {
		d.TopicKey = "task:" + strings.TrimSpace(n.RefID)
	}
	switch n.Kind {
	case feedAnnouncementPublished:

		d.Source = "announcement"
		d.Action, d.Priority, d.Rank = "immediate", "normal", 85
		d.TopicKey = "announcement:" + strings.TrimSpace(n.RefID)
	case feedPlanWorkbenchGoalOpen, feedPlanWorkbenchTaskAssigned:

		d.Source = "workbench_directory"
		d.Action, d.Priority, d.Rank = "immediate", "normal", 75
	case feedPlanWorkbenchReview:

		d.Source = "workbench_review"
		d.Action, d.Priority, d.Rank = "immediate", "normal", 80
	case feedTaskEscalated, feedTaskVoiceEscalated:
		d.Source = "task_escalation"
		d.Action, d.Priority, d.Rank = "immediate", "critical", 100
	case feedTaskUpdated:
		d.Source = "task_event"
		d.Action, d.Priority, d.Rank = "digest", "low", 10
	case feedDailyPlan, feedDailySummary:
		d.Source = "daily_digest"
		d.Action, d.Priority, d.Rank = "immediate", "normal", 80
	case feedTaskCompleted:
		d.Source = "task_event"
		d.Rank = 70
	case feedPlanSlotOverdue, feedTaskOverdue, feedTaskStale:
		d.Source = "slot_reminder"
		if n.Kind == feedTaskOverdue || n.Kind == feedTaskStale {
			d.Source = "task_chaser"
		}
		d.Rank = 60
	case feedPlanSlotDue, feedTaskDueSoon:
		d.Source = "slot_reminder"
		if n.Kind == feedTaskDueSoon {
			d.Source = "task_chaser"
		}
		d.Rank = 50
	case feedPlanSlotStart:
		d.Source = "slot_reminder"
		d.Rank = 40
	case feedPlanSlotSoon:
		d.Source = "slot_reminder"
		d.Rank = 30
	default:
		if n.RefType == "task" {
			d.Source = "task_event"
		}
	}
	return d
}

func chaserPushDecision(taskID, kind string) pushPolicyDecision {
	rank := 50
	if kind == "overdue" || kind == "stale" {
		rank = 60
	}
	return pushPolicyDecision{Action: "window", Priority: "normal", Source: "task_chaser", TopicKey: "task:" + taskID, Rank: rank}
}

func (s *Service) submitPolicyPush(ctx context.Context, recipients []string, payload PushPayload, decision pushPolicyDecision, dedupeBase string) map[string]any {
	recipients = uniqueUsernames(recipients)
	if len(recipients) == 0 {
		return map[string]any{"ok": true, "queued": false, "delivered": 0}
	}
	mode := s.config.NotificationPolicyMode
	if s.pushIntents == nil || mode == pushPolicyLegacy || decision.Action == "immediate" {
		now := time.Now().UTC()
		if payload.Policy == nil {
			payload.Policy = &PushPolicyMetadata{}
		}
		if payload.Policy.EventID == "" {
			payload.Policy.EventID = uuid.NewString()
		}
		if payload.Policy.Source == "" {
			payload.Policy.Source = decision.Source
		}
		if payload.Policy.TopicKey == "" {
			payload.Policy.TopicKey = decision.TopicKey
		}
		if payload.Policy.Action == "" {
			payload.Policy.Action = "immediate"
		}
		if payload.Policy.Priority == "" {
			payload.Policy.Priority = decision.Priority
		}
		if payload.Policy.ScheduledAt.IsZero() {
			payload.Policy.ScheduledAt = now
		}
		if payload.Policy.ReleasedAt.IsZero() {
			payload.Policy.ReleasedAt = now
		}
		return s.dispatchPush(ctx, recipients, payload)
	}
	if mode == pushPolicyShadow {
		_ = s.recordPolicyHistory(decision, recipients, payload, "shadow")
		now := time.Now().UTC()
		payload.Policy = &PushPolicyMetadata{EventID: uuid.NewString(), Source: decision.Source, TopicKey: decision.TopicKey, Action: "shadow-immediate", Priority: decision.Priority, ScheduledAt: now, ReleasedAt: now}
		return s.dispatchPush(ctx, recipients, payload)
	}
	now := time.Now().UTC()
	queued := 0
	for _, recipient := range recipients {
		eventID := uuid.NewString()
		dedupeKey := strings.TrimSpace(dedupeBase)
		if dedupeKey == "" {
			dedupeKey = eventID
		} else {
			dedupeKey += ":" + recipient
		}
		availableAt := notificationBucketEnd(now, s.config.NotificationMergeWindow)
		if decision.Action == "digest" {
			availableAt = nextDigestSummaryAt(now)
		}
		intent := pushIntent{EventID: eventID, Recipient: recipient, Source: decision.Source, Kind: payload.Kind, Priority: decision.Priority, TopicKey: decision.TopicKey, Action: decision.Action, DedupeKey: dedupeKey, Payload: payload, EventIDs: []string{eventID}, AvailableAt: availableAt, CreatedAt: now}
		if err := s.pushIntents.Upsert(ctx, intent, decision.Rank); err != nil {

			log.Printf("worker notification push intent enqueue failed recipient=%s source=%s kind=%s action=%s: %v", recipient, decision.Source, payload.Kind, decision.Action, err)
			payload.Policy = &PushPolicyMetadata{EventID: eventID, Source: decision.Source, TopicKey: decision.TopicKey, Action: "queue-fallback", Priority: decision.Priority, ScheduledAt: now, ReleasedAt: now}
			s.dispatchPush(ctx, []string{recipient}, payload)
			continue
		}
		queued++
		if decision.TopicKey != "" && decision.Rank >= 70 {
			_ = s.pushIntents.CancelLowerRank(ctx, recipient, decision.TopicKey, decision.Rank)
		}
	}
	return map[string]any{"ok": true, "queued": queued > 0, "delivered": 0, "intents": queued}
}

func shouldReplacePushIntent(existingRank, incomingRank int) bool {
	return incomingRank >= existingRank
}

func (s *Service) recordPolicyHistory(decision pushPolicyDecision, recipients []string, payload PushPayload, action string) error {
	return s.appendPushHistory(map[string]any{"scope": "push", "event": "policy", "status": "observed", "recipients": recipients, "kind": payload.Kind, "source": decision.Source, "topic_key": decision.TopicKey, "policy_action": action, "priority": decision.Priority})
}

func nextDigestSummaryAt(now time.Time) time.Time {
	local := now.In(workerLocation())
	next := time.Date(local.Year(), local.Month(), local.Day(), 19, 30, 0, 0, local.Location())
	if !next.After(local) {
		next = next.Add(24 * time.Hour)
	}
	return next.UTC()
}

func notificationBucketEnd(now time.Time, window time.Duration) time.Time {
	if window <= 0 {
		window = 30 * time.Minute
	}
	return now.UTC().Truncate(window).Add(window)
}

func notificationBucketLockKey(recipient string, availableAt time.Time) string {
	return fmt.Sprintf("%d:%s:%s", len(recipient), recipient, availableAt.UTC().Format(time.RFC3339Nano))
}

type SQLPushIntentStore struct{ db *sql.DB }

func NewSQLPushIntentStore(db *sql.DB) *SQLPushIntentStore { return &SQLPushIntentStore{db: db} }

func (s *SQLPushIntentStore) Upsert(ctx context.Context, in pushIntent, rank int) error {
	payload, err := json.Marshal(in.Payload)
	if err != nil {
		return err
	}
	events, _ := json.Marshal(in.EventIDs)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if in.Action == "window" {
		lockKey := notificationBucketLockKey(in.Recipient, in.AvailableAt)
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1)::bigint)`, lockKey); err != nil {
			return err
		}
	}
	result, err := tx.ExecContext(ctx, `
INSERT INTO notification_push_intents
  (event_id, recipient, source, kind, priority, rank, topic_key, policy_action, dedupe_key, payload, event_ids, available_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb,$11::jsonb,$12)
ON CONFLICT (recipient, dedupe_key) DO NOTHING`, in.EventID, in.Recipient, in.Source, in.Kind, in.Priority, rank, in.TopicKey, in.Action, in.DedupeKey, string(payload), string(events), in.AvailableAt)
	if err != nil {
		return err
	}
	inserted, err := result.RowsAffected()
	if err != nil || inserted == 0 || in.Action != "window" {
		if err != nil {
			return err
		}
		return tx.Commit()
	}

	var targetID string
	err = tx.QueryRowContext(ctx, `
SELECT id::text FROM notification_push_intents
WHERE recipient=$1 AND state='pending' AND policy_action='window'
  AND available_at=$2 AND dedupe_key<>$3
ORDER BY created_at,id LIMIT 1 FOR UPDATE`, in.Recipient, in.AvailableAt, in.DedupeKey).Scan(&targetID)
	if err == sql.ErrNoRows {
		return tx.Commit()
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
UPDATE notification_push_intents SET
  payload = CASE WHEN $2 >= rank THEN $3::jsonb ELSE payload END,
  source = CASE WHEN $2 >= rank THEN $4 ELSE source END,
  kind = CASE WHEN $2 >= rank THEN $5 ELSE kind END,
  topic_key = CASE WHEN $2 >= rank THEN $6 ELSE topic_key END,
  rank = GREATEST(rank,$2),
  event_ids = event_ids || to_jsonb($7::text),
  updated_at=now()
WHERE id=$1::uuid`, targetID, rank, string(payload), in.Source, in.Kind, in.TopicKey, in.EventID)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE notification_push_intents SET state='cancelled',policy_action='folded',updated_at=now() WHERE recipient=$1 AND dedupe_key=$2`, in.Recipient, in.DedupeKey); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLPushIntentStore) CancelLowerRank(ctx context.Context, recipient, topic string, rank int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE notification_push_intents SET state='cancelled', updated_at=now() WHERE recipient=$1 AND topic_key=$2 AND state='pending' AND rank < $3`, recipient, topic, rank)
	return err
}

func (s *SQLPushIntentStore) CancelTaskReminders(ctx context.Context, topic string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE notification_push_intents SET state='cancelled',updated_at=now() WHERE topic_key=$1 AND state='pending' AND policy_action='window' AND kind IN ('task_reminder','plan_slot_soon','plan_slot_start','plan_slot_due','plan_slot_overdue')`, topic)
	return err
}

func (s *Service) cancelTaskReminderIntents(ctx context.Context, taskID string) {
	if s.pushIntents == nil || strings.TrimSpace(taskID) == "" {
		return
	}
	_ = s.pushIntents.CancelTaskReminders(ctx, "task:"+strings.TrimSpace(taskID))
}

func (s *SQLPushIntentStore) ClaimDue(ctx context.Context, now time.Time, limit int) ([]pushIntent, error) {
	rows, err := s.db.QueryContext(ctx, `
WITH claimed AS (
 SELECT id FROM notification_push_intents WHERE policy_action='window' AND
   ((state='pending' AND available_at <= $1) OR (state='processing' AND claimed_at < $1 - interval '5 minutes'))
 ORDER BY available_at,created_at LIMIT $2 FOR UPDATE SKIP LOCKED
)
UPDATE notification_push_intents i SET state='processing',claimed_at=now(),updated_at=now()
FROM claimed WHERE i.id=claimed.id
RETURNING i.id::text,i.event_id,i.recipient,i.source,i.kind,i.priority,i.topic_key,i.policy_action,i.dedupe_key,i.payload::text,i.event_ids::text,i.available_at,i.created_at,i.attempts`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pushIntent
	for rows.Next() {
		var in pushIntent
		var rawPayload, rawEvents string
		if err := rows.Scan(&in.ID, &in.EventID, &in.Recipient, &in.Source, &in.Kind, &in.Priority, &in.TopicKey, &in.Action, &in.DedupeKey, &rawPayload, &rawEvents, &in.AvailableAt, &in.CreatedAt, &in.Attempts); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(rawPayload), &in.Payload); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(rawEvents), &in.EventIDs)
		out = append(out, in)
	}
	return out, rows.Err()
}

func (s *SQLPushIntentStore) Release(ctx context.Context, id string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE notification_push_intents SET state='released',released_at=$2,updated_at=now() WHERE id=$1::uuid`, id, at)
	return err
}

func (s *SQLPushIntentStore) Retry(ctx context.Context, id string, availableAt time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE notification_push_intents SET state='pending',available_at=$2,claimed_at=NULL,updated_at=now() WHERE id=$1::uuid`, id, availableAt)
	return err
}

func (s *SQLPushIntentStore) RetryFailure(ctx context.Context, id string, availableAt time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE notification_push_intents SET state='pending',available_at=$2,claimed_at=NULL,attempts=attempts+1,updated_at=now() WHERE id=$1::uuid`, id, availableAt)
	return err
}

func (s *SQLPushIntentStore) OrdinaryBatchCounts(ctx context.Context, recipient string, hourStart, dayStart time.Time) (int, int, error) {
	var hourly, daily int
	err := s.db.QueryRowContext(ctx, `
SELECT count(DISTINCT p.id) FILTER (WHERE p.created_at >= $2),count(DISTINCT p.id)
FROM push_history_events p
WHERE p.event='dispatch' AND p.policy_action='merged' AND p.created_at >= $3
  AND EXISTS (SELECT 1 FROM jsonb_array_elements(COALESCE(p.payload->'results','[]'::jsonb)) r
              WHERE lower(r->>'username')=$1 AND r->>'status'='sent')`, recipient, hourStart, dayStart).Scan(&hourly, &daily)
	return hourly, daily, err
}

func (s *SQLPushIntentStore) ConvertToDigest(ctx context.Context, id string, availableAt time.Time, reason string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE notification_push_intents SET state='pending',policy_action='digest',available_at=$2,claimed_at=NULL,updated_at=now(),payload=jsonb_set(payload,'{data,convergence_reason}',to_jsonb($3::text),true) WHERE id=$1::uuid`, id, availableAt, reason)
	return err
}

func (s *SQLPushIntentStore) ConvertAgedToDigest(ctx context.Context, now time.Time, maxAge time.Duration) (int64, error) {
	if maxAge <= 0 {
		return 0, nil
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE notification_push_intents SET state='pending',policy_action='digest',available_at=$1,claimed_at=NULL,updated_at=now(),payload=jsonb_set(payload,'{data,convergence_reason}',to_jsonb('intent_age_sla'::text),true)
WHERE policy_action='window' AND state IN ('pending','processing') AND created_at < $2`, now, now.Add(-maxAge))
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *SQLPushIntentStore) TryRecipientLock(ctx context.Context, recipient string) (*sql.Conn, bool, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, false, err
	}
	var locked bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtext($1)::bigint)`, recipient).Scan(&locked); err != nil {
		conn.Close()
		return nil, false, err
	}
	return conn, locked, nil
}

func releaseRecipientLock(conn *sql.Conn, recipient string) {
	if conn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = conn.ExecContext(ctx, `SELECT pg_advisory_unlock(hashtext($1)::bigint)`, recipient)
	_ = conn.Close()
}

func (s *SQLPushIntentStore) DigestCount(ctx context.Context, recipient string, through time.Time) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(sum(jsonb_array_length(event_ids)),0) FROM notification_push_intents WHERE recipient=$1 AND state='pending' AND policy_action='digest' AND available_at <= $2`, recipient, through).Scan(&count)
	return count, err
}

func (s *SQLPushIntentStore) ReleaseDigest(ctx context.Context, recipient string, through time.Time, batchID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE notification_push_intents SET state='released',released_at=now(),updated_at=now(),payload=jsonb_set(payload,'{data,digest_batch_id}',to_jsonb($3::text),true) WHERE recipient=$1 AND state='pending' AND policy_action='digest' AND available_at <= $2`, recipient, through, batchID)
	return err
}

func (s *SQLPushIntentStore) DueDigestRecipients(ctx context.Context, now time.Time, limit int) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT recipient FROM notification_push_intents
WHERE policy_action='digest' AND ((state='pending' AND available_at <= $1) OR (state='processing' AND claimed_at < $1 - interval '5 minutes'))
GROUP BY recipient ORDER BY min(available_at),recipient LIMIT $2`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var recipients []string
	for rows.Next() {
		var recipient string
		if err := rows.Scan(&recipient); err != nil {
			return nil, err
		}
		recipients = append(recipients, recipient)
	}
	return recipients, rows.Err()
}

func (s *SQLPushIntentStore) ClaimDigest(ctx context.Context, recipient string, now time.Time) (int, time.Time, int, error) {
	rows, err := s.db.QueryContext(ctx, `
WITH claimed AS (
 SELECT id FROM notification_push_intents
 WHERE recipient=$1 AND policy_action='digest' AND ((state='pending' AND available_at <= $2) OR (state='processing' AND claimed_at < $2 - interval '5 minutes'))
 ORDER BY available_at,created_at LIMIT 1000 FOR UPDATE SKIP LOCKED
)
UPDATE notification_push_intents i SET state='processing',claimed_at=$2,updated_at=now()
FROM claimed WHERE i.id=claimed.id
RETURNING i.event_ids::text,i.created_at,i.attempts`, recipient, now)
	if err != nil {
		return 0, time.Time{}, 0, err
	}
	defer rows.Close()
	eventCount := 0
	maxAttempts := 0
	var oldest time.Time
	for rows.Next() {
		var rawEvents string
		var createdAt time.Time
		var attempts int
		if err := rows.Scan(&rawEvents, &createdAt, &attempts); err != nil {
			return 0, time.Time{}, 0, err
		}
		var events []string
		_ = json.Unmarshal([]byte(rawEvents), &events)
		eventCount += len(events)
		if oldest.IsZero() || createdAt.Before(oldest) {
			oldest = createdAt
		}
		if attempts > maxAttempts {
			maxAttempts = attempts
		}
	}
	return eventCount, oldest, maxAttempts, rows.Err()
}

func (s *SQLPushIntentStore) FinishDigestClaim(ctx context.Context, recipient string, claimedAt, releasedAt time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE notification_push_intents SET state='released',released_at=$3,updated_at=now() WHERE recipient=$1 AND policy_action='digest' AND state='processing' AND claimed_at=$2`, recipient, claimedAt, releasedAt)
	return err
}

func (s *SQLPushIntentStore) RetryDigestClaim(ctx context.Context, recipient string, claimedAt, availableAt time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE notification_push_intents SET state='pending',available_at=$3,claimed_at=NULL,attempts=attempts+1,updated_at=now() WHERE recipient=$1 AND policy_action='digest' AND state='processing' AND claimed_at=$2`, recipient, claimedAt, availableAt)
	return err
}

func (s *Service) dispatchDuePolicyPushes(ctx context.Context, now time.Time) error {
	if s.pushIntents == nil || s.config.NotificationPolicyMode != pushPolicyEnforce {
		return nil
	}
	aged, err := s.pushIntents.ConvertAgedToDigest(ctx, now, s.config.NotificationIntentMaxAge)
	if err != nil {
		return fmt.Errorf("convert aged push intents: %w", err)
	}
	if aged > 0 {
		_ = s.appendPushHistory(map[string]any{"scope": "push", "event": "policy", "status": "observed", "policy_action": "age-digest", "converted": aged})
	}
	intents, err := s.pushIntents.ClaimDue(ctx, now, 100)
	if err != nil {
		return err
	}
	for _, in := range intents {
		if err := s.dispatchClaimedPolicyPush(ctx, now, in); err != nil {
			return err
		}
	}
	return s.dispatchDueDigestPushes(ctx, now)
}

func (s *Service) dispatchClaimedPolicyPush(ctx context.Context, now time.Time, in pushIntent) error {
	conn, locked, err := s.pushIntents.TryRecipientLock(ctx, in.Recipient)
	if err != nil {
		return fmt.Errorf("lock push recipient: %w", err)
	}
	if !locked {
		_ = conn.Close()
		return s.pushIntents.Retry(ctx, in.ID, now.Add(time.Minute))
	}
	defer releaseRecipientLock(conn, in.Recipient)

	dayStart := startOfWorkerDay(now)
	hourly, daily, err := s.pushIntents.OrdinaryBatchCounts(ctx, in.Recipient, now.Add(-time.Hour), dayStart)
	if err != nil {
		return fmt.Errorf("count recent push batches: %w", err)
	}
	if hourly >= s.config.NotificationHourlyLimit || daily >= s.config.NotificationDailyLimit {
		reason := "hourly_budget"
		if daily >= s.config.NotificationDailyLimit {
			reason = "daily_budget"
		}
		if err := s.pushIntents.ConvertToDigest(ctx, in.ID, nextDigestSummaryAt(now), reason); err != nil {
			return fmt.Errorf("convert quota push intent %s to digest: %w", in.ID, err)
		}
		return nil
	}
	if len(in.EventIDs) > 1 {
		in.Payload = convergedPushPayload(len(in.EventIDs))
	}
	in.Payload.Policy = &PushPolicyMetadata{EventID: in.EventID, Source: in.Source, TopicKey: in.TopicKey, Action: "merged", Priority: in.Priority, BatchID: in.ID, ScheduledAt: in.AvailableAt, ReleasedAt: now}
	result := s.dispatchPush(ctx, []string{in.Recipient}, in.Payload)
	if pushResultHasFailure(result) && in.Attempts < 2 {
		if err := s.pushIntents.RetryFailure(ctx, in.ID, now.Add(5*time.Minute)); err != nil {
			return fmt.Errorf("retry push intent %s: %w", in.ID, err)
		}
		return nil
	}
	if err := s.pushIntents.Release(ctx, in.ID, now); err != nil {
		return fmt.Errorf("release push intent %s: %w", in.ID, err)
	}
	return nil
}

func startOfWorkerDay(now time.Time) time.Time {
	local := now.In(workerLocation())
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location()).UTC()
}

func convergedPushPayload(eventCount int) PushPayload {
	return PushPayload{
		Title:     "任务动态汇总",
		Body:      fmt.Sprintf("你有 %d 条任务动态，点击查看详情", eventCount),
		Localized: convergedPushTexts(eventCount),
		Kind:      "notification_digest",
		URL:       "/workbench-next/?tab=tasks",
		Tag:       "notification-digest",
		Data:      map[string]any{"kind": "notification_digest", "event_count": eventCount, "url": "/workbench-next/?tab=tasks"},
	}
}

func (s *Service) dispatchDueDigestPushes(ctx context.Context, now time.Time) error {
	recipients, err := s.pushIntents.DueDigestRecipients(ctx, now, 100)
	if err != nil {
		return fmt.Errorf("list due digest recipients: %w", err)
	}
	for _, recipient := range recipients {
		conn, locked, err := s.pushIntents.TryRecipientLock(ctx, recipient)
		if err != nil {
			return fmt.Errorf("lock digest recipient: %w", err)
		}
		if !locked {
			_ = conn.Close()
			continue
		}
		eventCount, oldest, attempts, claimErr := s.pushIntents.ClaimDigest(ctx, recipient, now)
		if claimErr != nil {
			releaseRecipientLock(conn, recipient)
			return fmt.Errorf("claim digest for %s: %w", recipient, claimErr)
		}
		if eventCount == 0 {
			releaseRecipientLock(conn, recipient)
			continue
		}
		payload := convergedPushPayload(eventCount)
		payload.Policy = &PushPolicyMetadata{EventID: uuid.NewString(), Source: "notification_convergence", Action: "digest", Priority: "normal", BatchID: "digest:" + recipient + ":" + now.Format("20060102T150405"), ScheduledAt: oldest, ReleasedAt: now}
		result := s.dispatchPush(ctx, []string{recipient}, payload)
		if pushResultHasFailure(result) && attempts < 2 {
			err = s.pushIntents.RetryDigestClaim(ctx, recipient, now, now.Add(5*time.Minute))
		} else {
			err = s.pushIntents.FinishDigestClaim(ctx, recipient, now, now)
		}
		releaseRecipientLock(conn, recipient)
		if err != nil {
			return fmt.Errorf("finish digest for %s: %w", recipient, err)
		}
	}
	return nil
}

func pushResultHasFailure(result map[string]any) bool {
	results, _ := result["results"].([]PushDeliveryResult)
	for _, item := range results {
		if item.Status == "failed" {
			return true
		}
	}
	return false
}
