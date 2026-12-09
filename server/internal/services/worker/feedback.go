package worker

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

const (
	feedbackSettingsKey        = "feedback.settings"
	feedbackMaxAttachments     = 6
	feedbackMaxDescription     = 4000
	feedbackMaxReply           = 2000
	feedbackHourlyLimit        = 20
	feedFeedbackSubmitted      = "feedback_submitted"
	feedFeedbackUpdated        = "feedback_updated"
	feedbackListLimit          = 200
	feedbackContextValueMaxLen = 300
)

var (
	feedbackCategories = map[string]bool{"bug": true, "suggestion": true, "other": true}
	feedbackStatuses   = map[string]bool{"open": true, "in_progress": true, "resolved": true, "closed": true}

	feedbackContextKeys = []string{"platform", "client", "app_version", "app_build", "os_version", "device", "page", "locale", "user_agent", "screen"}
	errFeedbackNotFound = errors.New("feedback not found")
)

type feedbackReport struct {
	ID           string           `json:"id"`
	Reporter     string           `json:"reporter"`
	ReporterName string           `json:"reporter_name,omitempty"`
	Category     string           `json:"category"`
	Description  string           `json:"description"`
	Attachments  []map[string]any `json:"attachments"`
	Context      map[string]any   `json:"context"`
	Status       string           `json:"status"`
	Assignees    []string         `json:"assignees"`
	Reply        string           `json:"reply"`

	ReplyTranslated string `json:"reply_translated,omitempty"`
	ReplyLocale     string `json:"reply_locale,omitempty"`

	ReplyOriginal string `json:"reply_original,omitempty"`
	HandledBy     string `json:"handled_by,omitempty"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

func (s *Service) handleFeedback(w http.ResponseWriter, r *http.Request) {
	identity, ok := s.signedWebIdentity(w, r)
	if !ok {
		return
	}
	if s.db == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "feedback store unavailable"})
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/feedback"), "/")
	switch {
	case rest == "" && r.Method == http.MethodPost:
		s.handleFeedbackCreate(w, r, identity)
	case rest == "" && r.Method == http.MethodGet:
		s.handleFeedbackList(w, r, identity)
	case rest == "settings":
		s.handleFeedbackSettings(w, r, identity)
	case rest != "" && !strings.Contains(rest, "/") && r.Method == http.MethodGet:
		s.handleFeedbackGet(w, r, identity, rest)
	case rest != "" && !strings.Contains(rest, "/") && (r.Method == http.MethodPatch || r.Method == http.MethodPut):
		s.handleFeedbackUpdate(w, r, identity, rest)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleFeedbackCreate(w http.ResponseWriter, r *http.Request, identity requestauth.Identity) {
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	reporter := normalizeUsername(identity.Username)
	category := strings.ToLower(stringFromAny(body["category"]))
	if category == "" {
		category = "bug"
	}
	if !feedbackCategories[category] {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "category must be bug, suggestion or other"})
		return
	}
	description := strings.TrimSpace(stringFromAny(body["description"]))
	attachments := normalizeFeedbackAttachments(body["attachments"])
	if description == "" && len(attachments) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请描述遇到的问题"})
		return
	}
	if description == "" {
		description = "（只有截图）"
	}
	if len([]rune(description)) > feedbackMaxDescription {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "描述太长，请控制在 4000 字以内"})
		return
	}
	var recent int
	if err := s.db.QueryRowContext(r.Context(), `SELECT count(*) FROM feedback_reports WHERE reporter=$1 AND created_at > now() - interval '1 hour'`, reporter).Scan(&recent); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if recent >= feedbackHourlyLimit {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "提交太频繁了，请稍后再试"})
		return
	}
	owners, err := s.feedbackOwners(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	contextValue := normalizeFeedbackContext(body["context"])
	if ua := strings.TrimSpace(r.UserAgent()); ua != "" && contextValue["user_agent"] == nil {
		contextValue["user_agent"] = truncateWorkerText(ua, feedbackContextValueMaxLen)
	}
	attachmentsJSON, _ := json.Marshal(attachments)
	contextJSON, _ := json.Marshal(contextValue)
	id := newFeedbackID()
	if _, err := s.db.ExecContext(r.Context(), `
		INSERT INTO feedback_reports (id, reporter, category, description, attachments, context, assignees)
		VALUES ($1,$2,$3,$4,$5::jsonb,$6::jsonb,$7::text[])`,
		id, reporter, category, description, string(attachmentsJSON), string(contextJSON), owners); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	item, err := s.loadFeedback(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.notifyFeedbackSubmitted(r.Context(), item, owners)
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "item": item})
}

func (s *Service) handleFeedbackList(w http.ResponseWriter, r *http.Request, identity requestauth.Identity) {
	username := normalizeUsername(identity.Username)
	canHandle, err := s.canHandleFeedback(r.Context(), identity)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	all := r.URL.Query().Get("scope") == "all"
	if all && !canHandle {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "只有反馈负责人可以查看全部反馈"})
		return
	}
	where, args := []string{}, []any{}
	if !all {
		args = append(args, username)
		where = append(where, "f.reporter=$1")
	}
	if status := strings.TrimSpace(r.URL.Query().Get("status")); status != "" {
		if status == "pending" {
			where = append(where, "f.status IN ('open','in_progress')")
		} else if feedbackStatuses[status] {
			args = append(args, status)
			where = append(where, "f.status=$"+itoa(len(args)))
		}
	}
	query := feedbackSelectSQL
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY f.created_at DESC LIMIT " + itoa(feedbackListLimit)
	rows, err := s.db.QueryContext(r.Context(), query, args...)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	defer rows.Close()
	items := []feedbackReport{}
	for rows.Next() {
		item, err := scanFeedback(rows)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !canHandle {
			item = feedbackForReporterView(item)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": items, "can_handle": canHandle})
}

func (s *Service) handleFeedbackGet(w http.ResponseWriter, r *http.Request, identity requestauth.Identity, id string) {
	item, err := s.loadFeedback(r.Context(), id)
	if errors.Is(err, errFeedbackNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "反馈不存在"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	canHandle, err := s.canHandleFeedback(r.Context(), identity)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !canHandle && item.Reporter != normalizeUsername(identity.Username) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "反馈不存在"})
		return
	}
	if !canHandle {
		item = feedbackForReporterView(item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item": item, "can_handle": canHandle})
}

func (s *Service) handleFeedbackUpdate(w http.ResponseWriter, r *http.Request, identity requestauth.Identity, id string) {
	canHandle, err := s.canHandleFeedback(r.Context(), identity)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !canHandle {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "只有反馈负责人可以处理反馈"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	before, err := s.loadFeedback(r.Context(), id)
	if errors.Is(err, errFeedbackNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "反馈不存在"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	status, reply := before.Status, before.Reply
	if _, exists := body["status"]; exists {
		status = strings.ToLower(stringFromAny(body["status"]))
		if !feedbackStatuses[status] {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "status must be open, in_progress, resolved or closed"})
			return
		}
	}
	if _, exists := body["reply"]; exists {
		reply = strings.TrimSpace(stringFromAny(body["reply"]))
		if len([]rune(reply)) > feedbackMaxReply {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "回复太长，请控制在 2000 字以内"})
			return
		}
	}
	if status == before.Status && reply == before.Reply {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item": before})
		return
	}
	handler := normalizeUsername(identity.Username)

	translated, translatedLocale := before.ReplyTranslated, before.ReplyLocale
	if reply != before.Reply {
		translated, translatedLocale = s.translateFeedbackReply(r.Context(), reply, feedbackReporterLocale(before))
	}
	if _, err := s.db.ExecContext(r.Context(), `
		UPDATE feedback_reports SET status=$2, reply=$3, handled_by=$4, reply_translated=$5, reply_locale=$6, updated_at=now() WHERE id=$1`,
		id, status, reply, handler, translated, translatedLocale); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	item, err := s.loadFeedback(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.notifyFeedbackUpdated(r.Context(), item, handler)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item": item})
}

func (s *Service) handleFeedbackSettings(w http.ResponseWriter, r *http.Request, identity requestauth.Identity) {
	isAdmin, err := s.isFeedbackAdmin(r.Context(), identity)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	switch r.Method {
	case http.MethodGet:
		canHandle, err := s.canHandleFeedback(r.Context(), identity)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !canHandle {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden"})
			return
		}
		configured, err := s.feedbackConfiguredOwners(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		effective, err := s.feedbackOwners(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		source := "database"
		if len(configured) == 0 {
			source = "default_admins"
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "owners": configured, "effective_owners": effective, "source": source, "can_edit": isAdmin})
	case http.MethodPut:
		if !isAdmin {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "只有超级管理员可以设置反馈负责人"})
			return
		}
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		requested := []string{}
		if list, ok := body["owners"].([]any); ok {
			for _, value := range list {
				requested = append(requested, stringFromAny(value))
			}
		}
		owners := uniqueUsernames(requested)
		if len(owners) > 20 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "负责人最多 20 人"})
			return
		}
		if missing, err := s.feedbackInactiveUsers(r.Context(), owners); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		} else if len(missing) > 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "找不到在职员工：" + strings.Join(missing, "、")})
			return
		}
		raw, _ := json.Marshal(map[string]any{"owners": owners, "updated_by": normalizeUsername(identity.Username), "updated_at": time.Now().UTC().Format(time.RFC3339)})
		if _, err := s.db.ExecContext(r.Context(), `
			INSERT INTO settings (key, value) VALUES ($1, $2::jsonb)
			ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`, feedbackSettingsKey, string(raw)); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		effective, err := s.feedbackOwners(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		source := "database"
		if len(owners) == 0 {
			source = "default_admins"
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "owners": owners, "effective_owners": effective, "source": source, "can_edit": true})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) feedbackConfiguredOwners(ctx context.Context) ([]string, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=$1`, feedbackSettingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	var stored struct {
		Owners []string `json:"owners"`
	}
	if json.Unmarshal(raw, &stored) != nil {
		return []string{}, nil
	}
	return uniqueUsernames(stored.Owners), nil
}

func (s *Service) feedbackOwners(ctx context.Context) ([]string, error) {
	configured, err := s.feedbackConfiguredOwners(ctx)
	if err != nil {
		return nil, err
	}
	if len(configured) > 0 {
		inactive, err := s.feedbackInactiveUsers(ctx, configured)
		if err != nil {
			return nil, err
		}
		skip := map[string]bool{}
		for _, name := range inactive {
			skip[name] = true
		}
		active := []string{}
		for _, name := range configured {
			if !skip[name] {
				active = append(active, name)
			}
		}
		if len(active) > 0 {
			return active, nil
		}
	}
	return s.systemAdmins(ctx)
}

func (s *Service) feedbackInactiveUsers(ctx context.Context, usernames []string) ([]string, error) {
	if len(usernames) == 0 {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT lower(username) FROM users WHERE lower(username) = ANY($1::text[]) AND status='active'`, usernames)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	active := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		active[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	missing := []string{}
	for _, name := range usernames {
		if !active[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return missing, nil
}

func (s *Service) isFeedbackAdmin(ctx context.Context, identity requestauth.Identity) (bool, error) {
	if workerHasAnyRole(identity.Roles, "super_admin", "system_admin") {
		return true, nil
	}
	admins, err := s.systemAdmins(ctx)
	if err != nil {
		return false, err
	}
	username := normalizeUsername(identity.Username)
	for _, admin := range admins {
		if admin == username {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) canHandleFeedback(ctx context.Context, identity requestauth.Identity) (bool, error) {
	if admin, err := s.isFeedbackAdmin(ctx, identity); err != nil || admin {
		return admin, err
	}
	owners, err := s.feedbackOwners(ctx)
	if err != nil {
		return false, err
	}
	username := normalizeUsername(identity.Username)
	for _, owner := range owners {
		if owner == username {
			return true, nil
		}
	}
	return false, nil
}

const feedbackSelectSQL = `
	SELECT f.id, f.reporter, COALESCE(NULLIF(u.display_name,''), f.reporter), f.category, f.description,
	       f.attachments, f.context, f.status, array_to_json(f.assignees), f.reply, f.reply_translated, f.reply_locale, f.handled_by, f.created_at, f.updated_at
	FROM feedback_reports f
	LEFT JOIN users u ON lower(u.username) = f.reporter`

type feedbackScanner interface {
	Scan(dest ...any) error
}

func scanFeedback(row feedbackScanner) (feedbackReport, error) {
	var item feedbackReport
	var attachments, contextRaw []byte
	var assigneesRaw []byte
	var created, updated time.Time
	if err := row.Scan(&item.ID, &item.Reporter, &item.ReporterName, &item.Category, &item.Description,
		&attachments, &contextRaw, &item.Status, &assigneesRaw, &item.Reply, &item.ReplyTranslated, &item.ReplyLocale, &item.HandledBy, &created, &updated); err != nil {
		return item, err
	}
	item.Attachments = []map[string]any{}
	_ = json.Unmarshal(attachments, &item.Attachments)
	item.Context = map[string]any{}
	_ = json.Unmarshal(contextRaw, &item.Context)
	item.Assignees = []string{}
	_ = json.Unmarshal(assigneesRaw, &item.Assignees)
	item.CreatedAt = created.UTC().Format(time.RFC3339)
	item.UpdatedAt = updated.UTC().Format(time.RFC3339)
	return item, nil
}

func (s *Service) loadFeedback(ctx context.Context, id string) (feedbackReport, error) {
	item, err := scanFeedback(s.db.QueryRowContext(ctx, feedbackSelectSQL+` WHERE f.id=$1`, strings.TrimSpace(id)))
	if errors.Is(err, sql.ErrNoRows) {
		return item, errFeedbackNotFound
	}
	return item, err
}

func normalizeFeedbackAttachments(value any) []map[string]any {
	out := normalizeAttachments(value)
	if len(out) > feedbackMaxAttachments {
		out = out[:feedbackMaxAttachments]
	}
	return out
}

func normalizeFeedbackContext(value any) map[string]any {
	raw, _ := value.(map[string]any)
	out := map[string]any{}
	for _, key := range feedbackContextKeys {
		if text := stringFromAny(raw[key]); text != "" {
			out[key] = truncateWorkerText(text, feedbackContextValueMaxLen)
		}
	}
	return out
}

func newFeedbackID() string {
	buf := make([]byte, 6)
	_, _ = rand.Read(buf)
	return "fb-" + strings.ToLower(time.Now().UTC().Format("20060102150405")) + hex.EncodeToString(buf)
}

func feedbackCategoryLabel(category string) string {
	switch category {
	case "suggestion":
		return "建议"
	case "other":
		return "其他"
	}
	return "问题"
}

func feedbackStatusLabel(status string) string {
	switch status {
	case "in_progress":
		return "处理中"
	case "resolved":
		return "已解决"
	case "closed":
		return "已关闭"
	}
	return "待处理"
}

func feedbackURL(id string) string { return "/feedback/" + id }

func (s *Service) notifyFeedbackSubmitted(ctx context.Context, item feedbackReport, owners []string) {
	if len(owners) == 0 {
		return
	}
	preview := truncateWorkerText(strings.Join(strings.Fields(item.Description), " "), 120)
	name := firstString(item.ReporterName, item.Reporter)
	label := feedbackCategoryLabel(item.Category)
	s.recordFeed(ctx, FeedNotification{
		Recipients: owners,
		Kind:       feedFeedbackSubmitted,
		Title:      feedTitleKey(feedFeedbackSubmitted),
		Body:       "notif.kind." + feedFeedbackSubmitted + ".body",
		RefType:    "feedback",
		RefID:      item.ID,
		Actor:      item.Reporter,
		Payload: map[string]any{
			"feedback_id": item.ID, "reporter": item.Reporter, "reporter_name": name,
			"category": item.Category, "category_label": label, "preview": preview,
			"attachments": len(item.Attachments), "url": feedbackURL(item.ID),
		},
		DedupeKey: "feedback_submitted:" + item.ID,
		Push: &PushPayload{
			Title: "新的问题反馈：" + name, Body: "【" + label + "】" + preview, Kind: "feedback",
			URL: feedbackURL(item.ID), Tag: "feedback-" + item.ID, Sound: "default",
			Data: map[string]any{"kind": "feedback", "feedback_id": item.ID, "url": feedbackURL(item.ID)},
		},
	})
}

func (s *Service) notifyFeedbackUpdated(ctx context.Context, item feedbackReport, handler string) {
	if item.Reporter == "" || item.Reporter == handler {
		return
	}
	statusLabel := feedbackStatusLabel(item.Status)
	reply := feedbackReplyForReporter(item)
	body := "状态：" + statusLabel
	if reply != "" {
		body += " · " + truncateWorkerText(reply, 120)
	}
	s.recordFeed(ctx, FeedNotification{
		Recipients: []string{item.Reporter},
		Kind:       feedFeedbackUpdated,
		Title:      feedTitleKey(feedFeedbackUpdated),
		Body:       "notif.kind." + feedFeedbackUpdated + ".body",
		RefType:    "feedback",
		RefID:      item.ID,
		Actor:      handler,
		Payload: map[string]any{
			"feedback_id": item.ID, "status": item.Status, "status_label": statusLabel,
			"reply": truncateWorkerText(reply, 300), "preview": truncateWorkerText(strings.Join(strings.Fields(item.Description), " "), 60),
			"url": feedbackURL(item.ID),
		},
		DedupeKey: "feedback_updated:" + item.ID + ":" + item.Status + ":" + item.UpdatedAt,
		Push: &PushPayload{
			Title: "你的反馈有进展：" + statusLabel, Body: body, Kind: "feedback",
			URL: feedbackURL(item.ID), Tag: "feedback-" + item.ID, Sound: "default",
			Data: map[string]any{"kind": "feedback", "feedback_id": item.ID, "url": feedbackURL(item.ID)},
		},
	})
}

var errNoSystemAdmins = errors.New("no active super_admin / system_admin")

func (s *Service) systemAdmins(ctx context.Context) ([]string, error) {
	if s.adminLookup != nil {
		return s.adminLookup(ctx)
	}
	if s.db == nil {
		return nil, errNoSystemAdmins
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT lower(u.username)
		FROM users u
		JOIN user_roles ur ON ur.user_id=u.id
		JOIN roles r ON r.id=ur.role_id
		WHERE u.status='active' AND r.key IN ('super_admin','system_admin')
		ORDER BY lower(u.username)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var username string
		if err := rows.Scan(&username); err != nil {
			return nil, err
		}
		if username = normalizeUsername(username); username != "" {
			out = append(out, username)
		}
	}
	return out, rows.Err()
}
