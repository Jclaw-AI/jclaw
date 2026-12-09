package worker

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	taskSyncSettle    = 30 * time.Second
	taskSyncCursorTag = "v1."
)

var taskSyncNow = func() time.Time { return time.Now().UTC() }

type taskSyncCursor struct {
	T  time.Time `json:"t"`
	ID string    `json:"id,omitempty"`
}

func encodeTaskSyncCursor(c taskSyncCursor) string {
	body, _ := json.Marshal(taskSyncCursor{T: c.T.UTC(), ID: c.ID})
	return taskSyncCursorTag + base64.RawURLEncoding.EncodeToString(body)
}

func decodeTaskSyncCursor(raw string) (taskSyncCursor, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, taskSyncCursorTag) {
		return taskSyncCursor{}, errors.New("invalid sync_cursor")
	}
	body, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(raw, taskSyncCursorTag))
	if err != nil {
		return taskSyncCursor{}, errors.New("invalid sync_cursor")
	}
	var c taskSyncCursor
	if err := json.Unmarshal(body, &c); err != nil || c.T.IsZero() {
		return taskSyncCursor{}, errors.New("invalid sync_cursor")
	}
	return c, nil
}

func parseTaskSyncParams(q url.Values) (cursor taskSyncCursor, active bool, err error) {
	since := strings.TrimSpace(q.Get("updated_since"))
	rawCursor := strings.TrimSpace(q.Get("sync_cursor"))

	if since == "" && rawCursor == "" {
		return taskSyncCursor{}, false, nil
	}
	if since != "" && rawCursor != "" {
		return taskSyncCursor{}, true, errors.New("use either updated_since or sync_cursor, not both")
	}
	if rawCursor != "" {
		c, err := decodeTaskSyncCursor(rawCursor)
		return c, true, err
	}
	t, err := time.Parse(time.RFC3339Nano, since)
	if err != nil {

		t, err = time.Parse(time.RFC3339Nano, strings.Replace(since, " ", "+", 1))
	}
	if err != nil {
		return taskSyncCursor{}, true, errors.New("updated_since must be RFC3339, e.g. 2026-10-26T09:00:00+09:00")
	}
	return taskSyncCursor{T: t.UTC()}, true, nil
}

func (c taskSyncCursor) after(updated time.Time, id string) bool {
	if updated.After(c.T) {
		return true
	}
	return updated.Equal(c.T) && id > c.ID
}

func (s *Service) handleTasksIncremental(w http.ResponseWriter, r *http.Request, cursor taskSyncCursor) {
	pool := strings.TrimSpace(r.URL.Query().Get("pool"))
	if pool != "" && !strings.EqualFold(pool, "available") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "pool must be available"})
		return
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	limit, _ := resolveLegacyTaskListLimit(intFromQuery(r, "limit", 500))
	now := taskSyncNow()
	windowEnd := now.Add(-taskSyncSettle)

	var changed []TaskRecord
	if cursor.T.Before(windowEnd) {

		result, err := queryTasks(r.Context(), s.tasks, TaskQuery{UpdatedFrom: cursor.T})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if result.Truncated {

			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "too many changes since updated_since; use a later updated_since or the full list"})
			return
		}
		for _, rec := range result.Records {
			if rec.UpdatedAt.Before(windowEnd) && cursor.after(rec.UpdatedAt, rec.ID) {
				changed = append(changed, rec)
			}
		}
	}
	sort.SliceStable(changed, func(i, j int) bool {
		if !changed[i].UpdatedAt.Equal(changed[j].UpdatedAt) {
			return changed[i].UpdatedAt.Before(changed[j].UpdatedAt)
		}
		return changed[i].ID < changed[j].ID
	})
	updatedByID := make(map[string]time.Time, len(changed))
	candidates := make([]map[string]any, 0, len(changed))
	for _, rec := range changed {
		updatedByID[rec.ID] = rec.UpdatedAt
		candidates = append(candidates, taskRecordAsLegacy(rec))
	}

	visible, _, ok := s.legacyTaskListVisible(w, r, candidates)
	if !ok {
		return
	}
	visibleSet := make(map[string]bool, len(visible))
	for _, task := range visible {
		visibleSet[stringFromAny(task["id"])] = true
	}

	hasMore := len(changed) > limit
	page := changed
	if hasMore {
		page = changed[:limit]
	}
	pageVisible := make([]map[string]any, 0, len(page))
	pageSet := make(map[string]bool, len(page))
	for _, rec := range page {
		pageSet[rec.ID] = true
	}
	for _, task := range visible {
		if pageSet[stringFromAny(task["id"])] {
			pageVisible = append(pageVisible, task)
		}
	}
	listed := s.legacyTaskListFilter(r, pageVisible, status, pool)
	listedSet := make(map[string]bool, len(listed))
	for _, task := range listed {
		listedSet[stringFromAny(task["id"])] = true
	}
	removed := []string{}
	for _, task := range pageVisible {
		if id := stringFromAny(task["id"]); !listedSet[id] {
			removed = append(removed, id)
		}
	}

	next := taskSyncCursor{T: windowEnd}
	if !cursor.T.Before(windowEnd) {
		next = cursor
	}
	if hasMore {
		last := page[len(page)-1]
		next = taskSyncCursor{T: last.UpdatedAt, ID: last.ID}
	}

	identity, _ := s.sessionIdentity(r)
	isAdmin := s.workerAdminLike(r)
	actionScope := s.newTaskAuthzScope(r, identity.Username)
	out := make([]map[string]any, len(listed))
	taskIDs := make([]string, len(listed))
	for i, task := range listed {
		id := stringFromAny(task["id"])
		taskIDs[i] = id

		item := actionScope.withViewerActions(applyTaskRatingVisibility(task, identity.Username, isAdmin))
		if updated, ok := updatedByID[id]; ok {
			item["sync_updated_at"] = updated.UTC().Format(time.RFC3339Nano)
		}
		out[i] = item
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"incremental":   true,
		"count":         len(out),
		"tasks":         out,
		"removed_ids":   removed,
		"has_more":      hasMore,
		"next_cursor":   encodeTaskSyncCursor(next),
		"server_time":   now.Format(time.RFC3339Nano),
		"window_end":    windowEnd.Format(time.RFC3339Nano),
		"notify_counts": s.taskNotifyCounts(taskIDs),
	})
}
