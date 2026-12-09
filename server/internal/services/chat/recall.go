package chat

import (
	"net/http"
	"net/url"
	"strings"
	"time"
)

const chatRecallWindow = 5 * time.Minute

func (s *Service) handleDeletePost(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, valid := readJSONMap(w, r)
	if !valid {
		return
	}
	postID := strings.TrimSpace(stringFrom(body, "post_id"))
	if postID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "post_id 必填"})
		return
	}
	if !s.mattermostEnabled() {
		writeJSON(w, http.StatusOK, map[string]any{"error": "撤回暂仅在 Mattermost 模式下可用"})
		return
	}
	client, identity, errPayload, ok := s.mattermostClientForRequest(r)
	if !ok {
		writeJSON(w, http.StatusOK, errPayload)
		return
	}
	var post mattermostPost
	if err := client.doJSON(r.Context(), http.MethodGet, "/posts/"+url.PathEscape(postID), nil, &post); err != nil {
		writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
		return
	}
	if strings.TrimSpace(post.ChannelID) == "" || strings.TrimSpace(identity.UID) == "" || client.verifyMembership(r.Context(), post.ChannelID, identity.UID) != nil || s.ensureMattermostChannelIDAccessible(r.Context(), client, post.ChannelID, identity.Username, identity.UID) != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": errChannelScopeUnavailable.Error()})
		return
	}
	isOwner := post.UserID != "" && strings.EqualFold(strings.TrimSpace(post.UserID), strings.TrimSpace(identity.UID))
	isAdmin := chatHasRole(identity.Roles, "system_admin")
	if !isOwner && !isAdmin {
		writeJSON(w, http.StatusOK, map[string]any{"error": "只能撤回自己发送的消息"})
		return
	}
	if isOwner {
		createdAt := time.UnixMilli(post.CreateAt)
		if post.CreateAt <= 0 || time.Since(createdAt) > chatRecallWindow {
			writeJSON(w, http.StatusOK, map[string]any{"error": "消息发送超过 5 分钟，不能撤回"})
			return
		}
	}
	if err := client.doJSON(r.Context(), http.MethodDelete, "/posts/"+url.PathEscape(postID), nil, nil); err != nil {
		writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "post_id": postID})
}
