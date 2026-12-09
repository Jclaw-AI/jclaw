package worker

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
)

type agentTaskFlowRoute struct {
	fixedKey, fixedValue string
	fields               []string
	receive              bool
}

var agentTaskFlowRoutes = map[string]agentTaskFlowRoute{
	"agent-reschedule": {fixedKey: "action", fixedValue: "reschedule", fields: []string{"target_date", "plan_date", "estimate_hours", "reason"}, receive: true},
	"agent-delay":      {fixedKey: "state", fixedValue: "delayed", fields: []string{"note", "expected_completion_at", "plan_date", "estimate_hours"}},
	"agent-block":      {fixedKey: "state", fixedValue: "blocked", fields: []string{"note", "expected_completion_at", "plan_date", "estimate_hours"}},
	"agent-resume":     {fixedKey: "state", fixedValue: "normal"},
}

type rescheduleTaskInput struct {
	TargetDate    string  `json:"target_date" jsonschema:"新截止时间。带时区，如 2026-11-14T18:00:00+09:00；用户只说日期时取当天 18:00" jclaw:"format=date-time"`
	PlanDate      string  `json:"plan_date,omitempty" jsonschema:"改到哪天。计划任务才填，YYYY-MM-DD" jclaw:"format=date"`
	EstimateHours float64 `json:"estimate_hours,omitempty" jsonschema:"工时。计划任务才填；省略沿用原工时" jclaw:"minimum=0.1,maximum=24"`
	Reason        string  `json:"reason" jsonschema:"改期原因。至少 5 个字，会写进任务评论" jclaw:"minLength=5,maxLength=500"`
}

type delayTaskInput struct {
	Note                 string  `json:"note" jsonschema:"延期说明。至少 5 个字" jclaw:"minLength=5,maxLength=1000"`
	ExpectedCompletionAt string  `json:"expected_completion_at" jsonschema:"预计新完成时间。带时区，如 2026-11-14T18:00:00+09:00" jclaw:"format=date-time"`
	PlanDate             string  `json:"plan_date,omitempty" jsonschema:"改到哪天。计划任务才填，YYYY-MM-DD" jclaw:"format=date"`
	EstimateHours        float64 `json:"estimate_hours,omitempty" jsonschema:"工时。计划任务才填；省略沿用原工时" jclaw:"minimum=0.1,maximum=24"`
}

type blockTaskInput struct {
	Note                 string  `json:"note" jsonschema:"卡住原因。至少 5 个字，说清卡在哪、需要谁帮忙" jclaw:"minLength=5,maxLength=1000"`
	ExpectedCompletionAt string  `json:"expected_completion_at,omitempty" jsonschema:"预计新完成时间。带时区；用户没说就省略" jclaw:"format=date-time"`
	PlanDate             string  `json:"plan_date,omitempty" jsonschema:"改到哪天。计划任务才填，YYYY-MM-DD" jclaw:"format=date"`
	EstimateHours        float64 `json:"estimate_hours,omitempty" jsonschema:"工时。计划任务才填；省略沿用原工时" jclaw:"minimum=0.1,maximum=24"`
}

func (s *Service) handleAgentTaskFlow(w http.ResponseWriter, r *http.Request, id, segment string) bool {
	route, ok := agentTaskFlowRoutes[segment]
	if !ok {
		return false
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return true
	}
	in := readOptionalJSONMap(r)
	body := map[string]any{route.fixedKey: route.fixedValue}
	for _, key := range route.fields {
		if value, present := in[key]; present && value != nil {
			body[key] = value
		}
	}
	encoded, _ := json.Marshal(body)
	forward := r.Clone(r.Context())
	forward.Body = io.NopCloser(bytes.NewReader(encoded))
	forward.ContentLength = int64(len(encoded))
	if route.receive {
		s.handleTaskReceive(w, forward, id)
	} else {
		s.handleTaskProgress(w, forward, id)
	}
	return true
}
