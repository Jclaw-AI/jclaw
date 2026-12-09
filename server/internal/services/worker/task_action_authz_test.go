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
)

func newTaskActionAuthzService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	emp := `{
	  "aki":   {"role":"ceo","department":"社長室","active":true},
	  "tanaka": {"role":"Manager","department":"AI部门","active":true},
	  "lena":  {"role":"member","department":"AI部门","reports_to":"tanaka","active":true},
	  "dora":  {"role":"member","department":"AI部门","reports_to":"lena","active":true},
	  "kimura": {"role":"member","department":"AI部门","reports_to":"tanaka","active":true},
	  "eve":   {"role":"Manager","department":"营业部","active":true},
	  "carol": {"role":"member","department":"营业部","reports_to":"eve","active":true},
	  "zck":   {"role":"member","department":"管理部","active":true}
	}`
	if err := os.WriteFile(filepath.Join(dataDir, "employees.json"), []byte(emp), 0o644); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	svc, err := New(Config{HarnessDir: dir, TasksFile: filepath.Join(dir, "tasks.json")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return svc
}

var taskActionRoles = map[string]string{
	"aki": "boss", "tanaka": "manager", "eve": "manager",
	"dora": "member", "kimura": "member", "carol": "member",
	"lena": "member", "zck": "super_admin",
}

func createAuthzTask(t *testing.T, svc *Service, status string, metadata map[string]any) TaskRecord {
	t.Helper()
	meta := map[string]any{"assignees": []any{"dora"}}
	for k, v := range metadata {
		meta[k] = v
	}
	rec, err := svc.tasks.Create(context.Background(), TaskRecord{
		Title: "carol 派给 dora", Status: status, Priority: "normal",
		Creator: "carol", Assignee: "dora", Metadata: meta,
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	return rec
}

func getAuthzTask(t *testing.T, svc *Service, id string) TaskRecord {
	t.Helper()
	rec, ok, err := svc.tasks.Get(context.Background(), id)
	if err != nil || !ok {
		t.Fatalf("get task %s: ok=%v err=%v", id, ok, err)
	}
	return rec
}

func authzDo(t *testing.T, svc *Service, method, path, body, user string) map[string]any {
	t.Helper()
	return poolDo(t, svc, method, path, body, user, taskActionRoles[user])
}

func authzDoCode(t *testing.T, svc *Service, method, path, body, user string) (int, map[string]any) {
	t.Helper()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	req.Header.Set("X-JClaw-Username", user)
	req.Header.Set("X-JClaw-Roles", taskActionRoles[user])
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	out := map[string]any{}
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s: bad json %q", method, path, res.Body.String())
	}
	return res.Code, out
}

func denied(resp map[string]any) bool { return stringFromAny(resp["error"]) != "" }

type actionCase struct {
	name    string
	status  string
	meta    map[string]any
	method  string
	action  string
	body    string
	deny    []string
	allow   []string
	changed func(before, after TaskRecord) bool
}

func statusChanged(before, after TaskRecord) bool { return before.Status != after.Status }

func metaChanged(key string) func(before, after TaskRecord) bool {
	return func(before, after TaskRecord) bool {
		return stringFromAny(before.Metadata[key]) != stringFromAny(after.Metadata[key]) ||
			(before.Metadata[key] == nil) != (after.Metadata[key] == nil)
	}
}

func TestTaskActionAuthzSameCompany(t *testing.T) {
	cases := []actionCase{
		{
			name:   "done 发起人/负责人/本部门部长/社长可关;同部门无关社员、别部门部长不行",
			status: "open", method: http.MethodPost, action: "done", body: `{}`,
			deny:    []string{"kimura", "eve"},
			allow:   []string{"carol", "dora", "tanaka", "lena", "aki", "zck"},
			changed: statusChanged,
		},
		{
			name:   "complete 负责人与其管理人;发起人不行(只负责人交付)",
			status: "open", method: http.MethodPost, action: "complete", body: `{"completion_note":"做完了,交付见附件"}`,
			deny:    []string{"kimura", "eve", "carol"},
			allow:   []string{"dora", "tanaka", "lena", "aki", "zck"},
			changed: statusChanged,
		},
		{
			name:   "start 负责人与其管理人",
			status: "open", method: http.MethodPost, action: "start", body: `{}`,
			deny:    []string{"kimura", "eve", "carol"},
			allow:   []string{"dora", "tanaka", "lena", "aki", "zck"},
			changed: metaChanged("started_at"),
		},
		{
			name:   "progress 负责人与其管理人",
			status: "open", method: http.MethodPost, action: "progress", body: `{"state":"normal","note":"进展正常"}`,
			deny:    []string{"kimura", "eve", "carol"},
			allow:   []string{"dora", "tanaka", "lena", "zck"},
			changed: metaChanged("progress_state"),
		},
		{
			name:   "rate 发起人与管理人;负责人不能给自己评",
			status: "done", method: http.MethodPost, action: "rate", body: `{"rating":4,"note":"不错"}`,
			deny:    []string{"kimura", "eve", "dora"},
			allow:   []string{"carol", "tanaka", "lena", "aki", "zck"},
			changed: metaChanged("supervisor_rating"),
		},
		{
			name:   "playbook 口径同编辑",
			status: "open", meta: map[string]any{"is_project": true}, method: http.MethodPut, action: "playbook", body: `{"goal":"按期交付"}`,
			deny:    []string{"kimura", "eve"},
			allow:   []string{"carol", "dora", "tanaka", "lena", "aki", "zck"},
			changed: func(before, after TaskRecord) bool { return after.Metadata["playbook"] != nil },
		},
		{
			name:   "patch 发起人/负责人/管理人;别部门部长不行(旧 workerAdminLike 放行)",
			status: "open", method: http.MethodPatch, action: "patch", body: `{"title":"改过的标题"}`,
			deny:    []string{"kimura", "eve"},
			allow:   []string{"carol", "dora", "tanaka", "lena", "aki", "zck"},
			changed: func(before, after TaskRecord) bool { return before.Title != after.Title },
		},
		{
			name:   "DELETE 发起人/负责人/管理人",
			status: "open", method: http.MethodDelete, action: "", body: `{}`,
			deny:    []string{"kimura", "eve"},
			allow:   []string{"carol", "dora", "tanaka", "lena", "aki", "zck"},
			changed: statusChanged,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newTaskActionAuthzService(t)
			for _, user := range tc.deny {
				rec := createAuthzTask(t, svc, tc.status, tc.meta)
				code, resp := authzDoCode(t, svc, tc.method, taskActionPath(rec.ID, tc.action), tc.body, user)
				if !denied(resp) || code != http.StatusForbidden {
					t.Fatalf("%s 应被拒(403), got %d %#v", user, code, resp)
				}
				if after := getAuthzTask(t, svc, rec.ID); tc.changed(rec, after) {
					t.Fatalf("%s 被拒后任务不该变, before=%#v after=%#v", user, rec, after)
				}

				control := tc.allow[0]
				resp = authzDo(t, svc, tc.method, taskActionPath(rec.ID, tc.action), tc.body, control)
				if denied(resp) {
					t.Fatalf("对照 %s 应放行, got %#v", control, resp)
				}
				if after := getAuthzTask(t, svc, rec.ID); !tc.changed(rec, after) {
					t.Fatalf("对照 %s 放行后任务应变化, after=%#v", control, after)
				}
			}
			for _, user := range tc.allow {
				rec := createAuthzTask(t, svc, tc.status, tc.meta)
				resp := authzDo(t, svc, tc.method, taskActionPath(rec.ID, tc.action), tc.body, user)
				if denied(resp) {
					t.Fatalf("%s 应放行, got %#v", user, resp)
				}
				if after := getAuthzTask(t, svc, rec.ID); !tc.changed(rec, after) {
					t.Fatalf("%s 放行后任务应变化, after=%#v", user, after)
				}
			}
		})
	}
}

func taskActionPath(id, action string) string {
	if action == "" {
		return "/api/tasks/" + id
	}
	return "/api/tasks/" + id + "/" + action
}

func TestTaskDoneAndPlaybookRequireSession(t *testing.T) {
	svc := newTaskActionAuthzService(t)
	for _, tc := range []struct{ method, action, body string }{
		{http.MethodPost, "done", `{}`},
		{http.MethodPut, "playbook", `{"goal":"x"}`},
		{http.MethodPost, "suggest-charter", `{}`},
	} {
		rec := createAuthzTask(t, svc, "open", map[string]any{"is_project": true})
		req := httptest.NewRequest(tc.method, taskActionPath(rec.ID, tc.action), strings.NewReader(tc.body))
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		if res.Code != http.StatusUnauthorized {
			t.Fatalf("%s 无会话应 401, got %d %s", tc.action, res.Code, res.Body.String())
		}
		if after := getAuthzTask(t, svc, rec.ID); after.Status != "open" || after.Metadata["playbook"] != nil {
			t.Fatalf("%s 无会话被拒后不该改任务, got %#v", tc.action, after)
		}
		if resp := authzDo(t, svc, tc.method, taskActionPath(rec.ID, tc.action), tc.body, "dora"); denied(resp) {
			t.Fatalf("对照:%s 负责人带会话应放行, got %#v", tc.action, resp)
		}
	}
}

func TestTaskHardDeleteOnlyForManager(t *testing.T) {
	svc := newTaskActionAuthzService(t)
	rec := createAuthzTask(t, svc, "open", nil)
	resp := authzDo(t, svc, http.MethodDelete, taskActionPath(rec.ID, ""), `{"hard":true}`, "carol")
	if denied(resp) || stringFromAny(resp["deleted_mode"]) != "soft" {
		t.Fatalf("发起人 hard:true 应降为软删, got %#v", resp)
	}
	rec = createAuthzTask(t, svc, "open", nil)
	resp = authzDo(t, svc, http.MethodDelete, taskActionPath(rec.ID, ""), `{"hard":true}`, "tanaka")
	if denied(resp) || stringFromAny(resp["deleted_mode"]) != "hard" {
		t.Fatalf("对照:本部门部长 hard:true 应硬删, got %#v", resp)
	}
}

func TestTaskUploadAttachmentScope(t *testing.T) {
	svc := newTaskActionAuthzService(t)
	rec := createAuthzTask(t, svc, "open", nil)
	path := taskActionPath(rec.ID, "upload-attachment") + "?filename=a.txt"
	for _, user := range []string{"kimura", "eve"} {
		if resp := authzDo(t, svc, http.MethodPost, path, "hello", user); !denied(resp) {
			t.Fatalf("%s 不该能传附件, got %#v", user, resp)
		}
	}
	for _, user := range []string{"carol", "dora", "tanaka"} {
		if resp := authzDo(t, svc, http.MethodPost, path, "hello", user); denied(resp) {
			t.Fatalf("%s 应能传附件, got %#v", user, resp)
		}
	}
}

func TestTaskPoolClaimAndAcceptDeptScope(t *testing.T) {
	for _, action := range []string{"receive", "accept"} {
		t.Run(action, func(t *testing.T) {
			svc := newTaskActionAuthzService(t)
			newPool := func() TaskRecord {
				rec, err := svc.tasks.Create(context.Background(), TaskRecord{
					Title: "AI部门池任务", Status: "open", Priority: "normal", Creator: "tanaka",
					Metadata: map[string]any{"pool_status": "available", "department": "AI部门"},
				})
				if err != nil {
					t.Fatalf("create pool task: %v", err)
				}
				return rec
			}
			rec := newPool()

			if resp := authzDo(t, svc, http.MethodPost, taskActionPath(rec.ID, action), `{}`, "carol"); !denied(resp) {
				t.Fatalf("别部门社员不该能领, got %#v", resp)
			}
			if after := getAuthzTask(t, svc, rec.ID); after.Assignee != "" || len(anyStrings(after.Metadata["assignees"])) != 0 {
				t.Fatalf("被拒后不该有人认领, got %#v", after)
			}

			if resp := authzDo(t, svc, http.MethodPost, taskActionPath(rec.ID, action), `{}`, "kimura"); denied(resp) {
				t.Fatalf("本部门社员应能领, got %#v", resp)
			}
			if after := getAuthzTask(t, svc, rec.ID); !containsWorkerUsername(taskDedupAssignees(after), "kimura") {
				t.Fatalf("领取后应归 kimura, got %#v", after)
			}

			rec = newPool()
			if resp := authzDo(t, svc, http.MethodPost, taskActionPath(rec.ID, action), `{}`, "eve"); denied(resp) {
				t.Fatalf("部长领给自己应放行, got %#v", resp)
			}
		})
	}
}

func TestTaskActionsRequireSignedSession(t *testing.T) {
	svc := newTaskActionAuthzService(t)
	svc.config.SessionSecret = "test-secret"
	for _, tc := range []struct{ method, action, body string }{
		{http.MethodPost, "done", `{}`},
		{http.MethodPost, "complete", `{"completion_note":"做完了,交付见附件"}`},
		{http.MethodPost, "start", `{}`},
		{http.MethodPost, "progress", `{"state":"normal"}`},
		{http.MethodPatch, "patch", `{"title":"被未登录改掉"}`},
		{http.MethodPut, "", `{"title":"被未登录改掉"}`},
		{http.MethodDelete, "", `{}`},
		{http.MethodPut, "playbook", `{"goal":"x"}`},
		{http.MethodPost, "rate", `{"rating":1}`},
		{http.MethodPost, "request-cancel", `{"reason":"x"}`},
		{http.MethodPost, "receive", `{}`},
		{http.MethodPost, "accept", `{}`},
		{http.MethodPost, "upload-attachment?filename=a.txt", `hello`},
	} {
		rec := createAuthzTask(t, svc, "open", nil)

		req := httptest.NewRequest(tc.method, taskActionPath(rec.ID, tc.action), strings.NewReader(tc.body))
		req.Header.Set("X-JClaw-Username", "dora")
		req.Header.Set("X-JClaw-Roles", "super_admin")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		if res.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s 未登录应 401, got %d %s", tc.method, tc.action, res.Code, res.Body.String())
		}
		after := getAuthzTask(t, svc, rec.ID)
		if after.Status != rec.Status || after.Title != rec.Title || after.Metadata["playbook"] != nil {
			t.Fatalf("%s %s 未登录被拒后任务不该变, got %#v", tc.method, tc.action, after)
		}
	}

	rec := createAuthzTask(t, svc, "open", nil)
	signed := func(user, roles, method, action, body string) (int, string) {
		req := httptest.NewRequest(method, taskActionPath(rec.ID, action), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		addWorkerWebSession(t, req, user, roles)
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		return res.Code, res.Body.String()
	}
	if code, body := signed("eve", "manager", http.MethodPost, "complete", `{"completion_note":"别部门部长代完成"}`); code != http.StatusForbidden {
		t.Fatalf("签名会话:别部门部长 complete 应 403, got %d %s", code, body)
	}
	if after := getAuthzTask(t, svc, rec.ID); after.Status != "open" {
		t.Fatalf("别部门部长被拒后任务不该完成, got %s", after.Status)
	}
	if code, body := signed("dora", "member", http.MethodPost, "complete", `{"completion_note":"做完了,交付见附件"}`); code != http.StatusOK || strings.Contains(body, `"error"`) {
		t.Fatalf("签名会话:负责人本人 complete 应放行, got %d %s", code, body)
	}
	if after := getAuthzTask(t, svc, rec.ID); after.Status == "open" {
		t.Fatalf("负责人完成后任务应变化, got %s", after.Status)
	}
}
