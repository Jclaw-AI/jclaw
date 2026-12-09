package people

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

var createErrTestMMStatus = http.StatusBadRequest

func TestEmployeeAccountCreateMattermostConflictIs409(t *testing.T) {
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v4/users":
			if createErrTestMMStatus == http.StatusBadRequest {
				writeJSON(w, http.StatusBadRequest, map[string]any{"id": "app.user.save.email_exists.app_error", "message": "An account with that email already exists.", "status_code": 400})
				return
			}
			writeJSON(w, createErrTestMMStatus, map[string]any{"id": "mm-dup", "username": "dupmate"})
		case "/api/v4/teams/team-1/members":
			writeJSON(w, http.StatusCreated, map[string]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()
	svc, err := New(Config{
		EmployeesFile:        filepath.Join(t.TempDir(), "employees.json"),
		MattermostAPIURL:     mm.URL,
		MattermostBotToken:   "mm-bot-token",
		MattermostAdminToken: "mm-admin-token",
		MattermostTeamID:     "team-1",
		SessionSecret:        "test-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(io.Discard)

	const password = "Jclaw-temp-123!"
	req := newPeopleAdminRequest(t, http.MethodPost, "/api/employees", `{"username":"dupmate","email":"taken@example.com","password":"`+password+`","display_name":"Dup"}`)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	var body map[string]any
	_ = json.Unmarshal(res.Body.Bytes(), &body)
	if res.Code != http.StatusConflict || body["code"] != "mm_email_taken" || !strings.Contains(stringFromAny(body["error"]), "邮箱") || body["ok"] != false {
		t.Errorf("邮箱被占应 409 + 可读中文: %d %s", res.Code, res.Body.String())
	}
	if body["message"] != body["error"] {
		t.Errorf("message 应与 error 相同(可读中文): %v", body)
	}
	if !strings.Contains(logs.String(), `create employee "dupmate" failed: status=409 code=mm_email_taken`) {
		t.Errorf("应记一条失败日志: %q", logs.String())
	}
	if strings.Contains(logs.String(), password) || strings.Contains(res.Body.String(), password) {
		t.Errorf("日志 / 响应里不能出现密码")
	}
	if _, found, _ := svc.store.Get(req.Context(), "dupmate"); found {
		t.Errorf("建号失败时不应写本地员工记录")
	}

	bad := httptest.NewRecorder()
	svc.Routes().ServeHTTP(bad, newPeopleAdminRequest(t, http.MethodPost, "/api/employees", `{"username":"x","email":"a@b.c","password":"short"}`))
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), `"code":"invalid_input"`) {
		t.Errorf("输入不合法应 400: %d %s", bad.Code, bad.Body.String())
	}
}

func TestClassifyMattermostCreateError(t *testing.T) {
	for _, c := range []struct {
		err    string
		status int
		code   string
	}{
		{"MM 创建用户失败：400 {\"message\":\"An account with that email already exists.\"}", http.StatusConflict, "mm_email_taken"},
		{"MM 创建用户失败：400 {\"id\":\"app.user.save.email_exists.app_error\"}", http.StatusConflict, "mm_email_taken"},
		{"MM 创建用户失败：400 {\"message\":\"An account with that username already exists.\"}", http.StatusConflict, "mm_username_taken"},
		{"MM 创建用户失败：400 {\"id\":\"app.user.save.username_exists.app_error\"}", http.StatusConflict, "mm_username_taken"},
		{"Mattermost 创建用户未配置：JCLAW_PEOPLE_MATTERMOST_API_URL 必填", http.StatusServiceUnavailable, "mm_not_configured"},
		{"MM API err: dial tcp: connection refused", http.StatusBadGateway, "mm_create_failed"},
	} {
		status, code, message := classifyMattermostCreateError(errString(c.err))
		if status != c.status || code != c.code || message == "" {
			t.Errorf("%q → %d %s,应为 %d %s", c.err, status, code, c.status, c.code)
		}
	}
}

type errString string

func (e errString) Error() string { return string(e) }
