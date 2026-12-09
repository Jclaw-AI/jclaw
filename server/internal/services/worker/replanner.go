package worker

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"time"
)

const replannerStaleGrace = 15 * time.Minute

type replanChange struct {
	TaskID    string
	Message   string
	OldLabel  string
	Action    string
	Assignees []string
	RootID    string
	ChannelID string
}

type replanGroup struct {
	ChannelID string
	Changes   []replanChange
}

type replanSlot struct {
	Start time.Time
	End   time.Time
}

func (s *Service) runReplannerIfDue(ctx context.Context, now time.Time) error {
	if !s.config.ReplannerEnabled {
		return nil
	}
	interval := s.config.ReplannerInterval
	if interval <= 0 {
		interval = 2 * time.Hour
	}
	s.replannerMu.Lock()
	if !s.replannerLast.IsZero() && now.Sub(s.replannerLast) < interval {
		s.replannerMu.Unlock()
		return nil
	}
	s.replannerLast = now
	s.replannerMu.Unlock()
	return s.dispatchReplanner(ctx, now)
}

func (s *Service) dispatchReplanner(ctx context.Context, now time.Time) error {
	if !s.config.ReplannerEnabled {
		return nil
	}
	if s.config.ReplannerSkipWeekend && isWorkerWeekend(now, workerLocalTimeLocation()) {
		return nil
	}
	tasks, err := s.legacyTaskSnapshot()
	if err != nil {
		return err
	}
	taskMap := map[string]map[string]any{}
	allOpen := []map[string]any{}
	for _, task := range tasks {
		id := strings.TrimSpace(stringFromAny(task["id"]))
		if id != "" {
			taskMap[id] = task
		}
		if strings.EqualFold(stringFromAny(task["status"]), "open") && !hardDeletedTask(task) {
			allOpen = append(allOpen, task)
		}
	}
	activeRescheduleKeys := map[string]struct{}{}
	for _, task := range allOpen {
		if !strings.EqualFold(stringFromAny(task["reason"]), "replanner-rescheduled") {
			continue
		}
		owner := firstReplanOwner(task, nil)
		rootID := replannerRootID(task)
		if owner == "" || rootID == "" {
			continue
		}
		dateKey := replannerLocalDateKey(firstReplanTime(task["slot_start"], task["created_at"], now), replannerLocationForUser(owner))
		activeRescheduleKeys[replannerPlannedKey(rootID, owner, dateKey)] = struct{}{}
	}

	groups := map[string]*replanGroup{}
	changes := 0
	for _, task := range allOpen {
		if !boolFromAny(task["is_grandchild"]) {
			continue
		}
		end, okEnd := parseWorkerTime(stringFromAny(task["slot_end"]))
		if !okEnd || now.Sub(end) <= replannerStaleGrace {
			continue
		}
		if isHistoricalPlannerBackfill(task, now) {
			continue
		}
		parent := taskMap[stringFromAny(task["parent_id"])]
		owner := firstReplanOwner(task, parent)
		rootID := replannerRootID(task)
		if rootID == "" {
			rootID = stringFromAny(task["parent_id"])
		}
		action := ""
		if owner == "" {
			action = "缺 owner，保持超期"
		} else {
			action = s.replanOneSlot(ctx, task, parent, owner, rootID, allOpen, activeRescheduleKeys, now)
		}
		change := replanChange{
			TaskID:    stringFromAny(task["id"]),
			Message:   truncateWorkerText(stripLeadingBracket(stringFromAny(task["message"])), 80),
			OldLabel:  firstString(leadingBracketLabel(stringFromAny(task["message"])), "—"),
			Action:    action,
			Assignees: normalizeWorkerUsernames(anyStrings(task["assignees"])),
			RootID:    rootID,
			ChannelID: stringFromAny(task["source_channel_id"]),
		}
		groupKey := firstString(rootID, change.ChannelID, "default")
		group := groups[groupKey]
		if group == nil {
			group = &replanGroup{ChannelID: change.ChannelID}
			groups[groupKey] = group
		}
		group.Changes = append(group.Changes, change)
		changes++
	}

	for rootID, group := range groups {
		projectName := "项目"
		if root := taskMap[rootID]; root != nil {
			projectName = truncateWorkerText(stripLeadingBracket(firstString(stringFromAny(root["short_name"]), stringFromAny(root["title"]), stringFromAny(root["message"]))), 40)
		}
		message, props := buildReplanReportPost(group.Changes, projectName, now)
		if message == "" {
			continue
		}
		targetChannel := firstString(s.projectChannelID(), group.ChannelID)
		if targetChannel == "" {
			continue
		}
		if _, err := s.postMattermostChannel(ctx, targetChannel, message, "", props); err != nil {
			log.Printf("worker replanner report failed root=%s: %v", rootID, err)
		}
	}
	if changes > 0 {
		log.Printf("worker replanner processed %d stale slots", changes)
	}
	return nil
}

func (s *Service) replanOneSlot(ctx context.Context, task map[string]any, parent map[string]any, owner string, rootID string, allOpen []map[string]any, activeKeys map[string]struct{}, now time.Time) string {
	loc := replannerLocationForUser(owner)
	dateKey := replannerLocalDateKey(now, loc)
	todayKey := replannerPlannedKey(rootID, owner, dateKey)
	if existing := findExistingReplannedSlot(allOpen, rootID, owner, dateKey, stringFromAny(task["id"]), now); existing != nil {
		_, _, _ = s.updateTaskCompat(ctx, stringFromAny(task["id"]), map[string]any{"status": "rescheduled", "note": "replanner: duplicate reschedule skipped"})
		return "已存在同源顺延片 `" + shortTaskID(stringFromAny(existing["id"])) + "`，跳过重复生成"
	}
	if _, ok := activeKeys[todayKey]; ok {
		_, _, _ = s.updateTaskCompat(ctx, stringFromAny(task["id"]), map[string]any{"status": "rescheduled", "note": "replanner: duplicate reschedule skipped"})
		return "本轮已生成同源顺延片，跳过重复生成"
	}
	parentDue := firstString(stringFromAny(parent["due_at"]), stringFromAny(task["due_at"]))
	existingSlots := sameParentSlots(allOpen, stringFromAny(task["parent_id"]))
	nextSlot, ok := nextReplanFreeSlot(owner, now, parentDue, existingSlots)
	if !ok {
		return "无合适空闲时间片，保持超期"
	}
	nextDateKey := replannerLocalDateKey(nextSlot.Start, loc)
	nextKey := replannerPlannedKey(rootID, owner, nextDateKey)
	if existing := findExistingReplannedSlot(allOpen, rootID, owner, nextDateKey, stringFromAny(task["id"]), now); existing != nil {
		_, _, _ = s.updateTaskCompat(ctx, stringFromAny(task["id"]), map[string]any{"status": "rescheduled", "note": "replanner: duplicate reschedule skipped"})
		return "已存在同源顺延片 `" + shortTaskID(stringFromAny(existing["id"])) + "`，跳过重复生成"
	}
	if _, ok := activeKeys[nextKey]; ok {
		_, _, _ = s.updateTaskCompat(ctx, stringFromAny(task["id"]), map[string]any{"status": "rescheduled", "note": "replanner: duplicate reschedule skipped"})
		return "本轮已生成同源顺延片，跳过重复生成"
	}

	_, _, _ = s.updateTaskCompat(ctx, stringFromAny(task["id"]), map[string]any{
		"status": "rescheduled",
		"note":   "replanner: slot expired without feedback",
	})
	newTask := cloneMap(task)
	newID := newTaskID()
	label := formatReplanSlotLabel(nextSlot, loc)
	newTask["id"] = newID
	newTask["status"] = "open"
	newTask["message"] = replaceLeadingSlotLabel(stringFromAny(task["message"]), label)
	newTask["score"] = 80
	newTask["reason"] = "replanner-rescheduled"
	newTask["reschedule_root_id"] = rootID
	newTask["slot_start"] = nextSlot.Start.UTC().Format(time.RFC3339)
	newTask["slot_end"] = nextSlot.End.UTC().Format(time.RFC3339)
	newTask["due_at"] = nextSlot.End.UTC().Format(time.RFC3339)
	newTask["rescheduled_from"] = stringFromAny(task["id"])
	newTask["is_grandchild"] = true
	newTask["created_at"] = now.UTC().Format(time.RFC3339)
	newTask["last_update_at"] = now.UTC().Format(time.RFC3339)
	delete(newTask, "slot_card_post_id")
	delete(newTask, "slot_card_channel_id")
	delete(newTask, "slot_card_phase")
	delete(newTask, "slot_card_posted_at")
	if err := s.appendLegacyTaskCreate(ctx, newTask); err != nil {
		log.Printf("worker replanner create failed task=%s: %v", stringFromAny(task["id"]), err)
		return "顺延任务创建失败，保持超期"
	}
	activeKeys[nextKey] = struct{}{}
	return "顺延 → " + label + " (new `" + shortTaskID(newID) + "`)"
}

func (s *Service) appendLegacyTaskCreate(ctx context.Context, record map[string]any) error {
	if s.db != nil {
		return s.createTaskFromLegacyRecord(ctx, record)
	}
	file := strings.TrimSpace(s.config.LegacyTasksFile)
	if file == "" && strings.HasSuffix(strings.ToLower(strings.TrimSpace(s.config.TasksFile)), ".jsonl") {
		file = strings.TrimSpace(s.config.TasksFile)
	}
	if file == "" {
		file = replannerLegacyTaskFile(s.config)
	}
	if file != "" {
		return appendJSONL(file, record)
	}
	return s.createTaskFromLegacyRecord(ctx, record)
}

func (s *Service) createTaskFromLegacyRecord(ctx context.Context, record map[string]any) error {
	assignees := normalizeWorkerUsernames(anyStrings(record["assignees"]))
	createdAt, _ := parseWorkerTime(stringFromAny(record["created_at"]))
	updatedAt, _ := parseWorkerTime(stringFromAny(record["last_update_at"]))
	task := TaskRecord{
		ID:          stringFromAny(record["id"]),
		Title:       firstString(stringFromAny(record["message"]), stringFromAny(record["title"])),
		Description: stringFromAny(record["details"]),
		Status:      firstString(stringFromAny(record["status"]), "open"),
		Priority:    firstString(stringFromAny(record["priority"]), "normal"),
		Assignee:    anyFirstString(assignees),
		Creator:     firstString(stringFromAny(record["creator_username"]), stringFromAny(record["created_by"]), stringFromAny(record["creator"])),
		DueAt:       stringFromAny(record["due_at"]),
		Metadata:    cloneMap(record),
		CreatedAt:   createdAt,
		UpdatedAt:   updatedAt,
	}
	_, err := s.createTaskWithVoiceReminders(ctx, task)
	return err
}

func buildReplanReportPost(changes []replanChange, projectName string, now time.Time) (string, map[string]any) {
	if len(changes) == 0 {
		return "", nil
	}
	hm := now.In(workerLocalTimeLocation()).Format("15:04")
	lines := []string{
		"【" + firstString(projectName, "项目") + " · 计划重排】 · " + hm,
		"______________________________",
		"",
		"触发：时间片到期未汇报，或被标记卡住/延期。系统已自动调整。",
		"",
		fmt.Sprintf("_共调整 **%d** 项。如需人工干预，回复 `@jclaw 项目 %s` 查看最新状态。_", len(changes), firstString(projectName, "")),
	}
	attachments := []map[string]any{}
	for i, change := range changes {
		if i >= 12 {
			break
		}
		who := "—"
		if len(change.Assignees) > 0 {
			prefixed := make([]string, 0, len(change.Assignees))
			for _, assignee := range change.Assignees {
				prefixed = append(prefixed, "@"+assignee)
			}
			who = strings.Join(prefixed, " ")
		}
		attachments = append(attachments, map[string]any{
			"color": "#f59e0b",
			"title": "重排 · " + who,
			"text": strings.Join([]string{
				truncateWorkerText(change.Message, 50) + " `" + shortTaskID(change.TaskID) + "`",
				"原时间片：" + firstString(change.OldLabel, "—"),
				"处理：" + change.Action,
			}, "\n"),
		})
	}
	if len(changes) > len(attachments) {
		attachments = append(attachments, map[string]any{
			"color": "#f59e0b",
			"title": "更多调整",
			"text":  fmt.Sprintf("另 %d 项，回复查看项目状态。", len(changes)-len(attachments)),
		})
	}
	return strings.Join(lines, "\n"), map[string]any{"attachments": attachments}
}

func replannerRootID(task map[string]any) string {
	return firstString(
		stringFromAny(task["reschedule_root_id"]),
		stringFromAny(task["carried_from_task_id"]),
		stringFromAny(task["parent_milestone_id"]),
		stringFromAny(task["parent_id"]),
		stringFromAny(task["root_id"]),
		stringFromAny(task["id"]),
	)
}

func firstReplanOwner(task map[string]any, parent map[string]any) string {
	return firstString(
		normalizeUsername(firstString(anyStrings(task["assignees"])...)),
		normalizeUsername(stringFromAny(task["assignee"])),
		normalizeUsername(firstString(anyStrings(parent["assignees"])...)),
		normalizeUsername(stringFromAny(parent["assignee"])),
	)
}

func sameParentSlots(tasks []map[string]any, parentID string) []map[string]any {
	out := []map[string]any{}
	for _, task := range tasks {
		if stringFromAny(task["parent_id"]) == parentID {
			out = append(out, task)
		}
	}
	return out
}

func findExistingReplannedSlot(tasks []map[string]any, rootID string, owner string, dateKey string, excludeTaskID string, now time.Time) map[string]any {
	owner = normalizeUsername(owner)
	for _, task := range tasks {
		if stringFromAny(task["id"]) == excludeTaskID {
			continue
		}
		if !strings.EqualFold(stringFromAny(task["status"]), "open") || !strings.EqualFold(stringFromAny(task["reason"]), "replanner-rescheduled") {
			continue
		}
		if replannerRootID(task) != rootID || firstReplanOwner(task, nil) != owner {
			continue
		}
		if replannerLocalDateKey(firstReplanTime(task["slot_start"], task["created_at"], now), replannerLocationForUser(owner)) == dateKey {
			return task
		}
	}
	return nil
}

func nextReplanFreeSlot(owner string, after time.Time, dueISO string, existingSlots []map[string]any) (replanSlot, bool) {
	loc := replannerLocationForUser(owner)
	due, okDue := parseWorkerTime(dueISO)
	if !okDue || !due.After(after) {
		due = after.Add(7 * 24 * time.Hour)
	}
	for day := 0; day < 14; day++ {
		base := after.In(loc).AddDate(0, 0, day)
		if isWorkerWeekend(base, loc) {
			continue
		}
		for _, slot := range standardReplanSlotsForDate(base, loc) {
			if !slot.Start.After(after) || slot.Start.After(due) {
				continue
			}
			if !replanSlotConflicts(owner, slot, existingSlots) {
				return slot, true
			}
		}
	}
	return replanSlot{}, false
}

func standardReplanSlotsForDate(base time.Time, loc *time.Location) []replanSlot {
	workStart, workEnd, lunchStart, lunchEnd := 10, 19, 12, 13
	if loc.String() == "Asia/Shanghai" {
		workStart, workEnd = 9, 18
	}
	lunchHours := lunchEnd - lunchStart
	secondStart := workStart + 2
	secondEnd := secondStart + 2
	if secondStart <= lunchStart && secondStart+2 > lunchStart {
		secondEnd += lunchHours
	}
	templates := [][2]int{{workStart, workStart + 2}, {secondStart, secondEnd}, {secondEnd, secondEnd + 2}, {secondEnd + 2, workEnd}}
	out := []replanSlot{}
	local := base.In(loc)
	for _, tpl := range templates {
		if tpl[1] <= tpl[0] || tpl[1] > workEnd {
			continue
		}
		start := time.Date(local.Year(), local.Month(), local.Day(), tpl[0], 0, 0, 0, loc)
		end := time.Date(local.Year(), local.Month(), local.Day(), tpl[1], 0, 0, 0, loc)
		if end.After(start) {
			out = append(out, replanSlot{Start: start.UTC(), End: end.UTC()})
		}
	}
	return out
}

func replanSlotConflicts(owner string, slot replanSlot, existingSlots []map[string]any) bool {
	owner = normalizeUsername(owner)
	for _, existing := range existingSlots {
		if firstReplanOwner(existing, nil) != owner {
			continue
		}
		start, okStart := parseWorkerTime(stringFromAny(existing["slot_start"]))
		end, okEnd := parseWorkerTime(stringFromAny(existing["slot_end"]))
		if !okStart || !okEnd {
			continue
		}
		if end.After(slot.Start) && start.Before(slot.End) {
			return true
		}
	}
	return false
}

func replannerLocationForUser(username string) *time.Location {
	for _, name := range []string{"Asia/Tokyo", "Asia/Shanghai"} {
		if loc, err := time.LoadLocation(name); err == nil {
			return loc
		}
	}
	return time.Local
}

func replannerLocalDateKey(ts time.Time, loc *time.Location) string {
	return ts.In(loc).Format("2006-01-02")
}

func replannerPlannedKey(rootID string, owner string, dateKey string) string {
	return rootID + "::" + normalizeUsername(owner) + "::" + dateKey
}

func firstReplanTime(values ...any) time.Time {
	for _, value := range values {
		if ts, ok := parseWorkerTime(stringFromAny(value)); ok {
			return ts
		}
		if ts, ok := value.(time.Time); ok {
			return ts
		}
	}
	return time.Now().UTC()
}

func isWorkerWeekend(ts time.Time, loc *time.Location) bool {
	weekday := ts.In(loc).Weekday()
	return weekday == time.Saturday || weekday == time.Sunday
}

func formatReplanSlotLabel(slot replanSlot, loc *time.Location) string {
	start := slot.Start.In(loc)
	end := slot.End.In(loc)
	return fmt.Sprintf("%d/%d %02d:%02d-%02d:%02d", int(start.Month()), start.Day(), start.Hour(), start.Minute(), end.Hour(), end.Minute())
}

func leadingBracketLabel(value string) string {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "[") {
		return ""
	}
	idx := strings.Index(value, "]")
	if idx <= 0 {
		return ""
	}
	return strings.TrimSpace(value[1:idx])
}

func replaceLeadingSlotLabel(value string, label string) string {
	body := stripLeadingBracket(value)
	if body == "" {
		body = strings.TrimSpace(value)
	}
	return "[" + label + "] " + body
}

func shortTaskID(id string) string {
	id = strings.TrimSpace(id)
	if len([]rune(id)) <= 6 {
		return id
	}
	return string([]rune(id)[:6])
}

func replannerLegacyTaskFile(config Config) string {
	file := strings.TrimSpace(config.LegacyTasksFile)
	if file == "" && strings.HasSuffix(strings.ToLower(strings.TrimSpace(config.TasksFile)), ".jsonl") {
		file = strings.TrimSpace(config.TasksFile)
	}
	if file == "" && strings.TrimSpace(config.HarnessDir) != "" {
		file = filepath.Join(config.HarnessDir, "data", "tasks.jsonl")
	}
	return file
}
