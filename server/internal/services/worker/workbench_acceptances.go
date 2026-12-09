package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type workbenchAcceptance struct {
	ID           string `json:"id"`
	ItemID       string `json:"item_id"`
	ItemRevision int64  `json:"item_revision"`
	EmployeeID   string `json:"employee_id"`
	ProjectID    string `json:"project_id"`
	CycleID      string `json:"cycle_id"`
	Decision     string `json:"decision"`
	Alignment    string `json:"alignment"`
	Note         string `json:"note"`
	ReviewedAt   string `json:"reviewed_at"`
	Current      bool   `json:"current"`
	URL          string `json:"url,omitempty"`
}

type workbenchTaskAcceptance struct {
	TaskID     string `json:"task_id"`
	ID         string `json:"id"`
	Decision   string `json:"decision"`
	Note       string `json:"note"`
	ReviewedAt string `json:"reviewed_at"`
	Current    bool   `json:"current"`

	Source       string   `json:"source,omitempty"`
	EmployeeID   string   `json:"employee_id,omitempty"`
	ProjectID    string   `json:"project_id,omitempty"`
	CycleID      string   `json:"cycle_id,omitempty"`
	RootWorkID   string   `json:"root_work_id,omitempty"`
	DailyItemIDs []string `json:"daily_item_ids,omitempty"`

	PlanItemIDs []string `json:"plan_item_ids,omitempty"`
}

func (a workbenchTaskAcceptance) workbenchSelfWork() bool { return a.Source == "employee" }

func (a workbenchTaskAcceptance) workbenchSelfWorkKey() string {
	group := a.RootWorkID
	if group == "" {
		ids := append([]string(nil), a.DailyItemIDs...)
		sort.Strings(ids)
		group = "daily:" + strings.Join(ids, ",")
	}
	return a.EmployeeID + "|" + a.ProjectID + "|" + a.CycleID + "|" + group
}

type workbenchAcceptanceFeed struct {
	SchemaVersion   int                       `json:"schema_version"`
	Version         int64                     `json:"version"`
	FetchedAt       string                    `json:"fetched_at"`
	Acceptances     []workbenchAcceptance     `json:"acceptances"`
	TaskAcceptances []workbenchTaskAcceptance `json:"task_acceptances"`
}

type workbenchAcceptanceCache struct {
	mu   sync.Mutex
	at   time.Time
	feed workbenchAcceptanceFeed
}

const (
	workbenchAcceptanceTTL       = 30 * time.Second
	workbenchAcceptanceMaxBytes  = 8 << 20
	workbenchAcceptanceMaxRows   = 50000
	workbenchAcceptanceNoteLimit = 2000
	workbenchFeedbackHistory     = 10
)

var workbenchAcceptanceIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,160}$`)

func (s *Service) fetchWorkbenchAcceptances(ctx context.Context) (workbenchAcceptanceFeed, error) {
	s.workbenchAcceptances.mu.Lock()
	defer s.workbenchAcceptances.mu.Unlock()
	if !s.workbenchAcceptances.at.IsZero() && time.Since(s.workbenchAcceptances.at) < workbenchAcceptanceTTL {
		return s.workbenchAcceptances.feed, nil
	}
	data, err := s.workbenchGetLimit(ctx, s.workbenchFeedURL("acceptances", s.config.WorkbenchAcceptancesURL), workbenchAcceptanceMaxBytes)
	if err != nil {
		return workbenchAcceptanceFeed{}, err
	}
	feed, err := s.parseWorkbenchAcceptances(data)
	if err != nil {
		return workbenchAcceptanceFeed{}, err
	}
	s.workbenchAcceptances.at, s.workbenchAcceptances.feed = time.Now(), feed
	return feed, nil
}

func (s *Service) parseWorkbenchAcceptances(data []byte) (workbenchAcceptanceFeed, error) {
	var raw workbenchAcceptanceFeed
	if json.Unmarshal(data, &raw) != nil || raw.SchemaVersion != 1 || len(raw.Acceptances)+len(raw.TaskAcceptances) > workbenchAcceptanceMaxRows {
		return workbenchAcceptanceFeed{}, errWorkbenchUnavailable
	}
	host := ""
	if u, err := url.Parse(s.config.WorkbenchGoalsURL); err == nil {
		host = u.Host
	}
	feed := workbenchAcceptanceFeed{SchemaVersion: 1, Version: raw.Version, FetchedAt: raw.FetchedAt}
	for _, a := range raw.Acceptances {
		reviewed, ok := workbenchJSTTime(a.ReviewedAt)
		if !ok || !workbenchAcceptanceIDPattern.MatchString(a.ID) || !workbenchAcceptanceIDPattern.MatchString(a.ItemID) || a.ItemRevision < 1 ||
			strings.TrimSpace(a.EmployeeID) == "" || !workbenchDecisionValid(a.Decision) ||
			(a.Alignment != "" && a.Alignment != "aligned" && a.Alignment != "partial" && a.Alignment != "off_target") {
			continue
		}
		a.ReviewedAt, a.Note, a.URL = reviewed, truncateRunes(strings.TrimSpace(a.Note), workbenchAcceptanceNoteLimit), workbenchSafeLink(a.URL, host)
		feed.Acceptances = append(feed.Acceptances, a)
	}
	for _, a := range raw.TaskAcceptances {
		reviewed, ok := workbenchJSTTime(a.ReviewedAt)
		if !ok || !workbenchAcceptanceIDPattern.MatchString(a.ID) || !workbenchDecisionValid(a.Decision) {
			continue
		}
		a.PlanItemIDs = nil
		if a.workbenchSelfWork() {
			if !workbenchSelfWorkValid(a) {
				continue
			}
		} else if !workbenchDailyIDPattern.MatchString(a.TaskID) {
			continue
		}
		a.ReviewedAt, a.Note = reviewed, truncateRunes(strings.TrimSpace(a.Note), workbenchAcceptanceNoteLimit)
		feed.TaskAcceptances = append(feed.TaskAcceptances, a)
	}
	return feed, nil
}

func workbenchSelfWorkValid(a workbenchTaskAcceptance) bool {
	if strings.TrimSpace(a.EmployeeID) == "" || !workbenchDailyIDPattern.MatchString(a.ProjectID) || !workbenchDailyIDPattern.MatchString(a.CycleID) ||
		len(a.DailyItemIDs) == 0 || len(a.DailyItemIDs) > 1000 || (a.RootWorkID != "" && !workbenchDailyIDPattern.MatchString(a.RootWorkID)) {
		return false
	}
	for _, id := range a.DailyItemIDs {
		if !workbenchDailyIDPattern.MatchString(id) {
			return false
		}
	}
	return true
}

func workbenchSelfWorkMatches(employeeID string, a workbenchTaskAcceptance, byExport map[string]workbenchExportRow) []string {
	if a.EmployeeID != employeeID {
		return nil
	}
	seen := map[string]bool{}
	out := []string{}
	for _, id := range a.DailyItemIDs {
		e, ok := byExport[id]
		if !ok || e.projectID != a.ProjectID || e.cycleID != a.CycleID || (a.RootWorkID != "" && e.rootWorkID != a.RootWorkID) || e.workspaceTaskID != "" {
			continue
		}
		if !seen[e.taskID] {
			seen[e.taskID] = true
			out = append(out, e.taskID)
		}
	}
	return out
}

func workbenchDecisionValid(v string) bool {
	return v == "accepted" || v == "needs_more" || v == "rejected"
}

func workbenchJSTTime(v string) (string, bool) {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(v))
	if err != nil {
		return "", false
	}
	return t.In(workbenchDailyTokyo).Format(time.RFC3339), true
}

func workbenchSafeLink(raw, host string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || host == "" || u.Host != host || len(raw) > 2048 {
		return ""
	}
	return u.String()
}

type workbenchFeedbackItem struct {
	PlanItemID         string                `json:"plan_item_id"`
	ExportID           string                `json:"export_id"`
	WorkDate           string                `json:"work_date"`
	ExportedRevision   int64                 `json:"exported_revision"`
	Status             string                `json:"status"`
	UpdatedAfterReview bool                  `json:"updated_after_review"`
	Latest             workbenchAcceptance   `json:"latest"`
	Reviews            []workbenchAcceptance `json:"reviews"`
}

type workbenchExportRow struct {
	exportID, taskID, workDate, workspaceTaskID string
	projectID, cycleID, rootWorkID              string
	revision                                    int64
	updatedAt                                   time.Time
}

func (s *Service) handleWorkbenchFeedback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	target := normalizeUsername(firstString(r.URL.Query().Get("target_user"), identity.Username))
	if !s.canManagePlanOf(r, identity.Username, target) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "无权查看该员工的工作台反馈"})
		return
	}
	itemID := strings.TrimSpace(r.URL.Query().Get("item_id"))
	if itemID != "" && !workbenchDailyIDPattern.MatchString(itemID) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "item_id 格式不正确"})
		return
	}
	eligible, err := s.workbenchGoalEligible(r.Context(), target)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "暂无法核对员工部门"})
		return
	}
	empty := map[string]any{"enabled": eligible, "available": true, "items": []any{}, "tasks": []any{}}
	if !eligible || s.db == nil {
		empty["enabled"] = false
		writeJSON(w, http.StatusOK, empty)
		return
	}
	employeeID, exports, err := s.workbenchExportsOf(r.Context(), target, itemID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "暂无法读取导出记录"})
		return
	}
	if len(exports) == 0 {

		writeJSON(w, http.StatusOK, empty)
		return
	}
	feed, err := s.fetchWorkbenchAcceptances(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "available": false, "items": []any{}, "tasks": []any{}, "message": "工作台验收结论暂不可用，请稍后重试"})
		return
	}
	items, tasks := workbenchFeedbackFor(employeeID, exports, feed)
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "available": true, "items": items, "tasks": tasks, "version": feed.Version, "fetched_at": feed.FetchedAt})
}

func (s *Service) workbenchExportsOf(ctx context.Context, username, itemID string) (string, []workbenchExportRow, error) {
	var employeeID string
	if err := s.db.QueryRowContext(ctx, `SELECT id::text FROM users WHERE lower(username) = $1`, username).Scan(&employeeID); err != nil {
		if err == sql.ErrNoRows {
			return "", nil, nil
		}
		return "", nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT e.export_id, e.task_id, e.work_date::text, e.revision, COALESCE(e.payload->>'workspace_task_id', ''), COALESCE(t.updated_at, e.updated_at),
       COALESCE(e.payload->>'project_id', ''), COALESCE(e.payload->>'cycle_id', ''), COALESCE(e.payload->>'root_work_id', '')
FROM workbench_daily_export_revisions e LEFT JOIN tasks t ON t.legacy_id = e.task_id
WHERE e.employee_id = $1 AND ($2 = '' OR e.task_id = $2)
ORDER BY e.work_date DESC, e.export_id
LIMIT 5000`, employeeID, itemID)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	var out []workbenchExportRow
	for rows.Next() {
		var row workbenchExportRow
		if err := rows.Scan(&row.exportID, &row.taskID, &row.workDate, &row.revision, &row.workspaceTaskID, &row.updatedAt,
			&row.projectID, &row.cycleID, &row.rootWorkID); err != nil {
			return "", nil, err
		}
		out = append(out, row)
	}
	return employeeID, out, rows.Err()
}

func workbenchFeedbackFor(employeeID string, exports []workbenchExportRow, feed workbenchAcceptanceFeed) ([]workbenchFeedbackItem, []workbenchTaskAcceptance) {
	byExport := map[string]workbenchExportRow{}
	workspaceTasks := map[string]bool{}
	for _, e := range exports {
		byExport[e.exportID] = e
		if e.workspaceTaskID != "" {
			workspaceTasks[e.workspaceTaskID] = true
		}
	}
	reviews := map[string][]workbenchAcceptance{}
	for _, a := range feed.Acceptances {
		if _, mine := byExport[a.ItemID]; mine && a.EmployeeID == employeeID {
			reviews[a.ItemID] = append(reviews[a.ItemID], a)
		}
	}
	items := []workbenchFeedbackItem{}
	for _, e := range exports {
		list := reviews[e.exportID]
		if len(list) == 0 {
			continue
		}
		sort.SliceStable(list, func(i, j int) bool { return workbenchTimeAfter(list[i].ReviewedAt, list[j].ReviewedAt) })
		latest := list[0]
		status := latest.Decision
		if !latest.Current || latest.ItemRevision < e.revision {
			status = "pending_recheck"
		}
		reviewedAt, _ := time.Parse(time.RFC3339, latest.ReviewedAt)
		if len(list) > workbenchFeedbackHistory {
			list = list[:workbenchFeedbackHistory]
		}
		items = append(items, workbenchFeedbackItem{
			PlanItemID: e.taskID, ExportID: e.exportID, WorkDate: e.workDate, ExportedRevision: e.revision,
			Status: status, UpdatedAfterReview: e.updatedAt.After(reviewedAt), Latest: latest, Reviews: list,
		})
	}
	tasks := []workbenchTaskAcceptance{}
	latestTask := map[string]workbenchTaskAcceptance{}
	for _, a := range feed.TaskAcceptances {
		key := a.TaskID
		if a.workbenchSelfWork() {

			planItems := workbenchSelfWorkMatches(employeeID, a, byExport)
			if len(planItems) == 0 {
				continue
			}
			a.PlanItemIDs, a.TaskID = planItems, ""
			key = "self|" + a.workbenchSelfWorkKey()
		} else if !workspaceTasks[a.TaskID] {
			continue
		}
		if prev, ok := latestTask[key]; !ok || workbenchTimeAfter(a.ReviewedAt, prev.ReviewedAt) {
			latestTask[key] = a
		}
	}
	keys := make([]string, 0, len(latestTask))
	for k := range latestTask {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		tasks = append(tasks, latestTask[k])
	}
	return items, tasks
}

func workbenchTimeAfter(a, b string) bool {
	ta, _ := time.Parse(time.RFC3339, a)
	tb, _ := time.Parse(time.RFC3339, b)
	return ta.After(tb)
}
