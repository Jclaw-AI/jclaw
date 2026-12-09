package worker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkerAgentContractPublishesTaskFlowTools(t *testing.T) {
	document := loadWorkerAgentContract(t)
	cases := []struct {
		path, operationID, impact string
		required                  []string
	}{
		{"/api/tasks/{task_id}/agent-reschedule", "reschedule_task", "直接修改截止时间", []string{"target_date", "reason"}},
		{"/api/tasks/{task_id}/agent-delay", "delay_task", "标记为延期", []string{"note", "expected_completion_at"}},
		{"/api/tasks/{task_id}/agent-block", "block_task", "标记为卡住", []string{"note"}},
		{"/api/tasks/{task_id}/agent-resume", "resume_task", "直接把任务恢复为正常推进", nil},
		{"/api/notification-preferences", "update_my_notification_preferences", "来电通知始终开启", []string{}},
	}
	for _, item := range cases {
		operation := document.Paths.Value(item.path).Post
		if item.operationID == "update_my_notification_preferences" {
			operation = document.Paths.Value(item.path).Put
		}
		if operation == nil || operation.OperationID != item.operationID {
			t.Fatalf("POST %s operation=%+v want=%s", item.path, operation, item.operationID)
		}
		if operation.Extensions["x-jclaw-read-only"] != false || operation.Extensions["x-jclaw-chat-enabled"] != true ||
			operation.Extensions["x-jclaw-voice-enabled"] != false {
			t.Fatalf("%s governance=%+v", item.operationID, operation.Extensions)
		}
		if impact, _ := operation.Extensions["x-jclaw-impact"].(string); !strings.Contains(impact, item.impact) {
			t.Fatalf("%s impact=%q want contains %q", item.operationID, impact, item.impact)
		}
		action, _ := operation.Extensions["x-jclaw-action"].(map[string]any)
		if action["confirmation_policy"] != "always" || action["idempotency_mode"] != "required" {
			t.Fatalf("%s action=%+v", item.operationID, action)
		}
		capability, _ := operation.Extensions["x-jclaw-capability"].(map[string]any)
		if aliases, _ := capability["aliases"].([]any); len(aliases) < 3 {
			t.Fatalf("%s needs natural aliases: %+v", item.operationID, capability)
		}
		if item.required == nil {
			if operation.RequestBody != nil {
				t.Fatalf("%s should take no body", item.operationID)
			}
			continue
		}
		schema := operation.RequestBody.Value.Content.Get("application/json").Schema.Value
		assertFlatFormSchema(t, item.operationID, schema, item.required)
	}
	prefs := document.Paths.Value("/api/notification-preferences").Put.RequestBody.Value.Content.Get("application/json").Schema.Value
	if len(prefs.Properties) != 8 || prefs.Properties["incoming_call"] != nil {
		t.Fatalf("preferences form must expose exactly the 8 switchable keys (incoming_call is locked): %v", prefs.Properties)
	}
	reschedule := document.Paths.Value("/api/tasks/{task_id}/agent-reschedule").Post
	if action, _ := reschedule.Extensions["x-jclaw-action"].(map[string]any); action["preview_target"] == nil {
		t.Fatalf("reschedule_task must preview the task on the card: %+v", action)
	}
}

func newTaskFlowTestService(t *testing.T) http.Handler {
	t.Helper()
	dir := t.TempDir()
	legacy := filepath.Join(dir, "tasks.jsonl")
	if err := os.WriteFile(legacy, []byte(`{"id":"task-1","message":"客户回访","status":"open","assignees":["alice"],"created_by":"manager","created_at":"2026-11-05T01:00:00Z"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{
		TasksFile: filepath.Join(dir, "tasks.json"), LegacyTasksFile: legacy,
		TaskCommentsFile: filepath.Join(dir, "comments.jsonl"),
		SessionSecret:    "test-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc.Routes()
}

func postTaskFlow(t *testing.T, handler http.Handler, user, path, body string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	addWorkerWebSession(t, req, user, "")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	var out map[string]any
	_ = json.Unmarshal(res.Body.Bytes(), &out)
	if out == nil {
		out = map[string]any{}
	}
	out["_status"] = res.Code
	return out
}

func TestAgentTaskFlowRoutesReuseAppWorkflow(t *testing.T) {
	handler := newTaskFlowTestService(t)

	out := postTaskFlow(t, handler, "alice", "/api/tasks/task-1/agent-block", `{"state":"normal","note":"客户一直没给资料"}`)
	if out["ok"] != true || out["progress_state"] != "blocked" {
		t.Fatalf("block=%v", out)
	}
	out = postTaskFlow(t, handler, "alice", "/api/tasks/task-1/agent-delay", `{"note":"客户临时改了时间","expected_completion_at":"2026-11-14T18:00:00+09:00"}`)
	if out["ok"] != true || out["progress_state"] != "delayed" {
		t.Fatalf("delay=%v", out)
	}
	out = postTaskFlow(t, handler, "alice", "/api/tasks/task-1/agent-resume", ``)
	if out["progress_state"] != "normal" {
		t.Fatalf("resume=%v", out)
	}
	out = postTaskFlow(t, handler, "alice", "/api/tasks/task-1/agent-reschedule", `{"action":"accept","target_date":"2026-11-14T18:00:00+09:00","reason":"客户那边资料还没给"}`)
	if out["ok"] != true || out["mode"] != "reschedule" || out["applied"] != true {
		t.Fatalf("reschedule=%v", out)
	}
}

func TestAgentTaskFlowRoutesKeepAppAuthorization(t *testing.T) {
	handler := newTaskFlowTestService(t)
	out := postTaskFlow(t, handler, "bob", "/api/tasks/task-1/agent-reschedule", `{"target_date":"2026-11-14T18:00:00+09:00","reason":"我下周出差没法跟进"}`)
	if !strings.Contains(stringFromAny(out["error"]), "不是这个任务的负责人") {
		t.Fatalf("non-assignee reschedule=%v", out)
	}
	out = postTaskFlow(t, handler, "bob", "/api/tasks/task-1/agent-block", `{"note":"客户一直没给资料"}`)
	if out["_status"] != http.StatusForbidden {
		t.Fatalf("non-assignee block=%v", out)
	}
	out = postTaskFlow(t, handler, "alice", "/api/tasks/task-1/agent-transfer", `{"target_assignee":"carol","reason":"我下周出差没法跟进"}`)
	if out["ok"] == true {
		t.Fatalf("agent-transfer must no longer exist: %v", out)
	}
}
