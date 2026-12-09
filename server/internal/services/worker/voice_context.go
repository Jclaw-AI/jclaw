package worker

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (s *Service) handleVoiceContext(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if !s.authorizeVoiceCallResult(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return
	}
	username := normalizeUsername(r.URL.Query().Get("username"))
	if username == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "username required"})
		return
	}

	if s.tasks == nil {
		writeJSON(w, http.StatusOK, map[string]any{"username": username, "task_count": 0, "context": "暂时取不到任务数据。"})
		return
	}

	result, err := s.queryTasksReported(r.Context(), "voice-context", TaskQuery{
		Statuses: []string{"open", "in_progress", "accepted"},
		Owners:   []string{username},
	})
	records := result.Records
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	jst := time.FixedZone("JST", 9*60*60)
	now := time.Now()
	var b strings.Builder
	count := 0
	for _, task := range records {
		st := strings.TrimSpace(task.Status)
		if st != "open" && st != "in_progress" && st != "accepted" {
			continue
		}
		assignees := normalizeWorkerUsernames(anyStrings(task.Metadata["assignees"]))
		if len(assignees) == 0 && strings.TrimSpace(task.Assignee) != "" {
			assignees = []string{normalizeUsername(task.Assignee)}
		}
		hit := false
		for _, a := range assignees {
			if a == username {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		count++
		if count > 20 {
			continue
		}
		b.WriteString(strconv.Itoa(count))
		b.WriteString(". ")
		b.WriteString(truncateWorkerText(firstString(task.Title, "(未命名任务)"), 40))
		if dueAt, ok := parseWorkerTime(task.DueAt); ok {
			b.WriteString("(截止 ")
			b.WriteString(dueAt.In(jst).Format("01-02 15:04"))
			if now.After(dueAt) {
				b.WriteString(",已逾期")
			}
			b.WriteString(")")
		}
		b.WriteString("\n")
	}

	context := ""
	if count == 0 {
		context = "该同事当前没有未完成的任务。"
	} else {
		head := "该同事当前共有 " + strconv.Itoa(count) + " 个未完成任务(只读快照,截至来电时):\n"
		context = head + b.String()
		if count > 20 {
			context += "(仅列出前 20 条。)\n"
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"username": username, "task_count": count, "context": context})
}
