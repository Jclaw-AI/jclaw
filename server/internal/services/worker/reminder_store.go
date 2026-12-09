package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type ReminderStore interface {
	List(ctx context.Context, filter ReminderFilter) ([]ReminderRecord, error)
	Create(ctx context.Context, reminder ReminderRecord) (ReminderRecord, error)
	Cancel(ctx context.Context, id string, actor string) (bool, error)
	MarkDone(ctx context.Context, id string, actor string) (bool, error)
	MarkSent(ctx context.Context, id string, metadata map[string]any) (bool, error)
}

type ReminderFilter struct {
	Requester string
	Target    string
	Status    string
	Limit     int
	Mine      bool

	Company    map[string]struct{}
	CompanyIDs []string
}

func (f ReminderFilter) companyAllows(target string) bool {
	if f.Company == nil {
		return true
	}
	target = normalizeUsername(target)
	if target == "" || target == normalizeUsername(f.Requester) {
		return true
	}
	_, ok := f.Company[target]
	return ok
}

type ReminderRecord struct {
	ID          string           `json:"id"`
	Creator     string           `json:"creator"`
	Target      string           `json:"target"`
	WhenISO     string           `json:"when_iso"`
	Content     string           `json:"content"`
	Status      string           `json:"status"`
	Attachments []map[string]any `json:"attachments,omitempty"`
	CreatedAt   time.Time        `json:"created_at"`
}

var errReminderAccessDenied = errors.New("无权操作该提醒")

func reminderOwnedByActor(reminder ReminderRecord, actor string) bool {
	actor = normalizeUsername(actor)
	return actor != "" && (actor == normalizeUsername(reminder.Target) || actor == normalizeUsername(reminder.Creator))
}

type NotificationPreferenceStore interface {
	Get(ctx context.Context, username string) (map[string]any, error)
	Save(ctx context.Context, username string, patch map[string]any) (map[string]any, error)
	Defaults() map[string]any
}

type FileReminderStore struct {
	path string
	mu   sync.Mutex
}

func NewFileReminderStore(path string) *FileReminderStore {
	return &FileReminderStore{path: path}
}

func (s *FileReminderStore) List(_ context.Context, filter ReminderFilter) ([]ReminderRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	filter = normalizeReminderFilter(filter)
	out := []ReminderRecord{}
	for _, reminder := range db {
		reminder = normalizeReminder(reminder)
		if !reminderMatchesFilter(reminder, filter) || !filter.companyAllows(reminder.Target) {
			continue
		}
		out = append(out, reminder)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (s *FileReminderStore) Create(_ context.Context, reminder ReminderRecord) (ReminderRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return ReminderRecord{}, err
	}
	reminder, err = normalizeNewReminder(reminder)
	if err != nil {
		return ReminderRecord{}, err
	}
	db[reminder.ID] = reminder
	if err := s.saveLocked(db); err != nil {
		return ReminderRecord{}, err
	}
	return reminder, nil
}

func (s *FileReminderStore) Cancel(_ context.Context, id string, actor string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return false, err
	}
	reminder, ok := db[strings.TrimSpace(id)]
	if !ok {
		return false, nil
	}
	if !reminderOwnedByActor(reminder, actor) {
		return false, errReminderAccessDenied
	}
	reminder.Status = "cancelled"
	db[id] = reminder
	return true, s.saveLocked(db)
}

func (s *FileReminderStore) MarkDone(_ context.Context, id string, actor string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return false, err
	}
	reminder, ok := db[strings.TrimSpace(id)]
	if !ok {
		return false, nil
	}
	if !reminderOwnedByActor(reminder, actor) {
		return false, errReminderAccessDenied
	}
	reminder.Status = "done"
	db[id] = reminder
	return true, s.saveLocked(db)
}

func (s *FileReminderStore) MarkSent(_ context.Context, id string, metadata map[string]any) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return false, err
	}
	reminder, ok := db[strings.TrimSpace(id)]
	if !ok {
		return false, nil
	}
	reminder.Status = "sent"
	db[id] = reminder
	return true, s.saveLocked(db)
}

func (s *FileReminderStore) loadLocked() (map[string]ReminderRecord, error) {
	if s.path == "" {
		return map[string]ReminderRecord{}, nil
	}
	body, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]ReminderRecord{}, nil
		}
		return nil, err
	}
	var db map[string]ReminderRecord
	if err := json.Unmarshal(body, &db); err != nil {
		return nil, err
	}
	if db == nil {
		db = map[string]ReminderRecord{}
	}
	return db, nil
}

func (s *FileReminderStore) saveLocked(db map[string]ReminderRecord) error {
	if s.path == "" {
		return errors.New("reminders file path is not configured")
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

type SQLReminderStore struct {
	db *sql.DB
}

func NewSQLReminderStore(db *sql.DB) *SQLReminderStore {
	return &SQLReminderStore{db: db}
}

func (s *SQLReminderStore) List(ctx context.Context, filter ReminderFilter) ([]ReminderRecord, error) {
	filter = normalizeReminderFilter(filter)
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT r.id::text, COALESCE(target.username, ''), COALESCE(r.metadata->>'creator', ''), r.title, r.status, r.scheduled_at, r.created_at, COALESCE(r.metadata->>'attachments', '')
FROM reminders r
LEFT JOIN users target ON target.id = r.user_id
WHERE (
	($4 = false AND ($1 = '' OR lower(target.username) = lower($1)))
	OR ($4 = true AND (lower(target.username) = lower($5) OR lower(COALESCE(r.metadata->>'creator', '')) = lower($5)))
)
  AND ($2 = '' OR r.status = $2)
  AND (NOT $6 OR target.username IS NULL OR `+sqlref.UUIDInCSV("r.company_id", "$7")+` OR lower(target.username) = lower($5))
ORDER BY r.created_at DESC
LIMIT $3`, filter.Target, apiStatusToDB(filter.Status), limit, filter.Mine, filter.Requester,
		filter.Company != nil, strings.Join(filter.CompanyIDs, ","))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReminderRecord{}
	for rows.Next() {
		var reminder ReminderRecord
		var scheduledAt time.Time
		var attachmentsRaw string
		if err := rows.Scan(&reminder.ID, &reminder.Target, &reminder.Creator, &reminder.Content, &reminder.Status, &scheduledAt, &reminder.CreatedAt, &attachmentsRaw); err != nil {
			return nil, err
		}
		if strings.TrimSpace(attachmentsRaw) != "" {
			var atts []map[string]any
			if json.Unmarshal([]byte(attachmentsRaw), &atts) == nil {
				reminder.Attachments = atts
			}
		}
		reminder.WhenISO = scheduledAt.UTC().Format(time.RFC3339)
		reminder.Status = dbStatusToAPI(reminder.Status)
		if reminder.Creator == "" {
			reminder.Creator = reminder.Target
		}
		if reminderMatchesFilter(reminder, filter) {
			out = append(out, reminder)
		}
	}
	return out, rows.Err()
}

func (s *SQLReminderStore) Create(ctx context.Context, reminder ReminderRecord) (ReminderRecord, error) {
	reminder, err := normalizeNewReminder(reminder)
	if err != nil {
		return ReminderRecord{}, err
	}
	userID, err := s.ensureUser(ctx, reminder.Target)
	if err != nil {
		return ReminderRecord{}, err
	}
	scheduledAt, _ := time.Parse(time.RFC3339, reminder.WhenISO)
	metaMap := map[string]any{"creator": reminder.Creator}
	if len(reminder.Attachments) > 0 {
		metaMap["attachments"] = reminder.Attachments
	}
	metadata, _ := json.Marshal(metaMap)
	err = s.db.QueryRowContext(ctx, `
INSERT INTO reminders (user_id, title, body, status, scheduled_at, metadata)
VALUES ($1, $2, '', 'scheduled', $3, $4::jsonb)
RETURNING id::text, created_at`, userID, reminder.Content, scheduledAt, string(metadata)).Scan(&reminder.ID, &reminder.CreatedAt)
	if err != nil {
		return ReminderRecord{}, err
	}
	reminder.Status = "pending"
	return reminder, nil
}

func (s *SQLReminderStore) Cancel(ctx context.Context, id string, actor string) (bool, error) {
	actor = normalizeUsername(actor)
	var exists, updated bool
	err := s.db.QueryRowContext(ctx, `
WITH candidate AS (
  SELECT r.id,
    $2 <> '' AND (
      lower(COALESCE(target.username, '')) = lower($2)
        OR lower(COALESCE(r.metadata->>'creator', '')) = lower($2)
    ) AS allowed
  FROM reminders r
  LEFT JOIN users target ON target.id = r.user_id
  WHERE `+sqlref.UUIDEq("r.id", "$1")+`
), changed AS (
  UPDATE reminders r
  SET status = 'cancelled', updated_at = now(), metadata = r.metadata || $3::jsonb
  FROM candidate
  WHERE r.id = candidate.id AND candidate.allowed
  RETURNING 1
)
SELECT EXISTS(SELECT 1 FROM candidate), EXISTS(SELECT 1 FROM changed)`,
		strings.TrimSpace(id), actor,
		mustJSON(map[string]any{"cancelled_by": actor, "cancelled_at": time.Now().UTC().Format(time.RFC3339)}),
	).Scan(&exists, &updated)
	if err != nil {
		return false, err
	}
	if exists && !updated {
		return false, errReminderAccessDenied
	}
	return updated, nil
}

func (s *SQLReminderStore) MarkDone(ctx context.Context, id string, actor string) (bool, error) {
	actor = normalizeUsername(actor)
	var exists, updated bool
	err := s.db.QueryRowContext(ctx, `
WITH candidate AS (
  SELECT r.id,
    $2 <> '' AND (
      lower(COALESCE(target.username, '')) = lower($2)
        OR lower(COALESCE(r.metadata->>'creator', '')) = lower($2)
    ) AS allowed
  FROM reminders r
  LEFT JOIN users target ON target.id = r.user_id
  WHERE `+sqlref.UUIDEq("r.id", "$1")+`
), changed AS (
  UPDATE reminders r
  SET status = 'done', updated_at = now(), metadata = r.metadata || $3::jsonb
  FROM candidate
  WHERE r.id = candidate.id AND candidate.allowed
  RETURNING 1
)
SELECT EXISTS(SELECT 1 FROM candidate), EXISTS(SELECT 1 FROM changed)`,
		strings.TrimSpace(id), actor,
		mustJSON(map[string]any{"done_by": actor, "done_at": time.Now().UTC().Format(time.RFC3339)}),
	).Scan(&exists, &updated)
	if err != nil {
		return false, err
	}
	if exists && !updated {
		return false, errReminderAccessDenied
	}
	return updated, nil
}

func (s *SQLReminderStore) MarkSent(ctx context.Context, id string, metadata map[string]any) (bool, error) {
	if metadata == nil {
		metadata = map[string]any{}
	}
	metadata["sent_at"] = time.Now().UTC().Format(time.RFC3339)
	result, err := s.db.ExecContext(ctx, `
UPDATE reminders SET status = 'sent', updated_at = now(), metadata = metadata || $2::jsonb
WHERE `+sqlref.UUIDEq("id", "$1")+` AND status <> 'sent'`, strings.TrimSpace(id), mustJSON(metadata))
	if err != nil {
		return false, err
	}
	affected, _ := result.RowsAffected()
	return affected > 0, nil
}

func (s *SQLReminderStore) ensureUser(ctx context.Context, username string) (string, error) {
	username = normalizeUsername(username)
	var id string
	err := s.db.QueryRowContext(ctx, `
INSERT INTO users (username, display_name, status, source)
VALUES ($1, $1, 'active', 'worker')
ON CONFLICT (username) DO UPDATE SET updated_at = now()
RETURNING id`, username).Scan(&id)
	return id, err
}

type FileNotificationPreferenceStore struct {
	path string
	mu   sync.Mutex
}

func NewFileNotificationPreferenceStore(path string) *FileNotificationPreferenceStore {
	return &FileNotificationPreferenceStore{path: path}
}

func (s *FileNotificationPreferenceStore) Get(_ context.Context, username string) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	return mergePreferenceDefaults(mapFromAny(db[normalizeUsername(username)])), nil
}

func (s *FileNotificationPreferenceStore) Save(_ context.Context, username string, patch map[string]any) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	username = normalizeUsername(username)
	current := mergePreferenceDefaults(mapFromAny(db[username]))
	applyPreferencePatch(current, patch)
	db[username] = current
	if err := s.saveLocked(db); err != nil {
		return nil, err
	}
	return current, nil
}

func (s *FileNotificationPreferenceStore) Defaults() map[string]any {
	return defaultNotificationPreferences()
}

func (s *FileNotificationPreferenceStore) loadLocked() (map[string]map[string]any, error) {
	if s.path == "" {
		return map[string]map[string]any{}, nil
	}
	body, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]map[string]any{}, nil
		}
		return nil, err
	}
	var db map[string]map[string]any
	if err := json.Unmarshal(body, &db); err != nil {
		return nil, err
	}
	if db == nil {
		db = map[string]map[string]any{}
	}
	return db, nil
}

func (s *FileNotificationPreferenceStore) saveLocked(db map[string]map[string]any) error {
	if s.path == "" {
		return errors.New("notification preferences file path is not configured")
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

type SQLNotificationPreferenceStore struct {
	db *sql.DB
}

func NewSQLNotificationPreferenceStore(db *sql.DB) *SQLNotificationPreferenceStore {
	return &SQLNotificationPreferenceStore{db: db}
}

func (s *SQLNotificationPreferenceStore) Get(ctx context.Context, username string) (map[string]any, error) {
	var body string
	err := s.db.QueryRowContext(ctx, `SELECT value::text FROM settings WHERE key = $1`, notificationPreferenceKey(username)).Scan(&body)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return defaultNotificationPreferences(), nil
		}
		return nil, err
	}
	var prefs map[string]any
	if err := json.Unmarshal([]byte(body), &prefs); err != nil {
		return nil, err
	}
	return mergePreferenceDefaults(prefs), nil
}

func (s *SQLNotificationPreferenceStore) Save(ctx context.Context, username string, patch map[string]any) (map[string]any, error) {
	current, err := s.Get(ctx, username)
	if err != nil {
		return nil, err
	}
	applyPreferencePatch(current, patch)
	body, _ := json.Marshal(current)
	_, err = s.db.ExecContext(ctx, `
INSERT INTO settings (key, value, updated_at)
VALUES ($1, $2::jsonb, now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, notificationPreferenceKey(username), string(body))
	return current, err
}

func (s *SQLNotificationPreferenceStore) Defaults() map[string]any {
	return defaultNotificationPreferences()
}

func normalizeReminderFilter(filter ReminderFilter) ReminderFilter {
	filter.Requester = normalizeUsername(filter.Requester)
	filter.Target = normalizeUsername(filter.Target)
	if filter.Mine {
		filter.Target = ""
	} else if filter.Target == "" || filter.Target == "self" || filter.Target == "me" {
		filter.Target = filter.Requester
	} else if filter.Target == "all" {
		filter.Target = ""
	}
	filter.Status = strings.ToLower(strings.TrimSpace(filter.Status))
	if filter.Status == "" {
		filter.Status = "pending"
	}
	if filter.Limit <= 0 || filter.Limit > 200 {
		filter.Limit = 20
	}
	return filter
}

func normalizeNewReminder(reminder ReminderRecord) (ReminderRecord, error) {
	reminder.Creator = normalizeUsername(reminder.Creator)
	reminder.Target = normalizeUsername(firstString(reminder.Target, reminder.Creator))
	reminder.Content = strings.TrimSpace(reminder.Content)
	reminder.WhenISO = strings.TrimSpace(reminder.WhenISO)
	if reminder.Creator == "" {
		return ReminderRecord{}, errors.New("no session")
	}
	if reminder.Target == "" {
		return ReminderRecord{}, errors.New("target required")
	}
	if reminder.Content == "" {
		return ReminderRecord{}, errors.New("content required")
	}
	when, err := parseReminderTime(reminder.WhenISO)
	if err != nil {
		return ReminderRecord{}, errors.New("when_iso invalid")
	}
	reminder.WhenISO = when.UTC().Format(time.RFC3339)
	if reminder.ID == "" {
		reminder.ID = newReminderID()
	}
	if reminder.CreatedAt.IsZero() {
		reminder.CreatedAt = time.Now().UTC()
	}
	reminder.Status = "pending"
	return reminder, nil
}

func normalizeReminder(reminder ReminderRecord) ReminderRecord {
	reminder.Creator = normalizeUsername(reminder.Creator)
	reminder.Target = normalizeUsername(reminder.Target)
	reminder.Content = strings.TrimSpace(reminder.Content)
	reminder.Status = dbStatusToAPI(firstString(reminder.Status, "pending"))
	return reminder
}

func reminderMatchesFilter(reminder ReminderRecord, filter ReminderFilter) bool {
	if filter.Mine && reminder.Target != filter.Requester && reminder.Creator != filter.Requester {
		return false
	}
	if filter.Target != "" && reminder.Target != filter.Target {
		return false
	}
	switch filter.Status {
	case "all":
		return true
	case "pending":
		return reminder.Status == "pending" || reminder.Status == "scheduled"
	case "sent":
		return reminder.Status == "sent"
	case "cancelled":
		return reminder.Status == "cancelled"
	default:
		return reminder.Status == filter.Status
	}
}

func parseReminderTime(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, errors.New("empty time")
	}
	if t, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, value)
}

func dbStatusToAPI(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "scheduled":
		return "pending"
	default:
		return strings.ToLower(strings.TrimSpace(status))
	}
}

func apiStatusToDB(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "pending":
		return "scheduled"
	case "all", "":
		return ""
	default:
		return strings.ToLower(strings.TrimSpace(status))
	}
}

func newReminderID() string {
	return "rem-" + strings.ReplaceAll(time.Now().UTC().Format("20060102-150405.000000000"), ".", "-")
}

func notificationPreferenceKey(username string) string {
	return "notification.preferences." + normalizeUsername(username)
}

func defaultNotificationPreferences() map[string]any {
	return map[string]any{
		"incoming_call":     true,
		"chat_dm":           true,
		"chat_mentions":     true,
		"task_assigned":     true,
		"task_reminder":     true,
		"task_due_soon":     true,
		"task_overdue":      true,
		"action_required":   true,
		"resource_expiring": true,
	}
}

func mergePreferenceDefaults(saved map[string]any) map[string]any {
	out := defaultNotificationPreferences()
	for key, value := range normalizePreferencePatch(saved) {
		out[key] = value
	}
	out["incoming_call"] = true
	return out
}

func applyPreferencePatch(current map[string]any, patch map[string]any) {
	if nested := mapFromAny(patch["preferences"]); len(nested) > 0 {
		patch = nested
	}
	for key, value := range normalizePreferencePatch(patch) {
		current[key] = value
	}
	current["incoming_call"] = true
}

func normalizePreferencePatch(input map[string]any) map[string]any {
	out := map[string]any{}
	for _, key := range []string{
		"chat_dm",
		"chat_mentions",
		"task_assigned",
		"task_reminder",
		"task_due_soon",
		"task_overdue",
		"action_required",
		"resource_expiring",
	} {
		if value, ok := input[key]; ok {
			out[key] = value != false
		}
	}
	return out
}

func mapFromAny(value any) map[string]any {
	if typed, ok := value.(map[string]any); ok && typed != nil {
		return typed
	}
	return map[string]any{}
}

func mustJSON(value any) string {
	body, _ := json.Marshal(value)
	return string(body)
}
