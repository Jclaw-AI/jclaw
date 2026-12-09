package worker

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"
)

type dailyPlannerPolicy struct {
	WorkStart  int
	WorkEnd    int
	LunchStart int
	LunchEnd   int
}

type dailyPlannerSlot struct {
	Start        time.Time
	End          time.Time
	Label        string
	WorkMinutes  int
	BreakMinutes int
	NetWorkHours int
}

type dailyPlannerPoolItem struct {
	Task       map[string]any
	SourceType string
	SourceKey  string
	Title      string
	Details    string
	DueAt      time.Time
	Age        time.Duration
}

type dailyPlannerStep struct {
	Title       string
	Checklist   []string
	Deliverable string
}

type dailyPlannerAssignment struct {
	Item dailyPlannerPoolItem
	Step dailyPlannerStep
}

type DailyPlannerUserResult struct {
	Username          string           `json:"username"`
	Status            string           `json:"status"`
	Date              string           `json:"date"`
	GeneratedSlots    int              `json:"generated_slots"`
	MilestonesPlanned int              `json:"milestones_planned"`
	SkippedReason     string           `json:"skipped_reason,omitempty"`
	Error             string           `json:"error,omitempty"`
	Force             bool             `json:"force,omitempty"`
	Planned           []map[string]any `json:"planned,omitempty"`
}

type DailyPlannerTeamResult struct {
	Date                 string                   `json:"date"`
	Count                int                      `json:"count"`
	Results              []DailyPlannerUserResult `json:"results"`
	SummaryPosted        bool                     `json:"summary_posted"`
	SummaryPostID        string                   `json:"summary_post_id,omitempty"`
	SummaryChannelID     string                   `json:"summary_channel_id,omitempty"`
	SummarySkippedReason string                   `json:"summary_skipped_reason,omitempty"`
}

func (s *Service) runDailyPlannerIfDue(ctx context.Context, now time.Time) error {
	if !s.config.DailyPlannerEnabled {
		return nil
	}
	interval := s.config.DailyPlannerInterval
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	s.dailyPlannerMu.Lock()
	if !s.dailyPlannerLast.IsZero() && now.Sub(s.dailyPlannerLast) < interval {
		s.dailyPlannerMu.Unlock()
		return nil
	}
	s.dailyPlannerLast = now
	s.dailyPlannerMu.Unlock()

	usernames, err := s.dailyPlannerRunUsernames(map[string]any{"all": true})
	if err != nil || len(usernames) == 0 {
		return err
	}
	result, err := s.planDailyPlannerUsers(ctx, usernames, now, false, false)
	if err != nil {
		return err
	}
	if result.Count > 0 {
		log.Printf("worker daily planner processed %d users, summary_posted=%v", result.Count, result.SummaryPosted)
	}
	return nil
}

func (s *Service) planDailyPlannerUsers(ctx context.Context, usernames []string, now time.Time, force bool, manual bool) (DailyPlannerTeamResult, error) {
	normalized := normalizeWorkerUsernames(usernames)
	results := make([]DailyPlannerUserResult, 0, len(normalized))
	for _, username := range normalized {
		result := s.planDailyPlannerUser(ctx, username, now, force, manual)
		results = append(results, result)
	}
	teamResult := DailyPlannerTeamResult{
		Date:    dailyPlannerTeamDateKey(now),
		Count:   len(results),
		Results: results,
	}
	summary := s.publishDailyPlannerTeamSummary(ctx, now, results, force, manual)
	teamResult.SummaryPosted = summary.Posted
	teamResult.SummaryPostID = summary.PostID
	teamResult.SummaryChannelID = summary.ChannelID
	teamResult.SummarySkippedReason = summary.Reason
	return teamResult, nil
}

func (s *Service) planDailyPlannerUser(ctx context.Context, username string, now time.Time, force bool, manual bool) DailyPlannerUserResult {
	username = normalizeUsername(username)
	if username == "" {
		return DailyPlannerUserResult{Status: "failed", Error: "username required"}
	}
	location := s.dailyPlannerLocationForUser(username)
	policy := dailyPlannerPolicyForLocation(location)
	localNow := now.In(location)
	dateKey := localNow.Format("2006-01-02")
	result := DailyPlannerUserResult{
		Username: username,
		Status:   "skipped",
		Date:     dateKey,
		Force:    force,
	}
	makeupWorkday := s.calendarIsMakeupWorkday(ctx, dateKey, countryFromTimezone(location.String()))
	if (!makeupWorkday && dailyPlannerIsWeekend(localNow)) || s.dailyPlannerIsHoliday(ctx, dateKey) {
		result.SkippedReason = "weekend-or-holiday"
		return result
	}
	if !manual && (localNow.Hour() < policy.WorkStart || localNow.Hour() >= policy.WorkEnd) {
		result.SkippedReason = "outside-workday"
		return result
	}

	tasks, err := s.legacyTaskSnapshot()
	if err != nil {
		result.Status = "failed"
		result.Error = err.Error()
		return result
	}
	dayStart, dayEnd := dailyPlannerDayBounds(localNow, location)
	doneTasks := dailyPlannerDoneTasks(tasks)

	if force {
		s.dailyPlannerCancelCurrentSlots(ctx, tasks, username, dayStart, dayEnd, dateKey)
		tasks, err = s.legacyTaskSnapshot()
		if err != nil {
			result.Status = "failed"
			result.Error = err.Error()
			return result
		}
	}

	occupied := s.dailyPlannerCurrentSlots(tasks, username, dayStart, dayEnd)
	openSlots := dailyPlannerGenerateSlots(localNow, location, policy, occupied)
	activeMilestones, _, blockedMilestones, alreadyPlanned := s.dailyPlannerAnalyzeMilestones(tasks, username, dateKey, dayStart, dayEnd, doneTasks)
	pool := s.dailyPlannerBuildPool(tasks, username, localNow, dayStart, dayEnd, doneTasks)

	if len(openSlots) == 0 {
		result.SkippedReason = "already-planned"
		if len(alreadyPlanned) == 0 && len(occupied) == 0 {
			result.SkippedReason = "no-slots-today"
		}
		return result
	}
	if len(pool) == 0 {
		switch {
		case len(blockedMilestones) > 0:
			result.SkippedReason = "blocked-by-dependency"
		case len(activeMilestones) == 0:
			result.SkippedReason = "no-active-work"
		default:
			result.SkippedReason = "no-schedulable-work"
		}
		return result
	}

	assignments := dailyPlannerFallbackAssignments(pool, len(openSlots))
	planned := make([]map[string]any, 0, len(assignments))
	plannedMilestones := map[string]struct{}{}
	retiredSources := map[string]struct{}{}
	for index, slot := range openSlots {
		if index >= len(assignments) {
			break
		}
		assignment := assignments[index]
		created, sourceID, milestoneID, err := s.dailyPlannerCreateSlotTask(ctx, username, slot, assignment, localNow, dateKey)
		if err != nil {
			result.Status = "failed"
			result.Error = err.Error()
			return result
		}
		planned = append(planned, created)
		if milestoneID != "" {
			plannedMilestones[milestoneID] = struct{}{}
		}
		if sourceID != "" && dailyPlannerShouldRetireSource(assignment.Item.SourceType) {
			retiredSources[sourceID] = struct{}{}
		}
	}

	for sourceID := range retiredSources {
		_, _, _ = s.updateTaskCompat(ctx, sourceID, map[string]any{
			"status": "rescheduled",
			"note":   "daily-planner: absorbed into " + dateKey,
		})
	}
	for milestoneID := range plannedMilestones {
		s.dailyPlannerMarkMilestoneGenerated(ctx, tasks, milestoneID, dateKey)
	}

	result.Status = "planned"
	result.GeneratedSlots = len(planned)
	result.MilestonesPlanned = len(plannedMilestones)
	result.Planned = planned

	return result
}

func (s *Service) dailyPlannerSnapshotResults(usernames []string, now time.Time) []DailyPlannerUserResult {
	tasks, err := s.legacyTaskSnapshot()
	if err != nil {
		out := make([]DailyPlannerUserResult, 0, len(usernames))
		for _, username := range normalizeWorkerUsernames(usernames) {
			out = append(out, DailyPlannerUserResult{
				Username: username,
				Status:   "failed",
				Error:    err.Error(),
				Date:     now.Format("2006-01-02"),
			})
		}
		return out
	}
	doneTasks := dailyPlannerDoneTasks(tasks)
	out := make([]DailyPlannerUserResult, 0, len(usernames))
	for _, username := range normalizeWorkerUsernames(usernames) {
		location := s.dailyPlannerLocationForUser(username)
		localNow := now.In(location)
		dateKey := localNow.Format("2006-01-02")
		dayStart, dayEnd := dailyPlannerDayBounds(localNow, location)
		currentSlots := s.dailyPlannerCurrentSlots(tasks, username, dayStart, dayEnd)
		result := DailyPlannerUserResult{
			Username: username,
			Date:     dateKey,
			Status:   "skipped",
		}
		if len(currentSlots) > 0 {
			result.Status = "planned"
			result.GeneratedSlots = len(currentSlots)
			result.Planned = dailyPlannerPlannedItemsFromTasks(currentSlots)
			out = append(out, result)
			continue
		}
		activeMilestones, _, blockedMilestones, alreadyPlanned := s.dailyPlannerAnalyzeMilestones(tasks, username, dateKey, dayStart, dayEnd, doneTasks)
		switch {
		case len(blockedMilestones) > 0:
			result.SkippedReason = "blocked-by-dependency"
		case len(alreadyPlanned) > 0:
			result.SkippedReason = "already-planned"
		case len(activeMilestones) > 0:
			result.SkippedReason = "pending"
		default:
			result.SkippedReason = "no-active-work"
		}
		out = append(out, result)
	}
	return out
}

type dailyPlannerSummaryResult struct {
	Posted    bool
	PostID    string
	ChannelID string
	Reason    string
}

func (s *Service) publishDailyPlannerTeamSummary(ctx context.Context, now time.Time, results []DailyPlannerUserResult, force bool, manual bool) dailyPlannerSummaryResult {
	dateKey := dailyPlannerTeamDateKey(now)
	if !force && s.dailyPlannerSummaryAlreadyPosted(dateKey) {
		return dailyPlannerSummaryResult{Reason: "already-posted"}
	}
	channelID := strings.TrimSpace(s.projectChannelID())
	if channelID == "" {
		return dailyPlannerSummaryResult{Reason: "missing-channel"}
	}
	postedUsers := 0
	for _, result := range results {
		if result.Status == "planned" || result.Status == "skipped" {
			postedUsers++
		}
	}
	if postedUsers == 0 {
		return dailyPlannerSummaryResult{Reason: "no-users"}
	}
	post, err := s.postMattermostChannel(ctx, channelID, dailyPlannerSummaryMessage(dateKey, results, manual), "", nil)
	if err != nil {
		return dailyPlannerSummaryResult{Reason: "summary-post-failed: " + truncateRunes(err.Error(), 160)}
	}
	postID := strings.TrimSpace(post.ID)
	if postID == "" {
		return dailyPlannerSummaryResult{Reason: "summary-post-empty"}
	}
	s.dailyPlannerRecordSummary(dateKey, postID, firstString(post.ChannelID, channelID))
	for _, result := range results {
		for _, item := range result.Planned {
			taskID := stringFromAny(item["grandchild_id"])
			if taskID == "" {
				continue
			}
			_, _, _ = s.updateTaskCompat(ctx, taskID, map[string]any{
				"daily_plan_public_post_id":    postID,
				"daily_plan_thread_post_id":    postID,
				"daily_plan_public_channel_id": firstString(post.ChannelID, channelID),
			})
		}
	}
	return dailyPlannerSummaryResult{
		Posted:    true,
		PostID:    postID,
		ChannelID: firstString(post.ChannelID, channelID),
	}
}

func dailyPlannerSummaryMessage(dateKey string, results []DailyPlannerUserResult, manual bool) string {
	lines := []string{
		dateKey + " 团队今日任务",
		"",
		"| 成员 | 状态 | 今日安排 |",
		"| --- | --- | --- |",
	}
	for _, result := range results {
		status := "待补跑"
		detail := result.SkippedReason
		switch result.Status {
		case "planned":
			status = "已排程"
			parts := make([]string, 0, len(result.Planned))
			for _, item := range result.Planned {
				label := firstString(stringFromAny(item["label"]), stringFromAny(item["display_label"]))
				title := firstString(stringFromAny(item["title"]), stringFromAny(item["message"]))
				parts = append(parts, sanitizePlannerMarkdown(label+" "+title))
			}
			detail = strings.Join(parts, "<br>")
		case "failed":
			status = "失败"
			detail = sanitizePlannerMarkdown(result.Error)
		case "skipped":
			status = "跳过"
			detail = sanitizePlannerMarkdown(result.SkippedReason)
		}
		if strings.TrimSpace(detail) == "" {
			detail = "无"
		}
		lines = append(lines, fmt.Sprintf("| @%s | %s | %s |", result.Username, status, detail))
	}
	if manual {
		lines = append(lines, "", "_本次为手动补跑结果。_")
	}
	return strings.Join(lines, "\n")
}

func dailyPlannerPlannedItemsFromTasks(tasks []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(tasks))
	for _, task := range tasks {
		out = append(out, map[string]any{
			"grandchild_id": stringFromAny(task["id"]),
			"label":         firstString(stringFromAny(task["display_slot_label"]), stringFromAny(task["label"])),
			"display_label": firstString(stringFromAny(task["display_slot_label"]), stringFromAny(task["label"])),
			"title":         stripLeadingBracket(firstString(stringFromAny(task["message"]), stringFromAny(task["title"]))),
			"deliverable":   firstString(stringFromAny(task["details"]), stringFromAny(task["description"])),
			"checklist":     anySlice(task["checklist"]),
			"source_task_id": firstString(
				stringFromAny(task["carried_from_task_id"]),
				stringFromAny(task["parent_milestone_id"]),
				stringFromAny(task["parent_id"]),
			),
			"milestone_id": firstString(stringFromAny(task["parent_milestone_id"]), stringFromAny(task["parent_id"])),
			"channel_id":   stringFromAny(task["source_channel_id"]),
		})
	}
	return out
}

func sanitizePlannerMarkdown(value string) string {
	value = strings.ReplaceAll(strings.TrimSpace(value), "\n", " / ")
	value = strings.ReplaceAll(value, "|", "／")
	return value
}

func (s *Service) dailyPlannerSummaryAlreadyPosted(dateKey string) bool {

	if store, ok := s.notifications.(workerNotificationDedupeStore); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		posted, err := store.HasKindWithAttr(ctx, "daily-planner-team-summary", "date", dateKey)
		return err != nil || posted
	}
	for _, row := range s.readNotificationRows() {
		if stringFromAny(row["kind"]) == "daily-planner-team-summary" && stringFromAny(row["date"]) == dateKey {
			return true
		}
	}
	return false
}

func (s *Service) dailyPlannerRecordSummary(dateKey string, postID string, channelID string) {
	now := time.Now().UTC()
	row := map[string]any{
		"id":         "daily-planner-team-summary-" + dateKey,
		"legacy_key": "daily-planner-team-summary-" + dateKey,
		"kind":       "daily-planner-team-summary",
		"target":     "system",
		"source":     "go-worker-daily-planner",
		"date":       dateKey,
		"post_id":    postID,
		"channel_id": channelID,
		"at":         now.Format(time.RFC3339),
	}
	if s.notifications != nil {
		_ = s.notifications.Append(context.Background(), row)
		return
	}
	_ = appendJSONL(s.notificationFile(), row)
}

func (s *Service) dailyPlannerCreateSlotTask(ctx context.Context, username string, slot dailyPlannerSlot, assignment dailyPlannerAssignment, now time.Time, dateKey string) (map[string]any, string, string, error) {
	source := assignment.Item.Task
	title := strings.TrimSpace(assignment.Step.Title)
	if title == "" {
		title = assignment.Item.Title
	}
	title = truncateRunes(title, 30)
	sourceChannelID := strings.TrimSpace(stringFromAny(source["source_channel_id"]))
	projectChannelID := strings.TrimSpace(s.projectChannelID())
	targetChannelID := firstString(sourceChannelID, projectChannelID)
	sourcePostID := strings.TrimSpace(stringFromAny(source["source_post_id"]))
	if targetChannelID != sourceChannelID {
		sourcePostID = ""
	}
	parentMilestoneID := firstString(
		stringFromAny(source["parent_milestone_id"]),
		stringFromAny(source["parent_id"]),
	)
	if boolFromAny(source["is_milestone"]) {
		parentMilestoneID = stringFromAny(source["id"])
	}
	rootID := firstString(
		stringFromAny(source["root_id"]),
		parentMilestoneID,
		stringFromAny(source["id"]),
	)
	message := "[" + slot.Label + "] " + title
	metadata := map[string]any{
		"source_channel_id":          targetChannelID,
		"source_post_id":             sourcePostID,
		"channel_name":               stringFromAny(source["channel_name"]),
		"published_channel_id":       targetChannelID,
		"original_source_channel_id": sourceChannelID,
		"original_source_post_id":    stringFromAny(source["source_post_id"]),
		"original_channel_name":      stringFromAny(source["channel_name"]),
		"parent_id":                  parentMilestoneID,
		"parent_milestone_id":        parentMilestoneID,
		"root_id":                    rootID,
		"assignees":                  []string{username},
		"message":                    message,
		"details":                    assignment.Step.Deliverable,
		"checklist":                  assignment.Step.Checklist,
		"display_slot_label":         slot.Label,
		"reason":                     dailyPlannerSlotReason(assignment.Item.SourceType),
		"source_type":                assignment.Item.SourceType,
		"carried_from_task_id":       dailyPlannerCarrySourceID(assignment.Item),
		"slot_start":                 slot.Start.UTC().Format(time.RFC3339),
		"slot_end":                   slot.End.UTC().Format(time.RFC3339),
		"planner_generated_at":       now.UTC().Format(time.RFC3339),
		"planner_backfill":           slot.End.Before(now),
		"automation_suppressed":      slot.End.Before(now),
		"work_minutes":               slot.WorkMinutes,
		"break_minutes":              slot.BreakMinutes,
		"net_work_hours":             slot.NetWorkHours,
		"slot_index":                 len(assignment.Step.Checklist),
		"is_grandchild":              true,
		"generated_by":               "daily-jit",
		"original_text":              message,
		"authoritative_body":         message,
	}
	task := TaskRecord{
		Title:       message,
		Description: assignment.Step.Deliverable,
		Status:      "open",
		Priority:    firstString(stringFromAny(source["priority"]), "normal"),
		Assignee:    username,
		Creator:     "daily-planner",
		DueAt:       slot.End.UTC().Format(time.RFC3339),
		Metadata:    metadata,
	}
	created, _, err := s.createTaskDeduped(ctx, task)
	if err != nil {
		return nil, "", "", err
	}
	legacy := taskRecordAsLegacy(created)
	legacy["checklist"] = assignment.Step.Checklist
	legacy["label"] = slot.Label
	legacy["display_label"] = slot.Label
	return map[string]any{
		"grandchild_id":  legacy["id"],
		"label":          slot.Label,
		"display_label":  slot.Label,
		"title":          title,
		"deliverable":    assignment.Step.Deliverable,
		"checklist":      assignment.Step.Checklist,
		"source_task_id": stringFromAny(source["id"]),
		"milestone_id":   parentMilestoneID,
		"channel_id":     targetChannelID,
	}, stringFromAny(source["id"]), parentMilestoneID, nil
}

func dailyPlannerSlotReason(sourceType string) string {
	if sourceType == "carryover-slot" {
		return "daily-planner-carryover"
	}
	return "daily-planner-slot"
}

func dailyPlannerCarrySourceID(item dailyPlannerPoolItem) string {
	if item.SourceType == "carryover-slot" || item.SourceType == "rescheduled-slot" || item.SourceType == "invalid-current-slot" {
		return stringFromAny(item.Task["id"])
	}
	return ""
}

func dailyPlannerShouldRetireSource(sourceType string) bool {
	switch sourceType {
	case "carryover-slot", "rescheduled-slot", "invalid-current-slot":
		return true
	default:
		return false
	}
}

func (s *Service) dailyPlannerMarkMilestoneGenerated(ctx context.Context, tasks []map[string]any, milestoneID string, dateKey string) {
	for _, task := range tasks {
		if stringFromAny(task["id"]) != milestoneID {
			continue
		}
		values := anyStrings(task["daily_plan_generated_for"])
		for _, value := range values {
			if value == dateKey {
				return
			}
		}
		values = append(values, dateKey)
		_, _, _ = s.updateTaskCompat(ctx, milestoneID, map[string]any{
			"daily_plan_generated_for": values,
			"note":                     "daily-planner: planned slots for " + dateKey,
		})
		return
	}
}

func (s *Service) dailyPlannerCancelCurrentSlots(ctx context.Context, tasks []map[string]any, username string, dayStart time.Time, dayEnd time.Time, dateKey string) {
	for _, task := range tasks {
		if !dailyPlannerTaskInDay(task, username, dayStart, dayEnd) {
			continue
		}
		if !dailyPlannerManagedSlot(task) || !strings.EqualFold(stringFromAny(task["status"]), "open") {
			continue
		}
		_, _, _ = s.updateTaskCompat(ctx, stringFromAny(task["id"]), map[string]any{
			"status": "cancelled",
			"note":   "daily-planner: superseded by force rerun for " + dateKey,
		})
	}
}

func (s *Service) dailyPlannerAnalyzeMilestones(tasks []map[string]any, username string, dateKey string, dayStart time.Time, dayEnd time.Time, doneTasks map[string]struct{}) ([]map[string]any, []map[string]any, []map[string]any, []map[string]any) {
	active := []map[string]any{}
	eligible := []map[string]any{}
	blocked := []map[string]any{}
	alreadyPlanned := []map[string]any{}
	for _, task := range tasks {
		if hardDeletedTask(task) || !boolFromAny(task["is_milestone"]) || !strings.EqualFold(stringFromAny(task["status"]), "open") || !taskHasUser(task, username) {
			continue
		}
		if !milestoneActiveToday(task, dayStart, dayEnd) {
			continue
		}
		compact := compactDailyPlanMilestone(task)
		active = append(active, compact)
		if milestoneBlocked(task, doneTasks) {
			blocked = append(blocked, compact)
			continue
		}
		if dailyPlanAlreadyGeneratedFor(task, dateKey) || s.dailyPlannerMilestoneHasCurrentSlot(tasks, username, stringFromAny(task["id"]), dayStart, dayEnd) {
			alreadyPlanned = append(alreadyPlanned, compact)
			continue
		}
		eligible = append(eligible, compact)
	}
	return active, eligible, blocked, alreadyPlanned
}

func (s *Service) dailyPlannerMilestoneHasCurrentSlot(tasks []map[string]any, username string, milestoneID string, dayStart time.Time, dayEnd time.Time) bool {
	for _, task := range tasks {
		if !dailyPlannerTaskInDay(task, username, dayStart, dayEnd) || !dailyPlannerManagedSlot(task) {
			continue
		}
		if firstString(stringFromAny(task["parent_milestone_id"]), stringFromAny(task["parent_id"])) == milestoneID {
			return true
		}
	}
	return false
}

func (s *Service) dailyPlannerCurrentSlots(tasks []map[string]any, username string, dayStart time.Time, dayEnd time.Time) []map[string]any {
	slots := []map[string]any{}
	for _, task := range tasks {
		if dailyPlannerTaskInDay(task, username, dayStart, dayEnd) && dailyPlannerManagedSlot(task) && strings.EqualFold(stringFromAny(task["status"]), "open") {
			slots = append(slots, task)
		}
	}
	sort.Slice(slots, func(i, j int) bool {
		return stringFromAny(slots[i]["slot_start"]) < stringFromAny(slots[j]["slot_start"])
	})
	return slots
}

func (s *Service) dailyPlannerBuildPool(tasks []map[string]any, username string, now time.Time, dayStart time.Time, dayEnd time.Time, doneTasks map[string]struct{}) []dailyPlannerPoolItem {
	pool := []dailyPlannerPoolItem{}
	seen := map[string]struct{}{}
	todayKey := now.Format("2006-01-02")
	for _, task := range tasks {
		if hardDeletedTask(task) || !taskHasUser(task, username) || !strings.EqualFold(stringFromAny(task["status"]), "open") {
			continue
		}
		if boolFromAny(task["is_project"]) || boolFromAny(task["is_parent"]) {
			continue
		}
		if dailyPlannerManagedSlot(task) && dailyPlannerTaskInDay(task, username, dayStart, dayEnd) {
			continue
		}
		sourceType := ""
		if boolFromAny(task["is_milestone"]) {
			if milestoneBlocked(task, doneTasks) {
				continue
			}
			sourceType = "milestone"
		} else if dailyPlannerManagedSlot(task) {
			if due, ok := parseWorkerTime(stringFromAny(task["due_at"])); ok && due.Before(dayStart) {
				if boolFromAny(task["daily_plan_continue_next_day"]) || strings.EqualFold(stringFromAny(task["reason"]), "daily-planner-carryover") {
					sourceType = "carryover-slot"
				} else {
					continue
				}
			}
		}
		if sourceType == "" {
			if due, ok := parseWorkerTime(stringFromAny(task["due_at"])); ok {
				switch {
				case due.Before(now):
					sourceType = "overdue"
				case due.Format("2006-01-02") == todayKey:
					sourceType = "due-today"
				case due.Before(dayEnd.Add(7 * 24 * time.Hour)):
					sourceType = "due-soon"
				}
			}
		}
		if sourceType == "" {
			sourceType = "floating"
		}
		title := firstString(stringFromAny(task["message"]), stringFromAny(task["title"]), stringFromAny(task["description"]))
		title = stripLeadingBracket(title)
		if title == "" {
			continue
		}
		key := dailyPlannerSourceKey(task)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		dueAt, _ := parseWorkerTime(stringFromAny(task["due_at"]))
		age := time.Duration(0)
		if !dueAt.IsZero() && now.After(dueAt) {
			age = now.Sub(dueAt)
		}
		pool = append(pool, dailyPlannerPoolItem{
			Task:       task,
			SourceType: sourceType,
			SourceKey:  key,
			Title:      truncateRunes(title, 30),
			Details:    truncateRunes(stringFromAny(task["details"]), 200),
			DueAt:      dueAt,
			Age:        age,
		})
	}
	sort.Slice(pool, func(i, j int) bool {
		leftRank := dailyPlannerSourceTypeRank(pool[i].SourceType)
		rightRank := dailyPlannerSourceTypeRank(pool[j].SourceType)
		if leftRank != rightRank {
			return leftRank < rightRank
		}
		if pool[i].Age != pool[j].Age {
			return pool[i].Age > pool[j].Age
		}
		if !pool[i].DueAt.Equal(pool[j].DueAt) {
			if pool[i].DueAt.IsZero() {
				return false
			}
			if pool[j].DueAt.IsZero() {
				return true
			}
			return pool[i].DueAt.Before(pool[j].DueAt)
		}
		return pool[i].Title < pool[j].Title
	})
	return pool
}

func dailyPlannerFallbackAssignments(pool []dailyPlannerPoolItem, slotCount int) []dailyPlannerAssignment {
	if slotCount <= 0 || len(pool) == 0 {
		return nil
	}
	assignments := make([]dailyPlannerAssignment, 0, slotCount)
	titleCounts := map[string]int{}
	for index := 0; index < slotCount; index++ {
		item := pool[index%len(pool)]
		step := dailyPlannerFallbackStep(item)
		key := item.SourceKey + "|" + strings.ToLower(step.Title)
		titleCounts[key]++
		if titleCounts[key] > 1 {
			step.Title = truncateRunes(fmt.Sprintf("%s（第%d段）", step.Title, titleCounts[key]), 30)
		}
		assignments = append(assignments, dailyPlannerAssignment{Item: item, Step: step})
	}
	return assignments
}

func dailyPlannerFallbackStep(item dailyPlannerPoolItem) dailyPlannerStep {
	title := truncateRunes(firstString(item.Title, "推进任务"), 24)
	checklist := []string{
		"梳理本时段目标与边界",
		"完成本时段核心产出",
		"在线程同步结果与风险",
	}
	if item.SourceType == "carryover-slot" || item.SourceType == "overdue" {
		checklist = []string{
			"确认遗留项当前状态",
			"优先补齐最关键缺口",
			"同步完成情况与后续阻塞",
		}
	}
	deliverable := strings.TrimSpace(item.Details)
	if deliverable == "" {
		deliverable = title + " 本时段产出"
	}
	return dailyPlannerStep{
		Title:       title,
		Checklist:   checklist,
		Deliverable: truncateRunes(deliverable, 200),
	}
}

func dailyPlannerGenerateSlots(now time.Time, location *time.Location, policy dailyPlannerPolicy, occupied []map[string]any) []dailyPlannerSlot {
	templates := dailyPlannerStandardSlots(now, location, policy)
	if len(occupied) == 0 {
		return templates
	}
	slots := make([]dailyPlannerSlot, 0, len(templates))
	for _, candidate := range templates {
		conflict := false
		for _, existing := range occupied {
			start, okStart := parseWorkerTime(stringFromAny(existing["slot_start"]))
			end, okEnd := parseWorkerTime(stringFromAny(existing["slot_end"]))
			if !okStart || !okEnd {
				continue
			}
			if start.Before(candidate.End) && end.After(candidate.Start) {
				conflict = true
				break
			}
		}
		if !conflict {
			slots = append(slots, candidate)
		}
	}
	return slots
}

func dailyPlannerStandardSlots(now time.Time, location *time.Location, policy dailyPlannerPolicy) []dailyPlannerSlot {
	local := now.In(location)
	lunchHours := policy.LunchEnd - policy.LunchStart
	secondStart := policy.WorkStart + 2
	secondEnd := secondStart + 2
	if secondStart <= policy.LunchStart && secondStart+2 > policy.LunchStart {
		secondEnd += lunchHours
	}
	templates := [][2]int{
		{policy.WorkStart, policy.WorkStart + 2},
		{secondStart, secondEnd},
		{secondEnd, secondEnd + 2},
		{secondEnd + 2, policy.WorkEnd},
	}
	slots := make([]dailyPlannerSlot, 0, len(templates))
	for _, template := range templates {
		if template[1] <= template[0] || template[1] > policy.WorkEnd {
			continue
		}
		start := time.Date(local.Year(), local.Month(), local.Day(), template[0], 0, 0, 0, location)
		end := time.Date(local.Year(), local.Month(), local.Day(), template[1], 0, 0, 0, location)
		if !end.After(start) {
			continue
		}
		breakMinutes := 0
		if template[0] <= policy.LunchStart && template[1] > policy.LunchStart {
			breakMinutes = lunchHours * 60
		}
		slots = append(slots, dailyPlannerSlot{
			Start:        start.UTC(),
			End:          end.UTC(),
			Label:        fmt.Sprintf("%02d-%02d", start.Hour(), end.Hour()),
			WorkMinutes:  120,
			BreakMinutes: breakMinutes,
			NetWorkHours: 2,
		})
	}
	return slots
}

func dailyPlannerDayBounds(now time.Time, location *time.Location) (time.Time, time.Time) {
	local := now.In(location)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)
	end := start.Add(24*time.Hour - time.Nanosecond)
	return start.UTC(), end.UTC()
}

func dailyPlannerDoneTasks(tasks []map[string]any) map[string]struct{} {
	done := map[string]struct{}{}
	for _, task := range tasks {
		if strings.EqualFold(stringFromAny(task["status"]), "done") {
			done[stringFromAny(task["id"])] = struct{}{}
		}
	}
	return done
}

func dailyPlannerTaskInDay(task map[string]any, username string, dayStart time.Time, dayEnd time.Time) bool {
	if !taskHasUser(task, username) {
		return false
	}
	slotStart, ok := parseWorkerTime(stringFromAny(task["slot_start"]))
	return ok && !slotStart.Before(dayStart) && !slotStart.After(dayEnd)
}

func dailyPlannerManagedSlot(task map[string]any) bool {
	if !boolFromAny(task["is_grandchild"]) {
		return false
	}
	switch strings.TrimSpace(stringFromAny(task["generated_by"])) {
	case "daily-jit":
		return true
	}
	switch strings.TrimSpace(stringFromAny(task["reason"])) {
	case "daily-planner-slot", "daily-planner-carryover", "replanner-rescheduled":
		return true
	}
	return normalizeUsername(stringFromAny(task["creator_username"])) == "daily-planner"
}

func dailyPlannerSourceKey(task map[string]any) string {
	if boolFromAny(task["is_grandchild"]) {
		return firstString(
			stringFromAny(task["parent_milestone_id"]),
			stringFromAny(task["parent_id"]),
			stringFromAny(task["reschedule_root_id"]),
			stringFromAny(task["root_id"]),
			stringFromAny(task["id"]),
		)
	}
	return stringFromAny(task["id"])
}

func dailyPlannerSourceTypeRank(sourceType string) int {
	switch sourceType {
	case "carryover-slot":
		return 0
	case "overdue":
		return 1
	case "due-today":
		return 2
	case "due-soon":
		return 3
	case "milestone":
		return 4
	default:
		return 5
	}
}

func dailyPlannerPolicyForLocation(location *time.Location) dailyPlannerPolicy {
	if location != nil && location.String() == "Asia/Shanghai" {
		return dailyPlannerPolicy{WorkStart: 9, WorkEnd: 18, LunchStart: 12, LunchEnd: 13}
	}
	return dailyPlannerPolicy{WorkStart: 10, WorkEnd: 19, LunchStart: 12, LunchEnd: 13}
}

func (s *Service) dailyPlannerLocationForUser(username string) *time.Location {
	employees, err := s.loadWorkerEmployees()
	if err == nil {
		if employee := employees[normalizeUsername(username)]; employee != nil {
			if location := strings.TrimSpace(stringFromAny(employee["timezone"])); location != "" {
				if loaded, loadErr := time.LoadLocation(location); loadErr == nil {
					return loaded
				}
			}
		}
	}
	for _, name := range []string{"Asia/Tokyo", "Asia/Shanghai"} {
		if location, err := time.LoadLocation(name); err == nil {
			return location
		}
	}
	return time.Local
}

func (s *Service) dailyPlannerIsHoliday(ctx context.Context, dateKey string) bool {
	if s.db == nil {
		return false
	}
	var exists bool
	err := s.db.QueryRowContext(ctx, `
SELECT EXISTS(SELECT 1 FROM admin_holidays
 WHERE holiday_date::text = $1
   AND upper(country) IN ('CN','JP')
   AND lower(COALESCE(metadata->>'holiday_type','public')) <> 'makeup_workday'
   AND (status IS NULL OR lower(trim(status)) IN ('', 'approved', 'confirmed')))`, dateKey).Scan(&exists)
	return err == nil && exists
}

func (s *Service) calendarIsMakeupWorkday(ctx context.Context, dateKey, country string) bool {
	if s.db == nil {
		return false
	}
	var exists bool
	err := s.db.QueryRowContext(ctx, `
SELECT EXISTS(SELECT 1 FROM admin_holidays
 WHERE holiday_date::text = $1
   AND upper(country) = $2
   AND lower(COALESCE(metadata->>'holiday_type','')) = 'makeup_workday'
   AND (status IS NULL OR lower(trim(status)) IN ('', 'approved', 'confirmed')))`, dateKey, strings.ToUpper(country)).Scan(&exists)
	return err == nil && exists
}

func dailyPlannerIsWeekend(now time.Time) bool {
	switch now.Weekday() {
	case time.Saturday, time.Sunday:
		return true
	default:
		return false
	}
}

func dailyPlannerTeamDateKey(now time.Time) string {
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return now.UTC().Format("2006-01-02")
	}
	return now.In(location).Format("2006-01-02")
}

func dailyPlannerTeamOK(results []DailyPlannerUserResult) bool {
	for _, result := range results {
		if strings.EqualFold(result.Status, "failed") {
			return false
		}
	}
	return true
}
