package worker

import (
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	todoIDPrefix  = "todo:"
	todoScanLimit = 100
	todoScanPages = 3
)

func (s *Service) buildTodoItems(r *http.Request, viewer string) []NotificationFeedItem {
	ctx := r.Context()
	viewer = normalizeUsername(viewer)
	out := []NotificationFeedItem{}

	visible, restricted, err := s.teamVisibleUsernames(viewer)
	if err != nil {
		return out
	}
	canSee := func(user string) bool {
		if !restricted {
			return true
		}
		_, ok := visible[user]
		return ok
	}

	if s.tasks != nil && (!restricted || len(visible) > 0) {
		if items, err := s.planItemsNarrowed(ctx, "todo-pending-plans", "", "", false, planPendingOnly); err == nil {
			for _, rec := range items {
				if stringFromAny(rec.Metadata["plan_status"]) != "plan_pending" {
					continue
				}
				owner := planItemOwner(rec)
				if owner == "" || owner == viewer || !canSee(owner) {
					continue
				}
				at := rec.UpdatedAt
				if at.IsZero() {
					at = rec.CreatedAt
				}
				out = append(out, NotificationFeedItem{
					ID: todoIDPrefix + "plan:" + rec.ID, Kind: feedPlanSubmitted, Title: feedTitleKey(feedPlanSubmitted),
					RefType: "task", RefID: rec.ID, Actor: owner,
					Payload:   map[string]any{"task_id": rec.ID, "task_title": rec.Title, "actor": owner},
					CreatedAt: at.UTC().Format(time.RFC3339),
				})
			}
		}
	}

	return out
}

func normalizeTodoTime(value string) string {
	value = strings.TrimSpace(value)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, value); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return time.Now().UTC().Format(time.RFC3339)
}

func todoDedupeKey(item NotificationFeedItem) string {
	switch feedCategory(item.Kind) {
	case notifCatPlan:
		if id := firstNonEmpty(stringFromAny(item.Payload["task_id"]), item.RefID); id != "" {
			return "plan:" + id
		}
	}
	return ""
}

var todoFeedKinds = []string{feedPlanSubmitted}

func (s *Service) todoItemsFor(r *http.Request, viewer string, kinds []string) []NotificationFeedItem {
	virtual := s.buildTodoItems(r, viewer)
	if kinds != nil {
		allowed := map[string]bool{}
		for _, k := range kinds {
			allowed[k] = true
		}
		kept := virtual[:0]
		for _, it := range virtual {
			if allowed[it.Kind] {
				kept = append(kept, it)
			}
		}
		virtual = kept
	}

	out := []NotificationFeedItem{}
	for _, it := range s.decorateFeedItems(r, viewer, virtual) {
		if it.Actionable {
			out = append(out, it)
		}
	}
	return out
}

func (s *Service) listTodoPage(r *http.Request, viewer, cursor string, kinds []string) (NotificationFeedPage, error) {
	ctx := r.Context()
	page := NotificationFeedPage{Items: []NotificationFeedItem{}}
	unread, err := s.feed.UnreadCount(ctx, viewer)
	if err != nil {
		return page, err
	}
	page.UnreadCount = unread
	if cursor != "" {
		return page, nil
	}
	todo := s.todoItemsFor(r, viewer, kinds)
	if len(todo) == 0 {
		return page, nil
	}
	scanKinds := todoFeedKinds
	if kinds != nil {
		scanKinds = []string{}
		for _, k := range kinds {
			for _, tk := range todoFeedKinds {
				if k == tk {
					scanKinds = append(scanKinds, k)
				}
			}
		}
	}
	feedItems := []NotificationFeedItem{}
	next := ""
	for i := 0; i < todoScanPages && len(scanKinds) > 0; i++ {
		chunk, err := s.feed.ListFiltered(ctx, viewer, next, todoScanLimit, false, scanKinds)
		if err != nil {
			return page, err
		}
		feedItems = append(feedItems, chunk.Items...)
		if next = chunk.NextCursor; next == "" {
			break
		}
	}

	merged := overlayTodoWithFeed(todo, feedItems)
	real := []NotificationFeedItem{}
	for _, it := range merged {
		if !strings.HasPrefix(it.ID, todoIDPrefix) {
			real = append(real, it)
		}
	}
	decorated := map[string]NotificationFeedItem{}
	for _, it := range s.decorateFeedItems(r, viewer, real) {
		decorated[it.ID] = it
	}
	byKey := map[string]NotificationFeedItem{}
	for _, it := range todo {
		byKey[todoDedupeKey(it)] = it
	}
	for _, it := range merged {
		if d, ok := decorated[it.ID]; ok {
			if d.Actionable {
				it = d
			} else {
				it = byKey[todoDedupeKey(it)]
			}
		}
		page.Items = append(page.Items, it)
	}
	return page, nil
}

func overlayTodoWithFeed(todo, feed []NotificationFeedItem) []NotificationFeedItem {
	newest := map[string]NotificationFeedItem{}
	for _, it := range feed {
		key := todoDedupeKey(it)
		if key == "" {
			continue
		}
		if cur, ok := newest[key]; !ok || it.CreatedAt > cur.CreatedAt {
			newest[key] = it
		}
	}
	out := make([]NotificationFeedItem, 0, len(todo))
	for _, it := range todo {
		if real, ok := newest[todoDedupeKey(it)]; ok {
			it = real
		}
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out
}

func (s *Service) resolveTodoItem(r *http.Request, viewer, id string) (NotificationFeedItem, bool) {
	if !strings.HasPrefix(id, todoIDPrefix) {
		return NotificationFeedItem{}, false
	}
	for _, it := range s.buildTodoItems(r, viewer) {
		if it.ID == id {
			return it, true
		}
	}
	return NotificationFeedItem{}, false
}
