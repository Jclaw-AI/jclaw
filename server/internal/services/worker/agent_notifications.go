package worker

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"
)

type markMyNotificationsReadInput struct {
	IDs []string `json:"ids" jsonschema:"先从本人通知查询结果取得的固定通知 ID，最多 100 条；全部已读须先读完分页再分批传入，不包括确认后新到通知" jclaw:"minItems=1,maxItems=100,uniqueItems=true"`
}

func (s *Service) handleAgentNotificationsRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	r, ok := s.webSessionRequest(w, r)
	if !ok {
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || strings.TrimSpace(identity.Username) == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "no session"})
		return
	}
	var input markMyNotificationsReadInput
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		writeJSON(w, 400, map[string]any{"error": "invalid notification selection"})
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF || len(input.IDs) == 0 || len(input.IDs) > 100 {
		writeJSON(w, 400, map[string]any{"error": "select 1 to 100 notification IDs"})
		return
	}
	ids := make([]string, 0, len(input.IDs))
	seen := map[string]bool{}
	for _, raw := range input.IDs {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil || len(raw) != 36 {
			writeJSON(w, 400, map[string]any{"error": "invalid notification ID"})
			return
		}
		value := id.String()
		if !seen[value] {
			ids = append(ids, value)
			seen[value] = true
		}
	}
	if s.feed == nil {
		writeJSON(w, 503, map[string]any{"error": "notification storage unavailable"})
		return
	}
	updated, err := s.feed.MarkRead(r.Context(), identity.Username, ids)
	if err != nil {
		writeJSON(w, 503, map[string]any{"error": "notification update unavailable"})
		return
	}
	unread, err := s.feed.UnreadCount(r.Context(), identity.Username)
	if err != nil {
		writeJSON(w, 503, map[string]any{"error": "notification count unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": updated, "unread_count": unread})
}
