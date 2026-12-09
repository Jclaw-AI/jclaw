package worker

import (
	"net/http"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/serviceauth"
)

func (s *Service) handleVoiceCallResult(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if !s.authorizeVoiceCallResult(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	taskID := strings.TrimSpace(stringFrom(body, "task_id"))
	if taskID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "task_id required"})
		return
	}
	task, found, err := s.findLegacyTask(taskID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "task not found"})
		return
	}

	target := normalizeUsername(firstString(stringFrom(body, "target_username"), stringFrom(body, "target")))
	reminderID := strings.TrimSpace(stringFrom(body, "reminder_id"))
	callSessionID := strings.TrimSpace(stringFrom(body, "call_session_id"))
	transcript := strings.TrimSpace(stringFrom(body, "transcript"))
	userTranscript := strings.TrimSpace(stringFrom(body, "user_transcript"))
	summary := strings.TrimSpace(stringFrom(body, "summary"))
	userSpoke := boolFromAny(body["user_spoke"])

	classifyText := userTranscript
	if classifyText == "" {
		classifyText = transcript
	}
	outcome := normalizeVoiceOutcome(stringFrom(body, "outcome"), classifyText, userSpoke)

	now := time.Now().UTC()
	if reminderID != "" && s.voiceReminders != nil {
		reminder, reminderFound, reminderErr := s.voiceReminders.Get(r.Context(), reminderID)
		if reminderErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": reminderErr.Error()})
			return
		}
		if reminderFound {
			if reminder.TaskID != taskID || (target != "" && normalizeUsername(reminder.Target) != target) {
				writeJSON(w, http.StatusConflict, map[string]any{"error": "voice reminder context mismatch"})
				return
			}
			if reminder.CallSessionID == callSessionID && (reminder.Status == "acknowledged" || reminder.Status == "no_answer" || reminder.Status == "exhausted") {
				writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deduped": true, "task_id": taskID, "reminder_id": reminderID, "outcome": reminder.Outcome})
				return
			}
			reminderStatus := "acknowledged"
			if outcome == voiceOutcomeNoResponse {
				reminderStatus = "no_answer"
			}
			if err := s.voiceReminders.Mark(r.Context(), reminder.ID, reminderStatus, callSessionID, outcome, truncateWorkerText(summary, 500), ""); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			if outcome == voiceOutcomeNoResponse {
				reminder.Outcome = outcome
				reminder.CallSessionID = callSessionID
				_ = s.scheduleTaskVoiceRetry(r.Context(), reminder, task, now)
			}
		}
	}

	state := "acked"
	if outcome == voiceOutcomeNoResponse {
		state = "no_answer"
	}
	patch := map[string]any{
		"voice_call_state":     state,
		"voice_call_outcome":   outcome,
		"voice_call_result_at": now.Format(time.RFC3339),
	}
	if summary != "" {
		patch["voice_call_summary"] = truncateWorkerText(summary, 500)
	}

	if note := voiceProgressNote(outcome); note != "" {
		patch["voice_call_progress"] = note
	}
	_, _, _ = s.updateTaskCompat(r.Context(), taskID, patch)

	commentID := newTaskID()
	if resultKey := firstString(callSessionID, reminderID); resultKey != "" {
		commentID = "voice-call-result-" + taskID + "-" + resultKey
	}
	comment := map[string]any{
		"id":                  commentID,
		"task_id":             taskID,
		"body":                buildVoiceCallComment(outcome, summary, userTranscript, transcript),
		"author_username":     "jclaw",
		"author_display":      "JClaw 语音助手",
		"source":              "voice-agent",
		"source_channel_id":   stringFromAny(task["source_channel_id"]),
		"source_root_post_id": stringFromAny(task["source_post_id"]),
		"created_at":          now.Format(time.RFC3339),
		"updated_at":          now.Format(time.RFC3339),
		"updates":             []any{},
		"metadata": map[string]any{
			"voice_call_session_id": callSessionID,
			"voice_call_outcome":    outcome,
			"target_username":       target,
			"reminder_id":           reminderID,
		},
	}
	if err := s.appendTaskComment(comment); err != nil {

		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "task_id": taskID, "voice_call_state": state, "outcome": outcome,
			"warning": "comment append failed: " + err.Error(),
		})
		return
	}

	creator := normalizeUsername(firstString(stringFromAny(task["creator_username"]), stringFromAny(task["created_by"])))
	if creator != "" {
		s.recordFeed(r.Context(), FeedNotification{
			Recipients: []string{creator},
			Kind:       feedTaskVoiceResult,
			Title:      feedTitleKey(feedTaskVoiceResult),
			RefType:    "task",
			RefID:      taskID,
			Actor:      "jclaw",
			Payload: map[string]any{
				"task_id": taskID, "task_title": taskTitleForChase(task),
				"outcome": outcome, "target": target, "reminder_id": reminderID, "url": taskFeedURL(taskID),
			},
			DedupeKey: "task_voice_result:" + taskID + ":" + firstString(callSessionID, now.Format("150405")),
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "task_id": taskID, "reminder_id": reminderID, "voice_call_state": state, "outcome": outcome,
	})
}

func (s *Service) authorizeVoiceCallResult(r *http.Request) bool {
	for _, secret := range []string{s.config.InternalEventToken, s.config.VoiceDispatchToken, s.config.TaskActionSecret, s.config.PushDispatchToken} {
		if serviceauth.ValidateSharedToken(r, secret, "X-Calls-Bridge-Token", "X-Task-Action-Token") {
			return true
		}
	}
	return false
}

const (
	voiceOutcomeNoResponse = "no_response"
	voiceOutcomeCompleted  = "completed_claim"
	voiceOutcomeInProgress = "in_progress"
	voiceOutcomeDeferred   = "deferred"
	voiceOutcomeExtension  = "extension"
	voiceOutcomeDeclined   = "declined"
	voiceOutcomeAck        = "acknowledged"
)

func normalizeVoiceOutcome(raw, transcript string, userSpoke bool) string {
	raw = strings.TrimSpace(strings.ToLower(raw))
	switch raw {
	case voiceOutcomeNoResponse, voiceOutcomeCompleted, voiceOutcomeInProgress,
		voiceOutcomeDeferred, voiceOutcomeExtension, voiceOutcomeDeclined, voiceOutcomeAck:
		return raw
	}
	if !userSpoke && transcript == "" {
		return voiceOutcomeNoResponse
	}
	t := transcript
	contains := func(kws ...string) bool {
		for _, k := range kws {
			if strings.Contains(t, k) {
				return true
			}
		}
		return false
	}

	hasFuture := contains("打算", "准备", "计划", "明天", "后天", "晚点", "待会", "等会", "回头", "过会", "稍后", "一会", "马上", "这就", "尽快", "争取")
	completedKw := contains("已完成", "完成了", "做完了", "做好了", "已处理", "处理好", "搞定了", "搞定", "弄完", "已经好")
	inProgressKw := contains("在做", "正在", "处理中", "在弄", "进行中", "在搞", "去做", "做着", "在跟", "在写")
	switch {
	case contains("拒绝", "不做", "做不了", "没法处理", "处理不了", "取消", "不想做"):
		return voiceOutcomeDeclined
	case contains("延期", "延长", "推迟", "改期", "来不及", "宽限", "多给", "再给"):
		return voiceOutcomeExtension
	case completedKw && !hasFuture:
		return voiceOutcomeCompleted
	case (completedKw && hasFuture) || inProgressKw || contains("做完", "完成", "处理", "去弄"):
		return voiceOutcomeInProgress
	case hasFuture:
		return voiceOutcomeDeferred
	case userSpoke || t != "":
		return voiceOutcomeAck
	default:
		return voiceOutcomeNoResponse
	}
}

func voiceProgressNote(outcome string) string {
	switch outcome {
	case voiceOutcomeCompleted:
		return "电话中表示已完成(待确认)"
	case voiceOutcomeInProgress:
		return "电话中表示正在处理"
	case voiceOutcomeDeferred:
		return "电话中表示稍后处理"
	case voiceOutcomeExtension:
		return "电话中希望延期/需要更多时间"
	case voiceOutcomeDeclined:
		return "电话中表示无法处理"
	case voiceOutcomeAck:
		return "已接听并知悉提醒"
	default:
		return ""
	}
}

func voiceOutcomeLabel(outcome string) string {
	switch outcome {
	case voiceOutcomeCompleted:
		return "称已完成(待确认)"
	case voiceOutcomeInProgress:
		return "正在处理"
	case voiceOutcomeDeferred:
		return "稍后处理"
	case voiceOutcomeExtension:
		return "希望延期"
	case voiceOutcomeDeclined:
		return "无法处理"
	case voiceOutcomeAck:
		return "已接听知悉"
	case voiceOutcomeNoResponse:
		return "未应答"
	default:
		return outcome
	}
}

func buildVoiceCallComment(outcome, summary, userTranscript, transcript string) string {
	var b strings.Builder
	b.WriteString("📞 JClaw 语音回访\n结果:")
	b.WriteString(voiceOutcomeLabel(outcome))
	if userTranscript != "" {
		b.WriteString("\n对方回应:")
		b.WriteString(truncateWorkerText(userTranscript, 400))
	}
	if summary != "" {
		b.WriteString("\n摘要:")
		b.WriteString(truncateWorkerText(summary, 400))
	}
	if transcript != "" {
		b.WriteString("\n———\n接线员:")
		b.WriteString(truncateWorkerText(transcript, 800))
	}
	return b.String()
}
