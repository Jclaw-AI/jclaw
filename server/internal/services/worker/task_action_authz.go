package worker

import (
	"net/http"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

type taskActors struct {
	assignees []string
	creator   string
}

func taskActorsFromLegacy(task map[string]any) taskActors {
	assignees := normalizeWorkerUsernames(anyStrings(task["assignees"]))
	if single := normalizeUsername(stringFromAny(task["assignee"])); single != "" && !containsWorkerUsername(assignees, single) {
		assignees = append(assignees, single)
	}
	return taskActors{
		assignees: assignees,
		creator: normalizeUsername(firstNonEmpty(
			stringFromAny(task["created_by"]),
			stringFromAny(task["creator_username"]),
			stringFromAny(task["creator"]),
		)),
	}
}

func taskActorsFromRecord(task TaskRecord) taskActors {
	return taskActors{assignees: taskDedupAssignees(task), creator: normalizeUsername(task.Creator)}
}

func (a taskActors) isAssignee(actor string) bool {
	return actor != "" && containsWorkerUsername(a.assignees, actor)
}

func (a taskActors) isCreator(actor string) bool {
	return actor != "" && a.creator != "" && actor == a.creator
}

func (s *Service) canManageTask(r *http.Request, actor string, a taskActors) bool {
	return s.newTaskAuthzScope(r, actor).canManageTask(a)
}

func (s *Service) canWorkOnTask(r *http.Request, actor string, a taskActors) bool {
	return s.newTaskAuthzScope(r, actor).canWorkOnTask(a)
}

func (s *Service) canEditTask(r *http.Request, actor string, a taskActors) bool {
	return s.newTaskAuthzScope(r, actor).canEditTask(a)
}

type taskAuthzScope struct {
	s     *Service
	r     *http.Request
	actor string

	companyWideLoaded bool
	companyWide       bool

	visibleLoaded bool
	visible       map[string]struct{}
	visibleErr    error

	allows map[string]bool

	dirLoaded bool
	dir       map[string]orgscope.Employee
}

func (s *Service) newTaskAuthzScope(r *http.Request, actor string) *taskAuthzScope {
	return &taskAuthzScope{s: s, r: r, actor: normalizeUsername(actor)}
}

func (m *taskAuthzScope) isCompanyWide() bool {
	if !m.companyWideLoaded {
		m.companyWide = m.s.workerCompanyWideLike(m.r)
		m.companyWideLoaded = true
	}
	return m.companyWide
}

func (m *taskAuthzScope) companyAllows(target string) bool {
	if allowed, ok := m.allows[target]; ok {
		return allowed
	}
	allowed, err := m.s.companyAllows(m.r.Context(), m.s.viewerForActor(m.r, m.actor), target)
	if err != nil {
		etagjson.MarkDegraded(m.r.Context())
	}
	allowed = err == nil && allowed
	if m.allows == nil {
		m.allows = map[string]bool{}
	}
	m.allows[target] = allowed
	return allowed
}

func (m *taskAuthzScope) managerOf(target string) string {
	if !m.dirLoaded {
		m.dirLoaded = true
		if m.s.db != nil {
			if dir, err := orgscope.Directory(m.r.Context(), m.s.db); err == nil {
				m.dir = dir
			} else {
				etagjson.MarkDegraded(m.r.Context())
			}
		}
	}
	if emp, ok := m.dir[normalizeUsername(target)]; ok {
		return emp.ReportsTo
	}
	return ""
}

func (m *taskAuthzScope) canManagePlanOf(target string) bool {
	target = normalizeUsername(target)
	if m.actor == "" || target == "" {
		return false
	}
	if m.actor == target {
		return true
	}
	if !m.companyAllows(target) {
		return false
	}
	if m.isCompanyWide() {
		return true
	}
	if !m.visibleLoaded {
		m.visible, _, m.visibleErr = m.s.teamVisibleUsernames(m.actor)
		m.visibleLoaded = true
	}
	if m.visibleErr != nil {

		etagjson.MarkDegraded(m.r.Context())
		return false
	}
	_, ok := m.visible[target]
	return ok
}

func (m *taskAuthzScope) canManageTask(a taskActors) bool {
	if m.actor == "" {
		return false
	}
	if len(a.assignees) == 0 {
		return m.isCompanyWide()
	}
	for _, owner := range a.assignees {
		if owner == m.actor {
			continue
		}
		if m.canManagePlanOf(owner) {
			return true
		}
		if manager := normalizeUsername(m.managerOf(owner)); manager != "" && manager == m.actor && m.companyAllows(owner) {
			return true
		}
	}
	return false
}

func (m *taskAuthzScope) canWorkOnTask(a taskActors) bool {
	return a.isAssignee(m.actor) || m.canManageTask(a)
}

func (m *taskAuthzScope) canEditTask(a taskActors) bool {
	return a.isCreator(m.actor) || a.isAssignee(m.actor) || m.canManageTask(a)
}

type taskViewerActions struct {
	Edit          bool `json:"edit"`
	Delete        bool `json:"delete"`
	HardDelete    bool `json:"hard_delete"`
	Complete      bool `json:"complete"`
	Start         bool `json:"start"`
	Progress      bool `json:"progress"`
	Attach        bool `json:"attach"`
	RequestCancel bool `json:"request_cancel"`
	Rate          bool `json:"rate"`
	Manage        bool `json:"manage"`
}

func (m *taskAuthzScope) viewerActions(a taskActors, status string) taskViewerActions {
	manage := m.canManageTask(a)
	assignee := a.isAssignee(m.actor)
	creator := a.isCreator(m.actor)
	edit := creator || assignee || manage
	work := assignee || manage
	return taskViewerActions{
		Edit:          edit,
		Delete:        edit,
		HardDelete:    manage,
		Complete:      work,
		Start:         work,
		Progress:      work,
		Attach:        edit,
		RequestCancel: edit,
		Rate:          strings.EqualFold(strings.TrimSpace(status), "done") && (creator || manage),
		Manage:        manage,
	}
}

func (m *taskAuthzScope) viewerActionsMap(a taskActors, status string) map[string]any {
	v := m.viewerActions(a, status)
	return map[string]any{
		"edit": v.Edit, "delete": v.Delete, "hard_delete": v.HardDelete,
		"complete": v.Complete, "start": v.Start, "progress": v.Progress, "attach": v.Attach,
		"request_cancel": v.RequestCancel, "rate": v.Rate, "manage": v.Manage,
	}
}

func (m *taskAuthzScope) withViewerActions(task map[string]any) map[string]any {
	if task == nil {
		return task
	}
	out := make(map[string]any, len(task)+1)
	for k, v := range task {
		out[k] = v
	}
	out["viewer_actions"] = m.viewerActionsMap(taskActorsFromLegacy(task), stringFromAny(task["status"]))
	return out
}

type taskRecordWithViewerActions struct {
	TaskRecord
	ViewerActions taskViewerActions `json:"viewer_actions"`
}

func (s *Service) poolClaimOutOfScope(r *http.Request, identity requestauth.Identity, rec TaskRecord) string {
	if s.workerAdminLikeIdentity(r.Context(), identity) {
		return ""
	}
	actor := normalizeUsername(identity.Username)
	owner := planItemOwner(rec)
	if owner == actor {
		return ""
	}
	employees, err := s.loadWorkerEmployees()
	if err != nil {
		return ""
	}
	itemDept := strings.TrimSpace(stringFromAny(rec.Metadata["department"]))
	if itemDept == "" {
		itemDept = workerDeptOf(employees, owner)
	}
	if itemDept != "" && !sameDept(workerDeptOf(employees, actor), itemDept) {
		return "该条目不在你的可见范围(非本部门)"
	}
	return ""
}
