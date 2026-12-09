package worker

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
)

const (
	voiceTriggerBossAssigned            = "boss_assigned"
	voiceTriggerDueSoon                 = "due_soon"
	taskVoiceCancelTargetNotAllowlisted = "target_not_allowlisted"
)

func (s *Service) stampTaskCreatorAuthority(ctx context.Context, task TaskRecord, trustedRoles string) TaskRecord {
	if task.Metadata == nil {
		task.Metadata = map[string]any{}
	}
	isBoss, err := s.principalIsBoss(ctx, task.Creator, trustedRoles)
	if err != nil {
		log.Printf("worker creator authority lookup failed creator=%s: %v", task.Creator, err)
		task.Metadata["creator_authority"] = "unknown"
		return task
	}
	if isBoss {
		task.Metadata["creator_authority"] = "boss"
	} else {
		task.Metadata["creator_authority"] = "normal"
	}
	return task
}

func (s *Service) principalIsBoss(ctx context.Context, username, trustedRoles string) (bool, error) {
	if platformauthz.HasSessionRole(trustedRoles, "boss") || platformauthz.HasSessionRole(trustedRoles, "ceo") {
		return true, nil
	}
	if s.db == nil || strings.TrimSpace(username) == "" {
		return false, nil
	}
	summary, found, err := platformauthz.SummaryForPrincipal(ctx, s.db, username, "")
	if err != nil || !found {
		return false, err
	}
	for _, role := range summary.Roles {
		if role == "boss" || role == "ceo" {
			return true, nil
		}
	}
	return false, nil
}

func taskVoiceRemindersDisabled(task TaskRecord) bool {
	if task.Metadata == nil {
		return false
	}
	return boolFromAny(task.Metadata["voice_reminders_disabled"])
}

func (s *Service) scheduleTaskVoiceReminders(ctx context.Context, task TaskRecord, now time.Time) error {
	if !s.config.TaskVoiceEnabled || s.voiceReminders == nil || !workerTaskStatusActive(task.Status) {
		return nil
	}
	if taskVoiceRemindersDisabled(task) {
		return nil
	}
	assignees := taskDedupAssignees(task)
	if len(assignees) == 0 {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	if !s.config.DueSoonCallEnabled || !planReminderEligibleRecord(task) {
		return nil
	}
	dueAt, hasDue := parseWorkerTime(task.DueAt)
	if !hasDue || !dueAt.After(now) {
		return nil
	}
	dueScheduled := dueAt.Add(-s.config.DueSoonCallBefore)
	if dueScheduled.Before(now) {
		dueScheduled = now
	}
	scheduleKey := dueAt.UTC().Format(time.RFC3339)
	for _, target := range assignees {
		if err := s.createTaskVoiceReminder(ctx, task.ID, target, voiceTriggerDueSoon, scheduleKey, dueScheduled, 1); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) createTaskVoiceReminder(ctx context.Context, taskID, target, trigger, scheduleKey string, scheduledAt time.Time, attempt int) error {
	target = normalizeUsername(target)
	if target == "" || scheduledAt.IsZero() {
		return nil
	}
	dedupe := strings.Join([]string{taskID, target, trigger, scheduleKey, itoa(attempt)}, ":")
	_, _, err := s.voiceReminders.Create(ctx, TaskVoiceReminder{
		TaskID: taskID, Target: target, TriggerType: trigger, ScheduleKey: scheduleKey,
		ScheduledAt: scheduledAt.UTC(), Status: "queued", Attempt: attempt, DedupeKey: dedupe,
	})
	return err
}

func (s *Service) reconcileTaskVoiceReminders(ctx context.Context, now time.Time) error {
	if !s.config.TaskVoiceEnabled {
		return nil
	}

	if !s.config.DueSoonCallEnabled {
		return nil
	}
	result, err := s.queryTasksReported(ctx, "task-voice-reconcile", TaskQuery{})
	if err != nil {
		return err
	}
	rows := result.Records
	for _, task := range rows {
		if err := s.scheduleTaskVoiceReminders(ctx, task, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) runTaskVoiceSchedulerOnce(ctx context.Context, now time.Time) error {
	if !s.config.TaskVoiceEnabled || s.voiceReminders == nil {
		return nil
	}
	rows, err := s.voiceReminders.ClaimDue(ctx, now, 10)
	if err != nil {
		return err
	}
	for _, reminder := range rows {
		if reminder.TriggerType == voiceTriggerDueSoon && !s.config.DueSoonCallEnabled {
			_ = s.voiceReminders.Mark(ctx, reminder.ID, "cancelled", "", "", "", "due_soon_voice_disabled")
			continue
		}
		task, found, err := s.findLegacyTask(reminder.TaskID)
		if err != nil {
			_ = s.voiceReminders.Mark(ctx, reminder.ID, "failed", "", "", "", truncateWorkerText(err.Error(), 200))
			continue
		}
		if !found || !workerTaskStatusActive(stringFromAny(task["status"])) {
			_ = s.voiceReminders.Mark(ctx, reminder.ID, "cancelled", "", "", "", "task_not_active")
			continue
		}
		if reminder.TriggerType == voiceTriggerDueSoon && !planReminderEligibleTask(task) {
			_ = s.voiceReminders.Mark(ctx, reminder.ID, "cancelled", "", "", "", "not_plan_item")
			continue
		}
		if !containsWorkerUsername(anyStrings(task["assignees"]), reminder.Target) {
			_ = s.voiceReminders.Mark(ctx, reminder.ID, "cancelled", "", "", "", "target_removed")
			continue
		}
		if !voiceTargetAllowed(reminder.Target, s.config.VoiceEscalateAllowlist) {
			_ = s.voiceReminders.Mark(ctx, reminder.ID, "cancelled", "", "", "", taskVoiceCancelTargetNotAllowlisted)
			continue
		}
		if next, quiet := s.nextVoiceAllowedTime(now); quiet && !s.voiceQuietExempt(ctx, reminder.Target) {
			if reminder.TriggerType == voiceTriggerDueSoon {
				if dueAt, ok := parseWorkerTime(stringFromAny(task["due_at"])); !ok || !dueAt.After(next) {
					_ = s.voiceReminders.Mark(ctx, reminder.ID, "cancelled", "", "", "", "quiet_hours_deadline_passed")
					continue
				}
			}
			_ = s.voiceReminders.Reschedule(ctx, reminder.ID, next)
			continue
		}
		title := taskTitleForChase(task)
		sessionID, err := s.dialVoiceReminderWithContext(ctx, reminder.Target, reminder.TaskID, title, reminder.TriggerType, reminder.ScheduleKey, reminder.ID, reminder.Attempt)
		if err != nil {
			_ = s.voiceReminders.Mark(ctx, reminder.ID, "failed", "", "", "", truncateWorkerText(err.Error(), 200))
			_ = s.scheduleTaskVoiceRetry(ctx, reminder, task, now)
			continue
		}
		_ = s.voiceReminders.Mark(ctx, reminder.ID, "ringing", sessionID, "", "", "")
		s.recordFeed(ctx, FeedNotification{
			Recipients: []string{reminder.Target}, Kind: feedTaskVoiceEscalated,
			Title: feedTitleKey(feedTaskVoiceEscalated), RefType: "task", RefID: reminder.TaskID,
			Payload: map[string]any{"task_id": reminder.TaskID, "task_title": title, "trigger_type": reminder.TriggerType,
				"reminder_id": reminder.ID, "attempt": reminder.Attempt, "url": taskFeedURL(reminder.TaskID)},
			DedupeKey: "task_voice_reminder:" + reminder.ID,
		})
	}
	return nil
}

func (s *Service) scheduleTaskVoiceRetry(ctx context.Context, reminder TaskVoiceReminder, task map[string]any, now time.Time) error {
	if reminder.Attempt >= 2 {
		return s.voiceReminders.Mark(ctx, reminder.ID, "exhausted", reminder.CallSessionID, reminder.Outcome, reminder.Summary, reminder.LastError)
	}
	if reminder.TriggerType == voiceTriggerDueSoon && !s.config.DueSoonCallEnabled {
		return nil
	}
	if reminder.TriggerType == voiceTriggerDueSoon && !planReminderEligibleTask(task) {
		return nil
	}
	when := now.Add(10 * time.Minute)
	if reminder.TriggerType == voiceTriggerDueSoon {
		dueAt, ok := parseWorkerTime(stringFromAny(task["due_at"]))
		if !ok || !dueAt.After(now) {
			return nil
		}
		when = dueAt.Add(-s.config.DueSoonRetryBefore)
		if when.Before(now) {
			when = now.Add(s.config.VoiceSchedulerInterval)
		}
		if !when.Before(dueAt) {
			return nil
		}
	}
	return s.createTaskVoiceReminder(ctx, reminder.TaskID, reminder.Target, reminder.TriggerType, reminder.ScheduleKey, when, reminder.Attempt+1)
}

func (s *Service) nextVoiceAllowedTime(now time.Time) (time.Time, bool) {
	startMinute, endMinute, ok := parseVoiceQuietWindow(s.config.VoiceQuietStart, s.config.VoiceQuietEnd)
	if !ok {
		retryAfter := s.config.VoiceSchedulerInterval
		if retryAfter <= 0 {
			retryAfter = 30 * time.Second
		}
		return now.Add(retryAfter), true
	}
	jstZone := time.FixedZone("JST", 9*60*60)
	jst := now.In(jstZone)
	currentMinute := jst.Hour()*60 + jst.Minute()
	if !voiceMinuteInQuietWindow(currentMinute, startMinute, endMinute) {
		return now, false
	}
	end := time.Date(jst.Year(), jst.Month(), jst.Day(), endMinute/60, endMinute%60, 0, 0, jstZone)
	if !end.After(jst) {
		end = end.AddDate(0, 0, 1)
	}
	return end.UTC(), true
}

func (s *Service) handleTaskVoiceReminders(w http.ResponseWriter, r *http.Request, taskID string) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if s.voiceReminders == nil {
		writeJSON(w, http.StatusOK, map[string]any{"reminders": []TaskVoiceReminder{}})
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
	identity, ok := s.sessionIdentity(r)
	if !ok || !s.canAccessTaskComment(r, identity.Username, task) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden"})
		return
	}
	rows, err := s.voiceReminders.ListTask(r.Context(), taskID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reminders": rows, "total": len(rows)})
}

func (s *Service) cancelTaskVoiceReminders(ctx context.Context, taskID, triggerType, reason string) {
	if s.voiceReminders != nil {
		if err := s.voiceReminders.CancelPending(ctx, taskID, triggerType, reason); err != nil {
			log.Printf("worker cancel task voice reminders failed task=%s: %v", taskID, err)
		}
	}
}

func voiceReminderReason(trigger, scheduleKey string) string {
	if trigger == voiceTriggerBossAssigned && strings.HasPrefix(scheduleKey, phoneReminderScheduleKeyPrefix) {
		return "社长要求电话提醒你这项任务，请说明当前进度、卡点或需要的支持"
	}
	switch trigger {
	case voiceTriggerBossAssigned:
		return "社长刚刚分派了这项任务，请确认是否知悉并可以处理"
	case voiceTriggerDueSoon:
		return "任务将在五分钟后到期，请说明当前进度、卡点或延期需求"
	default:
		return fmt.Sprintf("task reminder: %s", trigger)
	}
}

func taskRecordFromLegacy(task map[string]any) TaskRecord {
	createdAt, _ := parseWorkerTime(stringFromAny(task["created_at"]))
	updatedAt, _ := parseWorkerTime(firstString(stringFromAny(task["last_update_at"]), stringFromAny(task["updated_at"])))
	assignees := normalizeWorkerUsernames(anyStrings(task["assignees"]))
	metadata := cloneMap(task)
	for _, key := range []string{
		"id", "message", "title", "details", "description", "status", "priority",
		"assignee", "created_by", "creator_username", "creator", "due_at", "completed_at",
		"created_at", "last_update_at", "updated_at",
	} {
		delete(metadata, key)
	}
	return TaskRecord{
		ID: stringFromAny(task["id"]), Title: firstString(stringFromAny(task["message"]), stringFromAny(task["title"])),
		Description: stringFromAny(task["details"]), Status: firstString(stringFromAny(task["status"]), "open"),
		Priority: firstString(stringFromAny(task["priority"]), "normal"), Assignee: anyFirstString(assignees),
		Creator: firstString(stringFromAny(task["created_by"]), stringFromAny(task["creator_username"]), stringFromAny(task["creator"])),
		DueAt:   stringFromAny(task["due_at"]), CompletedAt: stringFromAny(task["completed_at"]),
		Metadata: metadata, CreatedAt: createdAt, UpdatedAt: updatedAt,
	}
}
