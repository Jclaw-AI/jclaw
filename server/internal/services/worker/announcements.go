package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

const (
	announcementPermissionPublish = "announcement.publish"

	announcementStatusDraft     = "draft"
	announcementStatusPublished = "published"
	announcementStatusRevoked   = "revoked"

	announcementRefType      = "announcement"
	announcementListMaxLimit = 100
)

var announcementJST = time.FixedZone("JST", 9*60*60)

type Announcement struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	ContentMD string `json:"content_md"`
	Pinned    bool   `json:"pinned"`
	Status    string `json:"status"`
	PublishAt string `json:"publish_at,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
	CreatedBy string `json:"created_by"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`

	TargetCompanyIDs []string `json:"target_company_ids"`
}

func announcementTime(value sql.NullTime) string {
	if !value.Valid {
		return ""
	}
	return value.Time.In(announcementJST).Format("2006-01-02T15:04:05+09:00")
}

func announcementParseTime(raw string) (any, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if parsed, err := time.ParseInLocation(layout, raw, announcementJST); err == nil {
			return parsed, nil
		}
	}
	return nil, fmt.Errorf("时间格式不对：%q（用 2026-09-17T09:00:00+09:00 这种）", raw)
}

func (s *Service) announcementCanPublish(ctx context.Context, identity requestauth.Identity) bool {
	return s.workerIdentityHasCapability(ctx, identity, announcementPermissionPublish)
}

func (s *Service) handleAnnouncementsRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/announcements" {
		http.NotFound(w, r)
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "no session"})
		return
	}
	if s.db == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "公告栏需要数据库"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.handleAnnouncementList(w, r)
	case http.MethodPost:
		s.handleAnnouncementCreate(w, r, identity)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleAnnouncementsNested(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/announcements/"), "/")
	if rest == "" {
		http.NotFound(w, r)
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "no session"})
		return
	}
	if s.db == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "公告栏需要数据库"})
		return
	}
	if rest == "unread-count" {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		s.handleAnnouncementUnreadCount(w, r, identity)
		return
	}
	parts := strings.Split(rest, "/")
	id, action := parts[0], ""
	if len(parts) > 1 {
		action = parts[1]
	}
	switch {
	case action == "revoke" && r.Method == http.MethodPost:
		s.handleAnnouncementRevoke(w, r, identity, id)
	case action == "" && r.Method == http.MethodGet:
		s.handleAnnouncementDetail(w, r, id)
	case action == "" && r.Method == http.MethodPatch:
		s.handleAnnouncementPatch(w, r, identity, id)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleAnnouncementList(w http.ResponseWriter, r *http.Request) {
	limit := intFromQuery(r, "limit", 20)
	if limit <= 0 {
		limit = 20
	}
	if limit > announcementListMaxLimit {
		limit = announcementListMaxLimit
	}
	cursorPinned, cursorPublish, cursorID, err := parseAnnouncementCursor(r.URL.Query().Get("cursor"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}

	audience, err := s.announcementViewer(r)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"})
		return
	}
	rows, err := s.db.QueryContext(r.Context(), `
SELECT id::text, title, content_md, pinned, status, publish_at, expires_at, created_by, created_at, updated_at, COALESCE(array_to_json(target_company_ids)::text, '')
FROM announcements
WHERE status = 'published'
  AND (publish_at IS NULL OR publish_at <= now())
  AND (expires_at IS NULL OR expires_at > now())
  AND ($1::boolean IS NULL OR (pinned, COALESCE(publish_at, created_at), id::text) < ($1::boolean, $2::timestamptz, $3::text))
  AND `+announcementAudienceSQL+`
ORDER BY pinned DESC, COALESCE(publish_at, created_at) DESC, id::text DESC
LIMIT $4`, cursorPinned, cursorPublish, cursorID, limit+1, audience.unlimited, audience.companyID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	defer rows.Close()
	type rawAnnouncement struct {
		item    Announcement
		pinned  bool
		publish time.Time
		id      string
	}
	raw := []rawAnnouncement{}
	for rows.Next() {
		item, pinned, publish, id, scanErr := scanAnnouncement(rows)
		if scanErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": scanErr.Error()})
			return
		}
		raw = append(raw, rawAnnouncement{item: item, pinned: pinned, publish: publish, id: id})
	}
	if err := rows.Err(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	hasMore := len(raw) > limit
	if hasMore {
		raw = raw[:limit]
	}
	var lastPinned bool
	var lastPublish time.Time
	var lastID string
	if len(raw) > 0 {
		last := raw[len(raw)-1]
		lastPinned, lastPublish, lastID = last.pinned, last.publish, last.id
	}
	items := make([]Announcement, 0, len(raw))
	for _, entry := range raw {
		items = append(items, entry.item)
	}
	out := map[string]any{"ok": true, "items": items, "has_more": hasMore}
	if hasMore {
		out["next_cursor"] = formatAnnouncementCursor(lastPinned, lastPublish, lastID)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) handleAnnouncementDetail(w http.ResponseWriter, r *http.Request, id string) {
	audience, err := s.announcementViewer(r)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"})
		return
	}

	row := s.db.QueryRowContext(r.Context(), `
SELECT id::text, title, content_md, pinned, status, publish_at, expires_at, created_by, created_at, updated_at, COALESCE(array_to_json(target_company_ids)::text, '')
FROM announcements
WHERE `+sqlref.UUIDEq("id", "$1")+`
  AND status = 'published'
  AND (publish_at IS NULL OR publish_at <= now())
  AND (expires_at IS NULL OR expires_at > now())
  AND `+strings.NewReplacer("$5", "$2", "$6", "$3").Replace(announcementAudienceSQL), id, audience.unlimited, audience.companyID)
	item, _, _, _, err := scanAnnouncement(row)
	if errors.Is(err, sql.ErrNoRows) {

		writeJSON(w, http.StatusNotFound, map[string]any{"error": "公告不存在或已撤回"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "announcement": item})
}

func (s *Service) handleAnnouncementUnreadCount(w http.ResponseWriter, r *http.Request, identity requestauth.Identity) {
	var unread int
	err := s.db.QueryRowContext(r.Context(), `
SELECT count(*) FROM notifications
WHERE lower(recipient) = lower($1) AND kind = $2 AND read_at IS NULL`,
		identity.Username, feedAnnouncementPublished).Scan(&unread)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "unread": unread})
}

func (s *Service) handleAnnouncementCreate(w http.ResponseWriter, r *http.Request, identity requestauth.Identity) {
	if !s.announcementCanPublish(r.Context(), identity) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": announcementPermissionPublish + " required"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	title := strings.TrimSpace(stringFromAny(body["title"]))
	content := strings.TrimSpace(stringFromAny(body["content_md"]))
	if title == "" || content == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "标题和正文都不能为空"})
		return
	}
	status := strings.TrimSpace(stringFromAny(body["status"]))
	if status == "" {
		status = announcementStatusDraft
	}
	if status != announcementStatusDraft && status != announcementStatusPublished {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "status 只能是 draft 或 published"})
		return
	}
	publishAt, err := announcementParseTime(stringFromAny(body["publish_at"]))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	expiresAt, err := announcementParseTime(stringFromAny(body["expires_at"]))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}

	targets, errCode := s.parseAnnouncementTargets(r.Context(), identity, body)
	if errCode != nil {
		errCode.write(w)
		return
	}
	row := s.db.QueryRowContext(r.Context(), `
INSERT INTO announcements (title, content_md, pinned, status, publish_at, expires_at, created_by, target_company_ids)
VALUES ($1, $2, $3, $4, CASE WHEN $4 = 'published' AND $5::timestamptz IS NULL THEN now() ELSE $5::timestamptz END, $6, $7, CASE WHEN $8::jsonb IS NULL THEN NULL ELSE ARRAY(SELECT jsonb_array_elements_text($8::jsonb)) END)
RETURNING id::text, title, content_md, pinned, status, publish_at, expires_at, created_by, created_at, updated_at, COALESCE(array_to_json(target_company_ids)::text, '')`,
		title, content, boolFromAny(body["pinned"]), status, publishAt, expiresAt, normalizeUsername(identity.Username), targets)
	item, _, _, _, err := scanAnnouncement(row)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if item.Status == announcementStatusPublished {
		s.fanOutAnnouncement(r.Context(), item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "announcement": item})
}

func (s *Service) handleAnnouncementPatch(w http.ResponseWriter, r *http.Request, identity requestauth.Identity, id string) {
	if !s.announcementCanPublish(r.Context(), identity) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": announcementPermissionPublish + " required"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	var previousStatus, author string
	if err := s.db.QueryRowContext(r.Context(), `SELECT status, created_by FROM announcements WHERE `+sqlref.UUIDEq("id", "$1"), id).Scan(&previousStatus, &author); errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "公告不存在"})
		return
	} else if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !s.announcementAuthorInCompany(r.Context(), identity, author) {
		writeWorkerCrossCompany(w, "不能编辑其他公司的公告")
		return
	}
	_, hasTargets := body["target_company_ids"]
	targets, errCode := s.parseAnnouncementTargets(r.Context(), identity, body)
	if errCode != nil {
		errCode.write(w)
		return
	}
	status := strings.TrimSpace(stringFromAny(body["status"]))
	if status != "" && status != announcementStatusDraft && status != announcementStatusPublished && status != announcementStatusRevoked {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "status 只能是 draft / published / revoked"})
		return
	}
	publishAt, err := announcementParseTime(stringFromAny(body["publish_at"]))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	expiresAt, err := announcementParseTime(stringFromAny(body["expires_at"]))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	titleRaw, hasTitle := body["title"]
	contentRaw, hasContent := body["content_md"]
	pinnedRaw, hasPinned := body["pinned"]
	row := s.db.QueryRowContext(r.Context(), `
UPDATE announcements SET
  title      = CASE WHEN $2::boolean THEN $3 ELSE title END,
  content_md = CASE WHEN $4::boolean THEN $5 ELSE content_md END,
  pinned     = CASE WHEN $6::boolean THEN $7 ELSE pinned END,
  status     = COALESCE(NULLIF($8, ''), status),
  publish_at = CASE
                 WHEN $9::timestamptz IS NOT NULL THEN $9::timestamptz
                 WHEN NULLIF($8,'') = 'published' AND publish_at IS NULL THEN now()
                 ELSE publish_at
               END,
  expires_at = COALESCE($10::timestamptz, expires_at),
  target_company_ids = CASE
                 WHEN $11::boolean THEN (CASE WHEN $12::jsonb IS NULL THEN NULL ELSE ARRAY(SELECT jsonb_array_elements_text($12::jsonb)) END)
                 ELSE target_company_ids
               END,
  updated_at = now()
WHERE `+sqlref.UUIDEq("id", "$1")+`
RETURNING id::text, title, content_md, pinned, status, publish_at, expires_at, created_by, created_at, updated_at, COALESCE(array_to_json(target_company_ids)::text, '')`,
		id, hasTitle, strings.TrimSpace(stringFromAny(titleRaw)),
		hasContent, strings.TrimSpace(stringFromAny(contentRaw)),
		hasPinned, boolFromAny(pinnedRaw),
		status, publishAt, expiresAt, hasTargets, targets)
	item, _, _, _, err := scanAnnouncement(row)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	if previousStatus != announcementStatusPublished && item.Status == announcementStatusPublished {
		s.fanOutAnnouncement(r.Context(), item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "announcement": item, "fanned_out": previousStatus != announcementStatusPublished && item.Status == announcementStatusPublished})
}

func (s *Service) handleAnnouncementRevoke(w http.ResponseWriter, r *http.Request, identity requestauth.Identity, id string) {
	if !s.announcementCanPublish(r.Context(), identity) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": announcementPermissionPublish + " required"})
		return
	}
	var author string
	if err := s.db.QueryRowContext(r.Context(), `SELECT created_by FROM announcements WHERE `+sqlref.UUIDEq("id", "$1"), id).Scan(&author); err == nil {
		if !s.announcementAuthorInCompany(r.Context(), identity, author) {
			writeWorkerCrossCompany(w, "不能撤回其他公司的公告")
			return
		}
	}
	row := s.db.QueryRowContext(r.Context(), `
UPDATE announcements SET status = 'revoked', updated_at = now()
WHERE `+sqlref.UUIDEq("id", "$1")+`
RETURNING id::text, title, content_md, pinned, status, publish_at, expires_at, created_by, created_at, updated_at, COALESCE(array_to_json(target_company_ids)::text, '')`, id)
	item, _, _, _, err := scanAnnouncement(row)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "公告不存在"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "announcement": item})
}

func (s *Service) fanOutAnnouncement(ctx context.Context, item Announcement) {
	if s.db == nil {
		return
	}
	directory, err := orgscope.Directory(ctx, s.db)
	if err != nil {
		log.Printf("announcement fanout: 读组织架构失败 id=%s: %v", item.ID, err)
		return
	}
	recipients := make([]string, 0, len(directory))
	for username, employee := range directory {
		if !employee.Active {
			continue
		}
		recipients = append(recipients, normalizeUsername(username))
	}
	recipients, err = s.announcementRecipients(ctx, item, recipients)
	if err != nil {

		log.Printf("announcement fanout: 公司边界不可用,未推送 id=%s: %v", item.ID, err)
		return
	}
	if len(recipients) == 0 {
		log.Printf("announcement fanout: 没有在职收件人 id=%s", item.ID)
		return
	}
	url := announcementURL(item.ID)
	s.recordFeed(ctx, FeedNotification{
		Recipients: recipients,
		Kind:       feedAnnouncementPublished,
		Title:      feedTitleKey(feedAnnouncementPublished),
		RefType:    announcementRefType,
		RefID:      item.ID,
		Actor:      item.CreatedBy,
		Payload: map[string]any{
			"announcement_id": item.ID,
			"title":           item.Title,
			"pinned":          item.Pinned,
			"actor":           item.CreatedBy,
			"url":             url,
		},

		DedupeKey: "announcement:" + item.ID,
		Push: &PushPayload{
			Title: "新公告", Body: item.Title, Kind: "announcement",
			URL: url, Tag: "announcement-" + item.ID, Sound: "default",
			Data: map[string]any{"kind": "announcement", "announcement_id": item.ID, "url": url},
		},
	})
}

func announcementURL(id string) string {
	return "/workbench-next/?open_announcement_id=" + id
}

type announcementScanner interface {
	Scan(dest ...any) error
}

func scanAnnouncement(row announcementScanner) (Announcement, bool, time.Time, string, error) {
	var (
		item      Announcement
		publishAt sql.NullTime
		expiresAt sql.NullTime
		createdAt time.Time
		updatedAt time.Time
	)
	var targetsJSON string
	if err := row.Scan(&item.ID, &item.Title, &item.ContentMD, &item.Pinned, &item.Status,
		&publishAt, &expiresAt, &item.CreatedBy, &createdAt, &updatedAt, &targetsJSON); err != nil {
		return Announcement{}, false, time.Time{}, "", err
	}
	if strings.TrimSpace(targetsJSON) != "" {
		var targets []string
		if err := json.Unmarshal([]byte(targetsJSON), &targets); err != nil {
			return Announcement{}, false, time.Time{}, "", err
		}
		item.TargetCompanyIDs = targets
	}
	item.PublishAt = announcementTime(publishAt)
	item.ExpiresAt = announcementTime(expiresAt)
	item.CreatedAt = createdAt.In(announcementJST).Format("2006-01-02T15:04:05+09:00")
	item.UpdatedAt = updatedAt.In(announcementJST).Format("2006-01-02T15:04:05+09:00")
	order := createdAt
	if publishAt.Valid {
		order = publishAt.Time
	}
	return item, item.Pinned, order, item.ID, nil
}

func formatAnnouncementCursor(pinned bool, publishAt time.Time, id string) string {
	flag := "0"
	if pinned {
		flag = "1"
	}
	return flag + "|" + publishAt.In(announcementJST).Format("2006-01-02T15:04:05+09:00") + "|" + id
}

func parseAnnouncementCursor(raw string) (any, any, any, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil, nil, nil
	}
	parts := strings.SplitN(raw, "|", 3)
	if len(parts) != 3 {
		return nil, nil, nil, errors.New("cursor 格式不对")
	}
	publishAt, err := time.Parse(time.RFC3339, parts[1])
	if err != nil {
		return nil, nil, nil, errors.New("cursor 里的时间格式不对")
	}
	return parts[0] == "1", publishAt, parts[2], nil
}
