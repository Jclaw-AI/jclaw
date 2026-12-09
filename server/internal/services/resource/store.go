package resource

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

type ResourceStore interface {
	List(ctx context.Context, filter ResourceFilter) ([]ResourceRecord, error)
	Get(ctx context.Context, id string) (ResourceRecord, bool, error)
	Create(ctx context.Context, record ResourceRecord) (ResourceRecord, error)
	Update(ctx context.Context, id string, patch map[string]any) (ResourceRecord, bool, error)
	Delete(ctx context.Context, id string) (bool, error)
	Reveal(ctx context.Context, id string) (string, bool, bool, error)
}

type ResourceFilter struct {
	Query    string
	Category string
	Type     string

	Summary bool
}

var (
	resourceSummaryDroppedPayloadKeys  = []string{"content_base64", "content_text"}
	resourceSummaryDroppedMetadataKeys = []string{"_legacy_updates"}
)

func summarizeResource(record ResourceRecord) ResourceRecord {
	record.Details = ""
	record.Payload = withoutKeys(record.Payload, resourceSummaryDroppedPayloadKeys)
	record.Metadata = withoutKeys(record.Metadata, resourceSummaryDroppedMetadataKeys)
	return record
}

func withoutKeys(in map[string]any, keys []string) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	for _, k := range keys {
		delete(out, k)
	}
	return out
}

type ResourceRecord struct {
	ID          string         `json:"id"`
	Category    string         `json:"category"`
	Type        string         `json:"type"`
	Title       string         `json:"title"`
	Summary     string         `json:"summary,omitempty"`
	Details     string         `json:"details,omitempty"`
	Owner       string         `json:"owner,omitempty"`
	FolderID    string         `json:"folder_id"`
	Visibility  string         `json:"visibility"`
	Tags        []string       `json:"tags,omitempty"`
	ACL         map[string]any `json:"acl,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
	Payload     map[string]any `json:"payload,omitempty"`
	HasSecret   bool           `json:"has_secret"`
	EffectiveAt *time.Time     `json:"effective_at,omitempty"`
	ExpiresAt   *time.Time     `json:"expires_at,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

type FileResourceStore struct {
	path string
	mu   sync.Mutex
}

func NewFileResourceStore(path string) *FileResourceStore {
	return &FileResourceStore{path: path}
}

func (s *FileResourceStore) List(_ context.Context, filter ResourceFilter) ([]ResourceRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	out := make([]ResourceRecord, 0, len(db))
	query := strings.ToLower(strings.TrimSpace(filter.Query))
	for _, record := range db {
		record = normalizeResource(record)
		if filter.Category != "" && record.Category != filter.Category {
			continue
		}
		if filter.Type != "" && record.Type != filter.Type {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(record.Title+" "+record.Summary+" "+record.Details+" "+strings.Join(record.Tags, " ")), query) {

			metadata, _ := json.Marshal(record.Metadata)
			payload, _ := json.Marshal(record.Payload)
			if !strings.Contains(strings.ToLower(string(metadata)+" "+string(payload)), query) {
				continue
			}
		}
		record = redactResource(record)
		if filter.Summary {
			record = summarizeResource(record)
		}
		out = append(out, record)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

func (s *FileResourceStore) Get(_ context.Context, id string) (ResourceRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return ResourceRecord{}, false, err
	}
	record, ok := db[id]
	return redactResource(normalizeResource(record)), ok, nil
}

func (s *FileResourceStore) Create(_ context.Context, record ResourceRecord) (ResourceRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return ResourceRecord{}, err
	}
	now := time.Now().UTC()
	record = normalizeResource(record)
	if record.ID == "" {
		record.ID = newResourceID()
	}
	if record.CreatedAt.IsZero() {
		record.CreatedAt = now
	}
	record.UpdatedAt = now
	db[record.ID] = record
	if err := s.saveLocked(db); err != nil {
		return ResourceRecord{}, err
	}
	return redactResource(record), nil
}

func (s *FileResourceStore) Update(_ context.Context, id string, patch map[string]any) (ResourceRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return ResourceRecord{}, false, err
	}
	record, ok := db[id]
	if !ok {
		return ResourceRecord{}, false, nil
	}
	record = applyResourcePatch(record, patch)
	record.UpdatedAt = time.Now().UTC()
	db[id] = record
	if err := s.saveLocked(db); err != nil {
		return ResourceRecord{}, false, err
	}
	return redactResource(normalizeResource(record)), true, nil
}

func (s *FileResourceStore) Delete(_ context.Context, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return false, err
	}
	if _, ok := db[id]; !ok {
		return false, nil
	}
	delete(db, id)
	return true, s.saveLocked(db)
}

func (s *FileResourceStore) Reveal(_ context.Context, id string) (string, bool, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return "", false, false, err
	}
	record, ok := db[id]
	if !ok {
		return "", false, false, nil
	}
	secret := strings.TrimSpace(stringFromAny(record.Metadata["secret_payload"]))
	if secret == "" {
		return "", false, true, nil
	}
	return secret, true, true, nil
}

func (s *FileResourceStore) loadLocked() (map[string]ResourceRecord, error) {
	if s.path == "" {
		return map[string]ResourceRecord{}, nil
	}
	body, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]ResourceRecord{}, nil
		}
		return nil, err
	}
	var db map[string]ResourceRecord
	if err := json.Unmarshal(body, &db); err != nil {
		return nil, err
	}
	return db, nil
}

func (s *FileResourceStore) saveLocked(db map[string]ResourceRecord) error {
	if s.path == "" {
		return errors.New("resource file path is not configured")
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

type SQLResourceStore struct {
	db *sql.DB
}

func NewSQLResourceStore(db *sql.DB) *SQLResourceStore {
	return &SQLResourceStore{db: db}
}

func (s *SQLResourceStore) List(ctx context.Context, filter ResourceFilter) ([]ResourceRecord, error) {

	bodyCol, metadataCol, payloadCol := "r.body", "COALESCE(r.metadata, '{}'::jsonb)", "COALESCE(r.payload, '{}'::jsonb)"
	if filter.Summary {
		bodyCol = `split_part(r.body, E'\n\n', 1)`
		metadataCol = "(" + metadataCol + jsonbMinusKeys(resourceSummaryDroppedMetadataKeys) + ")"
		payloadCol = "(" + payloadCol + jsonbMinusKeys(resourceSummaryDroppedPayloadKeys) + ")"
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT r.legacy_id, r.category, COALESCE(NULLIF(r.type, ''), 'article'), r.title, `+bodyCol+`, COALESCE(owner.username, ''), r.visibility, COALESCE(r.acl, '{}'::jsonb)::text, `+metadataCol+`::text, `+payloadCol+`::text, r.effective_at, r.expires_at, r.created_at, r.updated_at
FROM resources r
LEFT JOIN users owner ON owner.id = r.owner_user_id
WHERE r.deleted_at IS NULL
  AND ($1 = '' OR r.category = $1)
  AND ($3 = '' OR COALESCE(NULLIF(r.type, ''), 'article') = $3)
  AND ($2 = '' OR lower(r.title || ' ' || r.body || ' ' || COALESCE(r.metadata::text, '') || ' ' || COALESCE(r.payload::text, '')) LIKE '%' || lower($2) || '%')
ORDER BY r.updated_at DESC`, filter.Category, filter.Query, filter.Type)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ResourceRecord{}
	for rows.Next() {
		record, err := scanResource(rows)
		if err != nil {
			return nil, err
		}
		record = redactResource(record)
		if filter.Summary {
			record = summarizeResource(record)
		}
		out = append(out, record)
	}
	return out, rows.Err()
}

func jsonbMinusKeys(keys []string) string {
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(" - '" + strings.ReplaceAll(k, "'", "''") + "'")
	}
	return b.String()
}

func (s *SQLResourceStore) Get(ctx context.Context, id string) (ResourceRecord, bool, error) {
	return s.get(ctx, id, true)
}

func (s *SQLResourceStore) get(ctx context.Context, id string, redact bool) (ResourceRecord, bool, error) {
	record, err := scanResource(s.db.QueryRowContext(ctx, `
SELECT r.legacy_id, r.category, COALESCE(NULLIF(r.type, ''), 'article'), r.title, r.body, COALESCE(owner.username, ''), r.visibility, COALESCE(r.acl, '{}'::jsonb)::text, COALESCE(r.metadata, '{}'::jsonb)::text, COALESCE(r.payload, '{}'::jsonb)::text, r.effective_at, r.expires_at, r.created_at, r.updated_at
FROM resources r
LEFT JOIN users owner ON owner.id = r.owner_user_id
WHERE r.deleted_at IS NULL AND (`+sqlref.IDOrLegacy("r.id", "r.legacy_id", "$1")+`)
LIMIT 1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return ResourceRecord{}, false, nil
	}
	if err != nil {
		return ResourceRecord{}, false, err
	}
	if redact {
		record = redactResource(record)
	}
	return record, true, nil
}

func (s *SQLResourceStore) Create(ctx context.Context, record ResourceRecord) (ResourceRecord, error) {
	record = normalizeResource(record)
	if record.ID == "" {
		record.ID = newResourceID()
	}
	ownerID, err := s.optionalUser(ctx, record.Owner)
	if err != nil {
		return ResourceRecord{}, err
	}
	aclBody, _ := json.Marshal(record.ACL)
	metadataBody, _ := json.Marshal(resourceMetadata(record))
	payloadBody, _ := json.Marshal(record.Payload)
	var id string
	err = s.db.QueryRowContext(ctx, `
INSERT INTO resources (legacy_id, category, type, title, body, owner_user_id, visibility, acl, metadata, payload, effective_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9::jsonb, $10::jsonb, $11, $12)
RETURNING legacy_id`, record.ID, record.Category, record.Type, record.Title, resourceBody(record), ownerID, record.Visibility, string(aclBody), string(metadataBody), string(payloadBody), nullableResourceTime(record.EffectiveAt), nullableResourceTime(record.ExpiresAt)).Scan(&id)
	if err != nil {
		return ResourceRecord{}, err
	}
	created, _, err := s.Get(ctx, id)
	return created, err
}

func (s *SQLResourceStore) Update(ctx context.Context, id string, patch map[string]any) (ResourceRecord, bool, error) {
	current, ok, err := s.get(ctx, id, false)
	if err != nil || !ok {
		return ResourceRecord{}, ok, err
	}
	current = applyResourcePatch(current, patch)
	aclBody, _ := json.Marshal(current.ACL)
	metadataBody, _ := json.Marshal(resourceMetadata(current))
	payloadBody, _ := json.Marshal(current.Payload)
	result, err := s.db.ExecContext(ctx, `
UPDATE resources SET category = $2, title = $3, body = $4, visibility = $5, acl = $6::jsonb, metadata = $7::jsonb, type = $8, effective_at = $9, expires_at = $10, payload = $11::jsonb, updated_at = now()
WHERE `+sqlref.IDOrLegacy("id", "legacy_id", "$1"), id, current.Category, current.Title, resourceBody(current), current.Visibility, string(aclBody), string(metadataBody), current.Type, nullableResourceTime(current.EffectiveAt), nullableResourceTime(current.ExpiresAt), string(payloadBody))
	if err != nil {
		return ResourceRecord{}, false, err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return ResourceRecord{}, false, nil
	}
	updated, _, err := s.Get(ctx, id)
	return updated, true, err
}

func (s *SQLResourceStore) Delete(ctx context.Context, id string) (bool, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE resources SET deleted_at = now(), updated_at = now() WHERE deleted_at IS NULL AND (`+sqlref.IDOrLegacy("id", "legacy_id", "$1")+`)`, id)
	if err != nil {
		return false, err
	}
	affected, _ := result.RowsAffected()
	return affected > 0, nil
}

func (s *SQLResourceStore) Reveal(ctx context.Context, id string) (string, bool, bool, error) {
	var metadata string
	err := s.db.QueryRowContext(ctx, `
SELECT COALESCE(metadata, '{}'::jsonb)::text
FROM resources
WHERE deleted_at IS NULL AND (`+sqlref.IDOrLegacy("id", "legacy_id", "$1")+`)
LIMIT 1`, id).Scan(&metadata)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, false, nil
	}
	if err != nil {
		return "", false, false, err
	}
	var body map[string]any
	_ = json.Unmarshal([]byte(metadata), &body)
	secret := strings.TrimSpace(stringFromAny(body["secret_payload"]))
	if secret == "" {
		return "", false, true, nil
	}
	return secret, true, true, nil
}

func (s *SQLResourceStore) optionalUser(ctx context.Context, username string) (any, error) {
	username = normalizeUsername(username)
	if username == "" {
		return nil, nil
	}
	var id string
	err := s.db.QueryRowContext(ctx, `
INSERT INTO users (username, display_name, status, source)
VALUES ($1, $1, 'active', 'resource')
ON CONFLICT (username) DO UPDATE SET updated_at = now()
RETURNING id`, username).Scan(&id)
	return id, err
}

func scanResource(row interface{ Scan(dest ...any) error }) (ResourceRecord, error) {
	var record ResourceRecord
	var body string
	var acl string
	var metadata string
	var payload string
	var effectiveAt sql.NullTime
	var expiresAt sql.NullTime
	if err := row.Scan(&record.ID, &record.Category, &record.Type, &record.Title, &body, &record.Owner, &record.Visibility, &acl, &metadata, &payload, &effectiveAt, &expiresAt, &record.CreatedAt, &record.UpdatedAt); err != nil {
		return ResourceRecord{}, err
	}
	_ = json.Unmarshal([]byte(acl), &record.ACL)
	_ = json.Unmarshal([]byte(metadata), &record.Metadata)
	_ = json.Unmarshal([]byte(payload), &record.Payload)
	if effectiveAt.Valid {
		t := effectiveAt.Time.UTC()
		record.EffectiveAt = &t
	}
	if expiresAt.Valid {
		t := expiresAt.Time.UTC()
		record.ExpiresAt = &t
	}
	record.Summary, record.Details = splitResourceBody(body)
	if tags := record.Metadata["tags"]; tags != nil {
		record.Tags = toStringSlice(tags)
	}
	record.HasSecret = record.Metadata["has_secret"] == true
	return normalizeResource(record), nil
}

func normalizeResource(record ResourceRecord) ResourceRecord {
	record.ID = strings.TrimSpace(record.ID)
	record.Category = normalizeResourceCategory(record.Category)
	record.Type = inferResourceType(record)
	record.Title = strings.TrimSpace(record.Title)
	record.Visibility = normalizeVisibility(record.Visibility)
	record.Owner = normalizeUsername(record.Owner)
	if record.ACL == nil {
		record.ACL = map[string]any{}
	}
	if record.Metadata == nil {
		record.Metadata = map[string]any{}
	}
	if record.Payload == nil {
		record.Payload = map[string]any{}
	}
	record.Tags = normalizeTags(record.Tags)

	record.FolderID = strings.TrimSpace(firstString(record.FolderID, stringFromAny(record.Metadata["folder_id"])))
	if record.FolderID != "" {
		record.Metadata["folder_id"] = record.FolderID
	} else {
		delete(record.Metadata, "folder_id")
	}
	return record
}

func applyResourcePatch(record ResourceRecord, patch map[string]any) ResourceRecord {
	if value := stringFrom(patch, "category"); value != "" {
		record.Category = value
	}
	if value := stringFrom(patch, "type"); value != "" {
		record.Type = value
	}
	if value := stringFrom(patch, "title"); value != "" {
		record.Title = value
	}
	if value := stringFrom(patch, "summary"); value != "" {
		record.Summary = value
	}
	if value := stringFrom(patch, "details"); value != "" {
		record.Details = value
	}
	if value := stringFrom(patch, "visibility"); value != "" {
		record.Visibility = value
	}

	if _, ok := patch["folder_id"]; ok {
		record.FolderID = strings.TrimSpace(stringFromAny(patch["folder_id"]))
		if record.Metadata == nil {
			record.Metadata = map[string]any{}
		}
		if record.FolderID != "" {
			record.Metadata["folder_id"] = record.FolderID
		} else {
			delete(record.Metadata, "folder_id")
		}
	}
	if tags := toStringSlice(patch["tags"]); len(tags) > 0 {
		record.Tags = tags
	}
	if acl, ok := patch["acl"].(map[string]any); ok {
		record.ACL = acl
	}
	if _, ok := patch["effective_at"]; ok {
		record.EffectiveAt = mustResourceTimePointer(patch["effective_at"])
	}
	if _, ok := patch["expires_at"]; ok {
		record.ExpiresAt = mustResourceTimePointer(patch["expires_at"])
	}
	if payload, ok := patch["payload"].(map[string]any); ok {
		record.Payload = payload
	}
	if value, ok := patch["secret_payload"]; ok {
		if record.Metadata == nil {
			record.Metadata = map[string]any{}
		}
		secret := strings.TrimSpace(stringFromAny(value))
		if secret == "" {
			delete(record.Metadata, "secret_payload")
			record.HasSecret = false
		} else {
			record.Metadata["secret_payload"] = secret
			record.HasSecret = true
		}
	}
	if metadata := mapFromAny(patch["metadata"]); len(metadata) > 0 {
		if record.Metadata == nil {
			record.Metadata = map[string]any{}
		}
		for key, value := range metadata {
			record.Metadata[key] = value
		}
	}
	return normalizeResource(record)
}

func redactResource(record ResourceRecord) ResourceRecord {
	record.HasSecret = record.Metadata["has_secret"] == true || record.HasSecret
	delete(record.Metadata, "secret_payload")
	delete(record.Metadata, "db_dsn_encrypted")
	return record
}

func resourceBody(record ResourceRecord) string {
	if record.Summary == "" {
		return record.Details
	}
	if record.Details == "" {
		return record.Summary
	}
	return record.Summary + "\n\n" + record.Details
}

func splitResourceBody(body string) (string, string) {
	parts := strings.SplitN(body, "\n\n", 2)
	if len(parts) == 2 {
		return parts[0], parts[1]
	}
	return body, ""
}

func resourceMetadata(record ResourceRecord) map[string]any {
	out := map[string]any{}
	for key, value := range record.Metadata {
		out[key] = value
	}
	out["tags"] = record.Tags
	out["has_secret"] = record.HasSecret
	return out
}

func normalizeResourceCategory(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "server", "api_key", "credential", "config", "doc", "link", "contact", "misc":
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return "misc"
	}
}

func nullableResourceTime(value *time.Time) any {
	if value == nil {
		return nil
	}
	return value.UTC()
}

func normalizeVisibility(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "team", "company", "public", visibilityGroup, visibilityInherit:
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return "private"
	}
}

func normalizeTags(values []string) []string {
	seen := map[string]struct{}{}
	out := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if len(value) > 30 {
			value = value[:30]
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
		if len(out) >= 20 {
			break
		}
	}
	return out
}

func toStringSlice(value any) []string {
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

func normalizeUsername(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func newResourceID() string {
	return "res-" + strings.ReplaceAll(time.Now().UTC().Format("20060102-150405.000000000"), ".", "-")
}
