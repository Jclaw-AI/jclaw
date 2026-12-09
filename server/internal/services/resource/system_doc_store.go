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
	"strconv"
	"strings"
	"sync"
	"time"
)

type SystemDocStore interface {
	List(ctx context.Context, filter SystemDocFilter) (SystemDocList, error)
	Create(ctx context.Context, doc SystemDocRecord) (SystemDocRecord, error)
	Update(ctx context.Context, id string, patch map[string]any, actor string) (SystemDocRecord, bool, error)
	Delete(ctx context.Context, id string) (bool, error)
	Get(ctx context.Context, id string) (SystemDocRecord, bool, error)
}

type SystemDocFilter struct {
	Query    string
	Category string
	Status   string
}

type SystemDocList struct {
	Docs            []SystemDocRecord         `json:"docs"`
	Count           int                       `json:"count"`
	Categories      []string                  `json:"categories"`
	CategoryOptions []SystemDocCategoryOption `json:"category_options"`
	Statuses        []string                  `json:"statuses"`
	LastUpdatedAt   string                    `json:"last_updated_at,omitempty"`
}

type SystemDocRecord struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Category      string   `json:"category"`
	CategoryLabel string   `json:"category_label,omitempty"`
	Summary       string   `json:"summary"`
	ContentMD     string   `json:"content_md"`
	Version       string   `json:"version"`
	ReleaseDate   string   `json:"release_date"`
	Status        string   `json:"status"`
	Tags          []string `json:"tags"`
	CreatedAt     string   `json:"created_at"`
	CreatedBy     string   `json:"created_by"`
	UpdatedAt     string   `json:"updated_at"`
	UpdatedBy     string   `json:"updated_by"`
}

type SystemDocCategory string

const (
	SystemDocCategoryReleaseNotes SystemDocCategory = "release_notes"
	SystemDocCategoryUsageGuide   SystemDocCategory = "usage_guide"
	SystemDocCategoryInstallGuide SystemDocCategory = "install_guide"
	SystemDocCategoryFAQ          SystemDocCategory = "faq"
	SystemDocCategoryPolicy       SystemDocCategory = "policy"
	SystemDocCategoryOther        SystemDocCategory = "other"
)

type SystemDocCategoryOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type FileSystemDocStore struct {
	path string
	mu   sync.Mutex
}

type systemDocFileDB struct {
	Docs          []SystemDocRecord `json:"docs"`
	LastUpdatedAt string            `json:"last_updated_at,omitempty"`
}

func NewFileSystemDocStore(path string) *FileSystemDocStore {
	return &FileSystemDocStore{path: path}
}

func (s *FileSystemDocStore) List(_ context.Context, filter SystemDocFilter) (SystemDocList, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return SystemDocList{}, err
	}
	docs := filterSystemDocs(db.Docs, filter)
	return systemDocListResponse(docs, len(docs), db.LastUpdatedAt), nil
}

func (s *FileSystemDocStore) Create(_ context.Context, doc SystemDocRecord) (SystemDocRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return SystemDocRecord{}, err
	}
	doc, err = normalizeNewSystemDoc(doc)
	if err != nil {
		return SystemDocRecord{}, err
	}
	db.Docs = append([]SystemDocRecord{doc}, db.Docs...)
	db.LastUpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := s.saveLocked(db); err != nil {
		return SystemDocRecord{}, err
	}
	return doc, nil
}

func (s *FileSystemDocStore) Update(_ context.Context, id string, patch map[string]any, actor string) (SystemDocRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return SystemDocRecord{}, false, err
	}
	for i, doc := range db.Docs {
		if doc.ID != id {
			continue
		}
		updated, err := applySystemDocPatch(doc, patch, actor)
		if err != nil {
			return SystemDocRecord{}, true, err
		}
		db.Docs[i] = updated
		db.LastUpdatedAt = updated.UpdatedAt
		if err := s.saveLocked(db); err != nil {
			return SystemDocRecord{}, true, err
		}
		return updated, true, nil
	}
	return SystemDocRecord{}, false, nil
}

func (s *FileSystemDocStore) Delete(_ context.Context, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return false, err
	}
	next := make([]SystemDocRecord, 0, len(db.Docs))
	found := false
	for _, doc := range db.Docs {
		if doc.ID == id {
			found = true
			continue
		}
		next = append(next, doc)
	}
	if !found {
		return false, nil
	}
	db.Docs = next
	db.LastUpdatedAt = time.Now().UTC().Format(time.RFC3339)
	return true, s.saveLocked(db)
}

func (s *FileSystemDocStore) Get(_ context.Context, id string) (SystemDocRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return SystemDocRecord{}, false, err
	}
	id = strings.TrimSpace(id)
	for _, doc := range db.Docs {
		if doc.ID == id {
			return normalizeSystemDoc(doc), true, nil
		}
	}
	return SystemDocRecord{}, false, nil
}

func (s *FileSystemDocStore) loadLocked() (systemDocFileDB, error) {
	db := systemDocFileDB{Docs: []SystemDocRecord{}}
	if s.path == "" {
		return db, nil
	}
	body, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return db, nil
		}
		return db, err
	}
	if err := json.Unmarshal(body, &db); err != nil {
		var docs []SystemDocRecord
		if arrayErr := json.Unmarshal(body, &docs); arrayErr != nil {
			return db, err
		}
		db.Docs = docs
	}
	db.Docs = normalizeSystemDocs(db.Docs)
	return db, nil
}

func (s *FileSystemDocStore) saveLocked(db systemDocFileDB) error {
	if s.path == "" {
		return errors.New("system docs file path is not configured")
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

type SQLSystemDocStore struct {
	db *sql.DB
}

func NewSQLSystemDocStore(db *sql.DB) *SQLSystemDocStore {
	return &SQLSystemDocStore{db: db}
}

func (s *SQLSystemDocStore) List(ctx context.Context, filter SystemDocFilter) (SystemDocList, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id::text, slug, title, body, to_json(tags)::text, version, status, category::text, summary, COALESCE(to_char(release_date, 'YYYY-MM-DD'), ''), COALESCE(NULLIF(version_label, ''), version::text), created_by_username, updated_by_username, created_at, updated_at
FROM system_docs
WHERE ($1 = '' OR status = $1)
  AND ($2 = '' OR category::text = $2)
  AND ($3 = '' OR lower(title || ' ' || body || ' ' || summary || ' ' || version_label || ' ' || array_to_string(tags, ' ')) LIKE '%' || lower($3) || '%')
ORDER BY updated_at DESC`, normalizeSystemDocStatus(filter.Status, ""), normalizeSystemDocCategoryFilter(filter.Category), strings.TrimSpace(filter.Query))
	if err != nil {
		return SystemDocList{}, err
	}
	defer rows.Close()
	all := []SystemDocRecord{}
	for rows.Next() {
		doc, err := scanSystemDoc(rows)
		if err != nil {
			return SystemDocList{}, err
		}
		all = append(all, doc)
	}
	docs := filterSystemDocs(all, SystemDocFilter{})
	lastUpdated := ""
	if len(all) > 0 {
		lastUpdated = all[0].UpdatedAt
	}
	return systemDocListResponse(docs, len(docs), lastUpdated), rows.Err()
}

func (s *SQLSystemDocStore) Create(ctx context.Context, doc SystemDocRecord) (SystemDocRecord, error) {
	doc, err := normalizeNewSystemDoc(doc)
	if err != nil {
		return SystemDocRecord{}, err
	}
	version := systemDocVersionNumber(doc.Version)
	var id string
	err = s.db.QueryRowContext(ctx, `
INSERT INTO system_docs (slug, title, body, tags, version, status, category, summary, release_date, version_label, created_by_username, updated_by_username)
VALUES ($1, $2, $3, $4, $5, $6, $7::system_doc_category, $8, NULLIF($9, '')::date, $10, $11, $12)
RETURNING id::text`, doc.ID, doc.Title, doc.ContentMD, doc.Tags, version, doc.Status, doc.Category, doc.Summary, doc.ReleaseDate, doc.Version, doc.CreatedBy, doc.UpdatedBy).Scan(&id)
	if err != nil {
		return SystemDocRecord{}, err
	}
	created, _, err := s.Get(ctx, id)
	return created, err
}

func (s *SQLSystemDocStore) Update(ctx context.Context, id string, patch map[string]any, actor string) (SystemDocRecord, bool, error) {
	current, ok, err := s.Get(ctx, id)
	if err != nil || !ok {
		return SystemDocRecord{}, ok, err
	}
	updated, err := applySystemDocPatch(current, patch, actor)
	if err != nil {
		return SystemDocRecord{}, true, err
	}
	version := systemDocVersionNumber(updated.Version)
	result, err := s.db.ExecContext(ctx, `
UPDATE system_docs SET title = $2, body = $3, tags = $4, version = $5, status = $6, category = $7::system_doc_category, summary = $8, release_date = NULLIF($9, '')::date, version_label = $10, updated_by_username = $11, updated_at = now()
WHERE `+sqlref.IDOrLegacy("id", "slug", "$1"), id, updated.Title, updated.ContentMD, updated.Tags, version, updated.Status, updated.Category, updated.Summary, updated.ReleaseDate, updated.Version, updated.UpdatedBy)
	if err != nil {
		return SystemDocRecord{}, true, err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return SystemDocRecord{}, false, nil
	}
	created, _, err := s.Get(ctx, id)
	return created, true, err
}

func (s *SQLSystemDocStore) Delete(ctx context.Context, id string) (bool, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM system_docs WHERE `+sqlref.IDOrLegacy("id", "slug", "$1"), strings.TrimSpace(id))
	if err != nil {
		return false, err
	}
	affected, _ := result.RowsAffected()
	return affected > 0, nil
}

func (s *SQLSystemDocStore) Get(ctx context.Context, id string) (SystemDocRecord, bool, error) {
	doc, err := scanSystemDoc(s.db.QueryRowContext(ctx, `
SELECT id::text, slug, title, body, to_json(tags)::text, version, status, category::text, summary, COALESCE(to_char(release_date, 'YYYY-MM-DD'), ''), COALESCE(NULLIF(version_label, ''), version::text), created_by_username, updated_by_username, created_at, updated_at
FROM system_docs
WHERE `+sqlref.IDOrLegacy("id", "slug", "$1")+`
LIMIT 1`, strings.TrimSpace(id)))
	if errors.Is(err, sql.ErrNoRows) {
		return SystemDocRecord{}, false, nil
	}
	return doc, err == nil, err
}

func scanSystemDoc(row interface{ Scan(dest ...any) error }) (SystemDocRecord, error) {
	var doc SystemDocRecord
	var slug string
	var tagsText string
	var version int
	var createdAt time.Time
	var updatedAt time.Time
	if err := row.Scan(&doc.ID, &slug, &doc.Title, &doc.ContentMD, &tagsText, &version, &doc.Status, &doc.Category, &doc.Summary, &doc.ReleaseDate, &doc.Version, &doc.CreatedBy, &doc.UpdatedBy, &createdAt, &updatedAt); err != nil {
		return SystemDocRecord{}, err
	}
	var tags []string
	_ = json.Unmarshal([]byte(tagsText), &tags)
	doc.Version = firstString(doc.Version, strconv.Itoa(version))
	doc.Tags = normalizeSystemDocTags(tags)
	doc.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	doc.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)
	if doc.ID == "" {
		doc.ID = slug
	}
	return normalizeSystemDoc(doc), nil
}

func normalizeNewSystemDoc(doc SystemDocRecord) (SystemDocRecord, error) {
	doc = normalizeSystemDoc(doc)
	if doc.Title == "" {
		return SystemDocRecord{}, errors.New("title 必填")
	}
	if doc.ContentMD == "" {
		return SystemDocRecord{}, errors.New("content_md 必填")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if doc.ID == "" {
		doc.ID = newSystemDocID(doc.Title)
	}
	if doc.CreatedAt == "" {
		doc.CreatedAt = now
	}
	if doc.UpdatedAt == "" {
		doc.UpdatedAt = doc.CreatedAt
	}
	if doc.CreatedBy == "" {
		doc.CreatedBy = doc.UpdatedBy
	}
	if doc.UpdatedBy == "" {
		doc.UpdatedBy = doc.CreatedBy
	}
	return doc, nil
}

func applySystemDocPatch(existing SystemDocRecord, patch map[string]any, actor string) (SystemDocRecord, error) {
	doc := existing
	if value := strings.TrimSpace(stringFrom(patch, "title")); value != "" {
		doc.Title = value
	}
	if value := strings.TrimSpace(stringFrom(patch, "summary")); value != "" {
		doc.Summary = value
	}
	if value := strings.TrimSpace(stringFrom(patch, "content_md")); value != "" {
		doc.ContentMD = value
	}
	if value := strings.TrimSpace(stringFrom(patch, "version")); value != "" {
		doc.Version = value
	}
	if value := strings.TrimSpace(stringFrom(patch, "release_date")); value != "" {
		doc.ReleaseDate = value
	}
	if value := strings.TrimSpace(stringFrom(patch, "category")); value != "" {
		doc.Category = value
	}
	if value := strings.TrimSpace(stringFrom(patch, "status")); value != "" {
		doc.Status = value
	}
	if tags := toStringSlice(patch["tags"]); len(tags) > 0 {
		doc.Tags = tags
	}
	doc.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	doc.UpdatedBy = normalizeUsername(actor)
	doc = normalizeSystemDoc(doc)
	if doc.Title == "" {
		return SystemDocRecord{}, errors.New("title 必填")
	}
	if doc.ContentMD == "" {
		return SystemDocRecord{}, errors.New("content_md 必填")
	}
	return doc, nil
}

func normalizeSystemDocs(docs []SystemDocRecord) []SystemDocRecord {
	out := make([]SystemDocRecord, 0, len(docs))
	for _, doc := range docs {
		doc = normalizeSystemDoc(doc)
		if doc.ID != "" && doc.Title != "" {
			out = append(out, doc)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return firstString(out[i].UpdatedAt, out[i].CreatedAt) > firstString(out[j].UpdatedAt, out[j].CreatedAt)
	})
	return out
}

func normalizeSystemDoc(doc SystemDocRecord) SystemDocRecord {

	doc.ID = strings.TrimSpace(doc.ID)
	doc.Title = strings.TrimSpace(doc.Title)
	doc.Category = normalizeSystemDocCategory(doc.Category)
	doc.CategoryLabel = systemDocCategoryLabel(doc.Category)
	doc.Summary = strings.TrimSpace(doc.Summary)
	doc.ContentMD = strings.TrimSpace(doc.ContentMD)
	doc.Version = strings.TrimSpace(doc.Version)
	doc.ReleaseDate = strings.TrimSpace(doc.ReleaseDate)
	if doc.ReleaseDate != "" {
		if _, err := time.Parse("2006-01-02", doc.ReleaseDate); err != nil {
			doc.ReleaseDate = ""
		}
	}
	doc.Status = normalizeSystemDocStatus(doc.Status, "published")
	doc.Tags = normalizeSystemDocTags(doc.Tags)
	doc.CreatedBy = normalizeUsername(doc.CreatedBy)
	doc.UpdatedBy = normalizeUsername(doc.UpdatedBy)
	return doc
}

func filterSystemDocs(docs []SystemDocRecord, filter SystemDocFilter) []SystemDocRecord {
	needle := strings.ToLower(strings.TrimSpace(filter.Query))
	category := normalizeSystemDocCategoryFilter(filter.Category)
	status := normalizeSystemDocStatus(filter.Status, "")
	out := []SystemDocRecord{}
	for _, doc := range normalizeSystemDocs(docs) {
		if category != "" && doc.Category != category {
			continue
		}
		if status != "" && doc.Status != status {
			continue
		}
		if needle != "" {
			haystack := strings.ToLower(strings.Join([]string{doc.Title, doc.Category, doc.Summary, doc.Version, doc.ReleaseDate, strings.Join(doc.Tags, " "), doc.ContentMD}, "\n"))
			if !strings.Contains(haystack, needle) {
				continue
			}
		}
		out = append(out, doc)
	}
	return out
}

func systemDocListResponse(docs []SystemDocRecord, count int, lastUpdated string) SystemDocList {
	return SystemDocList{
		Docs:            docs,
		Count:           count,
		Categories:      systemDocCategoryValues(),
		CategoryOptions: systemDocCategoryOptions(),
		Statuses:        systemDocStatuses(),
		LastUpdatedAt:   lastUpdated,
	}
}

func systemDocCategoryValues() []string {
	options := systemDocCategoryOptions()
	out := make([]string, 0, len(options))
	for _, option := range options {
		out = append(out, option.Value)
	}
	return out
}

func systemDocCategoryOptions() []SystemDocCategoryOption {
	return []SystemDocCategoryOption{
		{Value: string(SystemDocCategoryReleaseNotes), Label: "发布说明"},
		{Value: string(SystemDocCategoryUsageGuide), Label: "使用说明"},
		{Value: string(SystemDocCategoryInstallGuide), Label: "安装说明"},
		{Value: string(SystemDocCategoryFAQ), Label: "常见问题"},
		{Value: string(SystemDocCategoryPolicy), Label: "制度规范"},
		{Value: string(SystemDocCategoryOther), Label: "其他"},
	}
}

func systemDocCategoryLabel(category string) string {
	normalized := normalizeSystemDocCategory(category)
	for _, option := range systemDocCategoryOptions() {
		if option.Value == normalized {
			return option.Label
		}
	}
	return "其他"
}

func normalizeSystemDocCategoryFilter(value string) string {
	if strings.TrimSpace(value) == "" {
		return ""
	}
	return normalizeSystemDocCategory(value)
}

func normalizeSystemDocCategory(value string) string {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return string(SystemDocCategoryOther)
	}
	key := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(raw, " ", "_"), "-", "_"))
	switch key {
	case "release_notes", "release_note", "releasenotes", "changelog", "app_update", "app_updates":
		return string(SystemDocCategoryReleaseNotes)
	case "usage_guide", "user_guide", "usage", "guide", "manual", "system_docs":
		return string(SystemDocCategoryUsageGuide)
	case "install_guide", "installation", "install", "deploy_guide":
		return string(SystemDocCategoryInstallGuide)
	case "faq", "qa", "q_a":
		return string(SystemDocCategoryFAQ)
	case "policy", "policies", "rule", "rules":
		return string(SystemDocCategoryPolicy)
	case "other", "misc", "uncategorized":
		return string(SystemDocCategoryOther)
	}
	switch raw {
	case "系统更新", "更新说明", "发布说明", "版本更新":
		return string(SystemDocCategoryReleaseNotes)
	case "使用说明", "使用指南", "系统说明", "操作手册":
		return string(SystemDocCategoryUsageGuide)
	case "安装说明", "安装指南", "部署说明":
		return string(SystemDocCategoryInstallGuide)
	case "常见问题", "问答", "问题":
		return string(SystemDocCategoryFAQ)
	case "制度", "规范", "制度规范", "政策":
		return string(SystemDocCategoryPolicy)
	case "未分类", "其他":
		return string(SystemDocCategoryOther)
	default:
		return string(SystemDocCategoryOther)
	}
}

func normalizeSystemDocTags(tags []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
	}
	return out
}

func normalizeSystemDocStatus(value string, fallback string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "draft", "published", "archived":
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return fallback
	}
}

func systemDocStatuses() []string {
	return []string{"draft", "published", "archived"}
}

func systemDocVersionNumber(version string) int {
	number, err := strconv.Atoi(strings.TrimSpace(version))
	if err != nil || number <= 0 {
		return 1
	}
	return number
}

func newSystemDocID(title string) string {
	base := strings.ToLower(strings.TrimSpace(title))
	base = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, base)
	base = strings.Trim(base, "-")
	if base == "" {
		base = "doc"
	}
	if len(base) > 48 {
		base = base[:48]
	}
	return base + "-" + strings.ReplaceAll(time.Now().UTC().Format("20060102150405.000000"), ".", "")
}
