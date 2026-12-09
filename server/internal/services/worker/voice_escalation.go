package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (s *Service) chaseVoiceEscalations(ctx context.Context, now time.Time) error {
	if !s.config.VoiceEscalateEnabled {
		return nil
	}

	if s.voiceInQuietHours(now) {
		return nil
	}
	tasks, err := s.legacyTaskSnapshot()
	if err != nil {
		return err
	}
	dialed := map[string]struct{}{}
	limit := 5
	for _, task := range tasks {
		if limit <= 0 {
			break
		}
		if strings.TrimSpace(stringFromAny(task["status"])) != "open" {
			continue
		}
		if boolFromAny(task["is_project"]) || boolFromAny(task["is_parent"]) {
			continue
		}
		if !planReminderEligibleTask(task) {
			continue
		}

		dueAt, ok := parseWorkerTime(stringFromAny(task["due_at"]))
		if !ok || !now.After(dueAt) {
			continue
		}

		escalatedAt, ok := parseWorkerTime(stringFromAny(task["escalated_at"]))
		if !ok || now.Sub(escalatedAt) < s.config.VoiceEscalateAfter {
			continue
		}

		if strings.EqualFold(strings.TrimSpace(stringFromAny(task["voice_call_state"])), "acked") {
			continue
		}

		if intFromAny(task["voice_call_count"], 0) >= s.config.VoiceMaxCalls {
			continue
		}

		if lastCall, ok := parseWorkerTime(stringFromAny(task["voice_called_at"])); ok && now.Sub(lastCall) < s.config.VoiceCallCooldown {
			continue
		}
		assignees := normalizeWorkerUsernames(anyStrings(task["assignees"]))
		if len(assignees) == 0 {
			if assignee := normalizeUsername(stringFromAny(task["assignee"])); assignee != "" {
				assignees = []string{assignee}
			}
		}
		if len(assignees) == 0 {
			continue
		}
		target := assignees[0]
		if !voiceTargetAllowed(target, s.config.VoiceEscalateAllowlist) {
			continue
		}
		if _, done := dialed[target]; done {
			continue
		}

		title := taskTitleForChase(task)
		taskID := stringFromAny(task["id"])
		count := intFromAny(task["voice_call_count"], 0) + 1
		reason := fmt.Sprintf("overdue; escalated %dm ago; call #%d", int(now.Sub(escalatedAt).Minutes()), count)

		sessionID, dialErr := s.dialVoiceReminder(ctx, target, taskID, title, reason)
		patch := map[string]any{
			"voice_call_count": count,
			"voice_called_at":  now.Format(time.RFC3339),
		}
		if dialErr != nil {
			patch["voice_call_state"] = "failed"
			patch["voice_call_last_error"] = truncateWorkerText(dialErr.Error(), 200)
			log.Printf("worker voice escalation dial failed task=%s target=%s: %v", taskID, target, dialErr)
		} else {
			patch["voice_call_state"] = "ringing"
			patch["voice_call_session_id"] = sessionID
			dialed[target] = struct{}{}

			s.recordFeed(ctx, FeedNotification{
				Recipients: []string{target},
				Kind:       feedTaskVoiceEscalated,
				Title:      feedTitleKey(feedTaskVoiceEscalated),
				RefType:    "task",
				RefID:      taskID,
				Payload: map[string]any{
					"task_id": taskID, "task_title": title,
					"call_count": count, "url": taskFeedURL(taskID),
				},
				DedupeKey: "task_voice_escalated:" + taskID + ":" + strconv.Itoa(count),
			})
		}
		_, _, _ = s.updateTaskCompat(ctx, taskID, patch)
		limit--
	}
	return nil
}

func (s *Service) dialVoiceReminder(ctx context.Context, target, taskID, title, reason string) (string, error) {
	return s.dialVoiceReminderRequest(ctx, target, taskID, title, reason, "", "", 0)
}

func (s *Service) dialVoiceReminderWithContext(ctx context.Context, target, taskID, title, triggerType, scheduleKey, reminderID string, attempt int) (string, error) {
	return s.dialVoiceReminderRequest(ctx, target, taskID, title, voiceReminderReason(triggerType, scheduleKey), triggerType, reminderID, attempt)
}

func (s *Service) dialVoiceReminderRequest(ctx context.Context, target, taskID, title, reason, triggerType, reminderID string, attempt int) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(s.config.CallServiceURL), "/")
	if base == "" {
		return "", fmt.Errorf("call service url not configured")
	}
	payload, _ := json.Marshal(map[string]any{
		"target_username": target,
		"task_id":         taskID,
		"task_title":      title,
		"reason":          reason,
		"trigger_type":    triggerType,
		"reminder_id":     reminderID,
		"attempt":         attempt,
	})
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, base+"/api/internal/voice-reminder/dial", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if token := strings.TrimSpace(s.config.VoiceDispatchToken); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Calls-Bridge-Token", token)
	}
	res, err := (&http.Client{Timeout: 25 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", fmt.Errorf("voice dial HTTP %d: %s", res.StatusCode, firstString(stringFromAny(out["error"]), strings.TrimSpace(string(raw))))
	}
	return stringFromAny(out["call_session_id"]), nil
}

func (s *Service) voiceInQuietHours(now time.Time) bool {
	start, end, ok := parseVoiceQuietWindow(s.config.VoiceQuietStart, s.config.VoiceQuietEnd)
	if !ok {
		return true
	}
	jst := now.In(time.FixedZone("JST", 9*60*60))
	cur := jst.Hour()*60 + jst.Minute()
	return voiceMinuteInQuietWindow(cur, start, end)
}

func voiceMinuteInQuietWindow(current, start, end int) bool {
	if start < end {
		return current >= start && current < end
	}
	return current >= start || current < end
}

func voiceTargetAllowed(target, allowlist string) bool {
	allowlist = strings.TrimSpace(allowlist)
	if allowlist == "" {
		return true
	}
	target = normalizeUsername(target)
	if target == "" {
		return false
	}
	for _, u := range strings.Split(allowlist, ",") {
		if normalizeUsername(u) == target {
			return true
		}
	}
	return false
}

func parseVoiceHHMM(value string) (int, bool) {
	parts := strings.SplitN(strings.TrimSpace(value), ":", 2)
	if len(parts) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	m, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

func parseVoiceQuietWindow(startValue, endValue string) (int, int, bool) {
	start, startOK := parseVoiceHHMM(startValue)
	end, endOK := parseVoiceHHMM(endValue)
	return start, end, startOK && endOK && start != end
}
