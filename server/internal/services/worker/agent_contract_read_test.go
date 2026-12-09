package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func TestWorkerReadAgentContractPublishesGovernedWorkQueries(t *testing.T) {
	spec, err := workerAgentCatalog.OpenAPI()
	if err != nil {
		t.Fatal(err)
	}
	document, err := openapi3.NewLoader().LoadFromData(spec)
	if err != nil {
		t.Fatal(err)
	}
	for _, phrase := range []string{
		"我现在能看到哪些活跃项目",
		"张三最近在做什么，任务进度如何", "这周和上周的计划相比谁的进度掉队了",
		"列出公司 Asana 当前项目",
	} {
		if !strings.Contains(string(spec), phrase) {
			t.Fatalf("work-planning production disambiguation phrase %q is missing", phrase)
		}
	}

	cases := []struct {
		path       string
		operation  string
		permission string
	}{
		{"/api/agent/tasks", "list_visible_tasks", "worker.tasks"},
		{"/api/tasks/stats", "get_visible_task_stats", "worker.tasks"},
		{"/api/agent/tasks/{task_id}", "get_visible_task_detail", "worker.tasks"},
		{"/api/projects", "list_visible_projects", "worker.tasks"},
		{"/api/reminders", "list_my_reminders", "worker.reminders"},
		{"/api/me/daily-plan", "get_my_daily_plan", "worker.tasks"},
		{"/api/notifications", "list_my_notifications", "worker.tasks"},
		{"/api/notification-preferences", "get_my_notification_preferences", "worker.tasks"},
		{"/api/plan/week", "get_visible_week_plan", "worker.tasks"},
		{"/api/plan/workload", "get_visible_plan_workload", "worker.tasks"},
		{"/api/plan/pool", "list_visible_plan_pool", "worker.tasks"},
		{"/api/plan/review", "list_visible_pending_plan_reviews", "worker.approval.read||worker.tasks"},
	}
	for _, item := range cases {
		operation := document.Paths.Value(item.path).Get
		if operation == nil {
			t.Fatalf("GET %s is missing", item.path)
		}
		if operation.OperationID != item.operation {
			t.Fatalf("GET %s operation=%q want=%q", item.path, operation.OperationID, item.operation)
		}
		if operation.Extensions["x-jclaw-read-only"] != true {
			t.Fatalf("%s is not read-only: %+v", item.operation, operation.Extensions)
		}
		if operation.Extensions["x-jclaw-chat-enabled"] != true || operation.Extensions["x-jclaw-voice-enabled"] != true {
			t.Fatalf("%s channels are incomplete: %+v", item.operation, operation.Extensions)
		}
		if operation.Extensions["x-jclaw-required-permission"] != item.permission {
			t.Fatalf("%s permission=%v want=%s", item.operation, operation.Extensions["x-jclaw-required-permission"], item.permission)
		}
		capability, ok := operation.Extensions["x-jclaw-capability"].(map[string]any)
		if !ok || capability["kind"] != "query" || capability["domain"] != "work" || capability["skill_id"] != "work-planning" {
			t.Fatalf("%s capability=%+v", item.operation, operation.Extensions["x-jclaw-capability"])
		}
		if item.operation == "list_visible_projects" && capability["skill_priority"] != float64(110) {
			t.Fatalf("%s priority=%v want=110", item.operation, capability["skill_priority"])
		}
		if item.operation == "get_visible_task_stats" {
			if capability["skill_priority"] != float64(120) ||
				capability["semantic_summary"] != "按状态、负责人和时间范围统计当前用户有权查看的任务数量及人员分布；不列出逐项任务明细。" {
				t.Fatalf("task stats semantic contract=%+v", capability)
			}
			assertExactStringSlice(t, capability["examples"], []string{
				"统计我能看到的进行中、已完成和逾期任务数量以及人员分布。",
				"概括我可见任务的完成、进行和逾期情况。",
				"请基于实时结果概括我可见任务的完成、进行、逾期和人员分布。",
			})
			assertExactStringSlice(t, capability["anti_examples"], []string{
				"列出我能查看的任务明细", "查询部门组织架构", "查询计划任务工时",
			})
		}
		if operation.RequestBody != nil || operation.Responses == nil || operation.Responses.Value("200") == nil {
			t.Fatalf("%s request/response contract is incomplete", item.operation)
		}
		for _, required := range []string{"只能复述本次结果", "不得自行计算比例", "结果中没有的日期与数量"} {
			if !strings.Contains(operation.Description, required) {
				t.Fatalf("%s lost grounding instruction %q", item.operation, required)
			}
		}
	}

	assertQueryParameters(t, document.Paths.Value("/api/agent/tasks").Get, "limit", "status", "cursor", "scope", "creator", "assignee", "participants")
	assertQueryParameters(t, document.Paths.Value("/api/tasks/stats").Get, "status", "scope", "creator", "assignee", "participants", "from", "to", "include_open", "plan_date")
	assertQueryParameters(t, document.Paths.Value("/api/reminders").Get, "limit", "status")
	assertQueryParameters(t, document.Paths.Value("/api/notifications").Get, "cursor", "limit", "unread")
	assertNoQueryParameter(t, document.Paths.Value("/api/notification-preferences").Get, "username")
	assertQueryParameters(t, document.Paths.Value("/api/plan/week").Get, "week_of", "user", "scope")
	assertQueryParameters(t, document.Paths.Value("/api/plan/workload").Get, "user", "from", "to")
	assertQueryParameters(t, document.Paths.Value("/api/plan/review").Get, "week_of")
	assertNoQueryParameter(t, document.Paths.Value("/api/plan/pool").Get, "user")

	statsResponse := document.Paths.Value("/api/tasks/stats").Get.Responses.Value("200")
	if statsResponse == nil || statsResponse.Value == nil {
		t.Fatal("task stats response contract is missing")
	}
	statsMedia := statsResponse.Value.Content["application/json"]
	if statsMedia == nil || statsMedia.Schema == nil || statsMedia.Schema.Value == nil {
		t.Fatal("task stats JSON response schema is missing")
	}
	for _, name := range []string{"total", "open", "done", "overdue", "in_progress", "pending_accept", "supervised", "people", "attention_counts", "attention_badge"} {
		if statsMedia.Schema.Value.Properties[name] == nil {
			t.Fatalf("task stats response property %q is missing", name)
		}
	}
}

func assertExactStringSlice(t *testing.T, raw any, want []string) {
	t.Helper()
	items, ok := raw.([]any)
	if !ok || len(items) != len(want) {
		t.Fatalf("metadata=%v want=%v", raw, want)
	}
	for i, item := range items {
		if item != want[i] {
			t.Fatalf("metadata[%d]=%v want=%q", i, item, want[i])
		}
	}
}

func TestP1BWorkerReadsKeepObjectAndIdentityScope(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		HarnessDir:      dir,
		TasksFile:       filepath.Join(dir, "tasks.json"),
		PreferencesFile: filepath.Join(dir, "preferences.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := svc.Routes()

	put := httptest.NewRequest(http.MethodPut, "/api/notification-preferences", strings.NewReader(`{"preferences":{"chat_dm":false}}`))
	put.Header.Set("X-JClaw-Username", "current-user")
	putRes := httptest.NewRecorder()
	handler.ServeHTTP(putRes, put)
	if putRes.Code != http.StatusOK {
		t.Fatalf("save current-user preferences status=%d body=%s", putRes.Code, putRes.Body.String())
	}
	preferences := performWorkerRead(t, handler, "/api/notification-preferences?username=other-user", "current-user")
	if !strings.Contains(preferences, `"chat_dm":false`) {
		t.Fatalf("query injection changed notification preference identity: %s", preferences)
	}
}

func TestWorkerGovernedReadRoutesRejectWriteMethods(t *testing.T) {
	svc, err := New(Config{TasksFile: filepath.Join(t.TempDir(), "tasks.json")})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/api/me/daily-plan",
		"/api/notifications",
		"/api/plan/week",
		"/api/plan/workload",
		"/api/plan/pool",
		"/api/plan/review",
		"/api/tasks/stats",
	} {
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		recorder := httptest.NewRecorder()
		svc.Routes().ServeHTTP(recorder, request)
		if recorder.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST %s status=%d body=%s", path, recorder.Code, recorder.Body.String())
		}
	}
}

func TestGovernedTaskStatsContractKeepsRuntimeObjectACL(t *testing.T) {
	svc := newTaskStatsACLTestService(t)

	denied := requestTaskStats(t, svc, "/api/tasks/stats?assignee=bob", "alice", "boss")
	if denied.Code != http.StatusForbidden {
		t.Fatalf("member cross-user stats status=%d want=%d body=%s", denied.Code, http.StatusForbidden, denied.Body.String())
	}

	allowed := requestTaskStats(t, svc, "/api/tasks/stats?assignee=bob", "boss", "member")
	assertTaskStats(t, allowed, http.StatusOK, 2, []string{"alice", "bob"}, []string{"outsider"})
}

func TestVisiblePlanReadsKeepOrganizationScope(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	employees := `{
  "alice": {"role":"member","department":"sales","active":true},
  "bob": {"role":"member","department":"engineering","active":true},
  "boss": {"role":"boss","department":"management","active":true},
  "fixture-disabled": {"role":"member","department":"fixture-only","active":false}
}`
	if err := os.WriteFile(filepath.Join(dataDir, "employees.json"), []byte(employees), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{HarnessDir: dir, TasksFile: filepath.Join(dir, "tasks.json")})
	if err != nil {
		t.Fatal(err)
	}

	employeeDenied := performWorkerReadResponse(t, svc.Routes(), "/api/plan/workload?user=bob", "alice")
	if employeeDenied.Code != http.StatusForbidden || !strings.Contains(employeeDenied.Body.String(), "无权查看该成员工时") || strings.Contains(employeeDenied.Body.String(), `"series"`) {
		t.Fatalf("member workload ACL did not deny cross-user read: status=%d body=%s", employeeDenied.Code, employeeDenied.Body.String())
	}
	employeesByName, err := svc.loadWorkerEmployees()
	if err != nil {
		t.Fatal(err)
	}
	fixture, exists := employeesByName["fixture-disabled"]
	if !exists || !explicitFalseAny(fixture["active"]) {
		t.Fatalf("denial fixture must exist and remain inactive: %#v", fixture)
	}
	hermesDenied := performWorkerReadResponse(t, svc.Routes(), "/api/plan/workload?user=fixture-disabled", "boss")
	if hermesDenied.Code != http.StatusForbidden || !strings.Contains(hermesDenied.Body.String(), "无权查看该成员工时") || strings.Contains(hermesDenied.Body.String(), `"series"`) {
		t.Fatalf("boss workload ACL did not deny inactive out-of-scope fixture: status=%d body=%s", hermesDenied.Code, hermesDenied.Body.String())
	}
	hermesWeekDenied := performWorkerReadResponse(t, svc.Routes(), "/api/plan/week?user=fixture-disabled", "boss")
	if hermesWeekDenied.Code != http.StatusForbidden || !strings.Contains(hermesWeekDenied.Body.String(), "not allowed") || strings.Contains(hermesWeekDenied.Body.String(), `"items"`) {
		t.Fatalf("boss week-plan ACL did not deny inactive out-of-scope fixture: status=%d body=%s", hermesWeekDenied.Code, hermesWeekDenied.Body.String())
	}
	allowed := performWorkerRead(t, svc.Routes(), "/api/plan/workload?user=bob", "boss")
	if !strings.Contains(allowed, `"ok":true`) || !strings.Contains(allowed, `"user":"bob"`) {
		t.Fatalf("boss workload ACL did not preserve authorized scope: %s", allowed)
	}
}

func TestWorkerReadAgentRoutesKeepReminderIdentityScope(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		TasksFile:       filepath.Join(dir, "tasks.json"),
		RemindersFile:   filepath.Join(dir, "reminders.json"),
		PreferencesFile: filepath.Join(dir, "preferences.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.remind.Create(context.Background(), ReminderRecord{
		Creator: "alice", Target: "alice", WhenISO: "2026-08-23T01:00:00Z", Content: "alice reminder",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.remind.Create(context.Background(), ReminderRecord{
		Creator: "bob", Target: "bob", WhenISO: "2026-08-23T02:00:00Z", Content: "bob reminder",
	}); err != nil {
		t.Fatal(err)
	}

	reminders := performWorkerRead(t, svc.Routes(), "/api/reminders?status=pending", "alice")
	if strings.Contains(reminders, "bob reminder") || !strings.Contains(reminders, "alice reminder") {
		t.Fatalf("reminder ACL leaked another user: %s", reminders)
	}
}

func assertQueryParameters(t *testing.T, operation *openapi3.Operation, names ...string) {
	t.Helper()
	seen := map[string]bool{}
	for _, parameter := range operation.Parameters {
		if parameter.Value != nil && parameter.Value.In == "query" {
			seen[parameter.Value.Name] = true
		}
	}
	for _, name := range names {
		if !seen[name] {
			t.Fatalf("operation %s missing query parameter %s", operation.OperationID, name)
		}
	}
}

func assertNoQueryParameter(t *testing.T, operation *openapi3.Operation, name string) {
	t.Helper()
	for _, parameter := range operation.Parameters {
		if parameter.Value != nil && parameter.Value.In == "query" && parameter.Value.Name == name {
			t.Fatalf("operation %s unexpectedly exposes query parameter %s", operation.OperationID, name)
		}
	}
}

func performWorkerRead(t *testing.T, handler http.Handler, path, username string) string {
	t.Helper()
	recorder := performWorkerReadResponse(t, handler, path, username)
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET %s status=%d body=%s", path, recorder.Code, recorder.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("GET %s invalid JSON: %v", path, err)
	}
	return recorder.Body.String()
}

func performWorkerReadResponse(t *testing.T, handler http.Handler, path, username string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Header.Set("X-JClaw-Username", username)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}
