package worker

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

const agentTaskPageByteBudget = 12_000

func (s *Service) handleAgentTaskList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	r, ok := s.webSessionRequest(w, r)
	if !ok {
		return
	}
	identity, _ := s.sessionIdentity(r)
	visibility, err := s.taskStatsVisibilityFor(r.Context(), identity)
	if err != nil {
		status := http.StatusForbidden
		if errors.Is(err, errTaskStatsScopeUnavailable) {
			status = http.StatusServiceUnavailable
		}
		writeJSON(w, status, map[string]any{"error": "task visibility unavailable"})
		return
	}
	if cursor := strings.TrimSpace(r.URL.Query().Get("cursor")); cursor != "" {
		if _, valid := decodeTaskPageCursor(cursor); !valid {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid task cursor"})
			return
		}
	}
	filter := taskPageFilterFromRequest(r)
	if err := visibility.authorizeFilter(filter); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": err.Error()})
		return
	}
	filter = applyTaskPageScope(filter, r.URL.Query().Get("scope"), identity.Username)
	filter.VisibleUsernames = visibility.usernames
	filter.Audience = visibility.audience
	filter.IncludeParents = true
	if self, restricted := s.taskOnlyUser(r); restricted {
		filter = forceTaskPageFilterToSelf(filter, self)
	}
	pages, pagesOK := s.tasks.(taskPageStore)
	stats, statsOK := s.tasks.(taskStatsStore)
	if !pagesOK || !statsOK {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "task pagination unavailable"})
		return
	}
	page, err := pages.ListPage(r.Context(), filter)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "task listing unavailable"})
		return
	}

	wholeFilter := filter
	wholeFilter.Cursor = taskPageCursor{}
	counts, err := stats.AggregateStats(r.Context(), taskStatsFilter{Page: wholeFilter, VisibleUsernames: visibility.usernames, Username: identity.Username, Now: time.Now()})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "task statistics unavailable"})
		return
	}
	response := visibleTasksResponse{SchemaVersion: "jclaw.visible_tasks.page.v1", OK: true, Total: counts.Total, Open: counts.Open, Done: counts.Done, Tasks: []map[string]any{}}

	used := 1000
	for _, record := range page.Records {
		task := agentTaskListProjection(record)
		body, err := json.Marshal(task)
		if err != nil || len(body)+1000 > agentTaskPageByteBudget {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "task row exceeds listing budget; use task detail", "task_id": record.ID})
			return
		}
		if used+len(body)+1 > agentTaskPageByteBudget {
			break
		}
		used += len(body) + 1
		response.Tasks = append(response.Tasks, task)
	}
	response.Count = len(response.Tasks)
	response.HasMore = page.HasMore || response.Count < len(page.Records)
	if response.HasMore && response.Count > 0 {
		last := page.Records[response.Count-1]
		response.NextCursor = encodeTaskPageCursor(taskPageCursor{UpdatedAt: last.UpdatedAt, ID: last.ID})
	}
	response.Complete = filter.Cursor.ID == "" && !response.HasMore && response.Count == response.Total
	writeJSON(w, http.StatusOK, response)
}

func agentTaskListProjection(record TaskRecord) map[string]any {
	task := taskRecordAsLegacy(record)
	out := map[string]any{}
	truncated := []string{}

	for _, key := range []string{"id", "message", "details", "status", "priority", "due_at", "created_by", "assignees", "completed_at", "progress_state", "progress_note", "started_by", "started_at", "estimated_hours"} {
		value, exists := task[key]
		if !exists {
			continue
		}
		if text, ok := value.(string); ok && key != "id" {
			runes := []rune(text)
			if len(runes) > 400 {
				value = string(runes[:400])
				truncated = append(truncated, key)
			}
		}
		out[key] = value
	}
	if len(truncated) > 0 {
		out["truncated_fields"] = truncated
	}
	return out
}
