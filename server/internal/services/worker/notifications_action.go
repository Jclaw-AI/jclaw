package worker

import (
	"errors"
	"net/http"
	"strings"
	"time"
)

var errNotifActionUnsupported = errors.New("这条通知没有可执行的动作")

func (s *Service) handleNotificationAction(w http.ResponseWriter, r *http.Request, id string) {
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
		writeJSON(w, http.StatusOK, map[string]any{"error": "通知中心未启用"})
		return
	}
	body := readOptionalJSONMap(r)
	action := strings.TrimSpace(stringFromAny(body["action"]))
	note := strings.TrimSpace(stringFromAny(body["note"]))

	virtual := strings.HasPrefix(id, todoIDPrefix)
	var item NotificationFeedItem
	var found bool
	var err error
	if virtual {
		item, found = s.resolveTodoItem(r, identity.Username, id)
	} else {
		item, found, err = s.feed.Get(r.Context(), identity.Username, id)
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {

		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}

	decorated := s.decorateFeedItems(r, identity.Username, []NotificationFeedItem{item})[0]
	var chosen *NotifAction
	for i := range decorated.Actions {
		if decorated.Actions[i].ID == action {
			chosen = &decorated.Actions[i]
			break
		}
	}
	if chosen == nil {

		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "这条通知已经处理过或不再需要你处理", "stale": true, "item": decorated,
		})
		return
	}
	if chosen.RequiresNote && note == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "请填写理由"})
		return
	}

	if err := s.dispatchNotificationAction(r, identity.Username, decorated, action, note, body); err != nil {
		if errors.Is(err, errNotifActionUnsupported) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}

	if !virtual {
		_, _ = s.feed.MarkRead(r.Context(), identity.Username, []string{id})
	}
	unread, _ := s.feed.UnreadCount(r.Context(), identity.Username)

	out := decorated
	if virtual {

		out = s.decorateFeedItems(r, identity.Username, []NotificationFeedItem{item})[0]
		out.ReadAt = time.Now().UTC().Format(time.RFC3339)
	} else if fresh, ok2, err2 := s.feed.Get(r.Context(), identity.Username, id); err2 == nil && ok2 {
		out = s.decorateFeedItems(r, identity.Username, []NotificationFeedItem{fresh})[0]
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item": out, "unread_count": unread})
}

func (s *Service) dispatchNotificationAction(r *http.Request, actor string, item NotificationFeedItem, action, note string, body map[string]any) error {
	ctx := r.Context()
	switch item.Category {
	case notifCatPlan:
		taskID := firstNonEmpty(stringFromAny(item.Payload["task_id"]), item.RefID)
		if taskID == "" || s.tasks == nil {
			return errNotifActionUnsupported
		}
		rec, found, err := s.tasks.Get(ctx, taskID)
		if err != nil {
			return err
		}
		if !found {
			return errors.New("计划项已不存在")
		}
		if !s.canManagePlanOf(r, actor, planItemOwner(rec)) {
			return errors.New("只有上级才能审计划")
		}
		if action == "return" {
			return s.planReturnCore(ctx, rec, actor, note)
		}
		_, err = s.planApproveCore(ctx, rec, actor)
		return err
	}
	return errNotifActionUnsupported
}
