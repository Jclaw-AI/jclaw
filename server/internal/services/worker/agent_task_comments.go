package worker

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

type taskAgentCommentsInput struct {
	Cursor int `json:"cursor,omitempty" jsonschema:"上页 next_cursor，首次省略" jclaw:"minimum=0"`
	Limit  int `json:"limit,omitempty" jsonschema:"每页最多条数，默认 20；长评论会减少每页条数" jclaw:"minimum=1,maximum=100"`
}

func (s *Service) handleAgentTaskComments(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "method not allowed"})
		return
	}
	r, ok := s.webSessionRequest(w, r)
	if !ok {
		return
	}
	identity, _ := s.sessionIdentity(r)
	visibility, err := s.taskStatsVisibilityFor(r.Context(), identity)
	if err != nil {
		writeJSON(w, 403, map[string]any{"error": "task visibility unavailable"})
		return
	}
	task, found, err := s.tasks.Get(r.Context(), id)
	if err != nil {
		writeJSON(w, 503, map[string]any{"error": "task storage unavailable"})
		return
	}
	legacy := taskRecordAsLegacy(task)
	visible := found && visibility.visibleTask(legacy) && !hardDeletedTask(legacy) && stringFromAny(legacy["deleted_at"]) == ""
	if self, restricted := s.taskOnlyUser(r); restricted {
		visible = visible && taskBelongsToUser(legacy, self)
	}
	if !visible {
		writeJSON(w, 404, map[string]any{"error": "task not found"})
		return
	}
	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("cursor")); raw != "" {
		offset, err = strconv.Atoi(raw)
		if err != nil || offset < 0 {
			writeJSON(w, 400, map[string]any{"error": "invalid comment cursor"})
			return
		}
	}
	limit := intFromQuery(r, "limit", 20)
	if limit < 1 || limit > 100 {
		writeJSON(w, 400, map[string]any{"error": "invalid comment limit"})
		return
	}
	comments, err := s.readTaskCommentsSnapshot(task.ID)
	if err != nil {
		writeJSON(w, 503, map[string]any{"error": "comments unavailable"})
		return
	}
	if offset > len(comments) {
		writeJSON(w, 409, map[string]any{"error": "comments changed; restart pagination"})
		return
	}
	rows := []map[string]any{}
	used := 1000
	end := offset
	for end < len(comments) && len(rows) < limit {
		row := map[string]any{}
		for _, key := range []string{"id", "task_id", "body", "author_username", "author_display", "created_at", "updated_at", "mm_sync_status", "attachments"} {
			if v, ok := comments[end][key]; ok {
				row[key] = v
			}
		}
		raw, _ := json.Marshal(row)
		if len(rows) > 0 && used+len(raw) > 12000 {
			break
		}

		if len(raw) > 10000 {
			delete(row, "attachments")
			row["attachments_omitted"] = true
			raw, _ = json.Marshal(row)
		}
		rows = append(rows, row)
		used += len(raw)
		end++
	}
	response := map[string]any{"ok": true, "task_id": task.ID, "comments": rows, "total": len(comments), "has_more": end < len(comments), "complete": end == len(comments)}
	if end < len(comments) {
		response["next_cursor"] = end
	}
	writeJSON(w, 200, response)
}
