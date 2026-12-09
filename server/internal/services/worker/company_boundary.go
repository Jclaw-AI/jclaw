package worker

import (
	"context"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"
	"net/http"
	"sort"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func (s *Service) companyResolver() *orgboundary.Resolver {
	if s.boundary == nil {
		s.boundary = orgboundary.New(s.db)
	}
	return s.boundary
}

func workerViewer(identity requestauth.Identity) orgboundary.Viewer {
	return orgboundary.Viewer{Username: identity.Username, UID: identity.UID, Roles: identity.Roles}
}

func (s *Service) viewerForActor(r *http.Request, actor string) orgboundary.Viewer {
	if r != nil {
		if identity, ok := s.sessionIdentity(r); ok && normalizeUsername(identity.Username) == normalizeUsername(actor) {
			return workerViewer(identity)
		}
	}
	return orgboundary.Viewer{Username: normalizeUsername(actor)}
}

func (s *Service) companyVisible(ctx context.Context, viewer orgboundary.Viewer) (map[string]struct{}, error) {
	return s.companyResolver().VisibleCompanyUsernames(ctx, viewer)
}

func (s *Service) companyAllows(ctx context.Context, viewer orgboundary.Viewer, target string) (bool, error) {
	if strings.TrimSpace(target) == "" {
		return true, nil
	}
	return s.companyResolver().Allows(ctx, viewer, target)
}

func intersectCompanySet(set map[string]struct{}, visible map[string]struct{}) map[string]struct{} {
	if set == nil || visible == nil {
		return set
	}
	out := make(map[string]struct{}, len(set))
	for username := range set {
		if _, ok := visible[normalizeUsername(username)]; ok {
			out[username] = struct{}{}
		}
	}
	return out
}

func filterCompanyUsernames(usernames []string, visible map[string]struct{}) []string {
	if visible == nil {
		return usernames
	}
	out := make([]string, 0, len(usernames))
	for _, username := range usernames {
		if _, ok := visible[normalizeUsername(username)]; ok {
			out = append(out, username)
		}
	}
	return out
}

func writeWorkerCrossCompany(w http.ResponseWriter, message string) {
	writeJSON(w, http.StatusForbidden, orgboundary.ForbiddenBody(message))
}

func taskRecordCompanyVisible(task map[string]any, visible map[string]struct{}, viewerHQ bool) bool {
	if visible == nil {
		return true
	}
	people := []string{}
	for _, key := range []string{"created_by", "creator", "assignee", "assignee_username", "owner"} {
		if value := normalizeUsername(stringFromAny(task[key])); value != "" {
			people = append(people, value)
		}
	}
	for _, value := range anyStrings(task["assignees"]) {
		if value = normalizeUsername(value); value != "" {
			people = append(people, value)
		}
	}
	if len(people) == 0 {
		return viewerHQ
	}
	for _, username := range people {
		if _, ok := visible[username]; ok {
			return true
		}
	}
	return false
}

func orgboundaryViewerFor(actor string) orgboundary.Viewer {
	return orgboundary.Viewer{Username: normalizeUsername(actor)}
}

func taskRecordPeople(task TaskRecord) map[string]any {
	people := map[string]any{"creator": task.Creator, "assignee": task.Assignee}
	if task.Metadata != nil {
		people["assignees"] = task.Metadata["assignees"]
	}
	return people
}

func intersectTaskVisibleUsernames(current []string, company map[string]struct{}) []string {
	if company == nil {
		return current
	}
	if current == nil {
		out := make([]string, 0, len(company))
		for username := range company {
			out = append(out, username)
		}
		sort.Strings(out)
		return out
	}
	return filterCompanyUsernames(current, company)
}

func (s *Service) taskCrossCompanyForRequest(w http.ResponseWriter, r *http.Request, id string) bool {
	denial := s.taskBoundaryDenial(r, id)
	if denial.status == 0 {
		return false
	}
	writeJSON(w, denial.status, denial.body)
	return true
}

type taskBoundaryDenialInfo struct {
	status int
	body   any
	reason string
}

func (s *Service) taskBoundaryDenial(r *http.Request, id string) taskBoundaryDenialInfo {
	id = strings.TrimSpace(id)
	if id == "" || s.tasks == nil {
		return taskBoundaryDenialInfo{}
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || strings.TrimSpace(identity.Username) == "" {
		return taskBoundaryDenialInfo{}
	}
	company, viewerHQ, err := s.taskCompanyScope(r.Context(), identity)
	if err != nil {
		return taskBoundaryDenialInfo{status: http.StatusInternalServerError, body: map[string]any{"error": "could not verify company boundary"}, reason: "boundary_unavailable"}
	}
	audience, err := s.taskAudienceFor(r.Context(), identity.Username)
	if err != nil {
		return taskBoundaryDenialInfo{status: http.StatusInternalServerError, body: map[string]any{"error": "could not verify task audience"}, reason: "boundary_unavailable"}
	}
	if company == nil && !audience.active() {
		return taskBoundaryDenialInfo{}
	}
	task, found, err := s.tasks.Get(r.Context(), id)
	if err != nil || !found {
		return taskBoundaryDenialInfo{}
	}

	if !audience.allowsRecord(task) {
		return taskBoundaryDenialInfo{status: http.StatusNotFound, body: map[string]any{"error": "task not found"}, reason: "not_found"}
	}
	if company == nil || taskRecordCompanyVisible(taskRecordPeople(task), company, viewerHQ) {
		return taskBoundaryDenialInfo{}
	}
	return taskBoundaryDenialInfo{status: http.StatusForbidden, body: orgboundary.ForbiddenBody("这是其他公司的任务"), reason: "cross_company"}
}

func (s *Service) taskCompanyScope(ctx context.Context, identity requestauth.Identity) (map[string]struct{}, bool, error) {
	company, err := s.companyVisible(ctx, workerViewer(identity))
	if err != nil || company == nil {
		return company, true, err
	}
	viewerCompany, err := s.companyResolver().CompanyOf(ctx, identity.Username)
	if err != nil {
		return nil, false, err
	}
	return company, viewerCompany.ID == orgboundary.HQCompanyID, nil
}

func (s *Service) companyDepartmentNames(ctx context.Context, identity requestauth.Identity) (map[string]struct{}, error) {
	if s.db == nil {
		return nil, nil
	}
	viewerCompany, err := s.companyResolver().CompanyOf(ctx, identity.Username)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM departments WHERE `+sqlref.UUIDEq("company_id", "$1"), viewerCompany.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]struct{}{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[strings.ToLower(strings.TrimSpace(name))] = struct{}{}
	}
	return out, rows.Err()
}

func filterDepartmentNames(departments []string, allowed map[string]struct{}) []string {
	if allowed == nil {
		return departments
	}
	out := make([]string, 0, len(departments))
	for _, name := range departments {
		if _, ok := allowed[strings.ToLower(strings.TrimSpace(name))]; ok {
			out = append(out, name)
		}
	}
	return out
}
