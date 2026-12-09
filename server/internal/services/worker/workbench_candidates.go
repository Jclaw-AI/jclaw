package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

const (
	workbenchCandidatesMax      = 200
	workbenchFactsMaxPages      = 10
	workbenchCandidatesNotReady = "工作台未提供采集记录"
	workbenchFactsNotFound      = "工作台没有这条任务的采集记录"
	workbenchFactsUnbound       = "工作台人员绑定未确认"
	workbenchFactsUnavailable   = "工作台采集记录暂不可用，请稍后重试"
)

type workbenchFactAssociation struct {
	Kind        string `json:"kind"`
	DailyItemID string `json:"daily_item_id"`
}

type workbenchCandidate struct {
	DailyItemIDs []string `json:"daily_item_ids,omitempty"`
	Kind         string   `json:"kind"`
	Repository   string   `json:"repository"`
	Number       int64    `json:"number,omitempty"`
	SHA          string   `json:"sha,omitempty"`
	Title        string   `json:"title"`
	URL          string   `json:"url"`
	At           string   `json:"at"`
}

type workbenchActivityCandidate struct {
	workbenchCandidate
	Author        string `json:"author,omitempty"`
	Basis         string `json:"basis"`
	CandidateOnly bool   `json:"candidate_only"`
}

type workbenchFactsPage struct {
	SchemaVersion     int    `json:"schema_version"`
	TaskID            string `json:"task_id"`
	EmployeeID        string `json:"employee_id"`
	SnapshotID        string `json:"snapshot_id"`
	FetchedAt         string `json:"fetched_at"`
	FactsAsOf         string `json:"facts_as_of"`
	RepositorySources []struct {
		Repository string `json:"repository"`
		Stale      bool   `json:"stale"`
	} `json:"repository_sources"`
	PRs []struct {
		Repository  string                     `json:"repository"`
		Number      int64                      `json:"number"`
		URL         string                     `json:"url"`
		Title       string                     `json:"title"`
		MergedAt    *string                    `json:"merged_at"`
		Association []workbenchFactAssociation `json:"association"`
	} `json:"prs"`
	Commits []struct {
		Repository  string                     `json:"repository"`
		SHA         string                     `json:"sha"`
		URL         string                     `json:"url"`
		Title       string                     `json:"title"`
		CommittedAt *string                    `json:"committed_at"`
		Association []workbenchFactAssociation `json:"association"`
	} `json:"commits"`
	Deployments []struct {
		Repository  string  `json:"repository"`
		ID          int64   `json:"id"`
		URL         string  `json:"url"`
		Environment string  `json:"environment"`
		State       string  `json:"state"`
		CreatedAt   *string `json:"created_at"`
		UpdatedAt   *string `json:"updated_at"`
	} `json:"deployments"`
	UnresolvedRefs []json.RawMessage `json:"unresolved_refs"`

	ActivityCandidates []struct {
		Kind          string  `json:"kind"`
		Repository    string  `json:"repository"`
		Number        int64   `json:"number"`
		SHA           string  `json:"sha"`
		Title         string  `json:"title"`
		URL           string  `json:"url"`
		At            *string `json:"at"`
		Author        string  `json:"author"`
		CandidateOnly bool    `json:"candidate_only"`
		Basis         string  `json:"basis"`
	} `json:"activity_candidates"`
	CandidateNotice string  `json:"candidate_notice"`
	NextCursor      *string `json:"next_cursor"`
}

type workbenchFactsResult struct {
	Candidates []workbenchCandidate
	SnapshotID string
	FetchedAt  string
	FactsAsOf  string
	Stale      bool
	Truncated  bool

	Activity          []workbenchActivityCandidate
	ActivitySupported bool
	ActivityTruncated bool
	CandidateNotice   string
}

func (result *workbenchFactsResult) addPage(p workbenchFactsPage) {
	for _, src := range p.RepositorySources {
		if src.Stale {
			result.Stale = true
		}
	}
	for _, c := range workbenchFactsCandidates(p) {
		if len(result.Candidates) >= workbenchCandidatesMax {
			result.Truncated = true
			break
		}
		result.Candidates = append(result.Candidates, c)
	}
	if p.ActivityCandidates != nil {
		result.ActivitySupported = true
	}
	if notice := strings.TrimSpace(p.CandidateNotice); notice != "" && result.CandidateNotice == "" {
		result.CandidateNotice = truncateRunes(notice, 300)
	}
	for _, c := range workbenchActivityCandidates(p) {
		if len(result.Activity) >= workbenchCandidatesMax {
			result.ActivityTruncated = true
			break
		}
		result.Activity = append(result.Activity, c)
	}
}

func workbenchActivityCandidates(p workbenchFactsPage) []workbenchActivityCandidate {
	out := []workbenchActivityCandidate{}
	for _, a := range p.ActivityCandidates {
		basis := strings.TrimSpace(a.Basis)
		if !a.CandidateOnly || basis == "" || len(basis) > 64 {
			continue
		}
		at := ""
		if a.At != nil {
			at = strings.TrimSpace(*a.At)
		}
		c, ok := workbenchCandidateValid(workbenchCandidate{Kind: a.Kind, Repository: a.Repository, Number: a.Number, SHA: a.SHA, Title: a.Title, URL: a.URL, At: at})
		if !ok {
			continue
		}
		out = append(out, workbenchActivityCandidate{workbenchCandidate: c, Author: truncateRunes(strings.TrimSpace(a.Author), 100), Basis: basis, CandidateOnly: true})
	}
	return out
}

type workbenchFactsError struct{ message string }

func (e workbenchFactsError) Error() string { return e.message }

func (s *Service) handleWorkbenchCandidates(w http.ResponseWriter, r *http.Request) {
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
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "无权查看该员工的成果候选"})
		return
	}
	itemID := strings.TrimSpace(r.URL.Query().Get("item_id"))
	if !workbenchDailyIDPattern.MatchString(itemID) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "item_id 必填且格式正确"})
		return
	}
	eligible, err := s.workbenchGoalEligible(r.Context(), target)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "暂无法核对员工部门"})
		return
	}
	if !eligible {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "available": false})
		return
	}
	rec, found, err := s.tasks.Get(r.Context(), itemID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "暂无法读取计划项"})
		return
	}
	if !found || !isPlanItem(rec) || planItemOwner(rec) != target {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "计划项不存在"})
		return
	}
	unavailable := func(message string) {
		reason := workbenchCandidatesReason(message)
		writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "available": false, "message": message,
			"reason": reason, "retryable": reason == "unavailable"})
	}
	taskID := stringFromAny(mapFromAny(rec.Metadata["workbench_task"])["id"])
	var facts workbenchFactsResult
	switch {
	case taskID != "":
		facts, err = s.fetchWorkbenchFacts(r.Context(), taskID, target)
	default:

		projectID, cycleID := workbenchGoalIDs(rec.Metadata["workbench_goal"])
		if projectID == "" || cycleID == "" || strings.TrimSpace(s.config.WorkbenchGoalFactsURL) == "" {
			unavailable("该计划未关联工作台任务，没有可列的采集记录")
			return
		}
		facts, err = s.fetchWorkbenchGoalFacts(r.Context(), rec, projectID, cycleID, target)
	}
	if err != nil {
		var fe workbenchFactsError
		if errors.As(err, &fe) {
			unavailable(fe.message)
		} else {
			unavailable(workbenchFactsUnavailable)
		}
		return
	}
	out := map[string]any{"enabled": true, "available": true, "candidates": facts.Candidates, "version": facts.SnapshotID,
		"fetched_at": facts.FetchedAt, "facts_as_of": facts.FactsAsOf,

		"activity_candidates": facts.Activity, "activity_supported": facts.ActivitySupported}
	if facts.ActivityTruncated {
		out["activity_truncated"] = true
	}
	if facts.CandidateNotice != "" {
		out["candidate_notice"] = facts.CandidateNotice
	}
	if facts.Stale {
		out["stale"] = true
	}
	if facts.Truncated {
		out["truncated"] = true
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) fetchWorkbenchFacts(ctx context.Context, taskID, username string) (workbenchFactsResult, error) {
	base := strings.TrimSpace(s.config.WorkbenchFactsURL)
	if base == "" {
		return workbenchFactsResult{}, workbenchFactsError{workbenchCandidatesNotReady}
	}
	employeeID, err := s.workbenchEmployeeID(ctx, username)
	if err != nil || employeeID == "" {
		return workbenchFactsResult{}, workbenchFactsError{workbenchFactsUnavailable}
	}
	return s.fetchWorkbenchFactsPages(ctx, base, url.Values{"task_id": {taskID}, "employee_id": {employeeID}}, "", func(p workbenchFactsPage) bool {
		return p.TaskID == taskID && p.EmployeeID == employeeID
	})
}

func (s *Service) fetchWorkbenchGoalFacts(ctx context.Context, rec TaskRecord, projectID, cycleID, username string) (workbenchFactsResult, error) {
	base := strings.TrimSpace(s.config.WorkbenchGoalFactsURL)
	employeeID, err := s.workbenchEmployeeID(ctx, username)
	if err != nil || employeeID == "" {
		return workbenchFactsResult{}, workbenchFactsError{workbenchFactsUnavailable}
	}
	baseQuery := func() url.Values {
		return url.Values{"employee_id": {employeeID}, "project_id": {projectID}, "cycle_id": {cycleID}}
	}
	belongs := func(p workbenchFactsPage) bool { return p.EmployeeID == employeeID }
	query := baseQuery()
	selected := false
	if dailyID := s.workbenchLatestDailyItemID(ctx, rec.ID); dailyID != "" {
		query.Set("daily_item_id", dailyID)
		selected = true
	}
	if root := firstString(strings.TrimSpace(stringFromAny(rec.Metadata["series_id"])), rec.ID); workbenchDailyIDPattern.MatchString(root) &&
		(selected || s.workbenchRootExported(ctx, root)) {
		query.Set("root_work_id", root)
		selected = true
	}
	facts, err := s.fetchWorkbenchFactsPages(ctx, base, query, workbenchGoalFactsForbidden, belongs)
	if selected && workbenchFactsIs(err, workbenchFactsNotFound) {
		facts, err = s.fetchWorkbenchFactsPages(ctx, base, baseQuery(), workbenchGoalFactsForbidden, belongs)
	}
	if workbenchFactsIs(err, workbenchFactsNotFound) {
		return workbenchFactsResult{}, workbenchFactsError{workbenchGoalFactsGoalNotFound}
	}
	return facts, err
}

func (s *Service) workbenchLatestDailyItemID(ctx context.Context, taskID string) string {
	if s.db == nil {
		return ""
	}
	var id string
	if err := s.db.QueryRowContext(ctx, `SELECT export_id FROM workbench_daily_export_revisions WHERE task_id = $1 ORDER BY work_date DESC, export_id DESC LIMIT 1`, taskID).Scan(&id); err != nil {
		return ""
	}
	return id
}

func (s *Service) workbenchRootExported(ctx context.Context, root string) bool {
	if s.db == nil {
		return false
	}
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM workbench_daily_export_revisions r JOIN tasks t ON t.legacy_id = r.task_id
WHERE t.legacy_id = $1 OR t.metadata->>'series_id' = $1 LIMIT 1`, root).Scan(&one)
	return err == nil
}

func workbenchFactsIs(err error, message string) bool {
	var fe workbenchFactsError
	return errors.As(err, &fe) && fe.message == message
}

func workbenchCandidatesReason(message string) string {
	switch message {
	case workbenchFactsUnavailable:
		return "unavailable"
	case workbenchFactsUnbound:
		return "binding_unconfirmed"
	case workbenchGoalFactsForbidden:
		return "forbidden"
	case workbenchFactsNotFound, workbenchGoalFactsGoalNotFound:
		return "not_found"
	}
	return "not_configured"
}

const (
	workbenchGoalFactsForbidden    = "你不在该项目目标的参与人员中"
	workbenchGoalFactsGoalNotFound = "工作台中没有这个项目目标（可能已结束或被删除）"
)

func (s *Service) fetchWorkbenchFactsPages(ctx context.Context, base string, query url.Values, forbiddenMessage string, belongs func(workbenchFactsPage) bool) (workbenchFactsResult, error) {
	result := workbenchFactsResult{Candidates: []workbenchCandidate{}, Activity: []workbenchActivityCandidate{}}
	cursor := ""
	for page := 0; ; page++ {
		if page >= workbenchFactsMaxPages {
			return workbenchFactsResult{}, workbenchFactsError{workbenchFactsUnavailable}
		}
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		status, data, err := s.workbenchGetStatus(ctx, base, query, 1024*1024)
		switch {
		case err != nil:
			return workbenchFactsResult{}, workbenchFactsError{workbenchFactsUnavailable}
		case status == http.StatusNotFound:
			return workbenchFactsResult{}, workbenchFactsError{workbenchFactsNotFound}
		case status == http.StatusForbidden && forbiddenMessage != "":
			return workbenchFactsResult{}, workbenchFactsError{forbiddenMessage}
		case status == http.StatusConflict && page == 0:

			return workbenchFactsResult{}, workbenchFactsError{workbenchFactsUnbound}
		case status != http.StatusOK:

			return workbenchFactsResult{}, workbenchFactsError{workbenchFactsUnavailable}
		}
		var p workbenchFactsPage
		if json.Unmarshal(data, &p) != nil || p.SchemaVersion != 1 || !belongs(p) ||
			p.SnapshotID == "" || p.PRs == nil || p.Commits == nil || p.Deployments == nil {
			return workbenchFactsResult{}, workbenchFactsError{workbenchFactsUnavailable}
		}
		if page == 0 {
			result.SnapshotID, result.FetchedAt = p.SnapshotID, p.FetchedAt
			result.FactsAsOf, _ = workbenchJSTTime(p.FactsAsOf)
		} else if p.SnapshotID != result.SnapshotID {

			return workbenchFactsResult{}, workbenchFactsError{workbenchFactsUnavailable}
		}
		result.addPage(p)
		if p.NextCursor == nil || strings.TrimSpace(*p.NextCursor) == "" {
			return result, nil
		}
		cursor = strings.TrimSpace(*p.NextCursor)
	}
}

func workbenchFactsCandidates(p workbenchFactsPage) []workbenchCandidate {
	out := []workbenchCandidate{}
	at := func(v *string) string {
		if v == nil {
			return ""
		}
		return strings.TrimSpace(*v)
	}
	for _, pr := range p.PRs {
		if c, ok := workbenchCandidateValid(workbenchCandidate{DailyItemIDs: workbenchCandidateDailyIDs(pr.Association), Kind: "pr", Repository: pr.Repository, Number: pr.Number, Title: pr.Title, URL: pr.URL, At: at(pr.MergedAt)}); ok {
			out = append(out, c)
		}
	}
	for _, cm := range p.Commits {
		if c, ok := workbenchCandidateValid(workbenchCandidate{DailyItemIDs: workbenchCandidateDailyIDs(cm.Association), Kind: "commit", Repository: cm.Repository, SHA: cm.SHA, Title: cm.Title, URL: cm.URL, At: at(cm.CommittedAt)}); ok {
			out = append(out, c)
		}
	}
	for _, d := range p.Deployments {
		when := at(d.UpdatedAt)
		if when == "" {
			when = at(d.CreatedAt)
		}
		title := strings.TrimSpace(strings.Join([]string{strings.TrimSpace(d.Environment), strings.TrimSpace(d.State)}, " · "))
		title = strings.Trim(title, " ·")
		if c, ok := workbenchCandidateValid(workbenchCandidate{Kind: "deployment", Repository: d.Repository, Number: d.ID, Title: title, URL: d.URL, At: when}); ok {
			out = append(out, c)
		}
	}
	return out
}

func workbenchCandidateValid(f workbenchCandidate) (workbenchCandidate, bool) {
	if !workbenchDailyRepoPattern.MatchString(f.Repository) {
		return f, false
	}
	switch f.Kind {
	case "pr", "deployment":
		if f.Number <= 0 {
			return f, false
		}
		f.SHA = ""
	case "commit":
		if !workbenchDailyShaPattern.MatchString(f.SHA) {
			return f, false
		}
		f.Number = 0
	default:
		return f, false
	}
	u, err := url.Parse(strings.TrimSpace(f.URL))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(f.URL) > 2048 {
		return f, false
	}

	if f.At != "" {
		at, ok := workbenchJSTTime(f.At)
		if !ok {
			return f, false
		}
		f.At = at
	}
	f.URL, f.Title = u.String(), truncateRunes(strings.TrimSpace(f.Title), 200)
	return f, true
}

func (s *Service) workbenchEmployeeID(ctx context.Context, username string) (string, error) {
	if s.db == nil {
		return "", nil
	}
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT id::text FROM users WHERE lower(username) = lower($1)`, username).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func workbenchCandidateDailyIDs(associations []workbenchFactAssociation) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, a := range associations {
		if a.Kind != "daily_evidence" && a.Kind != "workbench_marker" {
			continue
		}
		id := strings.TrimSpace(a.DailyItemID)
		if id != a.DailyItemID || !workbenchDailyIDPattern.MatchString(id) || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
		if len(out) >= workbenchCandidatesMax {
			break
		}
	}
	return out
}
