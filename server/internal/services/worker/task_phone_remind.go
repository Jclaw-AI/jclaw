package worker

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const phoneReminderScheduleKeyPrefix = "requested:"

var phoneReminderJST = time.FixedZone("JST", 9*60*60)

type phoneReminderRequest struct {
	Task        map[string]any
	Requester   string
	RequestKey  string
	At          time.Time
	RequestedAt time.Time
}

type phoneReminderResult struct {
	Targets         []string
	ScheduledAt     time.Time
	DeferredUntil   time.Time
	DeferredTargets []string
}

func (s *Service) handleTaskPhoneRemind(w http.ResponseWriter, r *http.Request, taskID string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || strings.TrimSpace(identity.Username) == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "no session"})
		return
	}
	isBoss, err := s.principalIsBoss(r.Context(), identity.Username, identity.Roles)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !isBoss {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "只有社长可以要求电话提醒"})
		return
	}
	if !s.config.TaskVoiceEnabled || s.voiceReminders == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "任务电话提醒总开关未开启(JCLAW_WORKER_TASK_VOICE_REMINDERS_ENABLED),这通电话不会打"})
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
	body := readOptionalJSONMap(r)
	now := time.Now().UTC()
	at := now
	if raw := strings.TrimSpace(stringFromAny(body["phone_at"])); raw != "" {
		parsed, ok := parsePhoneReminderAt(raw)
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "phone_at 无法解析,请用 RFC3339(如 2026-10-20T15:00:00+09:00)"})
			return
		}
		if parsed.After(now) {
			at = parsed
		}
	}
	result, err := s.requestTaskPhoneReminder(r.Context(), phoneReminderRequest{
		Task: task, Requester: normalizeUsername(identity.Username),
		RequestKey: strings.TrimSpace(stringFromAny(body["request_key"])), At: at, RequestedAt: now,
	})
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	out := map[string]any{
		"ok": true, "task_id": stringFromAny(task["id"]), "targets": result.Targets,
		"scheduled_at": result.ScheduledAt.In(phoneReminderJST).Format(time.RFC3339),
		"quiet_hours":  s.config.VoiceQuietStart + "-" + s.config.VoiceQuietEnd + " JST",
	}
	if !result.DeferredUntil.IsZero() {
		out["deferred_until"] = result.DeferredUntil.In(phoneReminderJST).Format(time.RFC3339)
		out["deferred_targets"] = result.DeferredTargets
		note := "要求的时刻落在静默时段,打给 " + strings.Join(result.DeferredTargets, ",") + " 的电话顺延到 " +
			result.DeferredUntil.In(phoneReminderJST).Format("01-02 15:04") + " JST 再打;届时任务已完成或取消就不打"
		if len(result.DeferredTargets) < len(result.Targets) {
			note += "(社长本人不顺延,照常打)"
		}
		out["note"] = note
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) requestTaskPhoneReminder(ctx context.Context, req phoneReminderRequest) (phoneReminderResult, error) {
	task := req.Task
	taskID := stringFromAny(task["id"])
	if !workerTaskStatusActive(stringFromAny(task["status"])) {
		return phoneReminderResult{}, fmt.Errorf("任务已%s,不再打电话", stringFromAny(task["status"]))
	}
	targets := normalizeWorkerUsernames(anyStrings(task["assignees"]))
	if len(targets) == 0 {
		if assignee := normalizeUsername(stringFromAny(task["assignee"])); assignee != "" {
			targets = []string{assignee}
		}
	}
	if len(targets) == 0 {
		return phoneReminderResult{}, fmt.Errorf("任务没有负责人,无人可打")
	}
	blocked := []string{}
	for _, target := range targets {
		if !voiceTargetAllowed(target, s.config.VoiceEscalateAllowlist) {
			blocked = append(blocked, target)
		}
	}
	if len(blocked) > 0 {
		return phoneReminderResult{}, fmt.Errorf("外呼白名单不含 %s,电话不会打", strings.Join(blocked, ","))
	}
	key := req.RequestKey
	if key == "" {
		key = req.RequestedAt.UTC().Format(time.RFC3339Nano)
	}
	scheduleKey := phoneReminderScheduleKeyPrefix + key
	for _, target := range targets {
		if err := s.createTaskVoiceReminder(ctx, taskID, target, voiceTriggerBossAssigned, scheduleKey, req.At, 1); err != nil {
			return phoneReminderResult{}, err
		}
	}
	result := phoneReminderResult{Targets: targets, ScheduledAt: req.At}
	if next, quiet := s.nextVoiceAllowedTime(req.At); quiet {
		for _, target := range targets {
			if !s.voiceQuietExempt(ctx, target) {
				result.DeferredTargets = append(result.DeferredTargets, target)
			}
		}
		if len(result.DeferredTargets) > 0 {
			result.DeferredUntil = next
		}
	}
	return result, nil
}

func (s *Service) voiceQuietExempt(ctx context.Context, target string) bool {
	isBoss, err := s.principalIsBoss(ctx, target, "")
	return err == nil && isBoss
}

func parsePhoneReminderAt(raw string) (time.Time, bool) {
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		return parsed.UTC(), true
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if parsed, err := time.ParseInLocation(layout, raw, phoneReminderJST); err == nil {
			return parsed.UTC(), true
		}
	}
	return time.Time{}, false
}
