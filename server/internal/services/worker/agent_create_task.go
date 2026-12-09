package worker

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

type createMyTaskInput struct {
	Title         string  `json:"title" jsonschema:"任务标题" jclaw:"minLength=1,maxLength=200"`
	Details       string  `json:"details,omitempty" jsonschema:"任务说明" jclaw:"maxLength=2000"`
	Assignee      string  `json:"assignee,omitempty" jsonschema:"负责人账号。必须是 find_assignable_person 返回的账号；省略表示自己" jclaw:"maxLength=80"`
	Priority      string  `json:"priority,omitempty" jsonschema:"优先级" jclaw:"enum=low|normal|high|urgent"`
	DueAt         string  `json:"due_at,omitempty" jsonschema:"截止时间。带时区，如 2026-11-12T18:00:00+09:00" jclaw:"format=date-time"`
	PlanDate      string  `json:"plan_date,omitempty" jsonschema:"计划日期。YYYY-MM-DD" jclaw:"format=date"`
	EstimateHours float64 `json:"estimate_hours,omitempty" jsonschema:"预计工时" jclaw:"minimum=0.1,maximum=24"`
}

func (s *Service) handleAgentCreateTask(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	username := normalizeUsername(identity.Username)
	if !ok || username == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	taskBody, err := agentCreateTaskBody(body, username)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if planBody, ok := agentSelfPlanItemBody(taskBody, username, time.Now()); ok {

		encoded, _ := json.Marshal(planBody)
		planReq := r.Clone(r.Context())
		planReq.Body = io.NopCloser(bytes.NewReader(encoded))
		planReq.ContentLength = int64(len(encoded))
		s.handlePlanItemsRoot(w, planReq)
		return
	}
	created, deduped, err := s.createAuthorizedTask(r.Context(), identity, r, taskBody, TaskCreateSource{
		Name: "jclaw-worker-go", Dedupe: true,
	}, nil)
	if err != nil {
		writeTaskCreateError(w, err)
		return
	}
	if !deduped {
		s.recordTaskAssigned(r.Context(), created)
	}
	status := http.StatusCreated
	if deduped {
		status = http.StatusOK
	}
	writeJSON(w, status, map[string]any{"ok": true, "task_id": created.ID, "task": created, "deduped": deduped})
}

func agentCreateTaskBody(body map[string]any, actor string) (map[string]any, error) {
	title := strings.TrimSpace(stringFromAny(body["title"]))
	if title == "" {
		return nil, errBadRequest("请填写「任务标题」（title）")
	}
	if len([]rune(title)) > 200 {
		return nil, errBadRequest("「任务标题」不能超过 200 字")
	}
	assignee := normalizeUsername(strings.TrimPrefix(strings.TrimSpace(stringFromAny(body["assignee"])), "@"))
	if strings.ContainsAny(assignee, ",，、 ") {
		return nil, errBadRequest("一次只能指派一位负责人，请分开创建")
	}
	if assignee == "" {
		assignee = actor
	}
	out := map[string]any{
		"title":     title,
		"assignee":  assignee,
		"assignees": []any{assignee},
		"metadata":  map[string]any{"created_via": "agent_action"},
	}
	if details := strings.TrimSpace(stringFromAny(body["details"])); details != "" {
		out["description"] = details
	}
	if priority := strings.ToLower(strings.TrimSpace(stringFromAny(body["priority"]))); priority != "" {
		switch priority {
		case "low", "normal", "high", "urgent":
			out["priority"] = priority
		default:
			return nil, errBadRequest("「优先级」只能是 low、normal、high 或 urgent")
		}
	}
	if dueAt := strings.TrimSpace(stringFromAny(body["due_at"])); dueAt != "" {
		if _, ok := parseWorkerTime(dueAt); !ok {
			return nil, errBadRequest("「截止时间」格式不对，请用 2026-11-12T18:00:00+09:00 这种")
		}
		out["due_at"] = dueAt
	}
	if planDate := strings.TrimSpace(stringFromAny(body["plan_date"])); planDate != "" {
		if validPlanDate(planDate) == "" {
			return nil, errBadRequest("「计划日期」必须是 YYYY-MM-DD")
		}
		out["plan_date"] = planDate
	}
	if raw, present := body["estimate_hours"]; present && raw != nil {
		out["estimate_hours"] = raw
	}
	return out, nil
}

type agentBadRequestError string

func (e agentBadRequestError) Error() string { return string(e) }

func errBadRequest(message string) error { return agentBadRequestError(message) }

func agentSelfPlanItemBody(taskBody map[string]any, actor string, now time.Time) (map[string]any, bool) {
	if normalizeUsername(stringFromAny(taskBody["assignee"])) != actor {
		return nil, false
	}
	planDate := strings.TrimSpace(stringFromAny(taskBody["plan_date"]))
	_, hasHours := taskBody["estimate_hours"]
	if planDate == "" && !hasHours {
		return nil, false
	}
	if planDate == "" {
		planDate = now.In(workerLocation()).Format("2006-01-02")
	}
	out := map[string]any{"title": taskBody["title"], "plan_date": planDate, "week_of": ""}
	for _, key := range []string{"description", "estimate_hours", "due_at"} {
		if value, ok := taskBody[key]; ok {
			out[key] = value
		}
	}
	return out, true
}
