package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const slotReminderCycleLimit = 6

type slotReminderAction struct {
	Kind      string
	Phase     string
	PingCount int
}

func (s *Service) dispatchSlotReminders(ctx context.Context, now time.Time) error {
	if !s.config.SlotReminderEnabled {
		return nil
	}
	tasks, err := s.legacyTaskSnapshot()
	if err != nil {
		return err
	}
	taskMap := map[string]map[string]any{}
	for _, task := range tasks {
		if id := strings.TrimSpace(stringFromAny(task["id"])); id != "" {
			taskMap[id] = task
		}
	}
	sent := 0
	for _, task := range tasks {
		if sent >= slotReminderCycleLimit {
			break
		}
		if strings.TrimSpace(stringFromAny(task["status"])) != "open" {
			continue
		}

		isPlanWithSlot := strings.TrimSpace(stringFromAny(task["plan_kind"])) != "" && strings.TrimSpace(stringFromAny(task["slot_start"])) != ""
		if !boolFromAny(task["is_grandchild"]) && !isPlanWithSlot {
			continue
		}
		action, ok := s.slotReminderAction(task, now)
		if !ok {
			continue
		}
		if ok := s.postSlotReminder(ctx, task, taskMap, action, now); ok {
			sent++
		}
	}
	if sent > 0 {
		log.Printf("worker slot reminder posted %d events", sent)
	}
	return nil
}

func (s *Service) slotReminderAction(task map[string]any, now time.Time) (slotReminderAction, bool) {
	start, okStart := parseWorkerTime(stringFromAny(task["slot_start"]))
	end, okEnd := parseWorkerTime(stringFromAny(task["slot_end"]))
	if !okStart || !okEnd || !end.After(start) {
		return slotReminderAction{}, false
	}
	if isHistoricalPlannerBackfill(task, now) {
		return slotReminderAction{}, false
	}
	taskID := stringFromAny(task["id"])

	if lead := s.config.SlotLeadTime; lead > 0 && strings.TrimSpace(stringFromAny(task["plan_kind"])) != "" {
		if now.Before(start) && !now.Before(start.Add(-lead)) {
			if !s.hasSlotNotifyKind(taskID, "lead-start") {
				return slotReminderAction{Kind: "lead-start", Phase: "slot-lead", PingCount: 1}, true
			}
			return slotReminderAction{}, false
		}
	}

	slotStats, statsOK := s.slotNotifyStatsFor(taskID, "")
	if !statsOK {
		return slotReminderAction{}, false
	}
	last, hasLast := slotStats.LastSlotAt, !slotStats.LastSlotAt.IsZero()
	pingCount := slotStats.SlotCount

	createdAfterEnd := false
	if created, ok := parseWorkerTime(stringFromAny(task["created_at"])); ok && !created.Before(end) {
		createdAfterEnd = true
	}
	if !now.Before(start) && now.Before(end) {
		if !hasLast {
			return slotReminderAction{Kind: "slot-start", Phase: "slot-start", PingCount: 1}, true
		}
		if now.Sub(last) >= s.config.SlotNagInterval {
			next := pingCount + 1
			return slotReminderAction{Kind: fmt.Sprintf("slot-nag-%d", next), Phase: "slot-nag", PingCount: next}, true
		}
		return slotReminderAction{}, false
	}
	if createdAfterEnd && !now.Before(end) {
		return slotReminderAction{}, false
	}
	if !now.Before(end) && now.Sub(end) < 15*time.Minute {
		if !s.hasSlotNotifyKind(stringFromAny(task["id"]), "slot-end") {
			return slotReminderAction{Kind: "slot-end", Phase: "slot-end", PingCount: 1}, true
		}
		return slotReminderAction{}, false
	}
	if !now.Before(end.Add(15*time.Minute)) && now.Sub(end) < s.config.SlotPostEndWindow {
		if !hasLast || now.Sub(last) >= s.config.SlotPostEndInterval {
			next := pingCount + 1
			return slotReminderAction{Kind: fmt.Sprintf("slot-post-%d", next), Phase: "slot-postend", PingCount: next}, true
		}
	}
	return slotReminderAction{}, false
}

func (s *Service) postSlotReminder(ctx context.Context, task map[string]any, taskMap map[string]map[string]any, action slotReminderAction, now time.Time) bool {
	taskID := stringFromAny(task["id"])
	delivered := false

	if s.recordSlotFeed(ctx, task, action, now) {
		delivered = true
	}

	if targetChannel, rootID := s.slotReminderTarget(task); targetChannel != "" {
		message, props, emojis := s.buildSlotReminderPost(task, taskMap, action)
		post, err := s.postMattermostChannel(ctx, targetChannel, message, rootID, props)
		if err != nil {
			log.Printf("worker slot reminder mm failed task=%s kind=%s: %v", taskID, action.Kind, err)
		} else if postID := strings.TrimSpace(post.ID); postID == "" {
			log.Printf("worker slot reminder returned empty post id task=%s kind=%s", taskID, action.Kind)
		} else {
			delivered = true
			if _, _, err := s.updateTaskCompat(ctx, taskID, map[string]any{
				"slot_card_post_id":    postID,
				"slot_card_channel_id": firstString(post.ChannelID, targetChannel),
				"slot_card_phase":      action.Kind,
				"slot_card_posted_at":  now.UTC().Format(time.RFC3339),
			}); err != nil {
				log.Printf("worker slot reminder patch failed task=%s kind=%s: %v", taskID, action.Kind, err)
			}
			for _, emoji := range emojis {
				if err := s.addMattermostReaction(ctx, postID, emoji); err != nil {
					log.Printf("worker slot reminder seed reaction failed task=%s post=%s emoji=%s: %v", taskID, postID, emoji, err)
				}
			}
		}
	}
	if !delivered {
		return false
	}

	if err := s.recordSlotNotify(taskID, action.Kind, strings.Join(normalizeWorkerUsernames(anyStrings(task["assignees"])), ","), now); err != nil {
		log.Printf("worker slot reminder notify record failed task=%s kind=%s: %v", taskID, action.Kind, err)
	}
	return true
}

func slotFeedKindForPhase(phase string) string {
	switch phase {
	case "slot-lead":
		return feedPlanSlotSoon
	case "slot-start":
		return feedPlanSlotStart
	case "slot-end":
		return feedPlanSlotDue
	case "slot-postend":
		return feedPlanSlotOverdue
	default:
		return ""
	}
}

func (s *Service) recordSlotFeed(ctx context.Context, task map[string]any, action slotReminderAction, now time.Time) bool {
	if s.feed == nil {
		return false
	}
	if strings.TrimSpace(stringFromAny(task["plan_kind"])) == "" {
		return false
	}
	kind := slotFeedKindForPhase(action.Phase)
	if kind == "" {
		return false
	}
	taskID := stringFromAny(task["id"])
	if taskID == "" {
		return false
	}
	feedMarker := "feed-" + action.Phase
	if s.hasSlotNotifyKind(taskID, feedMarker) {
		return false
	}
	assignees := normalizeWorkerUsernames(anyStrings(task["assignees"]))
	if len(assignees) == 0 {
		if a := normalizeUsername(stringFromAny(task["assignee"])); a != "" {
			assignees = []string{a}
		}
	}
	if len(assignees) == 0 {
		return false
	}
	title := truncateWorkerText(stripLeadingBracket(firstString(stringFromAny(task["title"]), stringFromAny(task["message"]))), 80)
	if title == "" {
		title = "计划任务"
	}
	start, _ := parseWorkerTime(stringFromAny(task["slot_start"]))
	end, _ := parseWorkerTime(stringFromAny(task["slot_end"]))

	startHM, endHM := formatSlotHM(start), formatSlotHM(end)
	day := now.In(workerLocalTimeLocation()).Format("2006-01-02")
	pushTitle, pushBody, highPriority := slotFeedPush(kind, title, slotHoursLabel(task))
	s.recordFeed(ctx, FeedNotification{
		Recipients: assignees,
		Kind:       kind,
		Title:      feedTitleKey(kind),
		RefType:    "task",
		RefID:      taskID,
		Payload: map[string]any{
			"task_id": taskID, "task_title": title,
			"slot_start": startHM, "slot_end": endHM,
			"estimate_hours": numFromAny(task["estimate_hours"]),
			"url":            taskFeedURL(taskID),
		},
		DedupeKey: kind + ":" + taskID + ":" + day,
		Push: &PushPayload{
			Title:        pushTitle,
			Body:         pushBody,
			Kind:         kind,
			Tag:          kind + "-" + taskID + "-" + day,
			Sound:        "default",
			HighPriority: highPriority,
			Data:         map[string]any{"task_id": taskID, "kind": kind, "url": taskFeedURL(taskID)},
		},
	})
	if err := s.recordSlotNotify(taskID, feedMarker, strings.Join(assignees, ","), now); err != nil {
		log.Printf("worker slot feed marker record failed task=%s marker=%s: %v", taskID, feedMarker, err)
	}
	return true
}

func slotFeedPush(kind, title, hoursLabel string) (string, string, bool) {
	switch kind {
	case feedPlanSlotSoon:
		return "快到了，准备一下", title + hoursLabel, false
	case feedPlanSlotStart:
		return "该做这件事了", title + hoursLabel, false
	case feedPlanSlotDue:
		return "到点了，请汇报进展", title + hoursLabel, false
	case feedPlanSlotOverdue:
		return "还没完成，去处理", title + "：已完成 / 明天继续 / 改期", true
	default:
		return "计划提醒", title, false
	}
}

func slotHoursLabel(task map[string]any) string {
	if hours := numFromAny(task["estimate_hours"]); hours > 0 {
		return "（预计 " + trimNum(hours) + "H）"
	}
	return ""
}

func (s *Service) slotReminderTarget(task map[string]any) (string, string) {
	if channelID := strings.TrimSpace(stringFromAny(task["daily_plan_public_channel_id"])); channelID != "" {
		return channelID, strings.TrimSpace(firstString(stringFromAny(task["daily_plan_thread_post_id"]), stringFromAny(task["daily_plan_public_post_id"])))
	}
	if channelID := strings.TrimSpace(s.projectChannelID()); channelID != "" {
		return channelID, ""
	}
	return strings.TrimSpace(stringFromAny(task["source_channel_id"])), ""
}

func (s *Service) projectChannelID() string {
	if channelID := strings.TrimSpace(s.config.ProjectChannelID); channelID != "" {
		return channelID
	}
	if s.db != nil {
		var raw string
		err := s.db.QueryRowContext(context.Background(), `SELECT value::text FROM settings WHERE key = 'channels'`).Scan(&raw)
		if err == nil {
			settings := map[string]any{}
			if json.Unmarshal([]byte(raw), &settings) == nil {
				if channelID := strings.TrimSpace(stringFromAny(settings["projects"])); channelID != "" {
					return channelID
				}
			}
		}
		err = s.db.QueryRowContext(context.Background(), `SELECT value::text FROM settings WHERE key = 'admin.settings'`).Scan(&raw)
		if err == nil {
			settings := map[string]any{}
			if json.Unmarshal([]byte(raw), &settings) == nil {
				channels := mapFromAny(settings["channels"])
				if channelID := strings.TrimSpace(stringFromAny(channels["projects"])); channelID != "" {
					return channelID
				}
			}
		}
	}
	settingsFile := strings.TrimSpace(s.config.SettingsFile)
	if settingsFile == "" {
		return ""
	}
	body, err := os.ReadFile(settingsFile)
	if err != nil {
		return ""
	}
	var settings map[string]any
	if err := json.Unmarshal(body, &settings); err != nil {
		return ""
	}
	channels := mapFromAny(settings["channels"])
	return strings.TrimSpace(stringFromAny(channels["projects"]))
}

func (s *Service) buildSlotReminderPost(task map[string]any, taskMap map[string]map[string]any, action slotReminderAction) (string, map[string]any, []string) {
	owner := firstString(normalizeUsername(firstString(anyStrings(task["assignees"])...)), normalizeUsername(stringFromAny(task["assignee"])))
	if owner == "" {
		owner = "未指派"
	}
	projectName := s.slotProjectName(task, taskMap)

	bodyLine := strings.TrimSpace(stringFromAny(task["message"]))
	bodyLine = stripLeadingBracket(bodyLine)
	statusLine := slotStatusLine(action)
	lines := []string{
		"**@" + owner + "**",
		"项目：" + projectName,
	}
	if hoursLabel := slotHoursLabel(task); hoursLabel != "" {
		lines = append(lines, "预计投入："+strings.Trim(hoursLabel, "（）"))
	}
	lines = append(lines,
		"本项："+truncateWorkerText(bodyLine, 200),
		statusLine,
		"",
		"仍可打字汇报；与点 emoji 等价。",
	)
	body := strings.Join(lines, "\n")
	phaseTitle, color, emojis := slotPhaseStyle(action.Phase)
	attachment := map[string]any{
		"color":  color,
		"title":  phaseTitle,
		"text":   body,
		"footer": "@" + owner,
	}
	props := map[string]any{
		"attachments": []map[string]any{attachment},
		"jclaw_task": map[string]any{
			"task_id":       stringFromAny(task["id"]),
			"phase":         action.Phase,
			"kind":          action.Kind,
			"expected_user": owner,
		},
	}
	message := "@" + owner + " · " + projectName + " · 计划进度确认"
	return message, props, emojis
}

func slotStatusLine(action slotReminderAction) string {
	switch action.Phase {
	case "slot-lead":
		return "快到这件事了，请做好准备。"
	case "slot-start":
		return "该做这件事了，完成后请汇报。"
	case "slot-end":
		return "到点了，请汇报当前进展。"
	case "slot-postend":
		return "这件事还没完成，去处理：已完成 / 明天继续 / 改期。"
	default:
		if action.PingCount <= 1 {
			return "第 1 次追问，进展如何？"
		}
		return fmt.Sprintf("第 %d 次追问，较长时间无回复。", action.PingCount)
	}
}

func slotPhaseStyle(phase string) (string, string, []string) {
	switch phase {
	case "slot-lead":
		return "🕙 即将开始", "#6366f1", []string{"white_check_mark", "hourglass_flowing_sand", "construction", "fast_forward", "x"}
	case "slot-start":
		return "🔵 该开始了", "#3b82f6", []string{"white_check_mark", "hourglass_flowing_sand", "construction", "fast_forward", "x"}
	case "slot-end":
		return "🟢 该收尾了", "#10b981", []string{"white_check_mark", "hourglass_flowing_sand", "construction", "fast_forward", "x"}
	case "slot-postend":
		return "🔴 超时未完成", "#ef4444", []string{"white_check_mark", "hourglass_flowing_sand", "construction", "fast_forward", "x"}
	default:
		return "🟠 进度追问", "#f59e0b", []string{"white_check_mark", "hourglass_flowing_sand", "construction", "fast_forward", "x"}
	}
}

func (s *Service) slotProjectName(task map[string]any, taskMap map[string]map[string]any) string {
	for _, key := range []string{"parent_id", "parent_milestone_id", "root_id"} {
		parent := taskMap[stringFromAny(task[key])]
		if parent == nil {
			continue
		}
		if name := firstString(stringFromAny(parent["short_name"]), stringFromAny(parent["title"]), stringFromAny(parent["message"])); name != "" {
			return truncateWorkerText(stripLeadingBracket(name), 60)
		}
	}

	if strings.TrimSpace(stringFromAny(task["plan_kind"])) != "" {
		if name := firstString(stringFromAny(task["short_name"]), stringFromAny(task["title"]), stringFromAny(task["message"])); name != "" {
			return truncateWorkerText(stripLeadingBracket(name), 60)
		}
	}
	return "未知项目"
}

func isHistoricalPlannerBackfill(task map[string]any, now time.Time) bool {
	if boolFromAny(task["automation_suppressed"]) || boolFromAny(task["planner_backfill"]) {
		return true
	}
	if strings.TrimSpace(stringFromAny(task["generated_by"])) != "daily-jit" {
		return false
	}
	created, okCreated := parseWorkerTime(stringFromAny(task["created_at"]))
	end, okEnd := parseWorkerTime(stringFromAny(task["slot_end"]))
	return okCreated && okEnd && created.After(end) && end.Before(now)
}

func formatSlotHM(ts time.Time) string {
	if ts.IsZero() {
		return "--:--"
	}
	loc := workerLocalTimeLocation()
	return ts.In(loc).Format("15:04")
}

func workerLocalTimeLocation() *time.Location {
	for _, name := range []string{"Asia/Tokyo", "Asia/Shanghai"} {
		if loc, err := time.LoadLocation(name); err == nil {
			return loc
		}
	}
	return time.Local
}

func stripLeadingBracket(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "[") {
		if idx := strings.Index(value, "]"); idx >= 0 && idx+1 < len(value) {
			return strings.TrimSpace(value[idx+1:])
		}
	}
	return value
}

func (s *Service) notificationFile() string {
	if file := strings.TrimSpace(s.config.NotificationsFile); file != "" {
		return file
	}
	if harnessDir := strings.TrimSpace(s.config.HarnessDir); harnessDir != "" {
		return filepath.Join(harnessDir, "data", "notifications.jsonl")
	}
	return ""
}

func (s *Service) readNotificationRows() []map[string]any {
	if s.notifications != nil {
		rows, err := s.notifications.List(context.Background())
		if err == nil {
			return rows
		}
		return nil
	}
	rows, err := readWorkerJSONL(s.notificationFile())
	if err != nil {
		return nil
	}
	return rows
}

func (s *Service) hasSlotNotifyKind(taskID string, kind string) bool {
	stats, ok := s.slotNotifyStatsFor(taskID, kind)
	return !ok || stats.HasKind
}

func (s *Service) recordSlotNotify(taskID string, kind string, target string, now time.Time) error {
	row := map[string]any{
		"task_id": taskID,
		"kind":    kind,
		"at":      now.UTC().Format(time.RFC3339),
		"target":  target,
		"source":  "go-worker-slot-reminder",
	}
	if s.notifications != nil {
		return s.notifications.Append(context.Background(), row)
	}
	return appendJSONL(s.notificationFile(), row)
}
