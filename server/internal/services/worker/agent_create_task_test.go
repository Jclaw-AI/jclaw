package worker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func newAgentCreateTaskTestService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	svc, err := New(Config{
		TasksFile: filepath.Join(dir, "tasks.json"), PushDevicesFile: filepath.Join(dir, "push.json"),
		RemindersFile: filepath.Join(dir, "reminders.json"), PreferencesFile: filepath.Join(dir, "prefs.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func postAgentCreateTask(t *testing.T, svc *Service, user, role, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/agent-actions/tasks", strings.NewReader(body))
	if user != "" {
		addWorkerWebSession(t, req, user, role)
	}
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	return res
}

func TestAgentCreateTaskBodyMapsFlatInput(t *testing.T) {
	got, err := agentCreateTaskBody(map[string]any{
		"title": " 整理客户合同 ", "details": "周五前发给法务", "assignee": "@Lisi", "priority": "HIGH",
		"due_at": "2026-11-14T18:00:00+09:00", "plan_date": "2026-11-13", "estimate_hours": 2.5,
		"text": "覆盖标题的旧字段", "metadata": map[string]any{"source": "spoofed"},
	}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"title": "整理客户合同", "description": "周五前发给法务", "assignee": "lisi", "assignees": []any{"lisi"},
		"priority": "high", "due_at": "2026-11-14T18:00:00+09:00", "plan_date": "2026-11-13", "estimate_hours": 2.5,
		"metadata": map[string]any{"created_via": "agent_action"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("body=%#v\nwant=%#v", got, want)
	}
	self, err := agentCreateTaskBody(map[string]any{"title": "写周报"}, "alice")
	if err != nil || self["assignee"] != "alice" {
		t.Fatalf("self body=%#v err=%v, want assignee=alice", self, err)
	}
}

func TestAgentCreateTaskRejectsInvalidInputInChinese(t *testing.T) {
	svc := newAgentCreateTaskTestService(t)
	for _, tc := range []struct{ body, want string }{
		{`{"details":"没有标题"}`, "请填写「任务标题」"},
		{`{"title":"派两个人","assignee":"lisi,wangwu"}`, "一次只能指派一位负责人"},
		{`{"title":"截止时间乱写","due_at":"下周五"}`, "「截止时间」格式不对"},
		{`{"title":"优先级乱写","priority":"asap"}`, "「优先级」只能是"},
	} {
		res := postAgentCreateTask(t, svc, "aki", "boss", tc.body)
		if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), tc.want) {
			t.Fatalf("body=%s status=%d resp=%s, want 400 %q", tc.body, res.Code, res.Body.String(), tc.want)
		}
	}
	if res := postAgentCreateTask(t, svc, "", "", `{"title":"无会话"}`); res.Code != http.StatusUnauthorized {
		t.Fatalf("no session status=%d, want 401", res.Code)
	}
}

func TestAgentCreateTaskUsesTaskCreateAuthorization(t *testing.T) {
	svc := newAgentCreateTaskTestService(t)
	denied := postAgentCreateTask(t, svc, "carol", "member", `{"title":"越权派单","assignee":"lisi"}`)
	if denied.Code != http.StatusForbidden || !strings.Contains(denied.Body.String(), "没有创建任务权限") {
		t.Fatalf("member status=%d body=%s, want 403", denied.Code, denied.Body.String())
	}
	for _, tc := range []struct{ body, assignee string }{
		{`{"title":"把报价单发给客户","assignee":"lisi","due_at":"2026-11-12T17:00:00+09:00"}`, "lisi"},
		{`{"title":"准备周会材料"}`, "aki"},
	} {
		res := postAgentCreateTask(t, svc, "aki", "boss", tc.body)
		if res.Code != http.StatusCreated {
			t.Fatalf("create status=%d body=%s", res.Code, res.Body.String())
		}
		var payload struct {
			TaskID string     `json:"task_id"`
			Task   TaskRecord `json:"task"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.TaskID == "" || payload.Task.Assignee != tc.assignee || payload.Task.Creator != "aki" {
			t.Fatalf("task=%+v id=%q, want assignee %s creator aki", payload.Task, payload.TaskID, tc.assignee)
		}
		if payload.Task.Metadata["created_via"] != "agent_action" {
			t.Fatalf("metadata=%v, want created_via=agent_action", payload.Task.Metadata)
		}
	}
}

func TestAgentCreateTaskForSelfWithHoursBecomesAPlanItem(t *testing.T) {
	svc := newAgentCreateTaskTestService(t)
	res := postAgentCreateTask(t, svc, "zck-zr", "boss", `{"title":"助手继续完善","details":"回归测试","estimate_hours":8,"plan_date":"2026-11-11"}`)
	var out map[string]any
	_ = json.Unmarshal(res.Body.Bytes(), &out)
	item, _ := out["item"].(map[string]any)
	if res.Code != http.StatusOK || item == nil {
		t.Fatalf("status=%d body=%s, want a plan item", res.Code, res.Body.String())
	}
	task, found, err := svc.tasks.Get(t.Context(), stringFromAny(item["id"]))
	if err != nil || !found {
		t.Fatalf("created item not stored: %v", err)
	}
	if task.Assignee != "zck-zr" || task.Status != "open" || task.Metadata["plan_status"] != "draft" || task.Metadata["plan_date"] != "2026-11-11" || task.Metadata["week_of"] != "2026-W46" {
		t.Fatalf("task=%+v", task)
	}

	body, ok := agentSelfPlanItemBody(map[string]any{"title": "x", "assignee": "alice", "estimate_hours": 2.0}, "alice", time.Date(2026, 11, 11, 1, 0, 0, 0, time.UTC))
	if !ok || body["plan_date"] != "2026-11-11" {
		t.Fatalf("hours-only body=%#v ok=%v", body, ok)
	}
	if _, ok := agentSelfPlanItemBody(map[string]any{"title": "x", "assignee": "lisi", "plan_date": "2026-11-12"}, "alice", time.Now()); ok {
		t.Fatal("a task for someone else stays an assignment")
	}
	if _, ok := agentSelfPlanItemBody(map[string]any{"title": "x", "assignee": "alice"}, "alice", time.Now()); ok {
		t.Fatal("a plain self task without date or hours stays a task")
	}
}
