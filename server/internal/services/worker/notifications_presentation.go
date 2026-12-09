package worker

import (
	"net/http"
	"strings"
)

const (
	notifCatTask         = "task"
	notifCatPlan         = "plan"
	notifCatAnnouncement = "announcement"
	notifCatOps          = "ops"
	notifCatDigest       = "digest"
	notifCatCall         = "call"
)

const (
	notifPriorityCritical = "critical"
	notifPriorityHigh     = "high"
	notifPriorityNormal   = "normal"
	notifPriorityLow      = "low"
)

type NotifAction struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Style string `json:"style"`

	RequiresNote bool `json:"requires_note,omitempty"`
}

type NotifTarget struct {
	Type   string `json:"type"`
	ID     string `json:"id,omitempty"`
	TaskID string `json:"task_id,omitempty"`
}

func notifAction(id, style string, requiresNote bool) NotifAction {
	return NotifAction{ID: id, Label: "notif.action." + id, Style: style, RequiresNote: requiresNote}
}

var allFeedKinds = []string{
	feedTaskAssigned, feedTaskDeclined, feedTaskComment, feedTaskUpdated, feedTaskSupervised,
	feedTaskOverdue, feedTaskDueSoon, feedTaskStale, feedTaskEscalated, feedTaskVoiceEscalated,
	feedTaskVoiceResult, feedTaskCompleted,
	feedDailyPlan, feedDailySummary,
	feedPlanSubmitted, feedPlanReturned, feedPlanInserted, feedPlanApproved, feedPlanOverload,
	feedPlanOverrunReport, feedPlanEod, feedPlanSlotSoon, feedPlanSlotStart, feedPlanSlotDue, feedPlanSlotOverdue,
	feedPlanWorkbenchReview, feedPlanWorkbenchGoalOpen, feedPlanWorkbenchTaskAssigned,
	feedAnnouncementPublished,
	feedCallMissed, feedFeedbackSubmitted, feedFeedbackUpdated,
}

func feedKindsForCategory(category string) []string {
	out := []string{}
	for _, kind := range allFeedKinds {
		if feedCategory(kind) == category {
			out = append(out, kind)
		}
	}
	return out
}

func feedCategory(kind string) string {
	switch kind {
	case feedDailyPlan, feedDailySummary, feedPlanOverrunReport:
		return notifCatDigest
	case feedAnnouncementPublished:
		return notifCatAnnouncement
	case feedFeedbackSubmitted, feedFeedbackUpdated:

		return notifCatOps
	case feedCallMissed:

		return notifCatCall
	}
	if strings.HasPrefix(kind, "plan_") {
		return notifCatPlan
	}
	return notifCatTask
}

func feedPriority(kind string) string {
	switch kind {
	case feedTaskOverdue,
		feedTaskEscalated, feedTaskVoiceEscalated, feedPlanSlotOverdue:
		return notifPriorityCritical
	case feedTaskAssigned, feedTaskDeclined,
		feedTaskDueSoon, feedPlanSubmitted, feedPlanReturned,
		feedPlanSlotDue, feedPlanSlotStart, feedAnnouncementPublished, feedPlanWorkbenchReview,
		feedFeedbackSubmitted:
		return notifPriorityHigh
	case feedDailyPlan, feedDailySummary, feedPlanOverrunReport, feedTaskCompleted,
		feedPlanApproved:
		return notifPriorityLow
	}
	return notifPriorityNormal
}

func feedTarget(item NotificationFeedItem) NotifTarget {
	taskID := stringFromAny(item.Payload["task_id"])
	if item.RefType == "feedback" && item.RefID != "" {

		return NotifTarget{Type: "feedback", ID: item.RefID}
	}
	switch feedCategory(item.Kind) {
	case notifCatPlan:

		if item.Kind == feedPlanWorkbenchGoalOpen && item.RefID != "" {
			return NotifTarget{Type: "workbench_goal", ID: item.RefID}
		}
		if item.Kind == feedPlanWorkbenchTaskAssigned && item.RefID != "" {
			return NotifTarget{Type: "workbench_task", ID: item.RefID}
		}
		if taskID != "" {
			return NotifTarget{Type: "plan", ID: taskID, TaskID: taskID}
		}
		if isPlanWeekItem(item) {
			user, week, _ := parsePlanWeekRefID(item.RefID)
			return NotifTarget{Type: "plan_week", ID: user + "|" + week}
		}
	case notifCatAnnouncement:
		if item.RefID != "" {
			return NotifTarget{Type: "announcement", ID: item.RefID}
		}
	case notifCatCall:

		if caller := normalizeUsername(stringFromAny(item.Payload["caller"])); caller != "" && !isSystemCaller(caller, stringFromAny(item.Payload["room"])) {
			return NotifTarget{Type: "call", ID: caller}
		}
		return NotifTarget{Type: "none"}
	}
	if taskID != "" {
		return NotifTarget{Type: "task", ID: taskID, TaskID: taskID}
	}
	if item.RefType == "task" && item.RefID != "" {
		return NotifTarget{Type: "task", ID: item.RefID, TaskID: item.RefID}
	}
	return NotifTarget{Type: "none"}
}

func isSystemCaller(caller, room string) bool {
	return caller == "jclaw" || strings.HasPrefix(room, "jclaw-vr-")
}

type feedDecorationContext struct {
	viewer   string
	planning map[string]string
	canPlan  map[string]bool
	names    map[string]string
}

func (dc *feedDecorationContext) displayName(username string) string {
	if dc == nil {
		return username
	}
	if name := dc.names[normalizeUsername(username)]; name != "" {
		return name
	}
	return username
}

func (s *Service) buildFeedDecorationContext(r *http.Request, viewer string, items []NotificationFeedItem) *feedDecorationContext {
	ctx := r.Context()
	out := &feedDecorationContext{viewer: normalizeUsername(viewer)}

	needPlan := false
	for _, item := range items {
		if feedCategory(item.Kind) == notifCatPlan {
			needPlan = true
		}
	}

	out.names = s.userDisplayNames(ctx, true)
	if needPlan && s.tasks != nil {
		out.planning = map[string]string{}
		out.canPlan = map[string]bool{}
		for _, item := range items {
			if feedCategory(item.Kind) != notifCatPlan {
				continue
			}
			taskID := firstNonEmpty(stringFromAny(item.Payload["task_id"]), item.RefID)
			if taskID == "" {
				continue
			}
			if _, seen := out.planning[taskID]; seen {
				continue
			}
			rec, found, err := s.tasks.Get(ctx, taskID)
			if err != nil || !found {
				out.planning[taskID] = ""
				continue
			}
			out.planning[taskID] = stringFromAny(rec.Metadata["plan_status"])
			out.canPlan[taskID] = s.canManagePlanOf(r, out.viewer, planItemOwner(rec))
		}
	}
	return out
}

func (dc *feedDecorationContext) feedActions(item NotificationFeedItem) []NotifAction {
	switch feedCategory(item.Kind) {
	case notifCatPlan:

		if item.Kind != feedPlanSubmitted {
			return nil
		}
		taskID := firstNonEmpty(stringFromAny(item.Payload["task_id"]), item.RefID)
		if taskID == "" || dc.planning[taskID] != "plan_pending" || !dc.canPlan[taskID] {
			return nil
		}
		return []NotifAction{
			notifAction("approve", "primary", false),
			notifAction("return", "danger", true),
		}
	}
	return nil
}

func (s *Service) decorateFeedItems(r *http.Request, viewer string, items []NotificationFeedItem) []NotificationFeedItem {
	if len(items) == 0 {
		return items
	}
	dc := s.buildFeedDecorationContext(r, viewer, items)
	locale := notifLocaleFromRequest(r)
	for i := range items {
		items[i].Category = feedCategory(items[i].Kind)
		items[i].Priority = feedPriority(items[i].Kind)
		dc.applyTitleVariant(&items[i])
		items[i].Title, items[i].Body, items[i].TitleKey, items[i].BodyKey = dc.renderNotifText(locale, items[i])
		target := feedTarget(items[i])
		items[i].Target = &target
		actions := dc.feedActions(items[i])
		items[i].Actions = actions
		items[i].Actionable = len(actions) > 0
		dc.attachNotifFlow(locale, &items[i])
	}
	return items
}

func (dc *feedDecorationContext) applyTitleVariant(item *NotificationFeedItem) {
	if strings.TrimSpace(item.Title) != "" && !strings.HasPrefix(item.Title, "notif.") {
		return
	}
	switch item.Kind {
	case feedPlanSubmitted, feedPlanApproved:
		if isPlanWeekItem(*item) {
			item.Title = planWeekTitleKey(item.Kind)
		}
	}
}
