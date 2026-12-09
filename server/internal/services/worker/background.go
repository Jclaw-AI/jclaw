package worker

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
)

type workerMattermostClient struct {
	apiBase string
	token   string
	client  *http.Client
}

type workerMattermostPost struct {
	ID        string `json:"id"`
	ChannelID string `json:"channel_id"`
}

var errMattermostDMTargetMissing = errors.New("mattermost dm target missing")

func (s *Service) StartBackground(ctx context.Context) {
	if !s.config.BackgroundEnabled {
		return
	}
	interval := s.config.BackgroundInterval
	if interval <= 0 {
		interval = time.Minute
	}
	s.backgroundOnce.Do(func() {
		if s.config.TaskVoiceEnabled {
			voiceInterval := s.config.VoiceSchedulerInterval
			if voiceInterval <= 0 {

				voiceInterval = 30 * time.Second
			}
			go func() {
				ticker := time.NewTicker(voiceInterval)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case now := <-ticker.C:
						callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
						if err := s.runTaskVoiceSchedulerOnce(callCtx, now.UTC()); err != nil {
							log.Printf("worker task voice scheduler failed: %v", err)
						}
						cancel()
					}
				}
			}()
		}
		go func() {
			s.backfillRolledOverOnce(ctx)
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			s.runBackgroundOnce(ctx)
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					s.runBackgroundOnce(ctx)
				}
			}
		}()
	})
}

func (s *Service) runBackgroundOnce(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	now := time.Now().UTC()
	if err := s.drainTaskEffectJobs(ctx, 20); err != nil {
		log.Printf("worker task effect retry failed: %v", err)
	}

	if err := s.dispatchDailyDigest(ctx, now); err != nil {
		log.Printf("worker daily digest background failed: %v", err)
	}
	if err := s.dispatchDuePolicyPushes(ctx, now); err != nil {
		log.Printf("worker notification push convergence failed: %v", err)
	}
	if err := s.dispatchDueReminders(ctx, now); err != nil {
		log.Printf("worker reminders background failed: %v", err)
	}

	s.recomputePlanTimelineAllUsers(ctx, now)
	if err := s.dispatchSlotReminders(ctx, now); err != nil {
		log.Printf("worker slot reminder background failed: %v", err)
	}
	if err := s.runDailyPlannerIfDue(ctx, now); err != nil {
		log.Printf("worker daily planner background failed: %v", err)
	}
	if err := s.runReplannerIfDue(ctx, now); err != nil {
		log.Printf("worker replanner background failed: %v", err)
	}
	if err := s.chaseOpenTasks(ctx, now); err != nil {
		log.Printf("worker task chaser background failed: %v", err)
	}
	if err := s.reconcileTaskVoiceReminders(ctx, now); err != nil {
		log.Printf("worker task voice reconcile failed: %v", err)
	}
	if err := s.chaseVoiceEscalations(ctx, now); err != nil {
		log.Printf("worker voice escalation background failed: %v", err)
	}
	if err := s.dispatchRecurringTasks(ctx, now); err != nil {
		log.Printf("worker recurring task background failed: %v", err)
	}
	s.dispatchWeeklyOverrunReport(ctx, now)

	s.dispatchWorkbenchReviewNotifications(ctx, now)

	s.dispatchWorkbenchDirectoryNotifications(ctx, now)
}

func (s *Service) dispatchDueReminders(ctx context.Context, now time.Time) error {
	reminders, err := s.remind.List(ctx, ReminderFilter{Status: "pending", Target: "all", Limit: 100})
	if err != nil {
		return err
	}
	for _, reminder := range reminders {
		when, err := time.Parse(time.RFC3339, reminder.WhenISO)
		if err != nil || when.After(now) {
			continue
		}
		message := "JClaw 提醒\n\n" + reminder.Content
		sent := false
		if _, _, err := s.postMattermostDM(ctx, reminder.Target, message, map[string]any{
			"jclaw_reminder": true,
			"reminder_id":    reminder.ID,
		}); err == nil {
			sent = true
		} else {
			log.Printf("worker reminder mm failed id=%s target=%s: %v", reminder.ID, reminder.Target, err)
		}
		pushResult := s.submitPolicyPush(ctx, []string{reminder.Target}, PushPayload{
			Title:     "JClaw 提醒",
			Body:      reminder.Content,
			Localized: keyedPushTexts("notif.push.reminder.title", "", nil, reminder.Content),
			Kind:      "task_reminder",
			Tag:       "reminder-" + reminder.ID,
			Data:      map[string]any{"reminder_id": reminder.ID},
		}, pushPolicyDecision{Action: "immediate", Priority: "critical", Source: "user_reminder", TopicKey: "reminder:" + reminder.ID, Rank: 100}, "reminder:"+reminder.ID)
		if intFromAny(pushResult["delivered"], 0) > 0 {
			sent = true
		}
		if sent {
			if _, err := s.remind.MarkSent(ctx, reminder.ID, map[string]any{"sent_by": "go-worker-background"}); err != nil {
				log.Printf("worker reminder mark sent failed id=%s: %v", reminder.ID, err)
			}
		}
	}
	return nil
}

func (s *Service) chaseOpenTasks(ctx context.Context, now time.Time) error {
	tasks, err := s.legacyTaskSnapshot()
	if err != nil {
		return err
	}
	limit := 10

	locations := map[string]*time.Location{}
	locationOf := func(user string) *time.Location {
		if loc, ok := locations[user]; ok {
			return loc
		}
		loc := planTimelineLocation(s.countryOf(ctx, user))
		locations[user] = loc
		return loc
	}
	for _, task := range tasks {
		if limit <= 0 {
			break
		}
		kind, deadline, hasDeadline, ok := s.chaseCandidate(task, locationOf, now)
		if !ok {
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
		title := taskTitleForChase(task)
		taskID := stringFromAny(task["id"])
		feedKind := chaseFeedKind(kind)

		missingTargets := []string{}
		known := []string{}
		for _, assignee := range assignees {
			if id, err := s.lookupMattermostUserID(ctx, assignee); err == nil && id == "" {
				missingTargets = append(missingTargets, assignee)
				continue
			}
			known = append(known, assignee)
		}
		assignees = known
		feedErr := s.recordFeedDurable(ctx, FeedNotification{
			Recipients: assignees,
			Kind:       feedKind,
			Title:      feedTitleKey(feedKind),
			RefType:    "task",
			RefID:      taskID,
			Payload:    map[string]any{"task_id": taskID, "task_title": title, "slot_end": stringFromAny(task["slot_end"]), "deadline": chaseDeadlineText(deadline, hasDeadline), "url": taskFeedURL(taskID)},
			DedupeKey:  feedKind + ":" + taskID,
		})
		if feedErr != nil {
			log.Printf("worker task chaser feed failed task=%s: %v", taskID, feedErr)
		}
		sent := feedErr == nil && s.feed != nil && len(assignees) > 0
		for _, assignee := range assignees {
			pushResult := s.submitPolicyPush(ctx, []string{assignee}, PushPayload{
				Title:        "JClaw 任务催办",
				Body:         title,
				Localized:    keyedPushTexts("notif.push.task_chase.title", "", nil, title),
				Kind:         "task_reminder",
				Tag:          "task-" + taskID + "-" + kind,
				Sound:        "default",
				HighPriority: kind == "overdue",
				Data:         map[string]any{"task_id": taskID, "kind": kind, "url": taskFeedURL(taskID)},
			}, chaserPushDecision(taskID, kind), "")
			if intFromAny(pushResult["delivered"], 0) > 0 || intFromAny(pushResult["intents"], 0) > 0 {
				sent = true
			}
		}
		if sent {
			patch := map[string]any{
				"last_chased_at":  now.Format(time.RFC3339),
				"last_chase_kind": kind,
				"note":            "chased by go-worker-background",
			}

			if kind == "overdue" || kind == "stale" {
				count := intFromAny(task["chase_count"], 0) + 1
				patch["chase_count"] = count
				if s.config.ChaserEscalateAfter > 0 && count >= s.config.ChaserEscalateAfter && stringFromAny(task["escalated_at"]) == "" {
					if s.escalateChaseToManager(ctx, task, assignees, title, count) {
						patch["escalated_at"] = now.Format(time.RFC3339)
						patch["escalated_count"] = count
					}
				}
			}
			_, _, _ = s.updateTaskCompat(ctx, stringFromAny(task["id"]), patch)

			_ = s.appendTaskComment(map[string]any{
				"task_id":         taskID,
				"author_username": "jclaw",
				"author_display":  "JClaw",
				"body":            chaseTimelineBody(kind),
				"created_at":      now.Format(time.RFC3339),
			})
			limit--
		} else if len(missingTargets) > 0 {
			_, _, _ = s.updateTaskCompat(ctx, stringFromAny(task["id"]), map[string]any{
				"last_chase_skip_at":        now.Format(time.RFC3339),
				"last_chase_skip_kind":      kind,
				"last_chase_skip_reason":    "no-mattermost-dm-target",
				"last_chase_skip_assignees": missingTargets,
			})
			limit--
		}
	}
	return nil
}

func (s *Service) chaseCandidate(task map[string]any, locationOf func(string) *time.Location, now time.Time) (string, time.Time, bool, bool) {
	if !workerTaskStatusActive(stringFromAny(task["status"])) {
		return "", time.Time{}, false, false
	}
	if boolFromAny(task["is_project"]) || boolFromAny(task["is_parent"]) {
		return "", time.Time{}, false, false
	}
	if !planReminderEligibleTask(task) {
		return "", time.Time{}, false, false
	}
	deadline, hasDeadline := planChaseDeadline(task, locationOf)
	kind, ok := s.chaseKindAt(task, deadline, hasDeadline, now)
	return kind, deadline, hasDeadline, ok
}

func planChaseDeadline(task map[string]any, locationOf func(string) *time.Location) (time.Time, bool) {
	due, hasDue := parseWorkerTime(stringFromAny(task["due_at"]))
	hasDue = hasDue && !due.IsZero()
	planDate := validPlanDate(stringFromAny(task["plan_date"]))
	if planDate == "" {
		if hasDue {
			return due, true
		}
		return time.Time{}, false
	}
	owner := normalizeUsername(stringFromAny(task["assignee"]))
	if owner == "" {
		if list := anyStrings(task["assignees"]); len(list) > 0 {
			owner = normalizeUsername(list[0])
		}
	}
	loc := locationOf(owner)
	if hasDue && due.In(loc).Format("2006-01-02") >= planDate {
		return due, true
	}
	day, err := time.ParseInLocation("2006-01-02", planDate, loc)
	if err != nil {
		if hasDue {
			return due, true
		}
		return time.Time{}, false
	}
	policy := dailyPlannerPolicyForLocation(loc)
	return time.Date(day.Year(), day.Month(), day.Day(), policy.WorkEnd, 0, 0, 0, loc), true
}

func planStaleSuppressed(task map[string]any, deadline time.Time, hasDeadline bool, now time.Time) bool {
	planDate := validPlanDate(stringFromAny(task["plan_date"]))
	weekOf := normalizeWeekOfKey(stringFromAny(task["week_of"]))
	if planDate == "" && weekOf == "" {
		return false
	}
	if hasDeadline {
		return !now.After(deadline)
	}
	if monday, ok := mondayOfISOWeek(weekOf); ok {
		return now.Before(monday)
	}
	return false
}

func chaseDeadlineText(deadline time.Time, ok bool) string {
	if !ok {
		return ""
	}
	return deadline.Format(time.RFC3339)
}

func (s *Service) chaseKindForTask(task map[string]any, now time.Time) (string, bool) {
	deadline, ok := planChaseDeadline(task, func(string) *time.Location { return planTimelineLocation("JP") })
	return s.chaseKindAt(task, deadline, ok, now)
}

func (s *Service) chaseKindAt(task map[string]any, deadline time.Time, hasDeadline bool, now time.Time) (string, bool) {

	kind := ""
	if hasDeadline {
		if now.After(deadline) {
			kind = "overdue"
		} else if deadline.Sub(now) <= s.config.ChaserDueSoon {
			kind = "due-soon"
		}
	}
	if kind == "" && planStaleSuppressed(task, deadline, hasDeadline, now) {
		return "", false
	}
	if kind == "" {
		if lastUpdate, ok := parseWorkerTime(firstString(stringFromAny(task["last_update_at"]), stringFromAny(task["created_at"]))); ok && now.Sub(lastUpdate) >= s.config.ChaserStaleAfter {
			kind = "stale"
		}
	}
	if kind == "" {
		return "", false
	}

	if stringFromAny(task["last_chase_kind"]) == kind {
		if lastChased, ok := parseWorkerTime(stringFromAny(task["last_chased_at"])); ok && now.Sub(lastChased) < s.config.ChaserCooldown {
			return "", false
		}
	}
	if stringFromAny(task["last_chase_skip_kind"]) == kind {
		if lastSkip, ok := parseWorkerTime(stringFromAny(task["last_chase_skip_at"])); ok && now.Sub(lastSkip) < s.config.ChaserCooldown {
			return "", false
		}
	}
	return kind, true
}

func chaseFeedKind(kind string) string {
	switch kind {
	case "overdue":
		return feedTaskOverdue
	case "due-soon":
		return feedTaskDueSoon
	default:
		return feedTaskStale
	}
}

func chaseTimelineBody(kind string) string {
	switch kind {
	case "overdue":
		return "【督办】已逾期 · 已提醒负责人回报当前状态"
	case "due-soon":
		return "【督办】临期提醒 · 已提醒负责人按时完成"
	default:
		return "【督办】长时间无更新 · 已提醒负责人回报进度"
	}
}

func (s *Service) escalateChaseToManager(ctx context.Context, task map[string]any, assignees []string, title string, count int) bool {
	if s.db == nil {
		return false
	}
	dir, err := orgscope.Directory(ctx, s.db)
	if err != nil || len(dir) == 0 {
		return false
	}
	taskID := stringFromAny(task["id"])
	escalated := false
	notified := map[string]struct{}{}
	for _, assignee := range assignees {
		emp, ok := dir[normalizeUsername(assignee)]
		if !ok || emp.ReportsTo == "" {
			continue
		}
		manager := emp.ReportsTo
		if _, done := notified[manager]; done {
			continue
		}
		notified[manager] = struct{}{}
		assigneeName := assignee
		if emp.DisplayName != "" {
			assigneeName = emp.DisplayName
		}
		s.recordFeed(ctx, FeedNotification{
			Recipients: []string{manager},
			Kind:       feedTaskEscalated,
			Title:      feedTitleKey(feedTaskEscalated),
			RefType:    "task",
			RefID:      taskID,
			Payload: map[string]any{
				"task_id": taskID, "task_title": title,
				"assignee": assignee, "assignee_name": assigneeName,
				"count": count, "url": taskFeedURL(taskID),
			},
			DedupeKey: "task_escalated:" + taskID,
			Push: &PushPayload{
				Title:        "JClaw 督办升级",
				Body:         assigneeName + " 的任务已督办 " + itoa(count) + " 次未回应",
				Kind:         "task_reminder",
				Tag:          "escalate-" + taskID,
				Sound:        "default",
				HighPriority: true,
				Data:         map[string]any{"task_id": taskID, "url": taskFeedURL(taskID)},
			},
		})

		escalated = true

		_ = s.appendTaskComment(map[string]any{
			"task_id":         taskID,
			"author_username": "jclaw",
			"author_display":  "JClaw",
			"body":            "【督办升级】已督办 " + itoa(count) + " 次仍无回应，已上报上级 @" + manager + "，请跟进确认",
			"created_at":      time.Now().UTC().Format(time.RFC3339),
		})

	}
	return escalated
}

func chaseMessage(kind string, task map[string]any, now time.Time) string {
	title := taskTitleForChase(task)
	switch kind {
	case "overdue":
		return "JClaw 任务催办 · 已逾期\n\n任务：" + title + "\n请回复当前状态：完成、还在做、卡点或需要延期。"
	case "due-soon":
		return "JClaw 任务提醒 · 即将到期\n\n任务：" + title + "\n请确认是否能按时完成。"
	default:
		return "JClaw 任务跟踪\n\n任务：" + title + "\n这条任务较久没有更新，请回复一下当前进度。"
	}
}

func taskTitleForChase(task map[string]any) string {
	return truncateWorkerText(firstString(stringFromAny(task["message"]), stringFromAny(task["title"]), stringFromAny(task["description"]), stringFromAny(task["id"])), 80)
}

func truncateWorkerText(value string, max int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max]) + "..."
}

func (s *Service) postMattermostDM(ctx context.Context, username string, message string, props map[string]any) (string, string, error) {
	client, err := s.workerMattermostClient(ctx)
	if err != nil {
		return "", "", err
	}
	botID, err := s.workerMattermostBotUserID(ctx, client)
	if err != nil {
		return "", "", err
	}
	userID, err := s.lookupMattermostUserID(ctx, username)
	if err != nil {
		return "", "", err
	}
	if userID == "" {
		return "", "", fmt.Errorf("%w: @%s", errMattermostDMTargetMissing, username)
	}
	var channel struct {
		ID string `json:"id"`
	}
	if err := client.doJSON(ctx, http.MethodPost, "/channels/direct", []string{botID, userID}, &channel); err != nil {
		return "", "", err
	}
	var post workerMattermostPost
	if err := client.doJSON(ctx, http.MethodPost, "/posts", map[string]any{
		"channel_id": channel.ID,
		"message":    message,
		"props":      props,
	}, &post); err != nil {
		return "", "", err
	}
	return channel.ID, post.ID, nil
}

func (s *Service) postMattermostChannel(ctx context.Context, channelID string, message string, rootID string, props map[string]any) (workerMattermostPost, error) {
	client, err := s.workerMattermostClient(ctx)
	if err != nil {
		return workerMattermostPost{}, err
	}
	payload := map[string]any{
		"channel_id": channelID,
		"message":    message,
	}
	if strings.TrimSpace(rootID) != "" {
		payload["root_id"] = strings.TrimSpace(rootID)
	}
	if len(props) > 0 {
		payload["props"] = props
	}
	var post workerMattermostPost
	if err := client.doJSON(ctx, http.MethodPost, "/posts", payload, &post); err != nil {
		return workerMattermostPost{}, err
	}
	return post, nil
}

func (s *Service) addMattermostReaction(ctx context.Context, postID string, emoji string) error {
	postID = strings.TrimSpace(postID)
	emoji = strings.Trim(strings.TrimSpace(emoji), ":")
	if postID == "" || emoji == "" {
		return nil
	}
	client, err := s.workerMattermostClient(ctx)
	if err != nil {
		return err
	}
	botID, err := s.workerMattermostBotUserID(ctx, client)
	if err != nil {
		return err
	}
	return client.doJSON(ctx, http.MethodPost, "/reactions", map[string]any{
		"user_id":    botID,
		"post_id":    postID,
		"emoji_name": emoji,
		"create_at":  time.Now().UnixMilli(),
	}, nil)
}

func (s *Service) workerMattermostClient(ctx context.Context) (workerMattermostClient, error) {
	token := strings.TrimSpace(s.config.MattermostBotToken)
	if token == "" {
		return workerMattermostClient{}, errors.New("MATTERMOST_BOT_TOKEN not configured")
	}
	apiBase := normalizeWorkerMattermostAPIURL(s.config.MattermostAPIURL)
	if apiBase == "" {
		return workerMattermostClient{}, errors.New("JCLAW_MM_API_URL not configured")
	}
	return workerMattermostClient{apiBase: apiBase, token: token, client: &http.Client{Timeout: 15 * time.Second}}, nil
}

func (s *Service) workerMattermostBotUserID(ctx context.Context, client workerMattermostClient) (string, error) {
	if botID := strings.TrimSpace(s.config.MattermostBotUserID); botID != "" {
		return botID, nil
	}
	var me struct {
		ID string `json:"id"`
	}
	if err := client.doJSON(ctx, http.MethodGet, "/users/me", nil, &me); err != nil {
		return "", err
	}
	if strings.TrimSpace(me.ID) == "" {
		return "", errors.New("mattermost bot user id empty")
	}
	return strings.TrimSpace(me.ID), nil
}

func (s *Service) lookupMattermostUserID(ctx context.Context, username string) (string, error) {
	username = normalizeUsername(username)
	if username == "" {
		return "", nil
	}
	if s.db != nil {
		var id string
		err := s.db.QueryRowContext(ctx, `SELECT COALESCE(mattermost_user_id, '') FROM users WHERE lower(username) = lower($1) LIMIT 1`, username).Scan(&id)
		if err == nil && strings.TrimSpace(id) != "" {
			return strings.TrimSpace(id), nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		return "", nil
	}
	return s.lookupMattermostUserIDFromEmployees(username)
}

func (s *Service) lookupMattermostUserIDFromEmployees(username string) (string, error) {
	file := filepath.Join(firstNonEmpty(s.config.HarnessDir, "data"), "data", "employees.json")
	body, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	var employees map[string]any
	if err := json.Unmarshal(body, &employees); err != nil {
		return "", err
	}
	record := mapFromAny(employees[normalizeUsername(username)])
	if len(record) == 0 {
		return "", nil
	}
	return firstString(stringFromAny(record["mm_user_id"]), stringFromAny(record["mattermost_user_id"]), stringFromAny(record["mm_uid"])), nil
}

func (c workerMattermostClient) doJSON(ctx context.Context, method string, apiPath string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.apiBase+apiPath, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	resBody, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return &mattermostHTTPError{Status: res.StatusCode, Body: strings.TrimSpace(string(resBody))}
	}
	if out == nil || len(strings.TrimSpace(string(resBody))) == 0 {
		return nil
	}
	return json.Unmarshal(resBody, out)
}

func normalizeWorkerMattermostAPIURL(value string) string {
	value = strings.TrimRight(strings.TrimSpace(value), "/")
	if value == "" {
		return ""
	}
	if strings.HasSuffix(value, "/api/v4") {
		return value
	}
	return value + "/api/v4"
}

type mattermostHTTPError struct {
	Status int
	Body   string
}

func (e *mattermostHTTPError) Error() string { return fmt.Sprintf("MM %d: %s", e.Status, e.Body) }
