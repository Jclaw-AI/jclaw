package worker

import (
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
)

func teamDirectoryForTest() map[string]orgscope.Employee {
	return map[string]orgscope.Employee{
		"aki":     {Username: "aki", DisplayName: "秋", Role: "boss", Active: true},
		"tanaka":  {Username: "tanaka", DisplayName: "田中 美咲", Department: "AI部", Role: "manager", Active: true},
		"kimura":  {Username: "kimura", DisplayName: "木村", Department: "AI部", Role: "member", Active: true},
		"han":     {Username: "han", DisplayName: "何伟", Department: "AI部", Role: "member", Active: true},
		"morita":  {Username: "morita", DisplayName: "北", Department: "财务部", Role: "member", Active: true},
		"retired": {Username: "retired", Department: "AI部", Role: "member", Active: false},
		"zhouwen": {Username: "zhouwen", Department: "营业二部", Role: "manager", Active: true},
	}
}

func TestResolveAgentDepartment(t *testing.T) {
	people := agentTeamPeople(teamDirectoryForTest(), map[string]struct{}{"tanaka": {}, "morita": {}, "zhouwen": {}})
	for query, want := range map[string]string{"AI部": "AI部", "ai 部": "AI部", "AI": "AI部", "财务": "财务部", "营业二部": "营业二部"} {
		got, _, ok := resolveAgentDepartment(query, people)
		if !ok || got != want {
			t.Fatalf("resolve(%q)=%q,%v want %q", query, got, ok, want)
		}
	}
	if _, names, ok := resolveAgentDepartment("设计部", people); ok || len(names) != 3 {
		t.Fatalf("invisible department resolved; names=%v", names)
	}
	if _, _, ok := resolveAgentDepartment("部", people); ok {
		t.Fatal("ambiguous department must not resolve")
	}
}

func TestAgentProgressPeopleDefaultsToOwnDepartmentAndRejectsOthers(t *testing.T) {
	directory := teamDirectoryForTest()
	manager := newTaskStatsVisibility([]string{"tanaka", "kimura", "han"}, taskStatsScopeDepartment)
	people, department, note, err := agentProgressPeople(directory, manager, "tanaka", "")
	if err != nil || department != "AI部" || len(people) != 3 || note != "" {
		t.Fatalf("manager default people=%v department=%q note=%q err=%v", people, department, note, err)
	}
	if _, _, _, err := agentProgressPeople(directory, manager, "tanaka", "财务部"); err == nil {
		t.Fatal("manager must not read another department")
	}
	boss := newTaskStatsVisibility([]string{"aki", "tanaka", "kimura", "han", "morita", "zhouwen"}, taskStatsScopeOrganization)
	people, department, _, err = agentProgressPeople(directory, boss, "aki", "")
	if err != nil || department != "" || len(people) != 6 {
		t.Fatalf("boss default people=%d department=%q err=%v", len(people), department, err)
	}
	people, department, _, err = agentProgressPeople(directory, boss, "aki", "财务部")
	if err != nil || department != "财务部" || len(people) != 1 {
		t.Fatalf("boss finance people=%v department=%q err=%v", people, department, err)
	}
	member := newTaskStatsVisibility([]string{"kimura"}, taskStatsScopeSelf)
	people, department, note, err = agentProgressPeople(directory, member, "kimura", "")
	if err != nil || department != "AI部" || len(people) != 1 || people[0].Username != "kimura" || !strings.Contains(note, "只有本人") {
		t.Fatalf("member people=%v department=%q note=%q err=%v", people, department, note, err)
	}
}

func TestBuildDepartmentProgressComputesPlanRate(t *testing.T) {
	directory := teamDirectoryForTest()
	people := []orgscope.Employee{directory["tanaka"], directory["han"], directory["kimura"]}
	result := taskStatsResult{Total: 9, Open: 5, Done: 4, Overdue: 2, People: []taskPersonStats{
		{Username: "han", Total: 4, Open: 3, Done: 1, Overdue: 2},
		{Username: "kimura", Total: 5, Open: 2, Done: 3},
		{Username: "outsider", Total: 7, Open: 7},
	}}
	body := buildDepartmentProgress("2026-W46", people, result, map[string]agentPlanCount{"han": {Total: 4, Done: 1}, "kimura": {Total: 2, Done: 2}})
	plan := body["week_plan"].(map[string]any)
	if plan["total"] != 6 || plan["done"] != 3 || plan["completion_rate"] != 50.0 {
		t.Fatalf("week_plan=%v", plan)
	}
	members := body["members"].([]map[string]any)
	if len(members) != 3 {
		t.Fatalf("members=%v", members)
	}
	han := members[1]
	if han["username"] != "han" || han["tasks"].(map[string]any)["overdue"] != 2 || han["week_plan"].(map[string]any)["completion_rate"] != 25.0 {
		t.Fatalf("han=%v", han)
	}
	if tanaka := members[0]["week_plan"].(map[string]any); tanaka["total"] != 0 || tanaka["completion_rate"] != 0.0 {
		t.Fatalf("tanaka plan=%v", tanaka)
	}
	departments := body["departments"].([]map[string]any)
	if len(departments) != 1 || departments[0]["department"] != "AI部" || departments[0]["tasks_by_assignee"].(map[string]any)["open"] != 5 {
		t.Fatalf("departments=%v", departments)
	}
}

func TestWorkerTeamReadContracts(t *testing.T) {
	body, err := workerAgentCatalog.OpenAPI()
	if err != nil {
		t.Fatal(err)
	}
	document, err := openapi3.NewLoader().LoadFromData(body)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]struct {
		id, example string
		params      []string
	}{
		agentDepartmentProgressPath: {"get_department_work_progress", "我们部门的任务进度怎么样？", []string{"department", "week_of"}},
	} {
		operation := document.Paths.Value(path).Get
		if operation == nil || operation.OperationID != want.id {
			t.Fatalf("%s operation=%+v", path, operation)
		}
		if permission := operation.Extensions["x-jclaw-required-permission"]; permission != "worker.tasks" {
			t.Fatalf("%s permission=%v", want.id, permission)
		}
		names := []string{}
		for _, parameter := range operation.Parameters {
			if parameter.Value.Required {
				t.Fatalf("%s parameter %s must be optional", want.id, parameter.Value.Name)
			}
			names = append(names, parameter.Value.Name)
		}
		if strings.Join(names, ",") != strings.Join(want.params, ",") {
			t.Fatalf("%s parameters=%v want %v", want.id, names, want.params)
		}
		capability, _ := operation.Extensions["x-jclaw-capability"].(map[string]any)
		found := false
		for _, example := range capability["examples"].([]any) {
			found = found || example == want.example
		}
		if !found {
			t.Fatalf("%s examples=%v", want.id, capability["examples"])
		}
	}
}
