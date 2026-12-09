package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

const continuesWorkRejected = "只能续做同一员工、同一目标下的自建工作"

func workbenchGoalIDs(goal any) (string, string) {
	if goal == nil {
		return "", ""
	}
	var ids struct {
		ProjectID string `json:"project_id"`
		CycleID   string `json:"cycle_id"`
	}
	raw, _ := json.Marshal(goal)
	_ = json.Unmarshal(raw, &ids)
	return strings.TrimSpace(ids.ProjectID), strings.TrimSpace(ids.CycleID)
}

func (s *Service) applyContinuesWork(w http.ResponseWriter, ctx context.Context, body map[string]any, owner string, meta map[string]any) bool {
	raw, present := body["continues_work_of"]
	id := strings.TrimSpace(stringFromAny(raw))
	if !present || raw == nil || id == "" {
		return true
	}
	reject := func() bool {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": continuesWorkRejected, "code": "continues_work_rejected"})
		return false
	}
	if !workbenchDailyIDPattern.MatchString(id) {
		return reject()
	}
	prev, found, err := s.tasks.Get(ctx, id)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "暂无法读取被续的计划项，请稍后重试"})
		return false
	}
	if !found || !isPlanItem(prev) || planItemOwner(prev) != normalizeUsername(owner) {
		return reject()
	}
	if prev.Metadata["workbench_task"] != nil || meta["workbench_task"] != nil {
		return reject()
	}
	prevProject, prevCycle := workbenchGoalIDs(prev.Metadata["workbench_goal"])
	newProject, newCycle := workbenchGoalIDs(meta["workbench_goal"])
	if prevProject == "" || prevCycle == "" || prevProject != newProject || prevCycle != newCycle {
		return reject()
	}
	meta["series_id"] = firstString(strings.TrimSpace(stringFromAny(prev.Metadata["series_id"])), prev.ID)
	meta["continues_from"] = prev.ID
	return true
}
