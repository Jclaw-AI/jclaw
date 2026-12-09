package worker

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/serviceauth"
)

var botPrefixPattern = regexp.MustCompile(`(?i)^@jclaw[-a-z0-9]*[\s,:，：、]*`)
var mentionPattern = regexp.MustCompile(`@([a-zA-Z0-9._-]{2,64})`)

func taskFromAuthoritativeBody(body map[string]any, creator string, source string) TaskRecord {
	original := stripBotPrefix(firstString(
		stringFrom(body, "original_text"),
		stringFrom(body, "originalText"),
		stringFrom(body, "user_text"),
		stringFrom(body, "text"),
		stringFrom(body, "message"),
	))
	aiSummary := firstString(stringFrom(body, "ai_summary"), stringFrom(body, "summary"))
	title := firstString(original, stringFrom(body, "title"), aiSummary)
	description := firstString(aiSummary, stringFrom(body, "description"), stringFrom(body, "details"))
	assignees := anyStrings(body["assignees"])
	assignee := firstString(anyFirstString(body["assignees"]), stringFrom(body, "assignee"), stringFrom(body, "assignee_username"))
	if assignee == "" {
		assignee = firstString(extractMentionAssignees(original)...)
	}
	if len(assignees) == 0 && assignee != "" {
		assignees = []string{assignee}
	}
	metadata := map[string]any{
		"source":             firstString(source, "jclaw-worker-go"),
		"original_text":      original,
		"authoritative_body": original,
		"ai_summary":         aiSummary,
		"assignees":          normalizeWorkerUsernames(assignees),
	}
	if recurrence, ok := normalizeRepeatRuleFromBody(body); ok && recurrence != "" {
		metadata["repeat_rule"] = recurrence
		metadata["recurrence"] = recurrence
		metadata["recurring"] = true
	}
	for _, key := range []string{
		"source_channel_id", "source_post_id", "root_post_id", "mattermost_post_id",
		"channel_id", "channel_type", "trace_id", "project_id", "parent_id",
	} {
		if value := strings.TrimSpace(stringFrom(body, key)); value != "" {
			metadata[key] = value
		}
	}
	if extra := mapFromAny(body["metadata"]); len(extra) > 0 {
		for key, value := range extra {
			metadata[key] = value
		}
	}
	if planDate := validPlanDate(stringFrom(body, "plan_date")); planDate != "" {
		metadata["plan_date"] = planDate
	}
	if estimate := firstPositiveNumber(body["estimate_hours"], body["estimated_hours"]); estimate > 0 {
		metadata["estimate_hours"] = estimate
	}

	if atts := normalizeAttachments(body["attachments"]); len(atts) > 0 {
		metadata["attachments"] = atts
	}
	return TaskRecord{
		ID:          strings.TrimSpace(stringFrom(body, "id")),
		Title:       title,
		Description: description,
		Status:      firstString(stringFrom(body, "status"), "open"),
		Priority:    firstString(stringFrom(body, "priority"), "normal"),
		Assignee:    assignee,
		Creator:     firstString(creator, stringFrom(body, "creator"), stringFrom(body, "creator_username")),
		DueAt:       stringFrom(body, "due_at"),
		Metadata:    metadata,
	}
}

func promoteBossAssignmentToPlan(task TaskRecord, now time.Time) TaskRecord {
	if task.Metadata == nil ||
		strings.EqualFold(strings.TrimSpace(stringFromAny(task.Metadata["task_mode"])), "ordinary") ||
		!strings.EqualFold(strings.TrimSpace(stringFromAny(task.Metadata["creator_authority"])), "boss") ||
		strings.TrimSpace(stringFromAny(task.Metadata["plan_kind"])) != "" {
		return task
	}
	creator := normalizeUsername(task.Creator)
	externalAssignment := false
	firstExternal := ""
	for _, assignee := range taskDedupAssignees(task) {
		if assignee != "" && assignee != creator {
			externalAssignment = true
			firstExternal = assignee
			break
		}
	}
	if !externalAssignment {
		return task
	}

	planDate := validPlanDate(stringFromAny(task.Metadata["plan_date"]))
	if planDate == "" {
		if dueAt, ok := parseWorkerTime(task.DueAt); ok {
			planDate = dueAt.In(workerLocation()).Format("2006-01-02")
		} else {
			planDate = workerLocalToday(now)
		}
	}
	planDay, _ := time.ParseInLocation("2006-01-02", planDate, workerLocation())
	if source := strings.TrimSpace(stringFromAny(task.Metadata["source"])); source != "" && source != "assigned" {
		task.Metadata["assignment_origin_source"] = source
	}
	task.Metadata["source"] = "assigned"
	task.Metadata["plan_kind"] = "initiative"
	task.Metadata["plan_status"] = "approved"
	task.Metadata["plan_date"] = planDate
	task.Metadata["week_of"] = isoWeekOf(planDay)
	task.Metadata["assigned_by"] = creator
	task.Metadata["inserted_by"] = creator
	owner := normalizeUsername(task.Assignee)
	if owner == "" || owner == creator {
		owner = firstExternal
	}
	planAutoStartMeta(task.Metadata, nil, owner, now)
	return task
}

type TaskCreateSource struct {
	Name              string
	Dedupe            bool
	authorization     *taskCreateAuthorization
	targetsAuthorized bool
}

type taskCreator interface {
	Create(context.Context, TaskRecord) (TaskRecord, error)
}

type taskCreateRequestError struct {
	Status  int
	Message string
	Cause   error
}

func (e *taskCreateRequestError) Error() string {
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return e.Message
}

func (e *taskCreateRequestError) Unwrap() error { return e.Cause }

func (s *Service) createAuthorizedTask(ctx context.Context, identity requestauth.Identity, r *http.Request, body map[string]any, source TaskCreateSource, creator taskCreator) (TaskRecord, bool, error) {
	if raw := strings.TrimSpace(stringFrom(body, "plan_date")); raw != "" && validPlanDate(raw) == "" {
		return TaskRecord{}, false, &taskCreateRequestError{Status: http.StatusBadRequest, Message: "plan_date must be YYYY-MM-DD"}
	}
	if raw, present, valid := taskEstimateHours(body); present && (!valid || raw < 0 || raw > 10000 || math.IsNaN(raw) || math.IsInf(raw, 0)) {
		return TaskRecord{}, false, &taskCreateRequestError{Status: http.StatusBadRequest, Message: "estimate_hours must be between 0 and 10000"}
	}
	authz := taskCreateAuthorization{}
	if source.authorization != nil {
		authz = *source.authorization
	} else {
		var err error
		authz, err = s.taskCreateAuthorization(ctx, identity, r)
		if err != nil {
			return TaskRecord{}, false, &taskCreateRequestError{Status: http.StatusInternalServerError, Cause: err}
		}
	}
	if !authz.CanCreate {
		return TaskRecord{}, false, &taskCreateRequestError{Status: http.StatusForbidden, Message: "没有创建任务权限"}
	}
	if !source.targetsAuthorized {
		if ok, err := s.taskCreateTargetsAllowed(ctx, authz, identity.Username, taskAssigneesFromBody(body)); err != nil {
			return TaskRecord{}, false, &taskCreateRequestError{Status: http.StatusInternalServerError, Cause: err}
		} else if !ok {
			return TaskRecord{}, false, &taskCreateRequestError{Status: http.StatusForbidden, Message: "没有该派单范围权限"}
		}
	}
	task := taskFromAuthoritativeBody(body, identity.Username, source.Name)
	task = s.stampTaskCreatorAuthority(ctx, task, identity.Roles)
	if source.Name == "jclaw-worker-go" {
		task = promoteBossAssignmentToPlan(task, time.Now())
	}
	if task.Title == "" {
		return TaskRecord{}, false, &taskCreateRequestError{Status: http.StatusBadRequest, Message: "title required"}
	}
	if creator != nil {
		created, err := creator.Create(ctx, task)
		return created, false, err
	}
	if source.Dedupe {
		return s.createTaskDeduped(ctx, task, identity.Roles)
	}
	created, err := s.createTaskWithVoiceReminders(ctx, task, identity.Roles)
	return created, false, err
}

func writeTaskCreateError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	message := err.Error()
	var requestErr *taskCreateRequestError
	if errors.As(err, &requestErr) {
		status = requestErr.Status
		if requestErr.Message != "" {
			message = requestErr.Message
		}
	}
	writeJSON(w, status, map[string]any{"error": message})
}

func validPlanDate(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if _, err := time.Parse("2006-01-02", value); err != nil {
		return ""
	}
	return value
}

func taskEstimateHours(body map[string]any) (float64, bool, bool) {
	for _, key := range []string{"estimate_hours", "estimated_hours"} {
		value := body[key]
		if value == nil {
			continue
		}
		switch typed := value.(type) {
		case float64:
			return typed, true, true
		case float32:
			return float64(typed), true, true
		case int:
			return float64(typed), true, true
		case int64:
			return float64(typed), true, true
		case json.Number:
			parsed, err := typed.Float64()
			return parsed, true, err == nil
		case string:
			parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
			return parsed, true, err == nil
		default:
			return 0, true, false
		}
	}
	return 0, false, true
}

func firstPositiveNumber(values ...any) float64 {
	for _, value := range values {
		if number := numFromAny(value); number > 0 {
			return number
		}
	}
	return 0
}

func stripBotPrefix(value string) string {
	return strings.TrimSpace(botPrefixPattern.ReplaceAllString(strings.TrimSpace(value), ""))
}

func extractMentionAssignees(value string) []string {
	matches := mentionPattern.FindAllStringSubmatch(value, -1)
	out := []string{}
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		username := normalizeUsername(match[1])
		if username == "" || strings.HasPrefix(username, "jclaw") || username == "all" || username == "channel" {
			continue
		}
		out = append(out, username)
	}
	return normalizeWorkerUsernames(out)
}

func (s *Service) handleTaskIntakeCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	creator := ""
	trustedRoles := ""
	identity, hasIdentity := s.sessionIdentity(r)
	if hasIdentity {
		creator = identity.Username
		trustedRoles = identity.Roles
	}
	hasTaskToken := serviceauth.ValidateSharedToken(r, s.config.TaskActionSecret, "X-Task-Action-Token")
	if creator == "" && !hasTaskToken {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
		return
	}

	if creator != "" && !hasTaskToken {
		authz, err := s.taskCreateAuthorization(r.Context(), identity, r)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if !authz.CanCreate {
			writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "没有创建任务权限"})
			return
		}
		if ok, err := s.taskCreateTargetsAllowed(r.Context(), authz, identity.Username, taskAssigneesFromBody(body)); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		} else if !ok {
			writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "没有该派单范围权限"})
			return
		}
	}
	task := taskFromAuthoritativeBody(body, creator, "mattermost-task-intake-go")
	task = s.stampTaskCreatorAuthority(r.Context(), task, trustedRoles)
	if task.Title == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "original_text required"})
		return
	}
	created, deduped, err := s.createTaskDeduped(r.Context(), task, trustedRoles)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	status := http.StatusCreated
	if deduped {
		status = http.StatusOK
	}
	writeJSON(w, status, map[string]any{"ok": true, "task": created, "deduped": deduped})
}
