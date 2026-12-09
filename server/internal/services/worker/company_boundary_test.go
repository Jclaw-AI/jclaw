package worker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
)

const workerTestSubX = "11111111-1111-4111-8111-111111111111"

var workerTestSamCompany = workerTestSubX

func newWorkerCompanyTestService(t *testing.T) (*Service, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	svc, err := New(Config{
		SessionSecret: "test-secret",
		TasksFile:     filepath.Join(dir, "tasks.jsonl"),
		RemindersFile: filepath.Join(dir, "reminders.jsonl"),
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.boundary = orgboundary.NewStatic(
		map[string]string{"alice": orgboundary.HQCompanyID, "bob": orgboundary.HQCompanyID, "boss": orgboundary.HQCompanyID, "sam": workerTestSamCompany},
		[]orgboundary.Company{{ID: workerTestSubX, Code: "subx", Name: "子公司X", Kind: "subsidiary"}},
		func(v orgboundary.Viewer) bool { return v.Username == "boss" })
	return svc, svc.Routes()
}

func workerCompanyCall(t *testing.T, handler http.Handler, user, roles, method, target, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	addWorkerWebSession(t, req, user, roles)
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	return res.Code, res.Body.String()
}

func workerCrossCompany(code int, body string) bool {
	return code == http.StatusForbidden && strings.Contains(body, `"error":"cross_company_forbidden"`)
}

func TestWorkerCompanyBoundaryReminders(t *testing.T) {
	_, handler := newWorkerCompanyTestService(t)
	if code, body := workerCompanyCall(t, handler, "alice", "boss", http.MethodGet, "/api/reminders?target=sam", ""); !workerCrossCompany(code, body) {
		t.Errorf("看别家的人的提醒应 403: %d %s", code, body)
	}
	if code, body := workerCompanyCall(t, handler, "alice", "boss", http.MethodGet, "/api/reminders?target=bob", ""); code != http.StatusOK {
		t.Errorf("对照组:看本公司的人的提醒应 200: %d %s", code, body)
	}
	if code, body := workerCompanyCall(t, handler, "alice", "boss", http.MethodPost, "/api/reminders", `{"target":"sam","content":"x","when_iso":"2026-10-08T10:00:00+09:00"}`); !workerCrossCompany(code, body) {
		t.Errorf("给别家的人建提醒应 403: %d %s", code, body)
	}
	if code, body := workerCompanyCall(t, handler, "alice", "boss", http.MethodPost, "/api/reminders", `{"target":"bob","content":"x","when_iso":"2026-10-08T10:00:00+09:00"}`); workerCrossCompany(code, body) {
		t.Errorf("对照组:给本公司的人建提醒不应被公司闸拦: %d %s", code, body)
	}
}

func TestWorkerCompanyBoundaryPlanItems(t *testing.T) {
	svc, handler := newWorkerCompanyTestService(t)
	ctx := context.Background()
	samItem, err := svc.tasks.Create(ctx, TaskRecord{Title: "sam 的计划", Status: "open", Priority: "normal", Creator: "sam", Assignee: "sam", Metadata: map[string]any{"plan_kind": "routine", "plan_status": "draft"}})
	if err != nil {
		t.Fatal(err)
	}
	bobItem, err := svc.tasks.Create(ctx, TaskRecord{Title: "bob 的计划", Status: "open", Priority: "normal", Creator: "bob", Assignee: "bob", Metadata: map[string]any{"plan_kind": "routine", "plan_status": "draft"}})
	if err != nil {
		t.Fatal(err)
	}
	if code, body := workerCompanyCall(t, handler, "alice", "boss", http.MethodDelete, "/api/plan/items/"+samItem.ID, ""); !workerCrossCompany(code, body) {
		t.Errorf("删别家的人的计划项应 403: %d %s", code, body)
	}
	if code, body := workerCompanyCall(t, handler, "alice", "boss", http.MethodDelete, "/api/plan/items/"+bobItem.ID, ""); code != http.StatusOK {
		t.Errorf("对照组:老板类删本公司的人的计划项应 200: %d %s", code, body)
	}
}

func TestWorkerCompanyBoundaryPublicTasks(t *testing.T) {
	svc, handler := newWorkerCompanyTestService(t)
	ctx := context.Background()
	for _, task := range []TaskRecord{
		{Title: "公共-sam发", Status: "open", Priority: "normal", Creator: "sam"},
		{Title: "公共-bob发", Status: "open", Priority: "normal", Creator: "bob"},
		{Title: "公共-无主", Status: "open", Priority: "normal"},
	} {
		if _, err := svc.tasks.Create(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	list := func(user string) string {
		_, body := workerCompanyCall(t, handler, user, "member", http.MethodGet, "/api/tasks", "")
		return body
	}
	if body := list("sam"); !strings.Contains(body, "公共-sam发") || strings.Contains(body, "公共-bob发") || strings.Contains(body, "公共-无主") {
		t.Errorf("子公司员工只看本公司创建者发的公共任务,看不到无主任务: %s", body)
	}
	if body := list("alice"); strings.Contains(body, "公共-sam发") || !strings.Contains(body, "公共-bob发") || !strings.Contains(body, "公共-无主") {
		t.Errorf("本部员工看本部发的与无主的公共任务,看不到子公司发的: %s", body)
	}
	if body := list("boss"); !strings.Contains(body, "公共-sam发") || !strings.Contains(body, "公共-无主") {
		t.Errorf("对照组:view_all 全看: %s", body)
	}
}

func TestWorkerCompanyBoundaryDigestScope(t *testing.T) {
	svc, _ := newWorkerCompanyTestService(t)
	employees := map[string]orgscope.Employee{
		"alice": {Username: "alice", Active: true}, "bob": {Username: "bob", Active: true},
		"sam": {Username: "sam", Active: true}, "boss": {Username: "boss", Active: true},
	}
	scope := svc.digestScopeForCompany(context.Background(), employees["alice"], employees, "boss")
	if _, ok := scope["sam"]; ok {
		t.Errorf("老板档(无 view_all)的日报不应覆盖子公司的人: %v", scope)
	}
	if _, ok := scope["bob"]; !ok {
		t.Errorf("对照组:老板档覆盖本公司的人: %v", scope)
	}
	bossScope := svc.digestScopeForCompany(context.Background(), employees["boss"], employees, "boss")
	if _, ok := bossScope["sam"]; !ok {
		t.Errorf("对照组:view_all 的老板日报覆盖全员: %v", bossScope)
	}
}

func TestWorkerCompanyBoundaryPlanPool(t *testing.T) {
	svc := newPoolTestService(t)
	carolCompany := workerTestSamCompany
	svc.boundary = orgboundary.NewStatic(
		map[string]string{"tanaka": orgboundary.HQCompanyID, "kimura": orgboundary.HQCompanyID, "dora": orgboundary.HQCompanyID, "carol": carolCompany},
		[]orgboundary.Company{{ID: workerTestSubX, Code: "subx", Name: "子公司X", Kind: "subsidiary"}}, nil)
	poolCreatePlanItem(t, svc, "kimura", "AI部门条目", "draft")
	carolItem := poolCreatePlanItem(t, svc, "carol", "子公司条目", "draft")

	resp := poolDo(t, svc, http.MethodGet, "/api/plan/pool", "", "tanaka", "manager")
	titles := poolItemTitles(t, resp)
	if resp["scope"] != "all" || !titles["AI部门条目"] || titles["子公司条目"] {
		t.Errorf("管理者的「全部」视图应只有本公司的条目: scope=%v %v", resp["scope"], titles)
	}
	claim := poolDo(t, svc, http.MethodPost, "/api/plan/pool/claim", `{"id":"`+carolItem.ID+`"}`, "tanaka", "manager")
	if claim["error"] != "cross_company_forbidden" {
		t.Errorf("管理者领别家公司的条目应 403: %v", claim)
	}
}
