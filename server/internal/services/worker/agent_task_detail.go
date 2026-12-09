package worker

import (
	"net/http"
	"strings"
	"time"
)

func (s *Service) handleAgentTaskDetail(w http.ResponseWriter, r *http.Request) {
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
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "task visibility unavailable"})
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/agent/tasks/")
	if id == "" || strings.Contains(id, "/") {
		http.NotFound(w, r)
		return
	}
	task, found, err := s.tasks.Get(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "task lookup unavailable"})
		return
	}
	legacy := taskRecordAsLegacy(task)
	visible := found && visibility.visibleTask(legacy)
	if self, restricted := s.taskOnlyUser(r); restricted {
		visible = visible && taskBelongsToUser(legacy, self)
	}
	if !visible || hardDeletedTask(legacy) || strings.TrimSpace(stringFromAny(legacy["deleted_at"])) != "" {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "task not found"})
		return
	}
	out := map[string]any{"version": task.UpdatedAt.Format(time.RFC3339Nano)}
	for _, key := range []string{"id", "message", "details", "status", "priority", "due_at", "created_by", "assignees", "completed_at", "progress_state", "progress_note", "started_by", "started_at", "estimated_hours"} {
		if value, exists := legacy[key]; exists {
			out[key] = value
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "task": out})
}
