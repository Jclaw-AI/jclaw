package worker

import (
	"context"
	"encoding/json"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"
	"log"
	"strings"
	"time"
)

const (
	feedPlanWorkbenchReview         = "plan_workbench_review"
	workbenchReviewNotifyInterval   = 5 * time.Minute
	workbenchReviewNotifyFreshness  = 72 * time.Hour
	workbenchReviewNotifyNoteLength = 200
)

func (s *Service) dispatchWorkbenchReviewNotifications(ctx context.Context, now time.Time) {
	if s.db == nil || s.feed == nil || strings.TrimSpace(s.config.WorkbenchGoalsURL) == "" || strings.TrimSpace(s.config.WorkbenchTokenFile) == "" {
		return
	}
	if !s.workbenchReviewNotifiedAt.IsZero() && now.Sub(s.workbenchReviewNotifiedAt) < workbenchReviewNotifyInterval {
		return
	}
	s.workbenchReviewNotifiedAt = now
	if err := s.notifyWorkbenchReviews(ctx, now); err != nil {
		log.Printf("worker workbench review notify failed: %v", err)
	}
}

type workbenchLedgerEntry struct {
	exportID, taskID, employeeID, username, workspaceTaskID, title, workDate string
	projectID, cycleID, rootWorkID                                           string
}

func workbenchStringIn(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (s *Service) notifyWorkbenchReviews(ctx context.Context, now time.Time) error {
	feed, err := s.fetchWorkbenchAcceptances(ctx)
	if err != nil {
		return err
	}
	fresh := func(at string) bool {
		t, err := time.Parse(time.RFC3339, at)
		return err == nil && !t.After(now.Add(5*time.Minute)) && now.Sub(t) <= workbenchReviewNotifyFreshness
	}

	reviewsByItem := map[string][]workbenchAcceptance{}
	itemIDs := []string{}
	for _, a := range feed.Acceptances {
		if _, ok := reviewsByItem[a.ItemID]; !ok {
			itemIDs = append(itemIDs, a.ItemID)
		}
		reviewsByItem[a.ItemID] = append(reviewsByItem[a.ItemID], a)
	}
	latestTask := map[string]workbenchTaskAcceptance{}
	latestSelf := map[string]workbenchTaskAcceptance{}
	for _, a := range feed.TaskAcceptances {
		if a.workbenchSelfWork() {

			key := a.workbenchSelfWorkKey()
			if prev, ok := latestSelf[key]; !ok || workbenchTimeAfter(a.ReviewedAt, prev.ReviewedAt) {
				latestSelf[key] = a
			}
			continue
		}
		if prev, ok := latestTask[a.TaskID]; !ok || workbenchTimeAfter(a.ReviewedAt, prev.ReviewedAt) {
			latestTask[a.TaskID] = a
		}
	}
	selfReviews := []workbenchTaskAcceptance{}
	for _, a := range latestSelf {
		if a.Current && fresh(a.ReviewedAt) {
			selfReviews = append(selfReviews, a)
			for _, id := range a.DailyItemIDs {
				if _, ok := reviewsByItem[id]; !ok {
					reviewsByItem[id] = nil
					itemIDs = append(itemIDs, id)
				}
			}
		}
	}
	workspaceIDs := []string{}
	for id, a := range latestTask {
		if a.Current && fresh(a.ReviewedAt) {
			workspaceIDs = append(workspaceIDs, id)
		}
	}
	if len(itemIDs) == 0 && len(workspaceIDs) == 0 {
		return nil
	}
	entries, err := s.workbenchLedgerEntries(ctx, itemIDs, workspaceIDs)
	if err != nil {
		return err
	}
	eligible := map[string]bool{}
	allowed := func(username string) bool {
		if v, ok := eligible[username]; ok {
			return v
		}
		ok, err := s.workbenchGoalEligible(ctx, username)
		eligible[username] = err == nil && ok
		return eligible[username]
	}
	byExport := map[string]workbenchLedgerEntry{}
	for _, e := range entries {
		byExport[e.exportID] = e
	}
	for _, id := range itemIDs {
		e := byExport[id]
		if e.exportID == "" || e.username == "" {
			continue
		}
		var latest *workbenchAcceptance
		for i, a := range reviewsByItem[id] {
			if a.EmployeeID == e.employeeID && (latest == nil || workbenchTimeAfter(a.ReviewedAt, latest.ReviewedAt)) {
				latest = &reviewsByItem[id][i]
			}
		}
		if latest == nil || !latest.Current || !fresh(latest.ReviewedAt) || !allowed(e.username) {
			continue
		}
		s.recordWorkbenchReviewFeed(ctx, e, latest.Decision, latest.Note, "", "workbench-review:"+latest.ID)
	}

	for _, a := range selfReviews {
		var target *workbenchLedgerEntry
		for i, e := range entries {
			if e.employeeID != a.EmployeeID || e.username == "" || e.workspaceTaskID != "" || !workbenchStringIn(a.DailyItemIDs, e.exportID) ||
				e.projectID != a.ProjectID || e.cycleID != a.CycleID || (a.RootWorkID != "" && e.rootWorkID != a.RootWorkID) {
				continue
			}
			target = &entries[i]
			break
		}
		if target == nil || !allowed(target.username) {
			continue
		}
		s.recordWorkbenchReviewFeed(ctx, *target, a.Decision, a.Note, "task_", "workbench-task-review:"+a.ID+":"+target.username)
	}

	for _, wsID := range workspaceIDs {
		a := latestTask[wsID]
		seen := map[string]bool{}
		for _, e := range entries {
			if e.workspaceTaskID != wsID || seen[e.username] || e.username == "" || !allowed(e.username) {
				continue
			}
			seen[e.username] = true
			s.recordWorkbenchReviewFeed(ctx, e, a.Decision, a.Note, "task_", "workbench-task-review:"+a.ID+":"+e.username)
		}
	}
	return nil
}

func (s *Service) workbenchLedgerEntries(ctx context.Context, exportIDs, workspaceIDs []string) ([]workbenchLedgerEntry, error) {
	exportJSON, _ := json.Marshal(exportIDs)
	workspaceJSON, _ := json.Marshal(workspaceIDs)
	rows, err := s.db.QueryContext(ctx, `
SELECT e.export_id, e.task_id, e.employee_id, lower(COALESCE(u.username, e.username)), COALESCE(e.payload->>'workspace_task_id', ''),
       COALESCE(NULLIF(t.title, ''), e.payload->>'title', ''), e.work_date::text,
       COALESCE(e.payload->>'project_id', ''), COALESCE(e.payload->>'cycle_id', ''), COALESCE(e.payload->>'root_work_id', '')
FROM workbench_daily_export_revisions e
LEFT JOIN users u ON `+sqlref.UUIDEq("u.id", "e.employee_id")+`
LEFT JOIN tasks t ON t.legacy_id = e.task_id
WHERE e.export_id IN (SELECT jsonb_array_elements_text($1::jsonb))
   OR e.payload->>'workspace_task_id' IN (SELECT jsonb_array_elements_text($2::jsonb))
ORDER BY e.work_date DESC, e.export_id DESC`, string(exportJSON), string(workspaceJSON))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []workbenchLedgerEntry
	for rows.Next() {
		var e workbenchLedgerEntry
		if err := rows.Scan(&e.exportID, &e.taskID, &e.employeeID, &e.username, &e.workspaceTaskID, &e.title, &e.workDate,
			&e.projectID, &e.cycleID, &e.rootWorkID); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Service) recordWorkbenchReviewFeed(ctx context.Context, e workbenchLedgerEntry, decision, note, scope, dedupe string) {
	note = truncateRunes(strings.TrimSpace(note), workbenchReviewNotifyNoteLength)
	url := taskFeedURL(e.taskID)
	payload := map[string]any{
		"task_id": e.taskID, "task_title": e.title, "decision": decision, "note": note, "scope": strings.TrimSuffix(scope, "_"),
		"export_id": e.exportID, "work_date": e.workDate, "url": url, "ref_type": "task", "ref_id": e.taskID,
	}
	pushData := map[string]any{}
	for k, v := range payload {
		pushData[k] = v
	}
	pushData["kind"] = feedPlanWorkbenchReview
	title := workbenchReviewPushTitle(scope, decision)
	body := e.title
	if note != "" {
		body += " · " + note
	}
	s.recordFeed(ctx, FeedNotification{
		Recipients: []string{e.username},
		Kind:       feedPlanWorkbenchReview,
		Title:      "notif.kind." + feedPlanWorkbenchReview + "." + scope + decision + ".title",
		RefType:    "task",
		RefID:      e.taskID,
		Payload:    payload,
		DedupeKey:  dedupe,
		Push: &PushPayload{
			Title: "JClaw · " + title, Body: body, Kind: feedPlanWorkbenchReview, URL: url, Tag: dedupe,
			Sound: "default", HighPriority: decision != "accepted", Data: pushData,
		},
	})
}

func workbenchReviewPushTitle(scope, decision string) string {
	prefix := "工作台验收"
	if scope != "" {
		prefix = "工作台整项验收"
	}
	switch decision {
	case "accepted":
		return prefix + "通过"
	case "needs_more":
		return prefix + "：需补充"
	default:
		return prefix + "未通过"
	}
}
