package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type RecurringTask struct {
	WorkbenchGoal any `json:"workbench_goal,omitempty"`

	WorkbenchTask       any              `json:"workbench_task,omitempty"`
	WorkbenchAssignedBy string           `json:"workbench_assigned_by,omitempty"`
	ID                  string           `json:"id"`
	Title               string           `json:"title"`
	Description         string           `json:"description,omitempty"`
	Priority            string           `json:"priority,omitempty"`
	Assignees           []string         `json:"assignees"`
	Creator             string           `json:"creator,omitempty"`
	Recurrence          string           `json:"recurrence"`
	DueAt               string           `json:"due_at,omitempty"`
	Source              string           `json:"source,omitempty"`
	PlanKind            string           `json:"plan_kind,omitempty"`
	ValueLevel          string           `json:"value_level,omitempty"`
	Quadrant            string           `json:"quadrant,omitempty"`
	EstimateHours       float64          `json:"estimate_hours,omitempty"`
	DeliverableExpected string           `json:"deliverable_expected,omitempty"`
	DeliverableType     string           `json:"deliverable_type,omitempty"`
	Attachments         []map[string]any `json:"attachments,omitempty"`
	Active              bool             `json:"active"`

	StoppedAt  string `json:"stopped_at,omitempty"`
	StopReason string `json:"stop_reason,omitempty"`
	LastRun    string `json:"last_run,omitempty"`
	CreatedAt  string `json:"created_at,omitempty"`
}

var recurringMu sync.Mutex

func workerLocation() *time.Location {
	if loc, err := time.LoadLocation("Asia/Tokyo"); err == nil {
		return loc
	}
	return time.FixedZone("JST", 9*3600)
}
func workerLocalToday(now time.Time) string {
	return now.In(workerLocation()).Format("2006-01-02")
}

func recurringDueAtForDay(templateDueAt string, day time.Time) string {
	templateDueAt = strings.TrimSpace(templateDueAt)
	if templateDueAt == "" {
		return ""
	}
	parsed, err := time.Parse(time.RFC3339, templateDueAt)
	if err != nil {
		return templateDueAt
	}
	loc := workerLocation()
	base := parsed.In(loc)
	target := time.Date(day.In(loc).Year(), day.In(loc).Month(), day.In(loc).Day(), base.Hour(), base.Minute(), base.Second(), base.Nanosecond(), loc)
	return target.UTC().Format(time.RFC3339)
}

func recurringCreatedAtForDay(templateCreatedAt string, day time.Time) time.Time {
	templateCreatedAt = strings.TrimSpace(templateCreatedAt)
	if templateCreatedAt == "" {
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339, templateCreatedAt)
	if err != nil {
		return time.Time{}
	}
	loc := workerLocation()
	base := parsed.In(loc)
	return time.Date(day.In(loc).Year(), day.In(loc).Month(), day.In(loc).Day(), base.Hour(), base.Minute(), base.Second(), base.Nanosecond(), loc).UTC()
}

func (s *Service) recurringStorePath() string {
	base := strings.TrimSpace(s.config.TasksFile)
	if base == "" {
		base = filepath.Join("data", "tasks.json")
	}
	return filepath.Join(filepath.Dir(base), "recurring-tasks.json")
}

func (s *Service) loadRecurring() []RecurringTask {
	body, err := os.ReadFile(s.recurringStorePath())
	if err != nil {
		return nil
	}
	var out []RecurringTask
	if json.Unmarshal(body, &out) != nil {
		return nil
	}
	return out
}

func (s *Service) saveRecurring(list []RecurringTask) error {
	path := s.recurringStorePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	body, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, body, 0o644)
}

func normalizeRecurrence(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "daily", "every-day", "everyday":
		return "daily"
	case "weekdays", "workdays", "weekday":
		return "weekdays"
	default:
		return ""
	}
}

func normalizeRepeatRuleFromBody(body map[string]any) (string, bool) {
	if body == nil {
		return "", false
	}
	_, hasRepeatRule := body["repeat_rule"]
	_, hasRecurrence := body["recurrence"]
	if !hasRepeatRule && !hasRecurrence {
		return "", false
	}
	return normalizeRecurrence(firstString(stringFrom(body, "repeat_rule"), stringFrom(body, "recurrence"))), true
}

func (s *Service) upsertRecurringTemplate(t RecurringTask, today string) {
	t.Recurrence = normalizeRecurrence(t.Recurrence)
	if t.Recurrence == "" {
		return
	}
	t.Active = true
	t.StoppedAt, t.StopReason = "", ""
	if t.LastRun == "" {
		t.LastRun = today
	}
	if t.CreatedAt == "" {
		t.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if t.ID == "" {
		t.ID = "recur-" + time.Now().UTC().Format("20060102150405.000000")
	}
	s.bindRecurringIndex()
	defer invalidateRecurringIndex()
	if s.recurringTasks != nil {
		_ = s.recurringTasks.Upsert(context.Background(), t)
		return
	}
	recurringMu.Lock()
	defer recurringMu.Unlock()
	list := s.loadRecurring()
	found := false
	for i := range list {
		if list[i].ID == t.ID {
			list[i] = t
			found = true
			break
		}
	}
	if !found {
		list = append(list, t)
	}
	_ = s.saveRecurring(list)
}

func shouldRunRecurringOn(day time.Time, recurrence string) bool {
	switch recurrence {
	case "daily":
		return true
	case "weekdays":
		wd := day.Weekday()
		return wd != time.Saturday && wd != time.Sunday
	default:
		return false
	}
}

func (s *Service) dispatchRecurringTasks(ctx context.Context, now time.Time) error {
	list, err := s.recurringSnapshot(ctx)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return nil
	}
	loc := workerLocation()
	today := now.In(loc).Format("2006-01-02")
	day := now.In(loc)
	changed := false
	for i := range list {
		t := &list[i]
		if !t.Active || normalizeRecurrence(t.Recurrence) == "" {
			continue
		}
		if t.LastRun >= today {
			continue
		}
		if !shouldRunRecurringOn(day, normalizeRecurrence(t.Recurrence)) {

			t.LastRun = today
			changed = true
			continue
		}

		if s.digestIsHoliday(ctx, today) {
			t.LastRun = today
			changed = true
			continue
		}

		if fireAt := recurringCreatedAtForDay(t.CreatedAt, day); !fireAt.IsZero() && now.Before(fireAt) {
			continue
		}
		instance := taskRecordFromRecurring(*t, day)
		if _, _, err := s.createTaskDeduped(ctx, instance); err != nil {
			continue
		}
		t.LastRun = today
		changed = true
	}
	if changed {
		runByID := map[string]string{}
		for _, t := range list {
			runByID[t.ID] = t.LastRun
		}
		if s.recurringTasks != nil {
			_ = s.recurringTasks.UpdateLastRun(ctx, runByID)
		} else {
			recurringMu.Lock()

			latest := s.loadRecurring()
			for i := range latest {
				if lr, ok := runByID[latest[i].ID]; ok && lr > latest[i].LastRun {
					latest[i].LastRun = lr
				}
			}
			_ = s.saveRecurring(latest)
			recurringMu.Unlock()
		}
	}
	return nil
}

func (s *Service) recurringInstanceDates(ctx context.Context, templateID string) map[string]bool {
	out := map[string]bool{}
	if s.tasks == nil {
		return out
	}

	result, err := s.queryTasksReported(ctx, "recurring-instance-dates", TaskQuery{MetadataEquals: map[string]string{"recur_template_id": templateID}})
	if err != nil {
		return out
	}
	for _, r := range result.Records {
		if stringFromAny(r.Metadata["recur_template_id"]) != templateID {
			continue
		}
		if strings.EqualFold(r.Status, "cancelled") || taskDeletedForDedupe(r) {
			continue
		}
		if d := validPlanDate(stringFromAny(r.Metadata["plan_date"])); d != "" {
			out[d] = true
		}
	}
	return out
}

func (s *Service) materializeRecurringWeek(ctx context.Context, t RecurringTask, fromDate string) string {
	recurrence := normalizeRecurrence(t.Recurrence)
	if recurrence == "" || strings.TrimSpace(t.ID) == "" || s.tasks == nil {
		return ""
	}
	loc := workerLocation()
	base, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(fromDate), loc)
	if err != nil {
		return ""
	}
	sunday := base.AddDate(0, 0, 6-((int(base.Weekday())+6)%7))
	existing := s.recurringInstanceDates(ctx, t.ID)
	last := ""
	for day := base.AddDate(0, 0, 1); !day.After(sunday); day = day.AddDate(0, 0, 1) {
		if !shouldRunRecurringOn(day, recurrence) {
			continue
		}
		date := day.Format("2006-01-02")
		if s.digestIsHoliday(ctx, date) {
			continue
		}
		if existing[date] {
			last = date
			continue
		}
		instance := taskRecordFromRecurring(t, day)
		_, err := s.createTaskWithVoiceReminders(ctx, instance)
		if err != nil {
			break
		}
		last = date
	}
	return last
}

func (s *Service) cancelFutureRecurringInstances(ctx context.Context, templateID, actor string) int {
	templateID = strings.TrimSpace(templateID)
	if templateID == "" || s.tasks == nil {
		return 0
	}
	today := workerLocalToday(time.Now())
	result, err := s.queryTasksReported(ctx, "recurring-cancel-future", TaskQuery{
		MetadataEquals: map[string]string{"recur_template_id": templateID},
		Statuses:       []string{"open"},
	})
	if err != nil {
		return 0
	}
	cancelled := 0
	for _, r := range result.Records {
		if stringFromAny(r.Metadata["recur_template_id"]) != templateID {
			continue
		}

		if actor != "" && normalizeUsername(r.Creator) != actor {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(r.Status), "open") {
			continue
		}
		planDate := validPlanDate(stringFromAny(r.Metadata["plan_date"]))
		if planDate == "" || planDate <= today {
			continue
		}
		if _, ok, err := s.tasks.Update(ctx, r.ID, map[string]any{"status": "cancelled"}); err != nil || !ok {
			continue
		}
		s.recordTransition(ctx, r.ID, actor, "recurring_stopped", "open", "cancelled", "重复已停止,取消未来实例")
		cancelled++
	}
	return cancelled
}

func (s *Service) recurringSnapshot(ctx context.Context) ([]RecurringTask, error) {
	list, err := s.recurringSnapshotRaw(ctx)
	if err == nil {
		s.bindRecurringIndex()
		setRecurringIndex(list)
	}
	return list, err
}

func (s *Service) recurringSnapshotRaw(ctx context.Context) ([]RecurringTask, error) {
	if s.recurringTasks != nil {
		return s.recurringTasks.List(ctx)
	}
	recurringMu.Lock()
	defer recurringMu.Unlock()
	return s.loadRecurring(), nil
}

const (
	recurringStopByUser  = "stopped"
	recurringStopWeekEnd = "week_done"
)

func (s *Service) deactivateRecurringTemplate(ctx context.Context, id string, creator string) error {
	return s.deactivateRecurringTemplateFor(ctx, id, creator, recurringStopByUser)
}

func (s *Service) deactivateRecurringTemplateFor(ctx context.Context, id string, creator string, reason string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	creator = normalizeUsername(creator)
	s.bindRecurringIndex()
	defer invalidateRecurringIndex()
	if s.recurringTasks != nil {
		_, err := s.recurringTasks.Deactivate(ctx, id, creator, reason)
		return err
	}
	recurringMu.Lock()
	defer recurringMu.Unlock()
	list := s.loadRecurring()
	changed := false
	for i := range list {
		if list[i].ID != id {
			continue
		}
		if creator != "" && normalizeUsername(list[i].Creator) != creator {
			continue
		}
		if markRecurringStopped(&list[i], reason) {
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return s.saveRecurring(list)
}

func (s *Service) handleRecurringTasks(w http.ResponseWriter, r *http.Request, parts []string) {
	identity, _ := s.sessionIdentity(r)
	me := normalizeUsername(identity.Username)
	switch r.Method {
	case http.MethodGet:
		all, err := s.recurringSnapshot(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		out := []RecurringTask{}
		for _, t := range all {
			if t.Active && (me == "" || normalizeUsername(t.Creator) == me) {
				out = append(out, t)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "recurring": out})
	case http.MethodDelete:
		if len(parts) < 2 || strings.TrimSpace(parts[1]) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "id required"})
			return
		}
		id := strings.TrimSpace(parts[1])
		if s.recurringTasks != nil {
			removed, err := s.recurringTasks.Deactivate(r.Context(), id, me, recurringStopByUser)
			s.bindRecurringIndex()
			invalidateRecurringIndex()
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}

			cancelled := s.cancelFutureRecurringInstances(r.Context(), id, me)
			writeJSON(w, http.StatusOK, map[string]any{"ok": removed || cancelled > 0, "cancelled_future": cancelled})
			return
		}
		recurringMu.Lock()
		list := s.loadRecurring()
		removed, changed := false, false
		for i := range list {
			if list[i].ID == id && (me == "" || normalizeUsername(list[i].Creator) == me) {
				if list[i].Active {
					removed = true
				}
				if markRecurringStopped(&list[i], recurringStopByUser) {
					changed = true
				}
			}
		}
		if changed {
			_ = s.saveRecurring(list)
		}
		recurringMu.Unlock()
		s.bindRecurringIndex()
		invalidateRecurringIndex()
		cancelled := s.cancelFutureRecurringInstances(r.Context(), id, me)
		writeJSON(w, http.StatusOK, map[string]any{"ok": removed || cancelled > 0, "cancelled_future": cancelled})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func taskRecordFromRecurring(t RecurringTask, day time.Time) TaskRecord {
	assignees := normalizeWorkerUsernames(t.Assignees)
	assignee := ""
	if len(assignees) > 0 {
		assignee = assignees[0]
	}
	priority := strings.TrimSpace(t.Priority)
	if priority == "" {
		priority = "normal"
	}
	dueAt := recurringDueAtForDay(t.DueAt, day)
	recurrence := normalizeRecurrence(t.Recurrence)
	metadata := map[string]any{
		"source":            firstString(strings.TrimSpace(t.Source), "jclaw-worker-recurring"),
		"assignees":         assignees,
		"recurring":         true,
		"recur_template_id": t.ID,
		"recur_kind":        recurrence,
		"repeat_rule":       recurrence,
		"recurrence":        recurrence,
	}

	if strings.TrimSpace(dueAt) == "" {
		metadata["week_of"] = isoWeekOf(day)
		metadata["plan_date"] = day.Format("2006-01-02")
		metadata["plan_status"] = "approved"
		planAutoStartMeta(metadata, nil, assignee, time.Now())
		if pk := strings.TrimSpace(t.PlanKind); pk != "" {
			metadata["plan_kind"] = pk
		} else {
			metadata["plan_kind"] = "execute"
		}
		if t.EstimateHours > 0 {
			metadata["estimate_hours"] = t.EstimateHours
		}
		valueLevel := firstString(strings.TrimSpace(t.ValueLevel), "normal")
		metadata["value_level"] = valueLevel
		metadata["quadrant"] = firstString(strings.TrimSpace(t.Quadrant), planQuadrant(t.PlanKind, valueLevel))
		if deliverable := strings.TrimSpace(t.DeliverableExpected); deliverable != "" {
			metadata["deliverable_expected"] = deliverable
		}
		if deliverableType := strings.TrimSpace(t.DeliverableType); deliverableType != "" {
			metadata["deliverable_type"] = deliverableType
		} else if strings.TrimSpace(t.DeliverableExpected) != "" {
			metadata["deliverable_type"] = "note"
		}
		if len(t.Attachments) > 0 {
			metadata["attachments"] = normalizeAttachments(t.Attachments)
		}
	}
	if t.WorkbenchGoal != nil {
		metadata["workbench_goal"] = t.WorkbenchGoal
		metadata["inserted_by"] = t.WorkbenchAssignedBy
	}
	if t.WorkbenchTask != nil {
		metadata["workbench_task"] = t.WorkbenchTask
		metadata["inserted_by"] = t.WorkbenchAssignedBy
	}
	return TaskRecord{
		Title:       t.Title,
		Description: t.Description,
		Status:      "open",
		Priority:    priority,
		Assignee:    assignee,
		Creator:     normalizeUsername(t.Creator),
		DueAt:       dueAt,
		CreatedAt:   recurringCreatedAtForDay(t.CreatedAt, day),
		Metadata:    metadata,
	}
}

func markRecurringStopped(t *RecurringTask, reason string) bool {
	changed := false
	if t.Active {
		t.Active = false
		changed = true
	}
	if reason == recurringStopByUser {
		if t.StoppedAt == "" {
			t.StoppedAt = time.Now().UTC().Format(time.RFC3339)
			changed = true
		}
		if t.StopReason != recurringStopByUser {
			t.StopReason = recurringStopByUser
			changed = true
		}
	} else if t.StopReason == "" && t.StoppedAt == "" {
		t.StopReason = reason
		changed = true
	}
	return changed
}
