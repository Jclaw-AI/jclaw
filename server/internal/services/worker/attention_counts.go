package worker

import (
	"context"
	"strings"
	"time"
)

type attentionCounts struct {
	TaskCount int `json:"task_count"`
	PlanCount int `json:"plan_count"`
	Total     int `json:"total"`
	Badge     int `json:"badge"`
}

func (s *Service) attentionCountsForUser(username string, tasks []map[string]any) attentionCounts {
	username = normalizeUsername(username)
	if username == "" {
		return attentionCounts{}
	}
	if tasks == nil {
		snapshot, err := s.legacyTaskSnapshot()
		if err == nil {
			tasks = snapshot
		}
	}
	taskCount := 0
	for _, task := range tasks {
		if isAttentionTaskForUser(task, username) {
			taskCount++
		}
	}
	planCount := s.pendingPlanCountForUser(context.Background(), username)
	total := taskCount + planCount
	badge := total
	if badge > 99 {
		badge = 99
	}
	return attentionCounts{TaskCount: taskCount, PlanCount: planCount, Total: total, Badge: badge}
}

func (s *Service) pendingPlanCountForUser(ctx context.Context, username string) int {
	if s.tasks == nil {
		return 0
	}

	visible, restricted, err := s.teamVisibleUsernames(username)
	if err != nil || (restricted && len(visible) == 0) {
		return 0
	}

	items, err := s.planItemsNarrowed(ctx, "pending-plan-count", "", "", false, planPendingOnly)
	if err != nil {
		return 0
	}
	count := 0
	for _, item := range items {
		if stringFromAny(item.Metadata["plan_status"]) != "plan_pending" {
			continue
		}
		owner := planItemOwner(item)
		if owner == "" || owner == username {
			continue
		}
		if !restricted {
			count++
		} else if _, ok := visible[owner]; ok {
			count++
		}
	}
	return count
}

func (counts attentionCounts) asMap() map[string]any {
	return map[string]any{
		"task_count": counts.TaskCount,
		"plan_count": counts.PlanCount,
		"total":      counts.Total,
		"badge":      counts.Badge,
	}
}

type workerNotifyCounter interface {
	CountsByTask(ctx context.Context, taskIDs []string) (map[string]workerNotifyCount, error)
}

func (s *Service) taskNotifyCounts(taskIDs []string) map[string]any {
	wanted := make(map[string]struct{}, len(taskIDs))
	for _, id := range taskIDs {
		wanted[id] = struct{}{}
	}
	if counter, ok := s.notifications.(workerNotifyCounter); ok && s.notifications != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		counts, err := counter.CountsByTask(ctx, taskIDs)
		if err != nil {
			return map[string]any{}
		}
		out := make(map[string]any, len(counts))
		for taskID, c := range counts {
			var lastAt any
			if c.LastAt != "" {
				lastAt = c.LastAt
			}
			out[taskID] = map[string]any{"slot": c.Slot, "stale": c.Stale, "due": c.Due, "other": c.Other, "total": c.Total, "last_at": lastAt}
		}
		return out
	}
	out := map[string]any{}
	for _, row := range s.readNotificationRows() {
		taskID := stringFromAny(row["task_id"])
		if taskID == "" {
			continue
		}
		if _, ok := wanted[taskID]; !ok {
			continue
		}
		bucket := "other"
		kind := normalizeUsername(stringFromAny(row["kind"]))
		switch {
		case strings.HasPrefix(kind, "slot-"):
			bucket = "slot"
		case kind == "stale" || kind == "chase":
			bucket = "stale"
		case kind == "due-soon" || kind == "overdue":
			bucket = "due"
		}
		bag := mapFromAny(out[taskID])
		if len(bag) == 0 {
			bag = map[string]any{"slot": 0, "stale": 0, "due": 0, "other": 0, "total": 0, "last_at": nil}
			out[taskID] = bag
		}
		bag[bucket] = intFromAny(bag[bucket], 0) + 1
		bag["total"] = intFromAny(bag["total"], 0) + 1
		if at := stringFromAny(row["at"]); at != "" && (stringFromAny(bag["last_at"]) == "" || at > stringFromAny(bag["last_at"])) {
			bag["last_at"] = at
		}
	}
	return out
}

func isAttentionTaskForUser(task map[string]any, username string) bool {
	username = normalizeUsername(username)
	if username == "" || task == nil || hardDeletedTask(task) || stringFromAny(task["deleted_at"]) != "" || stringFromAny(task["deleted_by"]) != "" {
		return false
	}
	status := normalizeUsername(firstNonEmpty(stringFromAny(task["status"]), "open"))
	switch status {
	case "done", "completed", "cancelled", "canceled", "deleted":
		return false
	}
	return containsWorkerUsername(anyStrings(task["assignees"]), username)
}

func pushPayloadSyncsAttentionBadge(kind string) bool {
	switch normalizeUsername(kind) {
	case "chat-message", "incoming-call", "task-assigned", "task-reminder", "task-due-soon", "task-overdue", "action-required", "resource-expiring":
		return true
	default:
		return false
	}
}

func (s *Service) pushPayloadWithAttentionBadge(username string, payload PushPayload) PushPayload {
	out := clonePushPayload(payload)
	if !pushPayloadSyncsAttentionBadge(payload.Kind) {
		return out
	}
	counts := s.cachedAttentionCountsForUser(username)
	out.Badge = intPtr(counts.Badge)
	if out.Data == nil {
		out.Data = map[string]any{}
	}
	out.Data["badge"] = counts.Badge
	return out
}

func clonePushPayload(payload PushPayload) PushPayload {
	out := payload
	if payload.Data != nil {
		out.Data = make(map[string]any, len(payload.Data))
		for key, value := range payload.Data {
			if strings.TrimSpace(key) != "" {
				out.Data[key] = value
			}
		}
	}
	if payload.Badge != nil {
		out.Badge = intPtr(*payload.Badge)
	}
	return out
}

func intPtr(value int) *int {
	return &value
}
