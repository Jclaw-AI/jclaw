package worker

import (
	"net/http"
)

type notifSummary struct {
	OK     bool `json:"ok"`
	Unread int  `json:"unread"`
	Todo   struct {
		Total int `json:"total"`
		Plans int `json:"plans"`
	} `json:"todo"`
}

func (s *Service) handleNotificationsSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	ctx := r.Context()
	me := normalizeUsername(identity.Username)
	out := notifSummary{OK: true}
	if s.feed != nil {
		if unread, err := s.feed.UnreadCount(ctx, me); err == nil {
			out.Unread = unread
		}
	}

	summarizeTodoInto(&out, s.todoItemsFor(r, me, nil))
	s.writeListJSON(w, r, out)
}

func summarizeTodoInto(out *notifSummary, items []NotificationFeedItem) {
	out.Todo.Plans = 0
	for _, it := range items {
		if feedCategory(it.Kind) == notifCatPlan {
			out.Todo.Plans++
		}
	}
	out.Todo.Total = out.Todo.Plans
}
