package worker

import (
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/appcontract"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
)

const agentDepartmentProgressPath = "/api/agent-actions/department-progress"

type departmentProgressInput struct {
	Department string `json:"department,omitempty" jsonschema:"部门名称（如 AI部）；省略表示你本人所在部门，社长没有部门时为全部可见部门" jclaw:"maxLength=80"`
	WeekOf     string `json:"week_of,omitempty" jsonschema:"计划所在周。YYYY-MM-DD 或 YYYY-Www；省略表示本周"`
}

var errAgentTeamDepartmentNotVisible = errors.New("department not visible")

type agentTeamPerson struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Department  string `json:"department,omitempty"`
}

func agentTeamPersonOf(employee orgscope.Employee) agentTeamPerson {
	return agentTeamPerson{Username: employee.Username, DisplayName: firstString(employee.DisplayName, employee.Username), Department: employee.Department}
}

func normalizeDepartmentName(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(value), ""))
}

func resolveAgentDepartment(query string, people []orgscope.Employee) (string, []string, bool) {
	departments := map[string]struct{}{}
	for _, employee := range people {
		if strings.TrimSpace(employee.Department) != "" {
			departments[employee.Department] = struct{}{}
		}
	}
	names := make([]string, 0, len(departments))
	for name := range departments {
		names = append(names, name)
	}
	sort.Strings(names)
	want := normalizeDepartmentName(query)
	for _, name := range names {
		if normalizeDepartmentName(name) == want {
			return name, names, true
		}
	}
	matches := []string{}
	for _, name := range names {
		normalized := normalizeDepartmentName(name)
		if want != "" && (strings.Contains(normalized, want) || strings.Contains(want, normalized)) {
			matches = append(matches, name)
		}
	}
	if len(matches) == 1 {
		return matches[0], names, true
	}
	return "", names, false
}

func agentTeamPeople(directory map[string]orgscope.Employee, visible map[string]struct{}) []orgscope.Employee {
	out := []orgscope.Employee{}
	for username := range visible {
		employee, ok := directory[normalizeUsername(username)]
		if !ok || !employee.Active {
			continue
		}
		out = append(out, employee)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Department != out[j].Department {
			return out[i].Department < out[j].Department
		}
		return out[i].Username < out[j].Username
	})
	return out
}

func filterPeopleByDepartment(people []orgscope.Employee, department string) []orgscope.Employee {
	out := []orgscope.Employee{}
	for _, employee := range people {
		if employee.Department == department {
			out = append(out, employee)
		}
	}
	return out
}

type agentPlanCount struct {
	Total int
	Done  int
}

func planCompletionRate(count agentPlanCount) float64 {
	if count.Total == 0 {
		return 0
	}
	return round1(float64(count.Done) / float64(count.Total) * 100)
}

func buildDepartmentProgress(weekOf string, people []orgscope.Employee, result taskStatsResult, plans map[string]agentPlanCount) map[string]any {
	byPerson := map[string]taskPersonStats{}
	for _, stats := range result.People {
		byPerson[normalizeUsername(stats.Username)] = stats
	}
	members := []map[string]any{}
	type deptAgg struct {
		people                                   int
		open, done, overdue, inProgress, blocked int
		plan                                     agentPlanCount
	}
	departments := map[string]*deptAgg{}
	departmentOrder := []string{}
	planTotal := agentPlanCount{}
	for _, employee := range people {
		person := agentTeamPersonOf(employee)
		stats := byPerson[employee.Username]
		plan := plans[employee.Username]
		planTotal.Total += plan.Total
		planTotal.Done += plan.Done
		members = append(members, map[string]any{
			"username": person.Username, "display_name": person.DisplayName, "department": person.Department,
			"tasks": map[string]any{
				"total": stats.Total, "open": stats.Open, "done": stats.Done, "overdue": stats.Overdue,
				"in_progress": stats.InProgress, "pending_accept": stats.PendingAccept, "blocked": stats.Blocked,
			},
			"week_plan": map[string]any{"total": plan.Total, "done": plan.Done, "completion_rate": planCompletionRate(plan)},
		})
		name := firstString(employee.Department, "未分配部门")
		agg, ok := departments[name]
		if !ok {
			agg = &deptAgg{}
			departments[name] = agg
			departmentOrder = append(departmentOrder, name)
		}
		agg.people++
		agg.open += stats.Open
		agg.done += stats.Done
		agg.overdue += stats.Overdue
		agg.inProgress += stats.InProgress
		agg.blocked += stats.Blocked
		agg.plan.Total += plan.Total
		agg.plan.Done += plan.Done
	}
	departmentRows := []map[string]any{}
	for _, name := range departmentOrder {
		agg := departments[name]
		departmentRows = append(departmentRows, map[string]any{
			"department": name, "people": agg.people,
			"tasks_by_assignee": map[string]any{"open": agg.open, "done": agg.done, "overdue": agg.overdue, "in_progress": agg.inProgress, "blocked": agg.blocked},
			"week_plan":         map[string]any{"total": agg.plan.Total, "done": agg.plan.Done, "completion_rate": planCompletionRate(agg.plan)},
		})
	}
	return map[string]any{
		"ok":      true,
		"week_of": weekOf,
		"people":  len(people),
		"tasks": map[string]any{
			"total": result.Total, "open": result.Open, "done": result.Done, "overdue": result.Overdue,
			"in_progress": result.InProgress, "pending_accept": result.PendingAccept, "blocked": result.Blocked,
		},
		"week_plan":   map[string]any{"total": planTotal.Total, "done": planTotal.Done, "completion_rate": planCompletionRate(planTotal)},
		"departments": departmentRows,
		"members":     members,
		"note":        "tasks 是与这些成员相关（创建或负责）的任务去重总数，不限时间；members[].tasks 按负责人统计，多人负责的任务会在每人名下各算一次。week_plan 是该周计划项（不含已取消），completion_rate 是已完成项数占比（百分数，已由服务端算好）。",
	}
}

func (s *Service) handleAgentDepartmentProgress(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	actor := normalizeUsername(identity.Username)
	if !ok || actor == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "not authenticated"})
		return
	}
	ctx := r.Context()
	visibility, err := s.taskStatsVisibilityFor(ctx, identity)
	if err != nil {
		status := http.StatusForbidden
		if errors.Is(err, errTaskStatsScopeUnavailable) {
			status = http.StatusServiceUnavailable
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": "任务可见范围暂时无法确认或你没有任务查看权限"})
		return
	}
	directory, err := orgscope.Directory(ctx, s.db)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "人员名册暂时无法读取"})
		return
	}
	people, department, scopeNote, err := agentProgressPeople(directory, visibility, actor, r.URL.Query().Get("department"))
	if err != nil {
		_, names, _ := resolveAgentDepartment("", agentTeamPeople(directory, visibility.allowed))
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "这个部门不在你的可见范围内，或部门名称不对", "visible_departments": names})
		return
	}
	usernames := make([]string, 0, len(people))
	for _, employee := range people {
		usernames = append(usernames, employee.Username)
	}
	store, ok := s.tasks.(taskStatsStore)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "任务统计暂时不可用"})
		return
	}
	result, err := store.AggregateStats(ctx, taskStatsFilter{
		Page:             taskPageFilter{Audience: visibility.audience},
		Username:         actor,
		VisibleUsernames: usernames,
		Now:              time.Now(),
	})
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "任务统计暂时无法读取"})
		return
	}
	weekOf := normalizeWeekOfKey(firstString(strings.TrimSpace(r.URL.Query().Get("week_of")), isoWeekOf(time.Now().In(workerLocation()))))
	items, err := s.planWeekReadItems(ctx, "", weekOf, false)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "周计划暂时无法读取"})
		return
	}
	members := map[string]struct{}{}
	for _, username := range usernames {
		members[username] = struct{}{}
	}
	plans := map[string]agentPlanCount{}
	for _, item := range items {
		owner := normalizeUsername(planItemOwner(item))
		if _, ok := members[owner]; !ok || !visibility.audience.allowsRecord(item) {
			continue
		}
		if strings.EqualFold(item.Status, "cancelled") || strings.EqualFold(item.Status, "canceled") {
			continue
		}
		count := plans[owner]
		count.Total++
		if strings.EqualFold(item.Status, "done") {
			count.Done++
		}
		plans[owner] = count
	}
	body := buildDepartmentProgress(weekOf, people, result, plans)
	body["scope"] = string(visibility.scope)
	body["department"] = firstString(department, "全部可见部门")
	if scopeNote != "" {
		body["scope_note"] = scopeNote
	}
	writeJSON(w, http.StatusOK, body)
}

func agentProgressPeople(directory map[string]orgscope.Employee, visibility taskStatsVisibility, actor, departmentQuery string) ([]orgscope.Employee, string, string, error) {
	people := agentTeamPeople(directory, visibility.allowed)
	departmentQuery = strings.TrimSpace(departmentQuery)
	scopeNote := ""
	if visibility.scope == taskStatsScopeSelf {
		scopeNote = "你的任务可见范围只有本人，这里只统计你自己的任务和计划；看整个部门需要部长或社长权限。"
	}
	if departmentQuery == "" {
		own := strings.TrimSpace(directory[actor].Department)
		if own == "" {
			return people, "", scopeNote, nil
		}
		departmentQuery = own
	}
	resolved, _, found := resolveAgentDepartment(departmentQuery, people)
	if !found {
		return nil, "", "", errAgentTeamDepartmentNotVisible
	}
	members := filterPeopleByDepartment(people, resolved)
	if len(members) == 0 {
		return nil, "", "", errAgentTeamDepartmentNotVisible
	}
	return members, resolved, scopeNote, nil
}

func registerWorkerTeamReadOperations(catalog *appcontract.Catalog) {
	progress := workerReadOperation(
		"get_department_work_progress", agentDepartmentProgressPath, "查询部门工作进度",
		"按部门汇总任务进度和周计划完成度：每位成员的在办、已完成、逾期任务数，以及该周计划项数、已完成数和完成率（服务端已算好）。不传 department 时默认当前用户本人所在部门（部长问「我们部门」直接调用，不要反问部门名）；社长没有部门时汇总全部可见部门。部长只能看本部门，员工只看得到本人；部门不在可见范围会被拒绝。逐条任务明细用 list_visible_tasks，单人周计划明细用 get_visible_week_plan。",
		"查询本部门（或指定部门）的任务进度、逾期情况和本周计划完成度，按成员列出。",
		"worker.tasks", 119, 0,
		[]string{"部门任务进度", "我们部门的任务", "团队进度", "部门计划完成度", "本周计划完成率", "团队计划完成情况", "部门逾期任务", "部门工作情况"},
		[]string{"我们部门的任务进度怎么样？", "本周计划完成度怎么样？", "AI部这周计划完成了多少", "我们组现在有多少逾期任务", "各部门本周计划完成率", "团队这周进度如何"},
		[]string{"我有哪些未完成任务", "查询张三的任务详情", "创建一个任务", "我本周的计划是什么", "批准周计划"},
	)
	progress.VoiceEnabled = true
	appcontract.MustRegister[departmentProgressInput, map[string]any](catalog, progress)
}
