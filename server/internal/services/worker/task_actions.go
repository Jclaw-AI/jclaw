package worker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/httpserve"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func (s *Service) handleTaskDone(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}

	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	existing, found, err := s.findLegacyTask(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}
	if !s.canEditTask(r, normalizeUsername(identity.Username), taskActorsFromLegacy(existing)) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "只有任务发起人、负责人或其主管可以关闭任务"})
		return
	}
	body := readOptionalJSONMap(r)
	patch := map[string]any{
		"status":       "done",
		"note":         firstString(stringFrom(body, "note"), "closed via dashboard"),
		"completed_at": time.Now().UTC().Format(time.RFC3339),
	}
	if identity.Username != "" {
		patch["completed_by"] = normalizeUsername(identity.Username)
	}
	task, ok, err := s.updateTaskCompat(r.Context(), id, patch)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}
	s.recordTaskCompleted(r.Context(), task, normalizeUsername(identity.Username))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "status": "done", "task": task, "completed_by": patch["completed_by"]})
}

func (s *Service) handleTaskComplete(w http.ResponseWriter, r *http.Request, id string) {
	startedAt := time.Now()
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	body := readOptionalJSONMap(r)
	completionNote := truncateRunes(strings.TrimSpace(firstString(stringFrom(body, "completion_note"), stringFrom(body, "note"))), 2000)
	if len([]rune(completionNote)) < 5 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "请填写完成情况说明（至少 5 字）"})
		return
	}
	sessionUser := normalizeUsername(identity.Username)
	if s.db != nil {
		mutationCtx, cancel := taskCompletionMutationContext(r.Context())
		defer cancel()
		request := taskCompletionRequest{
			TaskID:         id,
			Actor:          sessionUser,
			CompletionNote: completionNote,
			Files:          normalizeTaskCompletionFiles(id, body["files"]),
			ActualHours:    floatFromBody(body, "actual_hours"),
		}
		result, err := s.completeTaskSQL(mutationCtx, request)

		if errors.Is(err, errTaskCompletionForbidden) {
			if rec, found, getErr := s.tasks.Get(mutationCtx, id); getErr == nil && found && s.canManageTask(r, sessionUser, taskActorsFromRecord(rec)) {
				request.Manager = true
				result, err = s.completeTaskSQL(mutationCtx, request)
			}
		}
		if err != nil {
			if errors.Is(err, errTaskCompletionForbidden) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "只有负责人可以完成任务"})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !result.Found {
			writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
			return
		}
		writeTaskCompleteServerTiming(w, startedAt, result.LookupDuration, result.DescendantsDuration, result.MutationDuration, result.SideEffectsDuration)
		if result.Already {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "already": true, "id": id})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"id":              id,
			"status":          "done",
			"completed_at":    result.CompletedAt,
			"collapsed_count": result.CollapsedCount,
		})
		return
	}
	lookupAt := time.Now()
	taskRecord, found, err := s.taskForCompletion(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	lookupDuration := time.Since(lookupAt)
	task := taskRecordAsLegacy(taskRecord)
	if !found || hardDeletedTask(task) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}
	if !s.canWorkOnTask(r, sessionUser, taskActorsFromLegacy(task)) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "只有负责人可以完成任务"})
		return
	}
	descendantsAt := time.Now()
	descendants, err := s.openRescheduleDescendants(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	descendantsDuration := time.Since(descendantsAt)
	if strings.EqualFold(stringFromAny(task["status"]), "done") && len(descendants) == 0 {
		writeTaskCompleteServerTiming(w, startedAt, lookupDuration, descendantsDuration, 0, 0)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "already": true, "id": id})
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	files := normalizeTaskCompletionFiles(id, body["files"])

	patch := map[string]any{
		"status":           "done",
		"completed_at":     now,
		"completed_by":     sessionUser,
		"completion_note":  completionNote,
		"completion_files": files,
		"note":             "completed by @" + sessionUser + ": " + truncateRunes(completionNote, 80),
	}

	if ah := floatFromBody(body, "actual_hours"); ah > 0 {
		patch["actual_hours"] = ah
		patch["settled_at"] = now
	}
	mutationAt := time.Now()
	var completedTask TaskRecord
	if !strings.EqualFold(stringFromAny(task["status"]), "done") {
		patch["transitions"] = appendTransitionList(task["transitions"], now, sessionUser, "complete", stringFromAny(task["status"]), "done", completionNote)
		updated, updatedOK, err := s.updateTaskCompat(r.Context(), id, patch)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !updatedOK {
			writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
			return
		}
		completedTask = taskRecordFromLegacy(updated)
	} else {
		completedTask = taskRecord
	}
	for _, descendant := range descendants {
		descendantID := descendant.ID
		if descendantID == "" {
			continue
		}
		childPatch := cloneMap(patch)
		childPatch["completed_via_task_id"] = id
		childPatch["note"] = "collapsed descendant after completing " + id + " by @" + sessionUser
		if _, _, err := s.updateTaskCompat(r.Context(), descendantID, childPatch); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
	}
	mutationDuration := time.Since(mutationAt)
	sideEffectsAt := time.Now()
	commentBody := "【任务完成】\n" + completionNote
	if len(files) > 0 {
		names := []string{}
		for _, file := range files {
			names = append(names, firstString(stringFromAny(file["name"]), stringFromAny(file["id"])))
		}
		commentBody += "\n\n附件（" + strconv.Itoa(len(files)) + " 个）：" + strings.Join(names, "、")
	}
	if err := s.appendTaskComment(map[string]any{
		"id":                  newTaskID(),
		"task_id":             id,
		"body":                commentBody,
		"author_username":     sessionUser,
		"author_display":      sessionUser,
		"source":              "task-workflow",
		"source_channel_id":   stringFromAny(task["source_channel_id"]),
		"source_root_post_id": stringFromAny(task["source_post_id"]),
		"mm_sync_status":      "skipped",
		"mm_sync_error":       "mattermost mirror not yet migrated",
		"created_at":          now,
		"updated_at":          now,
		"updates":             []any{},
	}); err != nil {
		log.Printf("worker task completion comment append failed task=%s: %v", id, err)
	}
	if err := s.enqueueTaskCompletedEffect(r.Context(), completedTask, sessionUser); err != nil {
		log.Printf("worker task completion effect enqueue failed task=%s: %v", id, err)
	}
	sideEffectsDuration := time.Since(sideEffectsAt)
	writeTaskCompleteServerTiming(w, startedAt, lookupDuration, descendantsDuration, mutationDuration, sideEffectsDuration)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"id":              id,
		"status":          "done",
		"completed_at":    now,
		"collapsed_count": len(descendants),
	})
}

func taskCompletionMutationContext(requestCtx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(requestCtx), 10*time.Second)
}

func (s *Service) taskForCompletion(ctx context.Context, id string) (TaskRecord, bool, error) {
	record, found, err := s.tasks.Get(ctx, strings.TrimSpace(id))
	if err != nil || found || s.db != nil {
		return record, found, err
	}
	legacy, found, err := s.findLegacyTask(id)
	if err != nil || !found {
		return TaskRecord{}, found, err
	}
	return taskRecordFromLegacy(legacy), true, nil
}

func (s *Service) openRescheduleDescendants(ctx context.Context, id string) ([]TaskRecord, error) {
	if store, ok := taskRescheduleStore(s.tasks); ok {
		return store.ListOpenRescheduleDescendants(ctx, id)
	}
	if s.db != nil {
		return nil, errors.New("task store does not support reschedule descendant lookup")
	}
	tasks, err := s.legacyTaskSnapshot()
	if err != nil {
		return nil, err
	}
	legacy := collectOpenRescheduleDescendants(tasks, id)
	out := make([]TaskRecord, 0, len(legacy))
	for _, task := range legacy {
		out = append(out, taskRecordFromLegacy(task))
	}
	return out, nil
}

func taskRescheduleStore(store TaskStore) (taskRescheduleDescendantStore, bool) {
	if generation, ok := store.(*generationTaskStore); ok {
		inner, ok := generation.TaskStore.(taskRescheduleDescendantStore)
		return inner, ok
	}
	inner, ok := store.(taskRescheduleDescendantStore)
	return inner, ok
}

func writeTaskCompleteServerTiming(w http.ResponseWriter, startedAt time.Time, lookup, descendants, mutation, sideEffects time.Duration) {
	w.Header().Set("Server-Timing", fmt.Sprintf(
		"lookup;dur=%.1f, descendants;dur=%.1f, mutation;dur=%.1f, side_effects;dur=%.1f, total;dur=%.1f",
		float64(lookup.Microseconds())/1000,
		float64(descendants.Microseconds())/1000,
		float64(mutation.Microseconds())/1000,
		float64(sideEffects.Microseconds())/1000,
		float64(time.Since(startedAt).Microseconds())/1000,
	))
}

func (s *Service) handleTaskRate(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	rater := normalizeUsername(identity.Username)
	body := readOptionalJSONMap(r)
	rating, err := parseTaskRatingValue(body["rating"])
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	note := truncateRunes(strings.TrimSpace(firstString(stringFrom(body, "note"), stringFrom(body, "comment"))), 500)

	tasks, err := s.legacyTaskSnapshot()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	var task map[string]any
	for _, candidate := range tasks {
		if stringFromAny(candidate["id"]) == id {
			task = candidate
			break
		}
	}
	if task == nil || hardDeletedTask(task) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}
	if !strings.EqualFold(stringFromAny(task["status"]), "done") {
		writeJSON(w, http.StatusOK, map[string]any{"error": "只有已完成任务可以评分"})
		return
	}

	actors := taskActorsFromLegacy(task)
	if !actors.isCreator(rater) && !s.canManageTask(r, rater, actors) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "只有任务发起人或主管可以评分"})
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	patch := map[string]any{
		"supervisor_rating":      rating,
		"supervisor_rating_note": note,
		"supervisor_rated_at":    now,
		"supervisor_rated_by":    rater,
	}
	updated, ok, err := s.updateTaskCompat(r.Context(), id, patch)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                     true,
		"id":                     id,
		"supervisor_rating":      rating,
		"supervisor_rating_note": note,
		"supervisor_rated_at":    now,
		"supervisor_rated_by":    rater,
		"task":                   updated,
	})
}

func applyTaskRatingVisibility(task map[string]any, viewer string, viewerIsAdmin bool) map[string]any {
	if task == nil {
		return task
	}
	if viewerIsAdmin {
		return task
	}
	creator := normalizeUsername(stringFromAny(firstNonNil(task["created_by"], task["creator"])))
	if creator != "" && normalizeUsername(viewer) == creator {
		return task
	}
	out := make(map[string]any, len(task))
	for k, v := range task {
		switch k {
		case "supervisor_rating", "supervisor_rating_note", "supervisor_rated_at", "supervisor_rated_by":
			continue
		}
		out[k] = v
	}
	return out
}

func parseTaskRatingValue(value any) (int, error) {
	var rating int
	switch v := value.(type) {
	case nil:
		return 0, errors.New("rating required (1-5)")
	case float64:
		rating = int(v)
	case json.Number:
		if i, err := v.Int64(); err == nil {
			rating = int(i)
		} else if f, err := v.Float64(); err == nil {
			rating = int(f)
		} else {
			return 0, errors.New("rating must be integer 1-5")
		}
	case int:
		rating = v
	case int64:
		rating = int(v)
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return 0, errors.New("rating required (1-5)")
		}
		parsed, err := strconv.Atoi(trimmed)
		if err != nil {
			return 0, errors.New("rating must be integer 1-5")
		}
		rating = parsed
	default:
		return 0, errors.New("rating must be integer 1-5")
	}
	if rating < 1 || rating > 5 {
		return 0, errors.New("rating must be 1-5")
	}
	return rating, nil
}

func (s *Service) handleTaskAccept(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	username := normalizeUsername(identity.Username)
	task, found, err := s.findLegacyTask(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}
	if status := strings.TrimSpace(stringFromAny(task["status"])); status != "" && status != "open" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "任务状态是 " + status + "，不能再接"})
		return
	}
	assignees := anyStrings(task["assignees"])
	isAssignee := containsWorkerUsername(assignees, username)
	if isAssignee && stringFromAny(task["accepted_at"]) != "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "already": true, "id": id, "mode": "ack", "accepted_at": task["accepted_at"], "accepted_by": task["accepted_by"]})
		return
	}
	mode := "ack"
	if !isAssignee {
		if len(assignees) > 0 && !boolFromAny(task["needs_reassign"]) {
			writeJSON(w, http.StatusOK, map[string]any{"error": "这个任务已经派给 @" + normalizeUsername(assignees[0]) + "，你抢不了。"})
			return
		}

		if rec, recFound, recErr := s.tasks.Get(r.Context(), id); recErr == nil && recFound {
			if reason := s.poolClaimOutOfScope(r, identity, rec); reason != "" {
				writeJSON(w, http.StatusOK, map[string]any{"error": reason})
				return
			}
		}
		assignees = append(assignees, username)
		mode = "claim"
	}
	now := time.Now().UTC().Format(time.RFC3339)
	patch := map[string]any{
		"assignees":      normalizeWorkerUsernames(assignees),
		"accepted_at":    now,
		"accepted_by":    username,
		"needs_reassign": false,
		"note":           mode + " by @" + username + " via Go worker",
	}
	_, _, err = s.updateTaskCompat(r.Context(), id, patch)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.recordTransition(r.Context(), id, username, mode, "", "accepted", "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "mode": mode, "assignees": patch["assignees"], "accepted_at": now, "accepted_by": username})
}

func (s *Service) handleTaskDecline(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	body, valid := readJSONMap(w, r)
	if !valid {
		return
	}
	reason := truncateRunes(strings.TrimSpace(stringFrom(body, "reason")), 200)
	if len([]rune(reason)) < 5 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "请写一句话理由（至少 5 字），让派活的人知道为啥拒。"})
		return
	}
	username := normalizeUsername(identity.Username)
	task, found, err := s.findLegacyTask(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}
	if status := strings.TrimSpace(stringFromAny(task["status"])); status != "" && status != "open" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "任务状态是 " + status + "，不能再拒"})
		return
	}
	assignees := normalizeWorkerUsernames(anyStrings(task["assignees"]))
	if !containsWorkerUsername(assignees, username) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "你不是这个任务的负责人，不能拒"})
		return
	}
	nextAssignees := []string{}
	for _, assignee := range assignees {
		if assignee != username {
			nextAssignees = append(nextAssignees, assignee)
		}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	declineLog := anySlice(task["decline_log"])
	declineLog = append(declineLog, map[string]any{"at": now, "by": username, "reason": reason})
	patch := map[string]any{
		"assignees":      nextAssignees,
		"needs_reassign": len(nextAssignees) == 0,
		"decline_log":    declineLog,
		"note":           "declined by @" + username + " · " + reason,
	}

	if len(nextAssignees) == 0 {
		patch["status"] = "declined"
	}
	if normalizeUsername(stringFromAny(task["accepted_by"])) == username {
		patch["accepted_at"] = nil
		patch["accepted_by"] = nil
	}
	_, _, err = s.updateTaskCompat(r.Context(), id, patch)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	if creator := normalizeUsername(firstNonEmpty(stringFromAny(task["created_by"]), stringFromAny(task["creator_username"]), stringFromAny(task["creator"]))); creator != "" && creator != username {
		title := firstNonEmpty(stringFromAny(task["message"]), stringFromAny(task["title"]), "任务")
		s.recordFeed(r.Context(), FeedNotification{
			Recipients: []string{creator},
			Kind:       feedTaskDeclined,
			Title:      feedTitleKey(feedTaskDeclined),
			RefType:    "task",
			RefID:      id,
			Actor:      username,
			Payload:    map[string]any{"task_id": id, "task_title": title, "actor": username, "reason": reason},
			Push: &PushPayload{
				Title:        "任务被拒绝",
				Body:         "@" + username + " 拒绝了「" + title + "」：" + reason,
				Kind:         "task-declined",
				URL:          taskFeedURL(id),
				Tag:          "task-declined-" + id,
				Sound:        "default",
				HighPriority: true,
				Data:         map[string]any{"kind": "task-declined", "task_id": id, "by": username, "url": taskFeedURL(id)},
			},
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "assignees": nextAssignees, "needs_reassign": len(nextAssignees) == 0, "total_declines": len(declineLog)})
}

func (s *Service) handleTaskReceive(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	body := readOptionalJSONMap(r)
	action := strings.TrimSpace(stringFromAny(body["action"]))
	username := normalizeUsername(identity.Username)
	if action == "" {
		task, found, err := s.findLegacyTask(id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		poolStatus := strings.ToLower(strings.TrimSpace(stringFromAny(task["pool_status"])))
		if found && (poolStatus == "available" || poolStatus == "claimed") {

			if rec, recFound, recErr := s.tasks.Get(r.Context(), id); recErr == nil && recFound {
				if reason := s.poolClaimOutOfScope(r, identity, rec); reason != "" {
					writeJSON(w, http.StatusOK, map[string]any{"error": reason})
					return
				}
			}
			claimed, ok, err := s.tasks.ClaimAvailable(r.Context(), id, username)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			if !ok {
				writeJSON(w, http.StatusConflict, map[string]any{"error": "任务已被其他人领取"})
				return
			}

			adoptMeta := poolPlanAdoptionMeta(claimed, "", 0)
			planAutoStartMeta(adoptMeta, claimed.Metadata, username, time.Now())
			if adopted, aok, aerr := s.tasks.Update(r.Context(), id, map[string]any{"metadata": adoptMeta}); aerr == nil && aok {
				claimed = adopted
				_ = s.syncPlanRecurringTemplate(r.Context(), adopted)
			}
			s.recordTransition(r.Context(), id, username, "claim_pool", claimed.Status, claimed.Status, "领取任务池任务")

			s.recomputePlanTimeline(r.Context(), username, time.Now().UTC(), nil)
			writeJSON(w, http.StatusOK, map[string]any{
				"ok": true, "id": id, "mode": "claim", "assignees": []string{username}, "task": claimed,
			})
			return
		}
	}
	if action != "accept" && action != "reschedule" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "action must be accept or reschedule"})
		return
	}
	task, found, err := s.findLegacyTask(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}
	if status := strings.TrimSpace(stringFromAny(task["status"])); status != "" && status != "open" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "任务状态是 " + status + "，不能再接"})
		return
	}
	if !containsWorkerUsername(anyStrings(task["assignees"]), username) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "你不是这个任务的负责人"})
		return
	}
	if action == "accept" {
		if acceptedAt := stringFromAny(task["accepted_at"]); acceptedAt != "" {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "already": true, "id": id, "mode": "accept", "accepted_at": acceptedAt})
			return
		}
		now := time.Now().UTC().Format(time.RFC3339)
		_, _, err := s.updateTaskCompat(r.Context(), id, map[string]any{
			"accepted_at":     now,
			"accepted_by":     username,
			"pending_request": nil,
			"note":            "received/accepted by @" + username + " via PWA",
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "mode": "accept", "accepted_at": now})
		return
	}

	reason := truncateRunes(strings.TrimSpace(stringFromAny(body["reason"])), 500)
	if len([]rune(reason)) < 5 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "请写一句原因（至少 5 字）。"})
		return
	}
	form := map[string]any{"reason": reason}
	targetDate := strings.TrimSpace(stringFromAny(body["target_date"]))
	if targetDate != "" {
		form["target_date"] = targetDate
	}
	s.fillPlanScheduleForm(r.Context(), form, body, task, username, id)
	if targetDate == "" && stringFromAny(form["plan_date"]) == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "改期需要提供新截止日期"})
		return
	}
	if err := s.applyTaskScheduleChange(r.Context(), "reschedule", id, form, username); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "mode": "reschedule", "applied": true})
}

func (s *Service) handleTaskStart(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	username := normalizeUsername(identity.Username)
	task, found, err := s.findLegacyTask(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}
	if status := strings.TrimSpace(stringFromAny(task["status"])); status != "open" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "任务状态是 " + status + "，不能开始"})
		return
	}
	if !s.canWorkOnTask(r, username, taskActorsFromLegacy(task)) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "只有负责人可以开始任务"})
		return
	}
	if startedAt := stringFromAny(task["started_at"]); startedAt != "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "already": true, "id": id, "started_at": startedAt})
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, _, err = s.updateTaskCompat(r.Context(), id, map[string]any{
		"started_at": now,
		"started_by": username,
		"note":       "started by @" + username + " via PWA",
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.recordTransition(r.Context(), id, username, "start", "accepted", "in_progress", "")
	s.recordTaskUpdated(r.Context(), task, username, "started")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "started_at": now})
}

func (s *Service) handleTaskProgress(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	body := readOptionalJSONMap(r)
	state := strings.TrimSpace(stringFromAny(body["state"]))
	if state != "delayed" && state != "blocked" && state != "normal" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "state must be delayed, blocked, or normal"})
		return
	}
	username := normalizeUsername(identity.Username)
	task, found, err := s.findLegacyTask(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}
	if status := strings.TrimSpace(stringFromAny(task["status"])); status != "open" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "任务状态是 " + status + "，不能更新进度状态"})
		return
	}
	if !s.canWorkOnTask(r, username, taskActorsFromLegacy(task)) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "只有负责人可以更新进度状态"})
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if state == "normal" {
		_, _, err := s.updateTaskCompat(r.Context(), id, map[string]any{
			"progress_state":       "normal",
			"progress_state_note":  "",
			"progress_expected_at": nil,
			"progress_state_at":    now,
			"progress_state_by":    username,
			"pending_request":      nil,
			"note":                 "progress_state=normal by @" + username,
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		_ = s.appendTaskComment(map[string]any{
			"id":              newTaskID(),
			"task_id":         id,
			"author_username": username,
			"body":            "【恢复正常】进度状态已恢复正常",
			"source":          "task-workflow",
			"created_at":      now,
			"updated_at":      now,
			"updates":         []any{},
		})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "progress_state": "normal"})
		return
	}
	note := truncateRunes(strings.TrimSpace(stringFromAny(body["note"])), 1000)
	if len([]rune(note)) < 5 {
		message := "请写一句卡住原因（至少 5 字）"
		if state == "delayed" {
			message = "请写一句延期说明（至少 5 字）"
		}
		writeJSON(w, http.StatusOK, map[string]any{"error": message})
		return
	}
	eta := ""
	if raw := strings.TrimSpace(firstString(stringFromAny(body["expected_completion_at"]), stringFromAny(body["eta"]))); raw != "" {
		if parsed, ok := parseWorkerTime(raw); ok {
			eta = parsed.UTC().Format(time.RFC3339)
		}
	}
	if state == "delayed" && eta == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "请选择预计新完成时间"})
		return
	}
	form := map[string]any{"note": note, "eta": eta}
	s.fillPlanScheduleForm(r.Context(), form, body, task, username, id)
	if err := s.applyTaskScheduleChange(r.Context(), state, id, form, username); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "progress_state": state})
}

func (s *Service) handleTaskUploadAttachment(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	task, found, err := s.findLegacyTask(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}
	username := normalizeUsername(identity.Username)

	if !s.canEditTask(r, username, taskActorsFromLegacy(task)) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "只有负责人可以上传附件"})
		return
	}
	const maxUploadBytes = 20 * 1024 * 1024
	body, err := io.ReadAll(io.LimitReader(r.Body, maxUploadBytes+1))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if len(body) > maxUploadBytes {
		writeJSON(w, http.StatusOK, map[string]any{"error": "upload too large"})
		return
	}
	if len(body) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "empty upload body"})
		return
	}
	contentType := strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	name := decodeTaskAttachmentFilename(r.Header.Get("X-File-Name"), "attachment"+extensionFromTaskAttachmentMime(contentType))
	attachmentID := newTaskAttachmentID()
	root := s.taskAttachmentsRoot(id)
	if err := os.MkdirAll(root, 0o700); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	diskPath := filepath.Join(root, attachmentID+"-"+name)
	if err := os.WriteFile(diskPath, body, 0o600); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	entry := map[string]any{
		"id":         attachmentID,
		"name":       name,
		"mime":       contentType,
		"size":       len(body),
		"owner":      username,
		"path":       diskPath,
		"created_at": time.Now().UTC().Format(time.RFC3339),
	}
	if err := s.upsertTaskAttachmentEntry(id, entry); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"id":      attachmentID,
		"name":    name,
		"url":     taskAttachmentURL(id, entry),
		"size":    len(body),
		"mime":    contentType,
		"file_id": nil,
	})
}

func (s *Service) handleTaskAttachmentDownload(w http.ResponseWriter, r *http.Request, id string, fileID string) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "no session"})
		return
	}
	task, found, err := s.findLegacyTask(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found || !s.canAccessTaskComment(r, identity.Username, task) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	entry, _ := s.findTaskAttachmentEntry(id, fileID)
	if entry == nil {
		if recovered := s.findTaskAttachmentEntryFromTaskContent(task, fileID); recovered != nil {
			entry = recovered
			_ = s.upsertTaskAttachmentEntry(id, recovered)
		}
	}
	resolved, ok := s.resolveTaskAttachmentFile(id, fileID, entry)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	disposition := "inline"
	if strings.TrimSpace(r.URL.Query().Get("download")) == "1" {
		disposition = "attachment"
	}
	w.Header().Set("Content-Type", resolved.mime)
	w.Header().Set("Content-Length", strconv.FormatInt(resolved.size, 10))
	w.Header().Set("Content-Disposition", httpserve.ContentDisposition(disposition, resolved.name))
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeFile(w, r, resolved.path)
}

func (s *Service) handleTaskPatch(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPut && r.Method != http.MethodPatch {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}

	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	existing, found, err := s.findLegacyTask(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}
	actor := normalizeUsername(identity.Username)
	creator := normalizeUsername(firstNonEmpty(
		stringFromAny(existing["created_by"]),
		stringFromAny(existing["creator_username"]),
		stringFromAny(existing["creator"]),
	))

	if !s.canEditTask(r, actor, taskActorsFromLegacy(existing)) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "只有任务发起人、责任人本人、其主管或管理员可以编辑任务"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	if raw, present := body["assignees"]; present {
		values, valid := raw.([]any)
		targets := make([]string, 0, len(values))
		for _, value := range values {
			username, isString := value.(string)
			if !isString || normalizeUsername(username) == "" {
				valid = false
				break
			}
			targets = append(targets, username)
		}
		targets = normalizeWorkerUsernames(targets)
		if !valid || len(targets) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "assignees must be a non-empty list of usernames"})
			return
		}
		previous := normalizeWorkerUsernames(anyStrings(existing["assignees"]))
		if strings.Join(previous, "\x00") != strings.Join(targets, "\x00") {
			authz, err := s.taskCreateAuthorization(r.Context(), identity, r)
			if err != nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "could not verify task assignment permissions"})
				return
			}
			allowed, err := s.taskCreateTargetsAllowed(r.Context(), authz, actor, targets)
			if err != nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "could not verify task assignment scope"})
				return
			}
			if !allowed {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "task assignment target is outside your permitted scope"})
				return
			}
			body["assignees"] = targets
		} else {

			delete(body, "assignees")
		}
	}
	patch := map[string]any{"note": firstString(stringFrom(body, "note"), "edited by @"+actor)}
	for _, key := range []string{
		"status", "assignees", "parent_id", "due_at", "slot_start", "slot_end",
		"daily_plan_continue_next_day", "estimated_hours", "message", "details", "title", "description",
		"repeat_rule", "recurrence",
	} {
		if value, exists := body[key]; exists {
			patch[key] = value
		}
	}
	task, found, err := s.updateTaskCompat(r.Context(), id, patch)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}
	_, dueChanged := body["due_at"]
	_, assigneesChanged := body["assignees"]
	status, statusChanged := body["status"]
	statusInactive := statusChanged && !workerTaskStatusActive(stringFromAny(status))
	if assigneesChanged || statusInactive {
		reason := "assignees_changed"
		if statusInactive {
			reason = "task_not_active"
		}
		s.cancelTaskVoiceReminders(r.Context(), id, "", reason)
	} else if dueChanged {
		s.cancelTaskVoiceReminders(r.Context(), id, voiceTriggerDueSoon, "due_at_changed")
	}
	if !statusInactive && (dueChanged || assigneesChanged) {
		if err := s.scheduleTaskVoiceReminders(r.Context(), taskRecordFromLegacy(task), time.Now().UTC()); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
	}
	if recurrence, explicit := normalizeRepeatRuleFromBody(body); explicit {
		templateID := firstString(stringFromAny(task["recur_template_id"]), stringFromAny(existing["recur_template_id"]), id)
		if recurrence == "" {
			if err := s.deactivateRecurringTemplate(r.Context(), templateID, creator); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
		} else {
			s.upsertRecurringTemplate(RecurringTask{
				WorkbenchGoal:       task["workbench_goal"],
				WorkbenchTask:       task["workbench_task"],
				WorkbenchAssignedBy: firstString(stringFromAny(task["inserted_by"]), creator),
				Source:              stringFromAny(task["source"]),
				ID:                  templateID,
				Title:               firstString(stringFromAny(task["message"]), stringFromAny(task["title"])),
				Description:         stringFromAny(task["details"]),
				Priority:            firstString(stringFromAny(task["priority"]), "normal"),
				Assignees:           anyStrings(task["assignees"]),
				Creator:             creator,
				Recurrence:          recurrence,
				DueAt:               stringFromAny(task["due_at"]),
				PlanKind:            stringFromAny(task["plan_kind"]),
				EstimateHours:       planEstimateHours(task),
			}, workerLocalToday(time.Now()))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "patch": patch, "task": task})
}

func (s *Service) handleTaskDelete(w http.ResponseWriter, r *http.Request, id string) {

	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	existing, found, err := s.findLegacyTask(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}
	actor := normalizeUsername(identity.Username)

	owner := firstNonEmpty(normalizeUsername(firstString(anyStrings(existing["assignees"])...)), normalizeUsername(stringFromAny(existing["assignee"])))
	deleteActors := taskActorsFromLegacy(existing)
	admin := s.canManageTask(r, actor, deleteActors)
	if !admin && !deleteActors.isCreator(actor) && !deleteActors.isAssignee(actor) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "只有任务发起人、责任人本人、其主管或管理员可以删除任务"})
		return
	}
	body := readOptionalJSONMap(r)
	hard := boolFromAny(body["hard"]) && admin
	now := time.Now().UTC().Format(time.RFC3339)
	patch := map[string]any{
		"status":       "cancelled",
		"deleted_at":   now,
		"deleted_by":   actor,
		"deleted_mode": "soft",
		"hard_deleted": false,
		"note":         "soft deleted via Go worker",
	}
	if hard {
		patch["deleted_mode"] = "hard"
		patch["hard_deleted"] = true
		patch["note"] = "hard deleted via Go worker"
	}
	_, found, err = s.updateTaskCompat(r.Context(), id, patch)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}

	if owner != "" {
		s.recomputePlanTimeline(r.Context(), owner, time.Now().UTC(), nil)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "deleted_mode": patch["deleted_mode"]})
}

func (s *Service) handleTaskPlaybook(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPut && r.Method != http.MethodPatch {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}

	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	existing, found, err := s.findLegacyTask(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}
	if !s.canEditTask(r, normalizeUsername(identity.Username), taskActorsFromLegacy(existing)) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "只有任务发起人、负责人或其主管可以修改项目章程"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	allowed := map[string]struct{}{}
	for _, key := range []string{"cadence", "slot_hours", "stale_hours", "focus_skills", "decomposition_style", "extra_prompt", "members", "project_summary", "goal", "plan", "non_goals", "constraints"} {
		allowed[key] = struct{}{}
	}
	playbook := map[string]any{}
	for key, value := range body {
		if _, ok := allowed[key]; ok {
			playbook[key] = value
		}
	}
	_, found, err = s.updateTaskCompat(r.Context(), id, map[string]any{"playbook": playbook, "note": "playbook updated via Go worker"})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "task not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "playbook": playbook})
}

func (s *Service) handleTaskSuggestCharter(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}

	if _, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret); !ok {
		return
	}
	task, found, err := s.findLegacyTask(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found || (!boolFromAny(task["is_project"]) && !boolFromAny(task["is_parent"])) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "not a project"})
		return
	}
	title := firstString(stringFromAny(task["short_name"]), stringFromAny(task["project_name"]), stringFromAny(task["message"]), id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "draft": map[string]any{
		"goal":        "完成「" + truncateRunes(title, 80) + "」并形成可验收交付。",
		"plan":        "M1 明确范围和负责人\nM2 拆分执行任务并跟踪风险\nM3 完成交付与验收",
		"non_goals":   "不扩大到未确认需求；不绕过验收直接上线",
		"constraints": "以现有团队、当前排期和已确认依赖为边界。",
	}})
}

func (s *Service) handleDailyPlan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	username := normalizeUsername(identity.Username)
	tasks, err := s.legacyTaskSnapshot()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	now := time.Now()
	date := now.Format("2006-01-02")
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	todayEnd := todayStart.Add(24*time.Hour - time.Nanosecond)
	slots := []map[string]any{}
	milestones := []map[string]any{}
	eligibleMilestones := []map[string]any{}
	blockedMilestones := []map[string]any{}
	alreadyPlannedMilestones := []map[string]any{}
	schedulableTasks := []map[string]any{}
	overdueTasksCount := 0
	doneTasks := map[string]struct{}{}
	for _, task := range tasks {
		if strings.EqualFold(stringFromAny(task["status"]), "done") {
			doneTasks[stringFromAny(task["id"])] = struct{}{}
		}
	}
	for _, task := range tasks {
		if hardDeletedTask(task) {
			continue
		}
		if !taskHasUser(task, username) {
			continue
		}
		if boolFromAny(task["is_grandchild"]) && (stringFromAny(task["status"]) == "open" || stringFromAny(task["status"]) == "done") {
			if ts, ok := parseWorkerTime(stringFromAny(task["slot_start"])); ok && !ts.Before(todayStart) && !ts.After(todayEnd) {
				slots = append(slots, compactDailyPlanSlot(task))
			}
		}
		if boolFromAny(task["is_milestone"]) && stringFromAny(task["status"]) == "open" {
			if !milestoneActiveToday(task, todayStart, todayEnd) {
				continue
			}
			compact := compactDailyPlanMilestone(task)
			milestones = append(milestones, compact)
			if dailyPlanAlreadyGeneratedFor(task, date) {
				alreadyPlannedMilestones = append(alreadyPlannedMilestones, compact)
			} else if milestoneBlocked(task, doneTasks) {
				blockedMilestones = append(blockedMilestones, compact)
			} else {
				eligibleMilestones = append(eligibleMilestones, compact)
			}
		}
		if dailyPlanSchedulableTask(task, username, now) {
			schedulableTasks = append(schedulableTasks, compactDailyPlanSchedulable(task))
		}
		if dailyPlanOverdueTask(task, username, now) {
			overdueTasksCount++
		}
	}
	sort.Slice(slots, func(i, j int) bool {
		return stringFromAny(slots[i]["slot_start"]) < stringFromAny(slots[j]["slot_start"])
	})
	sort.Slice(milestones, func(i, j int) bool {
		return stringFromAny(milestones[i]["start_at"])+stringFromAny(milestones[i]["id"]) < stringFromAny(milestones[j]["start_at"])+stringFromAny(milestones[j]["id"])
	})
	sort.Slice(schedulableTasks, func(i, j int) bool {
		return stringFromAny(schedulableTasks[i]["due_at"])+stringFromAny(schedulableTasks[i]["id"]) < stringFromAny(schedulableTasks[j]["due_at"])+stringFromAny(schedulableTasks[j]["id"])
	})
	status, skipReason := dailyPlannerStatus(slots, eligibleMilestones, blockedMilestones, alreadyPlannedMilestones)
	writeJSON(w, http.StatusOK, map[string]any{
		"date":                       date,
		"timezone":                   now.Location().String(),
		"slots_today":                slots,
		"milestones_active":          milestones,
		"eligible_milestones":        eligibleMilestones,
		"blocked_milestones":         blockedMilestones,
		"already_planned_milestones": alreadyPlannedMilestones,
		"schedulable_tasks":          schedulableTasks,
		"overdue_tasks_count":        overdueTasksCount,
		"planner_status":             status,
		"skip_reason":                skipReason,
		"pending":                    status == "pending",
	})
}

func uniqueStrings(values []string) []string {
	out := []string{}
	seen := map[string]struct{}{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		key := strings.ToLower(value)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, value)
	}
	return out
}

func (s *Service) handleReminderParse(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	body, valid := readJSONMap(w, r)
	if !valid {
		return
	}
	text := strings.TrimSpace(stringFrom(body, "text"))
	if text == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "请输入提醒内容"})
		return
	}
	whenISO := firstString(stringFrom(body, "when_iso"), time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	reminder, err := s.remind.Create(r.Context(), ReminderRecord{Creator: identity.Username, Target: identity.Username, WhenISO: whenISO, Content: text})
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": reminder.ID, "target": reminder.Target, "when_iso": reminder.WhenISO, "content": reminder.Content, "parsed_by": "go-rule-fallback"})
}

func (s *Service) handlePushTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	payload := PushPayload{
		Title:        "JClaw 测试推送",
		Body:         "如果你收到这条，推送链路正常",
		Localized:    keyedPushTexts("notif.push.test.title", "notif.push.test.body", nil, ""),
		Kind:         "test",
		Sound:        "default",
		HighPriority: true,
		Data:         map[string]any{"kind": "test"},
	}
	result := s.dispatchPush(r.Context(), []string{identity.Username}, payload)
	result["target"] = identity.Username
	result["provider"] = "go-worker"
	writeJSON(w, http.StatusOK, result)
}

func (s *Service) handlePushLog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, _ := s.sessionIdentity(r)
	allowed, err := s.pushLogAllowed(r.Context(), identity, r)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "worker.push.manage required"})
		return
	}
	filter := PushHistoryFilter{
		Limit:    intFromQuery(r, "limit", 100),
		Scope:    r.URL.Query().Get("scope"),
		Status:   r.URL.Query().Get("status"),
		Username: r.URL.Query().Get("username"),
		Query:    r.URL.Query().Get("q"),
	}
	entries, err := s.listPushHistory(filter)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	var comparison any
	q := r.URL.Query()
	if q.Get("before_start") != "" || q.Get("before_end") != "" || q.Get("after_start") != "" || q.Get("after_end") != "" {
		beforeStart, e1 := time.Parse(time.RFC3339, q.Get("before_start"))
		beforeEnd, e2 := time.Parse(time.RFC3339, q.Get("before_end"))
		afterStart, e3 := time.Parse(time.RFC3339, q.Get("after_start"))
		afterEnd, e4 := time.Parse(time.RFC3339, q.Get("after_end"))
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || beforeEnd.Sub(beforeStart) != 24*time.Hour || afterEnd.Sub(afterStart) != 24*time.Hour {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "before_start, before_end, after_start, after_end must define two 24-hour RFC3339 windows"})
			return
		}
		before, err := s.pushWindowStats(r.Context(), beforeStart, beforeEnd)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		after, err := s.pushWindowStats(r.Context(), afterStart, afterEnd)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		comparison = comparePushWindows(before, after)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"entries":    entries,
		"count":      len(entries),
		"stats":      s.pushLogStats(r.Context()),
		"comparison": comparison,
		"filters": map[string]any{
			"limit":    filter.Limit,
			"scope":    normalizeUsername(filter.Scope),
			"status":   normalizeUsername(filter.Status),
			"username": normalizeUsername(filter.Username),
			"q":        strings.TrimSpace(filter.Query),
		},
		"now":    time.Now().UnixMilli(),
		"source": "go-worker",
	})
}

func (s *Service) pushLogAllowed(ctx context.Context, identity requestauth.Identity, r *http.Request) (bool, error) {
	if s.workerAdminLikeIdentity(r.Context(), identity) {
		return true, nil
	}
	for _, permission := range []string{"worker.push.manage", "worker.push"} {
		allowed, _, err := platformauthz.HasPermission(ctx, s.db, identity.Username, identity.UID, identity.Roles, permission)
		if err != nil || allowed {
			return allowed, err
		}
	}
	return false, nil
}

func (s *Service) handleDailyPlannerRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, valid := readJSONMap(w, r)
	if !valid {
		return
	}
	now := time.Now().UTC()
	if rawNow := strings.TrimSpace(stringFrom(body, "now")); rawNow != "" {
		parsed, ok := parseWorkerTime(rawNow)
		if !ok {
			writeJSON(w, http.StatusOK, map[string]any{"error": "invalid now"})
			return
		}
		now = parsed
	}
	usernames, err := s.dailyPlannerRunUsernames(body)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	if len(usernames) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "username required, or pass all=true"})
		return
	}
	force := boolFromAny(body["force"])
	summaryOnly := boolFromAny(body["summary_only"])
	if summaryOnly {
		tasks, err := s.legacyTaskSnapshot()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		previewResults := make([]map[string]any, 0, len(usernames))
		for _, username := range usernames {
			planned := dailyPlannerRunItemsForUser(tasks, username, now)
			status := "planned"
			if len(planned) == 0 {
				status = "skipped"
			}
			previewResults = append(previewResults, map[string]any{
				"username": username,
				"status":   status,
				"planned":  planned,
				"count":    len(planned),
			})
		}
		snapshot := s.dailyPlannerSnapshotResults(usernames, now)
		summary := s.publishDailyPlannerTeamSummary(r.Context(), now, snapshot, force, true)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                     summary.Posted || strings.TrimSpace(summary.Reason) != "",
			"force":                  force,
			"summary_only":           true,
			"count":                  len(usernames),
			"usernames":              usernames,
			"summary_posted":         summary.Posted,
			"summary_post_id":        nullableString(summary.PostID),
			"summary_channel_id":     summary.ChannelID,
			"summary_skipped_reason": summary.Reason,
			"empty_work_notices":     []any{},
			"results":                previewResults,
		})
		return
	}
	teamResult, err := s.planDailyPlannerUsers(r.Context(), usernames, now, force, true)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                     dailyPlannerTeamOK(teamResult.Results),
		"force":                  force,
		"date":                   teamResult.Date,
		"count":                  len(teamResult.Results),
		"usernames":              usernames,
		"results":                teamResult.Results,
		"summary_posted":         teamResult.SummaryPosted,
		"summary_post_id":        nullableString(teamResult.SummaryPostID),
		"summary_channel_id":     teamResult.SummaryChannelID,
		"summary_skipped_reason": teamResult.SummarySkippedReason,
		"provider":               "go-worker-daily-planner",
		"generated_at":           time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Service) dailyPlannerRunUsernames(body map[string]any) ([]string, error) {
	if boolFromAny(body["all"]) {
		employees, err := s.loadWorkerEmployees()
		if err != nil {
			return nil, err
		}
		usernames := []string{}
		for username, employee := range employees {
			username = normalizeUsername(username)
			if username == "" || strings.HasPrefix(username, "_") || strings.EqualFold(stringFromAny(employee["role"]), "bot") || explicitFalseAny(employee["active"]) {
				continue
			}
			usernames = append(usernames, username)
		}
		sort.Strings(usernames)
		return usernames, nil
	}
	usernames := []string{}
	usernames = append(usernames, anyStrings(body["usernames"])...)
	usernames = append(usernames, stringFrom(body, "username"), stringFrom(body, "user"))
	return normalizeWorkerUsernames(usernames), nil
}

func (s *Service) loadWorkerEmployees() (map[string]map[string]any, error) {
	if s.db != nil {
		employees, err := orgscope.Directory(context.Background(), s.db)
		if err != nil {
			return nil, err
		}
		out := make(map[string]map[string]any, len(employees))
		for username, employee := range employees {
			if !employee.Active {
				continue
			}
			out[username] = map[string]any{
				"username":     employee.Username,
				"display_name": employee.DisplayName,
				"department":   employee.Department,
				"position":     employee.Position,
				"role":         employee.Role,
				"role_key":     employee.RoleKey,
				"role_label":   employee.RoleLabel,
				"reports_to":   employee.ReportsTo,
				"timezone":     employee.Timezone,
				"active":       employee.Active,
			}
		}
		for username, employee := range employees {
			if !employee.Active || employee.ReportsTo == "" {
				continue
			}
			manager := out[employee.ReportsTo]
			if manager == nil {
				continue
			}
			manager["direct_reports"] = append(anyStrings(manager["direct_reports"]), username)
		}
		return out, nil
	}
	harnessDir := strings.TrimSpace(s.config.HarnessDir)
	if harnessDir == "" {
		harnessDir = filepath.Join("apps", "harness")
	}
	file := filepath.Join(harnessDir, "data", "employees.json")
	body, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]map[string]any{}, nil
		}
		return nil, err
	}

	rawAny := map[string]json.RawMessage{}
	if err := json.Unmarshal(body, &rawAny); err != nil {
		return nil, err
	}
	out := map[string]map[string]any{}
	for username, rawRecord := range rawAny {
		if strings.HasPrefix(strings.TrimSpace(username), "_") {
			continue
		}
		record := map[string]any{}
		if err := json.Unmarshal(rawRecord, &record); err != nil {
			continue
		}
		out[normalizeUsername(username)] = record
	}
	return out, nil
}

func dailyPlannerRunItemsForUser(tasks []map[string]any, username string, now time.Time) []map[string]any {
	items := make([]map[string]any, 0, 12)
	today := now.Format("2006-01-02")
	for _, task := range tasks {
		if hardDeletedTask(task) || !taskHasUser(task, username) {
			continue
		}
		status := normalizeUsername(stringFromAny(task["status"]))
		if status == "done" || status == "completed" || status == "cancelled" || status == "rescheduled" {
			continue
		}
		if due := strings.TrimSpace(stringFromAny(task["due_at"])); due != "" && len(due) >= 10 && due[:10] != today {
			continue
		}
		items = append(items, map[string]any{
			"id":       stringFromAny(task["id"]),
			"title":    firstString(stringFromAny(task["title"]), stringFromAny(task["message"])),
			"priority": stringFromAny(task["priority"]),
			"assignee": username,
			"due_at":   stringFromAny(task["due_at"]),
			"status":   stringFromAny(task["status"]),
		})
		if len(items) >= 12 {
			break
		}
	}
	return items
}

func dailyPlannerRunOK(results []map[string]any) bool {
	for _, result := range results {
		if strings.EqualFold(stringFromAny(result["status"]), "failed") {
			return false
		}
	}
	return true
}

func explicitFalseAny(value any) bool {
	switch typed := value.(type) {
	case bool:
		return !typed
	case string:
		text := strings.ToLower(strings.TrimSpace(typed))
		return text == "false" || text == "0" || text == "no" || text == "off"
	default:
		return false
	}
}

func hardDeletedTask(task map[string]any) bool {
	return boolFromAny(task["hard_deleted"]) || strings.EqualFold(strings.TrimSpace(stringFromAny(task["deleted_mode"])), "hard")
}

func collectOpenRescheduleDescendants(tasks []map[string]any, taskID string) []map[string]any {
	startID := strings.TrimSpace(taskID)
	if startID == "" {
		return []map[string]any{}
	}
	childrenBySource := map[string][]map[string]any{}
	for _, task := range tasks {
		fromID := strings.TrimSpace(stringFromAny(task["rescheduled_from"]))
		if fromID == "" {
			continue
		}
		childrenBySource[fromID] = append(childrenBySource[fromID], task)
	}
	queue := []string{startID}
	seen := map[string]struct{}{startID: {}}
	descendants := []map[string]any{}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		for _, child := range childrenBySource[current] {
			childID := strings.TrimSpace(stringFromAny(child["id"]))
			if childID == "" {
				continue
			}
			if _, ok := seen[childID]; ok {
				continue
			}
			seen[childID] = struct{}{}
			queue = append(queue, childID)
			if strings.EqualFold(stringFromAny(child["status"]), "open") &&
				strings.EqualFold(stringFromAny(child["reason"]), "replanner-rescheduled") &&
				!hardDeletedTask(child) {
				descendants = append(descendants, child)
			}
		}
	}
	sort.Slice(descendants, func(i, j int) bool {
		left := taskSortTime(descendants[i])
		right := taskSortTime(descendants[j])
		if left == right {
			return stringFromAny(descendants[i]["id"]) < stringFromAny(descendants[j]["id"])
		}
		return left < right
	})
	return descendants
}

func normalizeTaskCompletionFiles(taskID string, value any) []map[string]any {
	values, ok := value.([]any)
	if !ok {
		return []map[string]any{}
	}
	if len(values) > 10 {
		values = values[:10]
	}
	files := []map[string]any{}
	for _, item := range values {
		raw := mapFromAny(item)
		id := strings.TrimSpace(firstString(stringFromAny(raw["id"]), stringFromAny(raw["file_id"])))
		name := strings.TrimSpace(stringFromAny(raw["name"]))
		url := strings.TrimSpace(stringFromAny(raw["url"]))
		if id == "" && name == "" && url == "" {
			continue
		}
		file := map[string]any{}
		if id != "" {
			file["id"] = id
			file["file_id"] = id
		}
		if name != "" {
			file["name"] = truncateRunes(name, 160)
		}
		if url != "" {
			file["url"] = truncateRunes(url, 500)
		} else if id != "" && taskID != "" {
			file["url"] = "/api/tasks/" + taskID + "/attachments/" + id
		}
		files = append(files, file)
	}
	return files
}

func taskWorkflowIdentity(w http.ResponseWriter, r *http.Request, secret string) (requestauth.Identity, bool) {
	identity, ok := requestauth.SignedIdentityFromRequest(r, secret)
	if !ok || strings.TrimSpace(identity.Username) == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return requestauth.Identity{}, false
	}
	return identity, true
}

type taskAttachmentIndex struct {
	Files map[string]map[string]any `json:"files"`
}

type resolvedTaskAttachmentFile struct {
	path string
	name string
	mime string
	size int64
}

func (s *Service) taskAttachmentsRoot(taskID string) string {
	root := strings.TrimSpace(s.config.TaskAttachmentsDir)
	if root == "" {
		root = filepath.Join("data", "task-attachments")
	}
	if taskID == "" {
		return root
	}
	return filepath.Join(root, safeTaskAttachmentPathPart(taskID))
}

func (s *Service) taskAttachmentIndexFile(taskID string) string {
	return filepath.Join(s.taskAttachmentsRoot(taskID), "_index.json")
}

func (s *Service) readTaskAttachmentIndex(taskID string) (taskAttachmentIndex, error) {
	index := taskAttachmentIndex{Files: map[string]map[string]any{}}
	body, err := os.ReadFile(s.taskAttachmentIndexFile(taskID))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return index, nil
		}
		return index, err
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return index, nil
	}
	if err := json.Unmarshal(body, &index); err != nil {
		return taskAttachmentIndex{Files: map[string]map[string]any{}}, err
	}
	if index.Files == nil {
		index.Files = map[string]map[string]any{}
	}
	return index, nil
}

func (s *Service) writeTaskAttachmentIndex(taskID string, index taskAttachmentIndex) error {
	if index.Files == nil {
		index.Files = map[string]map[string]any{}
	}
	if err := os.MkdirAll(s.taskAttachmentsRoot(taskID), 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.taskAttachmentIndexFile(taskID), append(body, '\n'), 0o600)
}

func (s *Service) upsertTaskAttachmentEntry(taskID string, entry map[string]any) error {
	id := strings.TrimSpace(stringFromAny(entry["id"]))
	if strings.TrimSpace(taskID) == "" || id == "" {
		return nil
	}
	index, err := s.readTaskAttachmentIndex(taskID)
	if err != nil {
		return err
	}
	index.Files[id] = map[string]any{
		"id":         id,
		"name":       firstString(stringFromAny(entry["name"]), "附件"),
		"mime":       firstString(stringFromAny(entry["mime"]), "application/octet-stream"),
		"size":       intFromAny(entry["size"], 0),
		"owner":      normalizeUsername(stringFromAny(entry["owner"])),
		"file_id":    strings.TrimSpace(stringFromAny(entry["file_id"])),
		"path":       strings.TrimSpace(stringFromAny(entry["path"])),
		"created_at": firstString(stringFromAny(entry["created_at"]), time.Now().UTC().Format(time.RFC3339)),
	}
	return s.writeTaskAttachmentIndex(taskID, index)
}

func (s *Service) findTaskAttachmentEntry(taskID string, attachmentID string) (map[string]any, string) {
	attachmentID = strings.TrimSpace(attachmentID)
	if strings.TrimSpace(taskID) == "" || attachmentID == "" {
		return nil, ""
	}
	index, err := s.readTaskAttachmentIndex(taskID)
	if err != nil {
		return nil, ""
	}
	if entry, ok := index.Files[attachmentID]; ok {
		return cloneMap(entry), attachmentID
	}
	for key, entry := range index.Files {
		if strings.TrimSpace(stringFromAny(entry["file_id"])) == attachmentID {
			return cloneMap(entry), key
		}
	}
	return nil, ""
}

func taskAttachmentURL(taskID string, entry map[string]any) string {
	publicID := firstString(stringFromAny(entry["file_id"]), stringFromAny(entry["id"]))
	if strings.TrimSpace(taskID) == "" || strings.TrimSpace(publicID) == "" {
		return ""
	}
	return "/api/tasks/" + url.PathEscape(taskID) + "/attachments/" + url.PathEscape(publicID)
}

func (s *Service) findTaskAttachmentEntryFromTaskContent(task map[string]any, attachmentID string) map[string]any {
	taskID := strings.TrimSpace(stringFromAny(task["id"]))
	attachmentID = strings.TrimSpace(attachmentID)
	if taskID == "" || attachmentID == "" {
		return nil
	}
	comments, err := s.readTaskCommentsSnapshot(taskID)
	if err == nil {
		for _, comment := range comments {
			for _, attachment := range anySlice(comment["attachments"]) {
				if recovered := buildRecoveredTaskAttachmentEntry(taskID, mapFromAny(attachment), stringFromAny(comment["author_username"]), attachmentID); recovered != nil {
					return recovered
				}
			}
		}
	}
	for _, attachment := range anySlice(task["completion_files"]) {
		if recovered := buildRecoveredTaskAttachmentEntry(taskID, mapFromAny(attachment), firstString(stringFromAny(task["completed_by"]), stringFromAny(task["accepted_by"])), attachmentID); recovered != nil {
			return recovered
		}
	}
	return nil
}

func buildRecoveredTaskAttachmentEntry(taskID string, attachment map[string]any, fallbackOwner string, requestedID string) map[string]any {
	rawID := strings.TrimSpace(stringFromAny(attachment["id"]))
	fileID := firstString(stringFromAny(attachment["file_id"]), stringFromAny(attachment["fileId"]), inferTaskAttachmentFileIDFromURL(stringFromAny(attachment["url"])))
	candidates := []string{rawID, fileID, stringFromAny(attachment["attachment_id"])}
	matched := false
	for _, candidate := range candidates {
		if strings.TrimSpace(candidate) == strings.TrimSpace(requestedID) {
			matched = true
			break
		}
	}
	if !matched {
		return nil
	}
	id := firstString(rawID, fileID, requestedID)
	if id == "" {
		return nil
	}
	name := firstString(stringFromAny(attachment["name"]), "附件")
	return map[string]any{
		"id":      id,
		"name":    name,
		"mime":    firstString(stringFromAny(attachment["mime"]), taskAttachmentMimeFromFilename(name)),
		"size":    intFromAny(firstNonNil(attachment["size"], attachment["size_bytes"], attachment["bytes"]), 0),
		"owner":   firstString(stringFromAny(attachment["owner"]), fallbackOwner),
		"file_id": fileID,
		"path":    stringFromAny(attachment["path"]),
	}
}

func (s *Service) resolveTaskAttachmentFile(taskID string, attachmentID string, entry map[string]any) (resolvedTaskAttachmentFile, bool) {
	if entry != nil && strings.TrimSpace(stringFromAny(entry["path"])) != "" {
		if resolved, ok := s.resolveIndexedTaskAttachmentFile(taskID, entry); ok {
			return resolved, true
		}
	}
	return s.resolveLegacyTaskAttachmentFile(taskID, attachmentID)
}

func (s *Service) resolveIndexedTaskAttachmentFile(taskID string, entry map[string]any) (resolvedTaskAttachmentFile, bool) {
	root, err := filepath.Abs(s.taskAttachmentsRoot(taskID))
	if err != nil {
		return resolvedTaskAttachmentFile{}, false
	}
	resolved, err := filepath.Abs(stringFromAny(entry["path"]))
	if err != nil {
		return resolvedTaskAttachmentFile{}, false
	}
	if resolved != root && !strings.HasPrefix(resolved, root+string(os.PathSeparator)) {
		return resolvedTaskAttachmentFile{}, false
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return resolvedTaskAttachmentFile{}, false
	}
	name := firstString(stringFromAny(entry["name"]), filepath.Base(resolved), "attachment.bin")
	return resolvedTaskAttachmentFile{
		path: resolved,
		name: name,
		mime: firstString(stringFromAny(entry["mime"]), taskAttachmentMimeFromFilename(name)),
		size: info.Size(),
	}, true
}

func (s *Service) resolveLegacyTaskAttachmentFile(taskID string, attachmentID string) (resolvedTaskAttachmentFile, bool) {
	root := s.taskAttachmentsRoot(taskID)
	files, err := os.ReadDir(root)
	if err != nil {
		return resolvedTaskAttachmentFile{}, false
	}
	attachmentID = safeTaskAttachmentPathPart(attachmentID)
	for _, file := range files {
		if file.IsDir() {
			continue
		}
		name := file.Name()
		if name != attachmentID && !strings.HasPrefix(name, attachmentID+"-") {
			continue
		}
		path := filepath.Join(root, name)
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		displayName := strings.TrimPrefix(name, attachmentID+"-")
		if displayName == "" {
			displayName = "attachment.bin"
		}
		return resolvedTaskAttachmentFile{
			path: path,
			name: displayName,
			mime: taskAttachmentMimeFromFilename(displayName),
			size: info.Size(),
		}, true
	}
	return resolvedTaskAttachmentFile{}, false
}

func inferTaskAttachmentFileIDFromURL(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	marker := "/attachments/"
	idx := strings.LastIndex(rawURL, marker)
	if idx < 0 {
		return ""
	}
	value := rawURL[idx+len(marker):]
	if cut := strings.IndexAny(value, "?#/"); cut >= 0 {
		value = value[:cut]
	}
	if decoded, err := url.PathUnescape(value); err == nil {
		value = decoded
	}
	if strings.HasPrefix(strings.ToLower(value), "fil_") {
		return value
	}
	return ""
}

func taskAttachmentMimeFromFilename(filename string) string {
	if ext := strings.TrimSpace(filepath.Ext(filename)); ext != "" {
		if value := mime.TypeByExtension(ext); value != "" {
			return strings.Split(value, ";")[0]
		}
	}
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".pdf":
		return "application/pdf"
	case ".txt":
		return "text/plain"
	case ".md":
		return "text/markdown"
	case ".json":
		return "application/json"
	case ".csv":
		return "text/csv"
	case ".zip":
		return "application/zip"
	default:
		return "application/octet-stream"
	}
}

func extensionFromTaskAttachmentMime(contentType string) string {
	if extensions, err := mime.ExtensionsByType(strings.TrimSpace(contentType)); err == nil && len(extensions) > 0 {
		return extensions[0]
	}
	switch strings.TrimSpace(strings.ToLower(contentType)) {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "application/pdf":
		return ".pdf"
	case "text/plain":
		return ".txt"
	default:
		return ".bin"
	}
}

func decodeTaskAttachmentFilename(raw string, fallback string) string {
	name := strings.TrimSpace(raw)
	if decoded, err := url.QueryUnescape(name); err == nil {
		name = decoded
	}
	name = filepath.Base(strings.ReplaceAll(strings.ReplaceAll(name, "\\", "/"), "\x00", ""))
	if strings.TrimSpace(name) == "" || name == "." || name == string(os.PathSeparator) {
		name = fallback
	}
	return safeTaskAttachmentFilename(name)
}

func safeTaskAttachmentFilename(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "attachment.bin"
	}
	out := strings.Builder{}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			out.WriteRune(r)
		case r == '.', r == '_', r == '-', r == ' ':
			out.WriteRune(r)
		default:
			out.WriteRune('_')
		}
	}
	cleaned := strings.TrimSpace(out.String())
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "attachment.bin"
	}
	runes := []rune(cleaned)
	if len(runes) > 160 {
		cleaned = string(runes[len(runes)-160:])
	}
	return cleaned
}

func safeTaskAttachmentPathPart(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "_"
	}
	out := strings.Builder{}
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			out.WriteRune(r)
		case r == '.', r == '_', r == '-':
			out.WriteRune(r)
		default:
			out.WriteRune('_')
		}
	}
	cleaned := strings.Trim(out.String(), ".")
	if cleaned == "" {
		return "_"
	}
	return cleaned
}

func newTaskAttachmentID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "att_" + strings.ReplaceAll(time.Now().UTC().Format("20060102150405.000000000"), ".", "")
	}
	return "att_" + hex.EncodeToString(buf[:])
}

func firstNonNil(values ...any) any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func (s *Service) updateTaskCompat(ctx context.Context, id string, patch map[string]any) (map[string]any, bool, error) {
	if id = strings.TrimSpace(id); id == "" {
		return nil, false, nil
	}
	if task, ok, err := s.tasks.Update(ctx, id, patch); err != nil || ok {
		if err != nil || !ok {
			return nil, ok, err
		}
		if s.db == nil {
			_ = s.appendLegacyTaskUpdate(id, patch)
		}
		return taskRecordAsLegacy(task), true, nil
	}
	if err := s.appendLegacyTaskUpdate(id, patch); err != nil {
		if !errors.Is(err, errNoLegacyTaskFile) {
			return nil, false, err
		}
		task, ok, err := s.tasks.Update(ctx, id, patch)
		if err != nil || !ok {
			return nil, ok, err
		}
		return taskRecordAsLegacy(task), true, nil
	}
	task, found, err := s.findLegacyTask(id)
	return task, found, err
}

var errNoLegacyTaskFile = errors.New("legacy task jsonl file is not configured")

func (s *Service) appendLegacyTaskUpdate(id string, patch map[string]any) error {
	file := strings.TrimSpace(s.config.LegacyTasksFile)
	if file == "" && strings.HasSuffix(strings.ToLower(strings.TrimSpace(s.config.TasksFile)), ".jsonl") {
		file = strings.TrimSpace(s.config.TasksFile)
	}
	if file == "" {
		return errNoLegacyTaskFile
	}
	row := cloneMap(patch)
	row["_update_for"] = id
	row["at"] = time.Now().UTC().Format(time.RFC3339)
	return appendJSONL(file, row)
}

func appendJSONL(file string, row map[string]any) error {
	if strings.TrimSpace(file) == "" {
		return errNoLegacyTaskFile
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	body, err := json.Marshal(row)
	if err != nil {
		return err
	}
	fh, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer fh.Close()
	_, err = fh.Write(append(body, '\n'))
	return err
}

func taskRecordAsLegacy(task TaskRecord) map[string]any {

	record := cloneMap(task.Metadata)
	authoritative := map[string]any{
		"id":             task.ID,
		"message":        task.Title,
		"details":        task.Description,
		"status":         task.Status,
		"priority":       task.Priority,
		"created_by":     task.Creator,
		"created_at":     task.CreatedAt.Format(time.RFC3339),
		"last_update_at": task.UpdatedAt.Format(time.RFC3339),
		"due_at":         task.DueAt,
		"completed_at":   task.CompletedAt,
		"assignee":       task.Assignee,
		"creator":        task.Creator,
	}
	for key, value := range authoritative {
		record[key] = value
	}
	assignees := anyStrings(record["assignees"])
	if len(assignees) == 0 && task.Assignee != "" {
		assignees = []string{task.Assignee}
	}
	if len(assignees) > 0 {
		record["assignees"] = assignees
	}

	applyRecurringStatus(record, task.Metadata, time.Now())
	return record
}

func readOptionalJSONMap(r *http.Request) map[string]any {
	if r.Body == nil {
		return map[string]any{}
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil || len(strings.TrimSpace(string(body))) == 0 {
		return map[string]any{}
	}
	var out map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.UseNumber()
	if err := decoder.Decode(&out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func containsWorkerUsername(values []string, username string) bool {
	username = normalizeUsername(username)
	for _, value := range values {
		if normalizeUsername(value) == username {
			return true
		}
	}
	return false
}

func normalizeWorkerUsernames(values []string) []string {
	seen := map[string]struct{}{}
	out := []string{}
	for _, value := range values {
		value = normalizeUsername(strings.TrimPrefix(value, "@"))
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func parseWorkerTime(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}

	for _, layout := range []string{
		time.RFC3339,
		"2006-01-02 15:04:05-07",
		"2006-01-02 15:04:05-0700",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if ts, err := time.Parse(layout, value); err == nil {
			return ts, true
		}
	}
	return time.Time{}, false
}

func plannerStatus(slots []map[string]any, milestones []map[string]any) string {
	if len(slots) > 0 {
		return "planned"
	}
	if len(milestones) > 0 {
		return "pending"
	}
	return "empty"
}

func dailyPlannerStatus(slots []map[string]any, eligible []map[string]any, blocked []map[string]any, alreadyPlanned []map[string]any) (string, string) {
	if len(slots) > 0 {
		return "planned", ""
	}
	if len(eligible) > 0 {
		return "pending", ""
	}
	if len(blocked) > 0 {
		return "blocked", "blocked-by-dependency"
	}
	if len(alreadyPlanned) > 0 {
		return "already-planned", "already-planned"
	}
	return "empty", "no-active-milestones"
}

func compactDailyPlanSlot(task map[string]any) map[string]any {
	return map[string]any{
		"id":                   stringFromAny(task["id"]),
		"message":              firstString(stringFromAny(task["message"]), stringFromAny(task["title"])),
		"details":              stringFromAny(task["details"]),
		"slot_start":           stringFromAny(task["slot_start"]),
		"slot_end":             stringFromAny(task["slot_end"]),
		"display_slot_label":   stringFromAny(task["display_slot_label"]),
		"status":               stringFromAny(task["status"]),
		"parent_milestone_id":  firstString(stringFromAny(task["parent_milestone_id"]), stringFromAny(task["parent_id"])),
		"generated_by":         firstString(stringFromAny(task["generated_by"]), "unknown"),
		"source_type":          stringFromAny(task["source_type"]),
		"carried_from_task_id": stringFromAny(task["carried_from_task_id"]),
		"reason":               stringFromAny(task["reason"]),
		"creator_username":     stringFromAny(task["creator_username"]),
		"slot_index":           task["slot_index"],
		"checklist":            anySlice(task["checklist"]),
		"is_grandchild":        true,
	}
}

func compactDailyPlanMilestone(task map[string]any) map[string]any {
	return map[string]any{
		"id":                  stringFromAny(task["id"]),
		"message":             firstString(stringFromAny(task["message"]), stringFromAny(task["title"])),
		"start_at":            stringFromAny(task["start_at"]),
		"end_at":              stringFromAny(task["end_at"]),
		"estimated_hours":     task["estimated_hours"],
		"depends_on_task_ids": anyStrings(task["depends_on_task_ids"]),
	}
}

func compactDailyPlanSchedulable(task map[string]any) map[string]any {
	return map[string]any{
		"id":                   stringFromAny(task["id"]),
		"message":              firstString(stringFromAny(task["message"]), stringFromAny(task["title"])),
		"due_at":               stringFromAny(task["due_at"]),
		"status":               stringFromAny(task["status"]),
		"source_type":          firstString(stringFromAny(task["source_type"]), "task"),
		"carried_from_task_id": stringFromAny(task["carried_from_task_id"]),
	}
}

func milestoneActiveToday(task map[string]any, start time.Time, end time.Time) bool {
	if raw := stringFromAny(task["start_at"]); raw != "" {
		if ts, ok := parseWorkerTime(raw); ok && ts.After(end) {
			return false
		}
	}
	if raw := stringFromAny(task["end_at"]); raw != "" {
		if ts, ok := parseWorkerTime(raw); ok && ts.Before(start) {
			return false
		}
	}
	return true
}

func milestoneBlocked(task map[string]any, doneTasks map[string]struct{}) bool {
	for _, dep := range anyStrings(task["depends_on_task_ids"]) {
		dep = strings.TrimSpace(dep)
		if dep == "" {
			continue
		}
		if _, ok := doneTasks[dep]; !ok {
			return true
		}
	}
	return false
}

func dailyPlanAlreadyGeneratedFor(task map[string]any, date string) bool {
	for _, value := range anyStrings(task["daily_plan_generated_for"]) {
		if strings.HasPrefix(value, date) {
			return true
		}
	}
	text := stringFromAny(task["daily_plan_generated_for"])
	return text == date || strings.Contains(text, date)
}

func dailyPlanSchedulableTask(task map[string]any, username string, now time.Time) bool {
	if hardDeletedTask(task) || !taskHasUser(task, username) || !strings.EqualFold(stringFromAny(task["status"]), "open") {
		return false
	}
	if boolFromAny(task["is_project"]) || boolFromAny(task["is_parent"]) || boolFromAny(task["is_milestone"]) {
		return false
	}
	if raw := stringFromAny(task["due_at"]); raw != "" {
		if ts, ok := parseWorkerTime(raw); ok && ts.Before(now.Add(24*time.Hour)) {
			return true
		}
	}
	return boolFromAny(task["daily_plan_continue_next_day"]) || strings.EqualFold(stringFromAny(task["reason"]), "daily-planner-carryover")
}

func dailyPlanOverdueTask(task map[string]any, username string, now time.Time) bool {
	if hardDeletedTask(task) || !taskHasUser(task, username) || !strings.EqualFold(stringFromAny(task["status"]), "open") {
		return false
	}
	ts, ok := parseWorkerTime(stringFromAny(task["due_at"]))
	return ok && ts.Before(now)
}

func truncateRunes(value string, max int) string {
	runes := []rune(strings.TrimSpace(value))
	if len(runes) <= max {
		return string(runes)
	}
	return string(runes[:max])
}

func anyFirstString(value any) string {
	values := anyStrings(value)
	if len(values) == 0 {
		return ""
	}
	return values[0]
}
