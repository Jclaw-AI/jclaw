package worker

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func (s *Service) handleTaskComments(w http.ResponseWriter, r *http.Request, taskID string) {
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	task, found, err := s.findLegacyTask(taskID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}
	if !s.canAccessTaskComment(r, identity.Username, task) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task comments require task visibility"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		comments, err := s.readTaskCommentsSnapshot(taskID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "task_id": taskID, "comments": comments, "total": len(comments)})
	case http.MethodPost:
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		commentBody := sanitizeTaskCommentBody(stringFrom(body, "body"))
		if commentBody == "" {
			writeJSON(w, http.StatusOK, map[string]any{"error": "comment body required"})
			return
		}
		source := strings.ToLower(strings.TrimSpace(stringFrom(body, "source")))
		sourcePostID := truncateRunes(strings.TrimSpace(stringFrom(body, "source_post_id")), 128)
		isTaskChase := source == "task-chase" && sourcePostID != ""
		if !isTaskChase {
			source = "dashboard"
			sourcePostID = ""
		}
		commentID := newTaskID()
		if isTaskChase {
			commentID = taskCommentSourceID(taskID, sourcePostID)
			comments, err := s.readTaskCommentsSnapshot(taskID)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			for _, existing := range comments {
				if stringFromAny(existing["id"]) == commentID || stringFromAny(existing["mm_post_id"]) == sourcePostID {
					writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deduped": true, "task_id": taskID, "comment": existing})
					return
				}
			}
		}
		now := time.Now().UTC().Format(time.RFC3339)
		author := normalizeUsername(identity.Username)
		syncStatus, syncErr := "skipped", ""
		if !isTaskChase {
			syncStatus, syncErr = s.mirrorTaskCommentToThread(r.Context(), task, author, commentBody)
		}
		comment := map[string]any{
			"id":                  commentID,
			"task_id":             taskID,
			"body":                commentBody,
			"author_username":     author,
			"author_display":      author,
			"source":              source,
			"source_channel_id":   stringFromAny(task["source_channel_id"]),
			"source_root_post_id": stringFromAny(task["source_post_id"]),
			"mm_sync_status":      syncStatus,
			"mm_sync_error":       syncErr,
			"created_at":          now,
			"updated_at":          now,
			"updates":             []any{},
		}
		if sourcePostID != "" {
			comment["mm_post_id"] = sourcePostID
		}

		if atts := normalizeAttachments(body["attachments"]); len(atts) > 0 {
			comment["attachments"] = atts
		}
		if err := s.appendTaskComment(comment); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}

		s.recordTaskComment(r.Context(), task, author, commentBody)
		resp := map[string]any{"ok": true, "deduped": false, "task_id": taskID, "comment": comment, "mm_sync_status": syncStatus}
		if syncErr != "" {
			resp["warning"] = syncErr
		}
		writeJSON(w, http.StatusOK, resp)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func taskCommentSourceID(taskID string, sourcePostID string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(taskID) + "\x00" + strings.TrimSpace(sourcePostID)))
	return "task-comment-" + fmt.Sprintf("%x", sum[:16])
}

func (s *Service) mirrorTaskCommentToThread(ctx context.Context, task map[string]any, author, body string) (string, string) {
	status, err := s.mirrorTaskCommentToThreadDedup(ctx, task, author, body, "")
	if err != nil {
		return "error", truncateRunes(err.Error(), 200)
	}
	if status == "skipped" {
		return status, "task has no source thread"
	}
	return status, ""
}

func (s *Service) mirrorTaskCommentToThreadDedup(ctx context.Context, task map[string]any, author, body, dedupeKey string) (string, error) {
	channelID := strings.TrimSpace(stringFromAny(task["source_channel_id"]))
	rootID := strings.TrimSpace(stringFromAny(task["source_post_id"]))
	if channelID == "" || rootID == "" {
		return "skipped", nil
	}
	dedupeKey = strings.TrimSpace(dedupeKey)
	if dedupeKey != "" {
		client, err := s.workerMattermostClient(ctx)
		if err != nil {
			return "error", err
		}
		var thread struct {
			Posts map[string]struct {
				Props map[string]any `json:"props"`
			} `json:"posts"`
		}
		path := "/posts/" + url.PathEscape(rootID) + "/thread?perPage=200"
		if err := client.doJSON(ctx, http.MethodGet, path, nil, &thread); err != nil {
			return "error", err
		}
		for _, post := range thread.Posts {
			if strings.TrimSpace(stringFromAny(post.Props["jclaw_approval_effect_key"])) == dedupeKey {
				return "deduped", nil
			}
		}
	}
	prefix := "💬 任务留言："
	if a := strings.TrimSpace(author); a != "" {
		prefix = "💬 @" + a + " 留言："
	}
	msg := prefix + "\n" + strings.TrimSpace(body)
	props := map[string]any{}
	if dedupeKey != "" {
		props["jclaw_approval_effect_key"] = dedupeKey
		props["jclaw_source"] = "approval-effect"
	}
	if _, err := s.postMattermostChannel(ctx, channelID, msg, rootID, props); err != nil {
		return "error", err
	}
	return "synced", nil
}

func (s *Service) findLegacyTask(taskID string) (map[string]any, bool, error) {
	tasks, err := s.legacyTaskSnapshot()
	if err != nil {
		return nil, false, err
	}
	for _, task := range tasks {
		if stringFromAny(task["id"]) == taskID {
			return task, true, nil
		}
	}
	return nil, false, nil
}

func (s *Service) readTaskCommentsSnapshot(taskID string) ([]map[string]any, error) {
	if s.taskComments != nil {
		return s.taskComments.List(context.Background(), taskID)
	}
	rows, err := readWorkerJSONL(s.taskCommentsFile())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []map[string]any{}, nil
		}
		return nil, err
	}
	byID := map[string]map[string]any{}
	for _, row := range rows {
		updateFor := stringFromAny(row["_update_for"])
		if updateFor != "" {
			base := byID[updateFor]
			if base == nil {
				continue
			}
			base["updates"] = append(anySlice(base["updates"]), taskCommentPatch(row))
			if at := stringFromAny(row["at"]); at != "" {
				base["updated_at"] = at
			}
			for key, value := range row {
				switch key {
				case "_update_for", "at", "note", "id", "task_id", "created_at", "updates":
					continue
				default:
					base[key] = value
				}
			}
			continue
		}
		id := stringFromAny(row["id"])
		if id == "" {
			continue
		}
		if _, ok := row["updates"]; !ok {
			row["updates"] = []any{}
		}
		byID[id] = cloneMap(row)
	}
	comments := []map[string]any{}
	for _, comment := range byID {
		if taskID != "" && stringFromAny(comment["task_id"]) != taskID {
			continue
		}
		if stringFromAny(comment["deleted_at"]) != "" {
			continue
		}
		comments = append(comments, comment)
	}
	sort.Slice(comments, func(i, j int) bool {
		return stringFromAny(comments[i]["created_at"]) < stringFromAny(comments[j]["created_at"])
	})
	return comments, nil
}

func (s *Service) appendTaskComment(comment map[string]any) error {
	if s.taskComments != nil {
		return s.taskComments.Append(context.Background(), comment)
	}
	file := s.taskCommentsFile()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	body, err := json.Marshal(comment)
	if err != nil {
		return err
	}
	fh, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer fh.Close()
	_, err = fh.Write(append(body, '\n'))
	return err
}

func (s *Service) taskCommentsFile() string {
	if file := strings.TrimSpace(s.config.TaskCommentsFile); file != "" {
		return file
	}
	return filepath.Join("data", "task-comments.jsonl")
}

func (s *Service) canAccessTaskComment(r *http.Request, username string, task map[string]any) bool {
	if normalizeUsername(username) == "" || task == nil {
		return false
	}
	return canAccessTaskCommentAs(s.workerAdminLike(r), username, task)
}

func canAccessTaskCommentAs(adminLike bool, username string, task map[string]any) bool {
	username = normalizeUsername(username)
	if username == "" || task == nil {
		return false
	}
	if adminLike {
		return true
	}
	for _, value := range []string{
		stringFromAny(task["created_by"]),
		stringFromAny(task["creator_username"]),
		stringFromAny(task["accepted_by"]),
	} {
		if normalizeUsername(value) == username {
			return true
		}
	}
	return taskHasUser(task, username)
}

func sanitizeTaskCommentBody(raw string) string {
	body := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n"))
	runes := []rune(body)
	if len(runes) > 2000 {
		body = string(runes[:2000])
	}
	return body
}

func taskCommentPatch(row map[string]any) map[string]any {
	patch := map[string]any{}
	for _, key := range []string{"at", "note", "body", "updated_at", "deleted_at", "deleted_by", "mm_post_id", "mm_sync_status", "mm_sync_error"} {
		if value, ok := row[key]; ok {
			patch[key] = value
		}
	}
	return patch
}

func anySlice(value any) []any {
	if typed, ok := value.([]any); ok {
		return typed
	}
	return []any{}
}
