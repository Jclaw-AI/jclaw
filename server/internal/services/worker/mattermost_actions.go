package worker

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (s *Service) handleMattermostTaskDecomposerAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	context := taskActionContext(body)
	if !s.verifyTaskActionSignature(context) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid task action signature"})
		return
	}
	action := strings.TrimSpace(stringFromAny(context["action"]))
	if action != "accept" && action != "reject" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported task action"})
		return
	}
	task, found, err := s.findLegacyTask(stringFromAny(context["task_id"]))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "task not found"})
		return
	}
	actor := taskActionActor(body)
	if actor == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing mattermost actor"})
		return
	}
	expectedUser := normalizeUsername(firstNonEmpty(stringFromAny(context["expected_user"]), stringFromAny(task["expected_owner"]), anyFirstString(task["assignees"])))
	if expectedUser == "" || actor != expectedUser {
		writeJSON(w, http.StatusOK, map[string]any{"ephemeral_text": "只有 @" + firstNonEmpty(expectedUser, "负责人") + " 可以操作这张卡片。"})
		return
	}
	current := strings.TrimSpace(firstNonEmpty(stringFromAny(task["acceptance_status"]), "pending"))
	if current == "accepted" {
		writeJSON(w, http.StatusOK, map[string]any{"ephemeral_text": "该任务已经被接受，无需重复操作。"})
		return
	}
	if current == "rejected" {
		writeJSON(w, http.StatusOK, map[string]any{"ephemeral_text": "该任务已经被打回，无需重复操作。"})
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	patch := map[string]any{"note": "decomposer action " + action + " by @" + actor}
	if action == "accept" {
		patch["acceptance_status"] = "accepted"
		patch["accepted_at"] = now
		patch["accepted_by"] = actor
	} else {
		patch["acceptance_status"] = "rejected"
		patch["rejected_at"] = now
		patch["rejected_by"] = actor
	}
	updated, _, err := s.updateTaskCompat(r.Context(), stringFromAny(task["id"]), patch)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ephemeral_text": taskActionProcessedText(updated, action)})
}

func (s *Service) handleMattermostTaskStatusAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	context := taskActionContext(body)
	if !s.verifyTaskActionSignature(context) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid task action signature"})
		return
	}
	action := strings.TrimSpace(stringFromAny(context["action"]))
	if _, ok := map[string]struct{}{"complete": {}, "progress": {}, "postpone": {}, "block": {}, "abandon": {}, "snooze": {}}[action]; !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported status action"})
		return
	}
	task, found, err := s.findLegacyTask(stringFromAny(context["task_id"]))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "task not found"})
		return
	}
	actor := taskActionActor(body)
	if actor == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing mattermost actor"})
		return
	}
	expectedUser := normalizeUsername(firstNonEmpty(stringFromAny(context["expected_user"]), anyFirstString(task["assignees"])))
	if expectedUser != "" && actor != expectedUser {
		writeJSON(w, http.StatusOK, map[string]any{"ephemeral_text": "只有 @" + expectedUser + " 可以操作这张卡片（或让管理员代点）。"})
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	phase := strings.TrimSpace(stringFromAny(context["phase"]))
	patch := map[string]any{
		"last_update_at": now,
		"note":           "status-button " + action + " (phase=" + phase + ") by @" + actor,
	}
	switch action {
	case "complete":
		patch["status"] = "done"
		patch["completed_at"] = now
		patch["completed_by"] = actor
	case "progress":
		patch["progress_acknowledged_at"] = now
	case "postpone":
		patch["postpone_pending_reason"] = true
	case "block":
		patch["blocked_pending_reason"] = true
	case "abandon":
		patch["status"] = "cancelled"
		patch["cancelled_at"] = now
		patch["cancelled_by"] = actor
	case "snooze":
		mins := intFromAny(context["minutes"], 30)
		patch["due_at"] = time.Now().Add(time.Duration(mins) * time.Minute).UTC().Format(time.RFC3339)
	}
	if _, _, err := s.updateTaskCompat(r.Context(), stringFromAny(task["id"]), patch); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ephemeral_text": statusActionText(action)})
}

func (s *Service) handleMattermostTaskIntakeAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	context := taskActionContext(body)
	if !s.verifyTaskActionSignature(context) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid signature"})
		return
	}
	action := strings.TrimSpace(stringFromAny(context["action"]))
	if _, ok := map[string]struct{}{"attach": {}, "new": {}, "cancel": {}}[action]; !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported intake action"})
		return
	}
	pendingKey := strings.TrimSpace(stringFromAny(context["pending_key"]))
	if pendingKey == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing pending_key"})
		return
	}
	actor := taskActionActor(body)
	if actor == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing actor"})
		return
	}
	if parts := strings.SplitN(pendingKey, ":", 2); len(parts) == 2 && parts[1] != "" && actor != normalizeUsername(parts[1]) {
		writeJSON(w, http.StatusOK, map[string]any{"ephemeral_text": "只有 @" + parts[1] + " 可以确认这个立项。"})
		return
	}
	projectID := strings.TrimSpace(stringFromAny(context["project_id"]))
	stepNote := intakeStepNote(action, projectID)
	if err := s.recordPendingIntakeClick(r.Context(), pendingKey, action, projectID, actor); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ephemeral_text": "已处理：" + stepNote + "。等待下一次 cron 自动处理。"})
}

func taskActionContext(body map[string]any) map[string]any {
	raw := body["context"]
	if raw == nil {
		return map[string]any{}
	}
	if typed, ok := raw.(map[string]any); ok {
		return typed
	}
	if text, ok := raw.(string); ok {
		out := map[string]any{}
		decoder := json.NewDecoder(strings.NewReader(text))
		decoder.UseNumber()
		if err := decoder.Decode(&out); err == nil {
			return out
		}
	}
	return map[string]any{}
}

func (s *Service) verifyTaskActionSignature(payload map[string]any) bool {
	secret := strings.TrimSpace(s.config.TaskActionSecret)
	actual := strings.TrimSpace(stringFromAny(payload["sig"]))
	if secret == "" || actual == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(taskActionCanonical(payload)))
	expected := hex.EncodeToString(mac.Sum(nil))
	if len(actual) != len(expected) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) == 1
}

func taskActionCanonical(payload map[string]any) string {
	return strings.Join([]string{
		"action=" + strings.TrimSpace(stringFromAny(payload["action"])),
		"action_id=" + strings.TrimSpace(stringFromAny(payload["action_id"])),
		"expected_user=" + normalizeUsername(stringFromAny(payload["expected_user"])),
		"task_id=" + strings.TrimSpace(stringFromAny(payload["task_id"])),
	}, "&")
}

func taskActionActor(body map[string]any) string {
	if actor := normalizeUsername(stringFromAny(body["user_name"])); actor != "" {
		return actor
	}
	user := mapFromBody(body["user"])
	return normalizeUsername(stringFromAny(user["username"]))
}

func taskActionProcessedText(task map[string]any, action string) string {
	owner := anyFirstString(task["assignees"])
	message := firstNonEmpty(stringFromAny(task["message"]), stringFromAny(task["title"]), stringFromAny(task["id"]))
	if action == "accept" {
		if owner != "" {
			return "已接受任务：" + message + "（@" + owner + "）"
		}
		return "已接受任务：" + message
	}
	if owner != "" {
		return "已打回任务：" + message + "（@" + owner + "）"
	}
	return "已打回任务：" + message
}

func statusActionText(action string) string {
	switch action {
	case "complete":
		return "已标记完成"
	case "progress":
		return "已记录，继续跟踪"
	case "postpone":
		return "已延期，请补理由"
	case "block":
		return "已记卡住，请补原因"
	case "abandon":
		return "已放弃该任务"
	case "snooze":
		return "已再推 30 分钟"
	default:
		return "已处理"
	}
}

func intakeStepNote(action string, projectID string) string {
	switch action {
	case "attach":
		short := projectID
		if len(short) > 6 {
			short = short[:6]
		}
		return "归入 " + short
	case "new":
		return "新建项目"
	default:
		return "取消"
	}
}

func (s *Service) recordPendingIntakeClick(ctx context.Context, pendingKey string, action string, projectID string, actor string) error {
	if s.pendingIntakes != nil {
		return s.pendingIntakes.RecordClick(ctx, pendingKey, action, projectID, actor)
	}
	file := strings.TrimSpace(s.config.PendingIntakesFile)
	if file == "" {
		return fmt.Errorf("pending intakes file is not configured")
	}
	pending := map[string]any{}
	if body, err := os.ReadFile(file); err == nil && len(strings.TrimSpace(string(body))) > 0 {
		decoder := json.NewDecoder(strings.NewReader(string(body)))
		decoder.UseNumber()
		if err := decoder.Decode(&pending); err != nil {
			return err
		}
	}
	item := mapFromBody(pending[pendingKey])
	item["pending_click_action"] = map[string]any{
		"action":     action,
		"project_id": projectID,
		"actor":      actor,
		"at":         time.Now().UTC().Format(time.RFC3339),
	}
	pending[pendingKey] = item
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	body, err := json.Marshal(pending)
	if err != nil {
		return err
	}
	return os.WriteFile(file, body, 0o600)
}

func intFromAny(value any, fallback int) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return int(parsed)
		}
	case float64:
		return int(typed)
	case string:
		text := strings.TrimSpace(strings.TrimSuffix(typed, "m"))
		if parsed, err := strconv.Atoi(text); err == nil {
			return parsed
		}
	}
	return fallback
}
