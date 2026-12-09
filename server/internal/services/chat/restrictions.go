package chat

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strings"
)

type chatRestriction struct {
	NoCreateGroup bool `json:"no_create_group"`
	NoGroupPost   bool `json:"no_group_post"`

	TaskOnly bool `json:"task_only"`
}

func (r chatRestriction) empty() bool { return !r.NoCreateGroup && !r.NoGroupPost && !r.TaskOnly }

type chatRestrictionStore interface {
	Get(ctx context.Context, username string) (chatRestriction, error)
	List(ctx context.Context) (map[string]chatRestriction, error)

	Upsert(ctx context.Context, username string, r chatRestriction, updatedBy string) error

	KnownUser(ctx context.Context, username string) (bool, error)
}

type sqlChatRestrictionStore struct{ db *sql.DB }

func (s *sqlChatRestrictionStore) Get(ctx context.Context, username string) (chatRestriction, error) {
	var out chatRestriction
	err := s.db.QueryRowContext(ctx, `
		SELECT no_create_group, no_group_post, task_only FROM chat_user_restrictions WHERE username = $1`,
		username).Scan(&out.NoCreateGroup, &out.NoGroupPost, &out.TaskOnly)
	if errors.Is(err, sql.ErrNoRows) {
		return chatRestriction{}, nil
	}
	return out, err
}

func (s *sqlChatRestrictionStore) List(ctx context.Context) (map[string]chatRestriction, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT username, no_create_group, no_group_post, task_only FROM chat_user_restrictions ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]chatRestriction{}
	for rows.Next() {
		var name string
		var r chatRestriction
		if err := rows.Scan(&name, &r.NoCreateGroup, &r.NoGroupPost, &r.TaskOnly); err != nil {
			return nil, err
		}
		out[name] = r
	}
	return out, rows.Err()
}

func (s *sqlChatRestrictionStore) Upsert(ctx context.Context, username string, r chatRestriction, updatedBy string) error {
	if r.empty() {
		_, err := s.db.ExecContext(ctx, `DELETE FROM chat_user_restrictions WHERE username = $1`, username)
		return err
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO chat_user_restrictions (username, no_create_group, no_group_post, task_only, updated_by, updated_at)
		VALUES ($1, $2, $3, $4, $5, now())
		ON CONFLICT (username) DO UPDATE SET
		  no_create_group = EXCLUDED.no_create_group,
		  no_group_post = EXCLUDED.no_group_post,
		  task_only = EXCLUDED.task_only,
		  updated_by = EXCLUDED.updated_by,
		  updated_at = now()`,
		username, r.NoCreateGroup, r.NoGroupPost, r.TaskOnly, updatedBy)
	return err
}

func (s *sqlChatRestrictionStore) KnownUser(ctx context.Context, username string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM users WHERE lower(username) = $1`, username).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Service) restrictionFor(ctx context.Context, username string) chatRestriction {
	if s.restrictions == nil {
		return chatRestriction{}
	}
	r, err := s.restrictions.Get(ctx, normalizeUsername(username))
	if err != nil {
		log.Printf("chat restriction lookup failed user=%s: %v", username, err)
		return chatRestriction{}
	}
	return r
}

func (s *Service) restrictionForRead(ctx context.Context, username string) (chatRestriction, error) {
	if s.restrictions == nil {
		return chatRestriction{}, nil
	}
	return s.restrictions.Get(ctx, normalizeUsername(username))
}

func groupPostBlocked(r chatRestriction, channelType string) bool {
	return r.NoGroupPost && !strings.EqualFold(strings.TrimSpace(channelType), "D")
}

const taskOnlyChatError = "管理员已将你的账号设为仅任务模式，无法使用聊天功能"

var taskOnlyBlockedActions = map[string]bool{
	"dm": true, "dm-with": true, "group": true, "group/members": true, "group/disband": true,
	"send": true, "upload": true, "forward": true, "delete-post": true,
	"translate": true, "transcribe": true, "stream": true,
}

func (s *Service) chatActionBlockedForTaskOnly(r *http.Request, action string) bool {
	if !taskOnlyBlockedActions[action] {
		return false
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		return false
	}
	return s.restrictionFor(r.Context(), identity.Username).TaskOnly
}

func (s *Service) handleChatRestrictionsMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return
	}
	rst, err := s.restrictionForRead(r.Context(), identity.Username)
	if err != nil {
		log.Printf("chat restriction read failed user=%s: %v", identity.Username, err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "restrictions unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"username":        normalizeUsername(identity.Username),
		"no_create_group": rst.NoCreateGroup,
		"no_group_post":   rst.NoGroupPost,
		"task_only":       rst.TaskOnly,
	})
}

func (s *Service) requireChatAdmin(w http.ResponseWriter, r *http.Request) (string, bool) {
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return "", false
	}
	if !chatHasRole(identity.Roles, "system_admin") {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "system_admin required"})
		return "", false
	}
	return normalizeUsername(identity.Username), true
}

func (s *Service) handleChatRestrictionsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if _, ok := s.requireChatAdmin(w, r); !ok {
		return
	}
	if s.restrictions == nil {
		writeJSON(w, http.StatusOK, map[string]any{"restrictions": map[string]any{}, "note": "restriction store not configured"})
		return
	}
	list, err := s.restrictions.List(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"restrictions": list, "count": len(list)})
}

func (s *Service) handleChatRestrictionsUser(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireChatAdmin(w, r)
	if !ok {
		return
	}
	if s.restrictions == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "restriction store not configured"})
		return
	}
	target := normalizeUsername(strings.TrimPrefix(r.URL.Path, "/api/chat/admin/restrictions/"))
	if target == "" || strings.Contains(target, "/") {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "username required"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		current, err := s.restrictions.Get(r.Context(), target)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"username": target, "no_create_group": current.NoCreateGroup, "no_group_post": current.NoGroupPost, "task_only": current.TaskOnly})
	case http.MethodPut:
		body, valid := readJSONMap(w, r)
		if !valid {
			return
		}
		known, err := s.restrictions.KnownUser(r.Context(), target)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !known {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unknown user: " + target})
			return
		}
		current, err := s.restrictions.Get(r.Context(), target)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}

		if v, has := body["no_create_group"]; has {
			current.NoCreateGroup = v == true
		}
		if v, has := body["no_group_post"]; has {
			current.NoGroupPost = v == true
		}
		if v, has := body["task_only"]; has {
			current.TaskOnly = v == true
		}
		if err := s.restrictions.Upsert(r.Context(), target, current, actor); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": target, "no_create_group": current.NoCreateGroup, "no_group_post": current.NoGroupPost, "task_only": current.TaskOnly})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}
