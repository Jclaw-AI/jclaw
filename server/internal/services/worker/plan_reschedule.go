package worker

import (
	"context"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

func (s *Service) handlePlanReschedule(w http.ResponseWriter, r *http.Request) {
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
	newDate := validPlanDate(stringFrom(body, "plan_date"))
	reason := strings.TrimSpace(stringFrom(body, "reason"))
	if taskID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "id 必填"})
		return
	}
	if newDate == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "plan_date 必须是 YYYY-MM-DD"})
		return
	}
	if utf8.RuneCountInString(reason) < 2 {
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
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "不是计划任务（没有 plan_kind），不能改计划日期"})
		return
	}
	owner := planItemOwner(rec)
	if !s.canManagePlanOf(r, actor, owner) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "只能改自己或自己管辖范围内成员的计划"})
		return
	}
	oldDate := strings.TrimSpace(stringFromAny(rec.Metadata["plan_date"]))
	oldWeek := firstString(planWeekOfFromPlanDate(oldDate), normalizeWeekOfKey(stringFromAny(rec.Metadata["week_of"])))
	newWeek := planWeekOfFromPlanDate(newDate)

	if oldDate == newDate {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "unchanged": true, "item": planItemView(rec)})
		return
	}

	patch := map[string]any{"metadata": map[string]any{
		"plan_date":     newDate,
		"week_of":       newWeek,
		"slot_start":    "",
		"slot_end":      "",
		"slot_source":   "",
		"slot_overflow": false,
	}}
	updated, _, err := s.tasks.Update(r.Context(), rec.ID, patch)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.recordTransition(r.Context(), rec.ID, actor, "reschedule", "", "", planRescheduleNote(oldDate, newDate, reason))

	_ = s.appendTaskComment(map[string]any{
		"id":              newTaskID(),
		"created_at":      time.Now().UTC().Format(time.RFC3339),
		"task_id":         rec.ID,
		"author_username": actor,
		"author_display":  actor,
		"body":            "【计划改期】" + planRescheduleNote(oldDate, newDate, reason),
	})

	for _, day := range []string{oldDate, newDate} {
		if at, ok := s.planRecomputeInstant(r.Context(), owner, day); ok {
			s.recomputePlanTimeline(r.Context(), owner, at, nil)
		}
	}
	if fresh, found, err := s.tasks.Get(r.Context(), rec.ID); err == nil && found {
		updated = fresh
	}
	capacity := map[string]any{}
	for _, week := range []string{oldWeek, newWeek} {
		if week != "" {
			capacity[week] = s.planWeekCapacity(r.Context(), owner, week)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"unchanged": false,
		"item":      planItemView(updated),
		"from":      oldDate,
		"to":        newDate,
		"old_week":  oldWeek,
		"new_week":  newWeek,
		"capacity":  capacity,
	})
}

func planRescheduleNote(oldDate, newDate, reason string) string {
	from := oldDate
	if from == "" {
		from = "（未排期）"
	}
	return "plan_date " + from + " → " + newDate + " · " + strings.TrimSpace(reason)
}

func (s *Service) planRecomputeInstant(ctx context.Context, owner, planDate string) (time.Time, bool) {
	planDate = validPlanDate(planDate)
	if planDate == "" {
		return time.Time{}, false
	}
	loc := planTimelineLocation(s.countryOf(ctx, owner))
	day, err := time.ParseInLocation("2006-01-02", planDate, loc)
	if err != nil {
		return time.Time{}, false
	}
	return time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, loc), true
}

func (s *Service) planWeekCapacity(ctx context.Context, owner, weekOf string) map[string]any {
	items, _ := s.planItemsForUserWeek(ctx, owner, weekOf)
	_, workingDays, capHours := s.planWeekDays(ctx, weekOf, s.countryOf(ctx, owner), items)
	cap, _ := planWeekAgg(items, capHours)
	cap["working_days"] = workingDays
	return cap
}
