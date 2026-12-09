package worker

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

func (s *Service) handlePlanLinkWorkbench(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	actor := normalizeUsername(identity.Username)
	body := readOptionalJSONMap(r)
	taskID := strings.TrimSpace(stringFrom(body, "id"))
	reason := strings.TrimSpace(stringFrom(body, "reason"))
	_, taskGiven := body["workbench_task"]
	_, goalGiven := body["workbench_goal"]
	switch {
	case taskID == "":
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "id 必填"})
		return
	case !taskGiven && !goalGiven:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "workbench_task 或 workbench_goal 至少给一个"})
		return
	case (taskGiven && body["workbench_task"] == nil) || (goalGiven && body["workbench_goal"] == nil):
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "这里只能补关联，不能清除关联"})
		return
	case utf8.RuneCountInString(reason) < 2:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "reason 必填（至少 2 个字）"})
		return
	}
	rec, found, err := s.tasks.Get(r.Context(), taskID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "任务不存在"})
		return
	}
	if !isPlanItem(rec) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "不是计划任务（没有 plan_kind），不能关联工作台"})
		return
	}
	owner := planItemOwner(rec)
	if !s.canManagePlanOf(r, actor, owner) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "只能给自己或自己管辖范围内成员的计划补关联"})
		return
	}
	oldTaskID := stringFromAny(mapFromAny(rec.Metadata["workbench_task"])["id"])
	oldProject, oldCycle := workbenchGoalIDs(rec.Metadata["workbench_goal"])
	wantTaskID := stringFromAny(mapFromAny(body["workbench_task"])["id"])
	if taskGiven && oldTaskID != "" && oldTaskID != wantTaskID {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "这条计划已关联别的工作台任务，回填只补不改", "code": "workbench_link_exists"})
		return
	}

	wbTask, _, okTask := s.resolveWorkbenchTask(w, r, body, owner, rec.Metadata["workbench_task"])
	if !okTask {
		return
	}
	wantProject, wantCycle := workbenchGoalIDs(body["workbench_goal"])
	if oldProject != "" && (oldProject != wantProject || oldCycle != wantCycle) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "这条计划已关联别的工作台目标，回填只补不改", "code": "workbench_link_exists"})
		return
	}
	if (!taskGiven || oldTaskID == wantTaskID) && oldProject == wantProject && oldCycle == wantCycle {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "unchanged": true, "item": planItemView(rec)})
		return
	}
	goal, _, okGoal := s.resolveWorkbenchGoal(w, r, body, owner, rec.Metadata["workbench_goal"])
	if !okGoal {
		return
	}
	meta := map[string]any{"workbench_goal": goal}
	if taskGiven {
		meta["workbench_task"] = wbTask
	}

	meta["workbench_linked_by"] = actor
	meta["workbench_linked_at"] = time.Now().UTC().Format(time.RFC3339)
	updated, _, err := s.tasks.Update(r.Context(), rec.ID, map[string]any{"metadata": meta})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	note := planLinkWorkbenchNote(goal, wbTask, reason)
	s.recordTransition(r.Context(), rec.ID, actor, "workbench_link", "", "", note)

	_ = s.appendTaskComment(map[string]any{
		"id":              newTaskID(),
		"created_at":      time.Now().UTC().Format(time.RFC3339),
		"task_id":         rec.ID,
		"author_username": actor,
		"author_display":  actor,
		"body":            "【补关联工作台】" + note,
	})
	if fresh, found, err := s.tasks.Get(r.Context(), rec.ID); err == nil && found {
		updated = fresh
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "unchanged": false, "item": planItemView(updated)})
}

func planLinkWorkbenchNote(goal, task any, reason string) string {
	parts := []string{}
	if g := workbenchSnapshotTitle(goal); g != "" {
		parts = append(parts, "目标「"+g+"」")
	}
	if t := workbenchSnapshotTitle(task); t != "" {
		parts = append(parts, "任务「"+t+"」")
	}
	parts = append(parts, strings.TrimSpace(reason))
	return strings.Join(parts, " · ")
}

func workbenchSnapshotTitle(v any) string {
	if v == nil {
		return ""
	}
	raw, _ := json.Marshal(v)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return truncateRunes(strings.TrimSpace(stringFromAny(m["title"])), 80)
}
