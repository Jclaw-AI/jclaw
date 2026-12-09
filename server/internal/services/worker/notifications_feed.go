package worker

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"
	"log"
	"net/url"
	"strings"
	"time"
)

type FeedNotification struct {
	Recipients []string
	Kind       string
	Title      string
	Body       string
	RefType    string
	RefID      string
	Actor      string
	Payload    map[string]any
	DedupeKey  string
	Push       *PushPayload
}

type NotificationFeedItem struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	Title     string         `json:"title"`
	Body      string         `json:"body,omitempty"`
	RefType   string         `json:"ref_type,omitempty"`
	RefID     string         `json:"ref_id,omitempty"`
	Actor     string         `json:"actor,omitempty"`
	Payload   map[string]any `json:"payload"`
	CreatedAt string         `json:"created_at"`
	ReadAt    string         `json:"read_at,omitempty"`

	Category   string `json:"category,omitempty"`
	Priority   string `json:"priority,omitempty"`
	Actionable bool   `json:"actionable"`

	TitleKey string `json:"title_key,omitempty"`
	BodyKey  string `json:"body_key,omitempty"`

	Flow    *NotifFlow    `json:"flow,omitempty"`
	Actions []NotifAction `json:"actions,omitempty"`
	Target  *NotifTarget  `json:"target,omitempty"`
}

type NotificationFeedPage struct {
	Items       []NotificationFeedItem `json:"items"`
	UnreadCount int                    `json:"unread_count"`
	NextCursor  string                 `json:"next_cursor,omitempty"`
}

type SQLNotificationFeedStore struct {
	db *sql.DB
}

func NewSQLNotificationFeedStore(db *sql.DB) *SQLNotificationFeedStore {
	return &SQLNotificationFeedStore{db: db}
}

func (s *SQLNotificationFeedStore) Insert(ctx context.Context, n FeedNotification) ([]string, error) {
	recipients := uniqueUsernames(n.Recipients)
	if len(recipients) == 0 || strings.TrimSpace(n.Kind) == "" {
		return nil, nil
	}
	payload := n.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	payloadJSON := mustJSON(payload)
	actor := normalizeUsername(n.Actor)
	inserted := make([]string, 0, len(recipients))
	for _, recipient := range recipients {
		dedupe := ""
		if strings.TrimSpace(n.DedupeKey) != "" {
			dedupe = strings.TrimSpace(n.DedupeKey) + ":" + recipient
		}
		res, err := s.db.ExecContext(ctx, `
INSERT INTO notifications (recipient, kind, title, body, ref_type, ref_id, actor, payload, dedupe_key)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9)
ON CONFLICT (dedupe_key) WHERE dedupe_key <> '' DO NOTHING`,
			recipient, n.Kind, n.Title, n.Body, n.RefType, n.RefID, actor, payloadJSON, dedupe)
		if err != nil {
			return inserted, err
		}

		if aff, _ := res.RowsAffected(); aff > 0 {
			inserted = append(inserted, recipient)
		}
	}
	return inserted, nil
}

func (s *SQLNotificationFeedStore) Get(ctx context.Context, recipient string, id string) (NotificationFeedItem, bool, error) {
	var item NotificationFeedItem
	recipient = normalizeUsername(recipient)
	if recipient == "" || strings.TrimSpace(id) == "" {
		return item, false, nil
	}
	var payloadRaw string
	var createdAt time.Time
	var readAt sql.NullTime
	err := s.db.QueryRowContext(ctx, `
SELECT id::text, kind, title, body, ref_type, ref_id, actor, payload::text, created_at, read_at
FROM notifications
WHERE lower(recipient) = lower($1) AND id = $2::uuid`, recipient, id).
		Scan(&item.ID, &item.Kind, &item.Title, &item.Body, &item.RefType, &item.RefID, &item.Actor, &payloadRaw, &createdAt, &readAt)
	if errors.Is(err, sql.ErrNoRows) {
		return item, false, nil
	}
	if err != nil {
		return item, false, err
	}
	item.Payload = map[string]any{}
	if strings.TrimSpace(payloadRaw) != "" {
		_ = json.Unmarshal([]byte(payloadRaw), &item.Payload)
	}
	item.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	if readAt.Valid {
		item.ReadAt = readAt.Time.UTC().Format(time.RFC3339)
	}
	return item, true, nil
}

func (s *SQLNotificationFeedStore) List(ctx context.Context, recipient string, cursor string, limit int, unreadOnly bool) (NotificationFeedPage, error) {
	return s.ListFiltered(ctx, recipient, cursor, limit, unreadOnly, nil)
}

func (s *SQLNotificationFeedStore) ListFiltered(ctx context.Context, recipient string, cursor string, limit int, unreadOnly bool, kinds []string) (NotificationFeedPage, error) {
	recipient = normalizeUsername(recipient)
	page := NotificationFeedPage{Items: []NotificationFeedItem{}}
	if recipient == "" {
		return page, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	cursorTime, cursorID, hasCursor := decodeFeedCursor(cursor)
	if !hasCursor {

		cursorID = "00000000-0000-0000-0000-000000000000"
	}
	kindList := strings.Join(kinds, ",")
	rows, err := s.db.QueryContext(ctx, `
SELECT id::text, kind, title, body, ref_type, ref_id, actor, payload::text, created_at, read_at
FROM notifications
WHERE lower(recipient) = lower($1)
  AND ($2 = false OR read_at IS NULL)
  AND ($3 = false OR (created_at, id) < ($4, $5::uuid))
  AND ($7 = '' OR kind = ANY(string_to_array($7, ',')))
ORDER BY created_at DESC, id DESC
LIMIT $6`, recipient, unreadOnly, hasCursor, cursorTime, cursorID, limit+1, kindList)
	if err != nil {
		return page, err
	}
	defer rows.Close()

	precise := []string{}
	for rows.Next() {
		var item NotificationFeedItem
		var payloadRaw string
		var createdAt time.Time
		var readAt sql.NullTime
		if err := rows.Scan(&item.ID, &item.Kind, &item.Title, &item.Body, &item.RefType, &item.RefID, &item.Actor, &payloadRaw, &createdAt, &readAt); err != nil {
			return page, err
		}
		precise = append(precise, createdAt.UTC().Format(time.RFC3339Nano))
		item.Payload = map[string]any{}
		if strings.TrimSpace(payloadRaw) != "" {
			_ = json.Unmarshal([]byte(payloadRaw), &item.Payload)
		}
		item.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		if readAt.Valid {
			item.ReadAt = readAt.Time.UTC().Format(time.RFC3339)
		}
		page.Items = append(page.Items, item)
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	if len(page.Items) > limit {
		last := page.Items[limit-1]
		page.Items = page.Items[:limit]
		page.NextCursor = encodeFeedCursor(precise[limit-1], last.ID)
	}
	unread, err := s.UnreadCount(ctx, recipient)
	if err != nil {
		return page, err
	}
	page.UnreadCount = unread
	return page, nil
}

func (s *SQLNotificationFeedStore) UnreadCount(ctx context.Context, recipient string) (int, error) {
	recipient = normalizeUsername(recipient)
	if recipient == "" {
		return 0, nil
	}
	var count int
	err := s.db.QueryRowContext(ctx, `
SELECT count(*) FROM notifications WHERE lower(recipient) = lower($1) AND read_at IS NULL`, recipient).Scan(&count)
	return count, err
}

func (s *SQLNotificationFeedStore) MarkRead(ctx context.Context, recipient string, ids []string) (int, error) {
	recipient = normalizeUsername(recipient)
	cleaned := make([]string, 0, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			cleaned = append(cleaned, id)
		}
	}
	if recipient == "" || len(cleaned) == 0 {
		return 0, nil
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE notifications SET read_at = now()
WHERE lower(recipient) = lower($1) AND read_at IS NULL AND `+sqlref.UUIDInCSV("id", "$2"), recipient, strings.Join(cleaned, ","))
	if err != nil {
		return 0, err
	}
	affected, _ := result.RowsAffected()
	return int(affected), nil
}

func (s *SQLNotificationFeedStore) UnreadCountKinds(ctx context.Context, recipient string, kinds []string) (int, error) {
	if len(kinds) == 0 {
		return s.UnreadCount(ctx, recipient)
	}
	recipient = normalizeUsername(recipient)
	if recipient == "" {
		return 0, nil
	}
	var count int
	err := s.db.QueryRowContext(ctx, `
SELECT count(*) FROM notifications
WHERE lower(recipient) = lower($1) AND read_at IS NULL AND kind = ANY(string_to_array($2, ','))`,
		recipient, strings.Join(kinds, ",")).Scan(&count)
	return count, err
}

func (s *SQLNotificationFeedStore) MarkAllRead(ctx context.Context, recipient string) (int, error) {
	return s.MarkAllReadKinds(ctx, recipient, nil)
}

func (s *SQLNotificationFeedStore) MarkAllReadKinds(ctx context.Context, recipient string, kinds []string) (int, error) {
	recipient = normalizeUsername(recipient)
	if recipient == "" {
		return 0, nil
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE notifications SET read_at = now()
WHERE lower(recipient) = lower($1) AND read_at IS NULL
  AND ($2 = '' OR kind = ANY(string_to_array($2, ',')))`, recipient, strings.Join(kinds, ","))
	if err != nil {
		return 0, err
	}
	affected, _ := result.RowsAffected()
	return int(affected), nil
}

func (s *SQLNotificationFeedStore) SettleRef(ctx context.Context, refType, refID string, kinds []string, keep []string) ([]string, error) {
	if s == nil || s.db == nil || strings.TrimSpace(refID) == "" || len(kinds) == 0 {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
UPDATE notifications SET read_at = now()
WHERE ref_type = $1 AND ref_id = $2 AND read_at IS NULL
  AND kind = ANY(string_to_array($3, ','))
  AND NOT (lower(recipient) = ANY(string_to_array($4, ',')))
RETURNING lower(recipient)`,
		refType, refID, strings.Join(kinds, ","), strings.Join(uniqueUsernames(keep), ","))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	settled := []string{}
	for rows.Next() {
		var recipient string
		if err := rows.Scan(&recipient); err != nil {
			return settled, err
		}
		settled = append(settled, recipient)
	}
	return uniqueUsernames(settled), rows.Err()
}

func (s *Service) settleFeedRef(ctx context.Context, refType, refID string, kinds []string, keep []string) {
	if s.feed == nil {
		return
	}
	settled, err := s.feed.SettleRef(ctx, refType, refID, kinds, keep)
	if err != nil {
		log.Printf("worker notification settle failed ref=%s/%s kinds=%v: %v", refType, refID, kinds, err)
		return
	}
	if len(settled) > 0 {

		go s.postNotificationFeedEvent(settled, "settled", refType, refID)
	}
}

const (
	feedTaskAssigned       = "task_assigned"
	feedTaskDeclined       = "task_declined"
	feedTaskComment        = "task_comment"
	feedTaskUpdated        = "task_updated"
	feedTaskSupervised     = "task_supervised"
	feedTaskOverdue        = "task_overdue"
	feedTaskDueSoon        = "task_due_soon"
	feedTaskStale          = "task_stale"
	feedTaskEscalated      = "task_escalated"
	feedTaskVoiceEscalated = "task_voice_escalated"
	feedTaskVoiceResult    = "task_voice_result"
	feedTaskCompleted      = "task_completed"
	feedDailyPlan          = "daily_plan"
	feedDailySummary       = "daily_summary"
	feedPlanSubmitted      = "plan_submitted"
	feedPlanReturned       = "plan_returned"
	feedPlanInserted       = "plan_inserted"
	feedPlanApproved       = "plan_approved"
	feedPlanOverload       = "plan_overload"
	feedPlanOverrunReport  = "plan_overrun_report"
	feedPlanEod            = "plan_eod"
	feedPlanSlotSoon       = "plan_slot_soon"
	feedPlanSlotStart      = "plan_slot_start"
	feedPlanSlotDue        = "plan_slot_due"
	feedPlanSlotOverdue    = "plan_slot_overdue"

	feedAnnouncementPublished = "announcement_published"

	feedCallMissed = "call_missed"
)

func feedTitleKey(kind string) string { return "notif.kind." + kind + ".title" }

func (s *Service) recordTaskAssigned(ctx context.Context, task TaskRecord) {
	if s.feed == nil {
		return
	}
	creator := normalizeUsername(task.Creator)
	recipients := []string{}
	for _, assignee := range taskDedupAssignees(task) {
		if assignee != "" && assignee != creator {
			recipients = append(recipients, assignee)
		}
	}
	if len(recipients) == 0 {
		return
	}
	title := firstString(task.Title, stringFromAny(task.Metadata["message"]))
	s.recordFeed(ctx, FeedNotification{
		Recipients: recipients,
		Kind:       feedTaskAssigned,
		Title:      feedTitleKey(feedTaskAssigned),
		RefType:    "task",
		RefID:      task.ID,
		Actor:      creator,
		Payload:    map[string]any{"task_id": task.ID, "task_title": title, "actor": creator},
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

func (s *Service) recordTaskCompleted(ctx context.Context, task map[string]any, actor string) {
	if s.feed == nil {
		return
	}
	taskID := stringFromAny(task["id"])

	s.cancelTaskReminderIntents(ctx, taskID)
	actor = normalizeUsername(actor)
	creator := taskCreatorUsername(task)
	if creator == "" || creator == actor {
		return
	}
	title := taskTitleForChase(task)
	s.recordFeed(ctx, FeedNotification{
		Recipients: []string{creator},
		Kind:       feedTaskCompleted,
		Title:      feedTitleKey(feedTaskCompleted),
		RefType:    "task",
		RefID:      taskID,
		Actor:      actor,
		Payload:    map[string]any{"task_id": taskID, "task_title": title, "actor": actor},
		Push: &PushPayload{
			Title: "任务已完成",
			Body:  "@" + actor + "：" + title,
			Kind:  "task-completed",
			URL:   taskFeedURL(taskID),
			Tag:   "task-completed-" + taskID,
			Sound: "default",
			Data:  map[string]any{"kind": "task-completed", "task_id": taskID, "url": taskFeedURL(taskID)},
		},
	})
}

func (s *Service) recordTaskUpdated(ctx context.Context, task map[string]any, actor string, change string) {
	if s.feed == nil {
		return
	}
	actor = normalizeUsername(actor)
	creator := taskCreatorUsername(task)
	if creator == "" || creator == actor {
		return
	}
	taskID := stringFromAny(task["id"])
	title := taskTitleForChase(task)
	s.recordFeed(ctx, FeedNotification{
		Recipients: []string{creator},
		Kind:       feedTaskUpdated,
		Title:      feedTitleKey(feedTaskUpdated),
		RefType:    "task",
		RefID:      taskID,
		Actor:      actor,
		Payload:    map[string]any{"task_id": taskID, "task_title": title, "actor": actor, "change": change},
		Push: &PushPayload{
			Title: "任务有进展",
			Body:  "@" + actor + "：" + title,
			Kind:  "task-updated",
			URL:   taskFeedURL(taskID),
			Tag:   "task-updated-" + taskID,
			Data:  map[string]any{"kind": "task-updated", "task_id": taskID, "change": change, "url": taskFeedURL(taskID)},
		},
	})
}

func taskCreatorUsername(task map[string]any) string {
	return normalizeUsername(firstString(stringFromAny(task["created_by"]), stringFromAny(task["creator"])))
}

func (s *Service) recordTaskComment(ctx context.Context, task map[string]any, author string, body string) {
	if s.feed == nil {
		return
	}
	author = normalizeUsername(author)
	taskID := stringFromAny(task["id"])
	recipients := []string{}
	if creator := taskCreatorUsername(task); creator != "" && creator != author {
		recipients = append(recipients, creator)
	}
	for _, a := range normalizeWorkerUsernames(anyStrings(task["assignees"])) {
		if a != "" && a != author {
			recipients = append(recipients, a)
		}
	}
	recipients = uniqueUsernames(recipients)
	if len(recipients) == 0 {
		return
	}
	title := taskTitleForChase(task)
	preview := strings.TrimSpace(body)
	if r := []rune(preview); len(r) > 60 {
		preview = string(r[:60]) + "…"
	}
	s.recordFeed(ctx, FeedNotification{
		Recipients: recipients,
		Kind:       feedTaskComment,
		Title:      feedTitleKey(feedTaskComment),
		RefType:    "task",
		RefID:      taskID,
		Actor:      author,
		Payload:    map[string]any{"task_id": taskID, "task_title": title, "actor": author, "preview": preview, "url": taskFeedURL(taskID)},
		Push: &PushPayload{
			Title: "任务新留言", Body: "@" + author + "：" + preview, Kind: "task-comment",
			URL: taskFeedURL(taskID), Tag: "task-comment-" + taskID, Sound: "default",
			Data: map[string]any{"kind": "task-comment", "task_id": taskID, "url": taskFeedURL(taskID)},
		},
	})
}

func (s *Service) recordFeed(ctx context.Context, n FeedNotification) {
	if err := s.recordFeedDurable(ctx, n); err != nil {
		log.Printf("worker notification feed insert failed kind=%s ref=%s/%s: %v", n.Kind, n.RefType, n.RefID, err)
	}
}

func (s *Service) recordFeedDurable(ctx context.Context, n FeedNotification) error {
	if len(uniqueUsernames(n.Recipients)) == 0 {
		return nil
	}

	pushTargets := uniqueUsernames(n.Recipients)
	insertedTargets := []string{}
	if s.feed != nil {
		inserted, err := s.feed.Insert(ctx, n)
		if err != nil {
			return err
		}
		pushTargets = inserted
		insertedTargets = append(insertedTargets, inserted...)
	}
	if len(insertedTargets) > 0 {

		go s.postNotificationFeedEvent(insertedTargets, n.Kind, n.RefType, n.RefID)
	}

	if n.Push != nil && s.config.FeedPushEnabled && len(pushTargets) > 0 {
		decision := classifyFeedPush(n)
		dedupe := n.DedupeKey
		push := s.localizeFeedPush(ctx, n, *n.Push)
		s.submitPolicyPush(ctx, pushTargets, push, decision, dedupe)
	}
	return nil
}

func taskFeedURL(taskID string) string {
	return "/workbench-next/?open_task_id=" + url.QueryEscape(taskID)
}

func encodeFeedCursor(createdAt string, id string) string {
	if createdAt == "" || id == "" {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte(createdAt + "|" + id))
}

func decodeFeedCursor(cursor string) (time.Time, string, bool) {
	cursor = strings.TrimSpace(cursor)
	if cursor == "" {
		return time.Time{}, "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, "", false
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 {
		return time.Time{}, "", false
	}
	parsed, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return time.Time{}, "", false
	}
	return parsed, parts[1], true
}
