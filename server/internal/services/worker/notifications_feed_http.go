package worker

import (
	"net/http"
	"strings"
)

func (s *Service) handleNotificationsRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/notifications" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}

	if s.feed == nil {
		s.writeListJSON(w, r, map[string]any{"ok": true, "items": []any{}, "unread_count": 0, "next_cursor": ""})
		return
	}
	var kinds []string
	if cat := strings.TrimSpace(r.URL.Query().Get("category")); cat != "" && cat != "all" {
		kinds = feedKindsForCategory(cat)
		if len(kinds) == 0 {

			s.writeListJSON(w, r, map[string]any{"ok": true, "items": []any{}, "unread_count": 0, "next_cursor": ""})
			return
		}
	}

	if strings.TrimSpace(r.URL.Query().Get("view")) == "todo" {
		page, err := s.listTodoPage(r, identity.Username, r.URL.Query().Get("cursor"), kinds)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		s.writeListJSON(w, r, map[string]any{
			"ok": true, "items": page.Items, "unread_count": page.UnreadCount, "next_cursor": page.NextCursor,
			"category_unread_count": s.categoryUnread(r, identity.Username, kinds, page.UnreadCount),
		})
		return
	}
	page, err := s.feed.ListFiltered(r.Context(), identity.Username, r.URL.Query().Get("cursor"), intFromQuery(r, "limit", 30), boolFromQuery(r, "unread"), kinds)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.writeListJSON(w, r, map[string]any{
		"ok":           true,
		"items":        s.decorateFeedItems(r, identity.Username, page.Items),
		"unread_count": page.UnreadCount,
		"next_cursor":  page.NextCursor,

		"category_unread_count": s.categoryUnread(r, identity.Username, kinds, page.UnreadCount),
	})
}

func (s *Service) categoryUnread(r *http.Request, viewer string, kinds []string, global int) int {
	if len(kinds) == 0 {
		return global
	}
	n, err := s.feed.UnreadCountKinds(r.Context(), viewer, kinds)
	if err != nil {
		return 0
	}
	return n
}

func (s *Service) writeListJSON(w http.ResponseWriter, r *http.Request, payload any) {
	if boolEnv("JCLAW_WORKER_LIST_ETAG", true) {
		writeJSONWithETag(w, r, http.StatusOK, payload)
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Service) handleNotificationsNested(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/notifications/"), "/")

	if rest == "summary" {
		s.handleNotificationsSummary(w, r)
		return
	}

	if id, tail, found := strings.Cut(rest, "/"); found && tail == "action" && id != "" {
		s.handleNotificationAction(w, r, id)
		return
	}
	action := rest
	if action != "read" && action != "read-all" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	if s.feed == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": 0, "unread_count": 0})
		return
	}
	var updated int
	var err error
	body := readOptionalJSONMap(r)
	if action == "read-all" {

		category := strings.TrimSpace(firstNonEmpty(r.URL.Query().Get("category"), stringFromAny(body["category"])))
		var kinds []string
		if category != "" && category != "all" {
			if kinds = feedKindsForCategory(category); len(kinds) == 0 {
				writeJSON(w, http.StatusOK, map[string]any{"error": "unknown category"})
				return
			}
		}
		updated, err = s.feed.MarkAllReadKinds(r.Context(), identity.Username, kinds)
	} else {
		updated, err = s.feed.MarkRead(r.Context(), identity.Username, stringSliceFromAny(body["ids"]))
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	unread, err := s.feed.UnreadCount(r.Context(), identity.Username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": updated, "unread_count": unread})
}
