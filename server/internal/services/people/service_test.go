package people

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func TestManifest(t *testing.T) {
	svc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	m := svc.Manifest()
	if m.ID != "jclaw-people" {
		t.Fatalf("manifest ID = %q, want jclaw-people", m.ID)
	}
	if len(m.Menus) == 0 {
		t.Fatal("manifest menus are empty")
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest Validate() returned error: %v", err)
	}
}

func TestValidateRuntimeConfigProduction(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{
		Addr:          "127.0.0.1:3465",
		Environment:   "production",
		EmployeesFile: filepath.Join(dir, "employees.json"),
		AvatarDir:     filepath.Join(dir, "avatars"),
		SessionSecret: "test-secret",
		DatabaseURL:   "postgres://user:pass@localhost:5432/jclaw?sslmode=disable",
	}
	if err := os.WriteFile(cfg.EmployeesFile, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfg.AvatarDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := cfg.ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error: %v", err)
	}
}

func TestValidateRuntimeConfigProductionFailures(t *testing.T) {
	cfg := Config{
		Environment:   "production",
		EmployeesFile: filepath.Join(t.TempDir(), "missing", "employees.json"),
		DatabaseURL:   "not-a-url",
	}
	err := cfg.ValidateRuntimeConfig()
	if err == nil {
		t.Fatal("ValidateRuntimeConfig() returned nil, want error")
	}
	message := err.Error()
	for _, want := range []string{
		"addr_required",
		"session_secret_required",
		"database_url_invalid",
		"employees_file_unavailable",
		"avatar_dir_required",
	} {
		if !strings.Contains(message, want) {
			t.Fatalf("ValidateRuntimeConfig() error = %v, want %s", err, want)
		}
	}
}

func TestValidateRuntimeConfigDevelopmentAllowsEmpty(t *testing.T) {
	if err := (Config{Environment: "development"}).ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error in development mode: %v", err)
	}
}

func TestReadyzReportsConfigFailure(t *testing.T) {
	svc := &Service{config: Config{Environment: "production"}}
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz status = %d, want 503; body=%s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "session_secret_required") {
		t.Fatalf("readyz body = %s, want session_secret_required", res.Body.String())
	}
}

func TestCheckReadyUsesLocalReadyzEndpoint(t *testing.T) {
	readyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			t.Fatalf("path = %s, want /readyz", r.URL.Path)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))
	defer readyServer.Close()
	if err := CheckReady(context.Background(), readyServer.URL); err != nil {
		t.Fatalf("CheckReady() returned error: %v", err)
	}

	notReadyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false})
	}))
	defer notReadyServer.Close()
	if err := CheckReady(context.Background(), notReadyServer.URL); err == nil {
		t.Fatal("CheckReady() returned nil, want non-ready error")
	}
}

func TestReadyURLFromAddr(t *testing.T) {
	cases := map[string]string{
		"":                  "http://127.0.0.1:3465/readyz",
		":3465":             "http://127.0.0.1:3465/readyz",
		"0.0.0.0:3465":      "http://127.0.0.1:3465/readyz",
		"127.0.0.1:3465":    "http://127.0.0.1:3465/readyz",
		"http://test:3465/": "http://test:3465/readyz",
	}
	for input, want := range cases {
		if got := ReadyURLFromAddr(input); got != want {
			t.Fatalf("ReadyURLFromAddr(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestProfileAvatarHandledInGo(t *testing.T) {
	dir := t.TempDir()
	avatarDir := filepath.Join(dir, "avatars")
	svc, err := New(Config{
		EmployeesFile: filepath.Join(dir, "employees.json"),
		AvatarDir:     avatarDir,
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	seedReq := newPeopleAdminRequest(t, http.MethodPost, "/api/employees", `{"username":"alice","display_name":"Alice","active":true}`)
	seedRes := httptest.NewRecorder()
	handler.ServeHTTP(seedRes, seedReq)
	if seedRes.Code != http.StatusCreated {
		t.Fatalf("seed status=%d body=%s", seedRes.Code, seedRes.Body.String())
	}

	uploadReq := httptest.NewRequest(http.MethodPost, "/api/me/avatar", strings.NewReader(`{"mime":"image/png","base64":"cG5nLWJvZHk="}`))
	addPeopleSession(t, uploadReq, "alice", "system_user")
	uploadRes := httptest.NewRecorder()
	handler.ServeHTTP(uploadRes, uploadReq)
	if uploadRes.Code != http.StatusOK || !strings.Contains(uploadRes.Body.String(), `"ok":true`) || !strings.Contains(uploadRes.Body.String(), `/api/me/avatar?user=alice`) {
		t.Fatalf("upload status=%d body=%s", uploadRes.Code, uploadRes.Body.String())
	}
	if _, err := os.Stat(filepath.Join(avatarDir, "alice.png")); err != nil {
		t.Fatalf("avatar file missing: %v", err)
	}

	imageReq := httptest.NewRequest(http.MethodGet, "/api/me/avatar?user=alice", nil)
	addPeopleSession(t, imageReq, "alice", "system_user")
	imageRes := httptest.NewRecorder()
	handler.ServeHTTP(imageRes, imageReq)
	if imageRes.Code != http.StatusOK || imageRes.Header().Get("Content-Type") != "image/png" || imageRes.Body.String() != "png-body" {
		t.Fatalf("image status=%d type=%s body=%q", imageRes.Code, imageRes.Header().Get("Content-Type"), imageRes.Body.String())
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/me/avatars", nil)
	addPeopleSession(t, listReq, "alice", "system_user")
	listRes := httptest.NewRecorder()
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK || !strings.Contains(listRes.Body.String(), `"alice":`) {
		t.Fatalf("list status=%d body=%s", listRes.Code, listRes.Body.String())
	}

	deleteReq := httptest.NewRequest(http.MethodDelete, "/api/me/avatar", nil)
	addPeopleSession(t, deleteReq, "alice", "system_user")
	deleteRes := httptest.NewRecorder()
	handler.ServeHTTP(deleteRes, deleteReq)
	if deleteRes.Code != http.StatusOK || !strings.Contains(deleteRes.Body.String(), `"ok":true`) {
		t.Fatalf("delete status=%d body=%s", deleteRes.Code, deleteRes.Body.String())
	}
	if _, err := os.Stat(filepath.Join(avatarDir, "alice.png")); !os.IsNotExist(err) {
		t.Fatalf("avatar file still exists or stat failed unexpectedly: %v", err)
	}
}

func TestMyDepartmentsHandledInGo(t *testing.T) {
	svc, err := New(Config{
		EmployeesFile: filepath.Join(t.TempDir(), "employees.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	for _, body := range []string{
		`{"username":"alice","display_name":"Alice","department":"Sales"}`,
		`{"username":"bob","display_name":"Bob","department":"Ops"}`,
		`{"username":"charlie","display_name":"Charlie","department":"Legal","active":false}`,
	} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, newPeopleAdminRequest(t, http.MethodPost, "/api/employees", body))
		if res.Code != http.StatusCreated {
			t.Fatalf("seed status=%d body=%s", res.Code, res.Body.String())
		}
	}

	unauthRes := httptest.NewRecorder()
	handler.ServeHTTP(unauthRes, httptest.NewRequest(http.MethodGet, "/api/me/departments", nil))
	if unauthRes.Code != http.StatusUnauthorized {
		t.Fatalf("unauth departments status=%d body=%s", unauthRes.Code, unauthRes.Body.String())
	}

	req := httptest.NewRequest(http.MethodGet, "/api/me/departments", nil)
	addPeopleSession(t, req, "alice", "system_user")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("departments status=%d body=%s", res.Code, res.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode departments: %v", err)
	}
	departments := body["departments"].([]any)
	if len(departments) != 2 || departments[0] != "Ops" || departments[1] != "Sales" {
		t.Fatalf("departments body=%#v", body)
	}
	items := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items len = %d, want 2; body=%#v", len(items), body)
	}
	tree := body["tree"].([]any)
	if len(tree) != 2 {
		t.Fatalf("tree len = %d, want 2; body=%#v", len(tree), body)
	}
}

func TestMyDepartmentsUsesOrgStoreWhenAvailable(t *testing.T) {
	org := newFakeOrgStore()
	_, _ = org.CreateDepartment(context.Background(), DepartmentCreateInput{Name: "Sales", SortOrder: 20})
	root, _ := org.CreateDepartment(context.Background(), DepartmentCreateInput{Name: "Operations", SortOrder: 10})
	_, _, _ = org.UpdateDepartment(context.Background(), "dept-1", DepartmentPatchInput{ParentRef: stringPtr(root.ID)})

	svc := &Service{
		config: Config{SessionSecret: "test-secret"},
		store:  NewFileEmployeeStore(filepath.Join(t.TempDir(), "employees.json")),
		org:    org,
	}
	req := httptest.NewRequest(http.MethodGet, "/api/me/departments", nil)
	addPeopleSession(t, req, "alice", "system_user")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"Operations"`) || !strings.Contains(res.Body.String(), `"tree"`) {
		t.Fatalf("my departments status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestMyDepartmentsRejectsSpoofedHeaderWhenSessionSecretConfigured(t *testing.T) {
	svc, err := New(Config{
		EmployeesFile: filepath.Join(t.TempDir(), "employees.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	req := httptest.NewRequest(http.MethodGet, "/api/me/departments", nil)
	req.Header.Set("X-JClaw-Username", "alice")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized || !strings.Contains(res.Body.String(), "not authenticated") {
		t.Fatalf("spoofed header status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestWelcomeDoneHandledInGo(t *testing.T) {
	svc, err := New(Config{
		EmployeesFile: filepath.Join(t.TempDir(), "employees.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	seedRes := httptest.NewRecorder()
	handler.ServeHTTP(seedRes, newPeopleAdminRequest(t, http.MethodPost, "/api/employees", `{"username":"alice","display_name":"Alice"}`))
	if seedRes.Code != http.StatusCreated {
		t.Fatalf("seed status=%d body=%s", seedRes.Code, seedRes.Body.String())
	}

	req := httptest.NewRequest(http.MethodPost, "/api/welcome/done", nil)
	addPeopleSession(t, req, "alice", "system_user")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"ok":true`) || !strings.Contains(res.Body.String(), `"welcome_done_at"`) {
		t.Fatalf("welcome status=%d body=%s", res.Code, res.Body.String())
	}

	againReq := httptest.NewRequest(http.MethodPost, "/api/welcome/done", nil)
	addPeopleSession(t, againReq, "alice", "system_user")
	againRes := httptest.NewRecorder()
	handler.ServeHTTP(againRes, againReq)
	if againRes.Code != http.StatusOK || !strings.Contains(againRes.Body.String(), `"already":true`) {
		t.Fatalf("welcome again status=%d body=%s", againRes.Code, againRes.Body.String())
	}
}

func TestMyDisplayNameHandledInGo(t *testing.T) {
	svc, err := New(Config{
		EmployeesFile: filepath.Join(t.TempDir(), "employees.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	seedRes := httptest.NewRecorder()
	handler.ServeHTTP(seedRes, newPeopleAdminRequest(t, http.MethodPost, "/api/employees", `{"username":"alice","display_name":"Alice"}`))
	if seedRes.Code != http.StatusCreated {
		t.Fatalf("seed status=%d body=%s", seedRes.Code, seedRes.Body.String())
	}

	req := httptest.NewRequest(http.MethodPut, "/api/me/display-name", strings.NewReader(`{"display_name":"  Alice   Zhang  "}`))
	addPeopleSession(t, req, "alice", "system_user")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"ok":true`) || !strings.Contains(res.Body.String(), `"display_name":"Alice Zhang"`) {
		t.Fatalf("display name status=%d body=%s", res.Code, res.Body.String())
	}
	getRes := httptest.NewRecorder()
	handler.ServeHTTP(getRes, newPeopleAdminRequest(t, http.MethodGet, "/api/employees/alice", ""))
	if getRes.Code != http.StatusOK || !strings.Contains(getRes.Body.String(), `"display_name":"Alice Zhang"`) {
		t.Fatalf("get employee status=%d body=%s", getRes.Code, getRes.Body.String())
	}
}

func TestCompatStatus(t *testing.T) {
	svc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/people/compat", nil)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "go-people-owned") {
		t.Fatalf("body = %q, want go-people-owned", res.Body.String())
	}
}

func TestEmployeeCRUDHandledInGo(t *testing.T) {
	svc, err := New(Config{
		EmployeesFile: filepath.Join(t.TempDir(), "employees.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	create := newPeopleAdminRequest(t, http.MethodPost, "/api/employees", `{
		"username":"alice",
		"display_name":"Alice",
		"email":"alice@example.com",
		"role":"manager",
		"department":"Sales",
		"can_create_tasks":true
	}`)
	createRes := httptest.NewRecorder()
	handler.ServeHTTP(createRes, create)
	if createRes.Code != http.StatusCreated || !strings.Contains(createRes.Body.String(), `"ok":true`) {
		t.Fatalf("create status=%d body=%s", createRes.Code, createRes.Body.String())
	}

	listRes := httptest.NewRecorder()
	handler.ServeHTTP(listRes, newPeopleAdminRequest(t, http.MethodGet, "/api/employees", ""))
	if listRes.Code != http.StatusOK || !strings.Contains(listRes.Body.String(), `"alice"`) || !strings.Contains(listRes.Body.String(), `"derived_groups"`) {
		t.Fatalf("list status=%d body=%s", listRes.Code, listRes.Body.String())
	}

	update := newPeopleAdminRequest(t, http.MethodPut, "/api/employees/alice", `{"active":false,"groups":["ops"]}`)
	updateRes := httptest.NewRecorder()
	handler.ServeHTTP(updateRes, update)
	if updateRes.Code != http.StatusOK || !strings.Contains(updateRes.Body.String(), `"active":false`) {
		t.Fatalf("update status=%d body=%s", updateRes.Code, updateRes.Body.String())
	}

	getRes := httptest.NewRecorder()
	handler.ServeHTTP(getRes, newPeopleAdminRequest(t, http.MethodGet, "/api/employees/alice", ""))
	if getRes.Code != http.StatusOK || !strings.Contains(getRes.Body.String(), `"ops"`) {
		t.Fatalf("get status=%d body=%s", getRes.Code, getRes.Body.String())
	}
}

func TestEmployeeAccountCreateUsesMattermostAndTeamJoin(t *testing.T) {
	usersCreated := 0
	teamJoined := 0
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mm-admin-token" {
			t.Fatalf("authorization=%q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/api/v4/users":
			usersCreated++
			writeJSON(w, http.StatusCreated, map[string]any{"id": "mm-user-1", "username": "newmate", "email": "newmate@example.com"})
		case "/api/v4/teams/team-1/members":
			teamJoined++
			writeJSON(w, http.StatusCreated, map[string]any{"team_id": "team-1", "user_id": "mm-user-1"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()
	svc, err := New(Config{
		EmployeesFile:      filepath.Join(t.TempDir(), "employees.json"),
		MattermostAPIURL:   mm.URL,
		MattermostBotToken: "mm-admin-token",
		MattermostTeamID:   "team-1",
		SessionSecret:      "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := newPeopleAdminRequest(t, http.MethodPost, "/api/employees", `{"username":"newmate","email":"newmate@example.com","password":"Jclaw-temp-123!","display_name":"New Mate"}`)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK ||
		!strings.Contains(res.Body.String(), `"ok":true`) ||
		!strings.Contains(res.Body.String(), `"team_joined":true`) ||
		!strings.Contains(res.Body.String(), `"username":"newmate"`) ||
		usersCreated != 1 ||
		teamJoined != 1 {
		t.Fatalf("create account status=%d users=%d team=%d body=%s", res.Code, usersCreated, teamJoined, res.Body.String())
	}
}

func TestAdminResetMMPasswordUsesMattermostAPIAndSignedSessionRole(t *testing.T) {
	passwordReset := 0
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mm-admin-token" {
			t.Fatalf("authorization=%q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/api/v4/users/username/zhangsan":
			writeJSON(w, http.StatusOK, map[string]any{"id": "mm-zhangsan", "username": "zhangsan"})
		case "/api/v4/users/mm-zhangsan/password":
			if r.Method != http.MethodPut {
				t.Fatalf("method=%s, want PUT", r.Method)
			}
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode password body: %v", err)
			}
			if body["new_password"] != "JclawTemp123!" {
				t.Fatalf("new_password=%q", body["new_password"])
			}
			if _, ok := body["user_id"]; ok {
				t.Fatalf("unexpected user_id in body=%#v", body)
			}
			passwordReset++
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"OK"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()

	svc, err := New(Config{
		EmployeesFile:      filepath.Join(t.TempDir(), "employees.json"),
		MattermostAPIURL:   mm.URL,
		MattermostBotToken: "mm-admin-token",
		VaultKeyFile:       writePeopleVaultKeyFile(t),
		SessionSecret:      "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	for _, body := range []string{
		`{"username":"sunqinxue","display_name":"Sun","role":"member","roles":["member"]}`,
		`{"username":"zhangsan","display_name":"Zhang San","role":"member"}`,
	} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, newPeopleAdminRequest(t, http.MethodPost, "/api/employees", body))
		if res.Code != http.StatusCreated {
			t.Fatalf("seed status=%d body=%s", res.Code, res.Body.String())
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/api/admin/reset-mm-password", strings.NewReader(`{"username":"zhangsan","new_password":"JclawTemp123!"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-JClaw-Username", "sunqinxue")
	addPeopleSession(t, req, "sunqinxue", "system_admin system_user")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"ok":true`) || passwordReset != 1 {
		t.Fatalf("reset status=%d resets=%d body=%s", res.Code, passwordReset, res.Body.String())
	}
	record, ok, err := svc.store.Get(context.Background(), "zhangsan")
	if err != nil || !ok {
		t.Fatalf("store.Get(zhangsan) ok=%v err=%v", ok, err)
	}
	if strings.TrimSpace(record.stringValue("mm_password_reset_at")) == "" {
		t.Fatalf("missing mm_password_reset_at in %#v", record)
	}
	decrypted, err := svc.decryptVaultValue(record.stringValue("mm_password_enc"))
	if err != nil {
		t.Fatalf("decryptVaultValue(mm_password_enc): %v", err)
	}
	if decrypted != "JclawTemp123!" {
		t.Fatalf("mm_password_enc=%q", decrypted)
	}
}

func TestAdminResetMMPasswordAcceptsLegacyPasswordField(t *testing.T) {
	passwordReset := 0
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mm-admin-token" {
			t.Fatalf("authorization=%q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/api/v4/users/username/zhangsan":
			writeJSON(w, http.StatusOK, map[string]any{"id": "mm-zhangsan", "username": "zhangsan"})
		case "/api/v4/users/mm-zhangsan/password":
			if r.Method != http.MethodPut {
				t.Fatalf("method=%s, want PUT", r.Method)
			}
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode password body: %v", err)
			}
			if body["new_password"] != "LegacyPwd123!" {
				t.Fatalf("new_password=%q", body["new_password"])
			}
			if _, ok := body["user_id"]; ok {
				t.Fatalf("unexpected user_id in body=%#v", body)
			}
			passwordReset++
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"OK"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()

	svc, err := New(Config{
		EmployeesFile:      filepath.Join(t.TempDir(), "employees.json"),
		MattermostAPIURL:   mm.URL,
		MattermostBotToken: "mm-admin-token",
		SessionSecret:      "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	for _, body := range []string{
		`{"username":"sunqinxue","display_name":"Sun","role":"member","roles":["member"]}`,
		`{"username":"zhangsan","display_name":"Zhang San","role":"member"}`,
	} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, newPeopleAdminRequest(t, http.MethodPost, "/api/employees", body))
		if res.Code != http.StatusCreated {
			t.Fatalf("seed status=%d body=%s", res.Code, res.Body.String())
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/api/admin/reset-mm-password", strings.NewReader(`{"username":"zhangsan","password":"LegacyPwd123!"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-JClaw-Username", "sunqinxue")
	addPeopleSession(t, req, "sunqinxue", "system_admin system_user")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"ok":true`) || passwordReset != 1 {
		t.Fatalf("reset status=%d resets=%d body=%s", res.Code, passwordReset, res.Body.String())
	}
}

func TestBulkGroupsHandledInGo(t *testing.T) {
	svc, err := New(Config{
		EmployeesFile: filepath.Join(t.TempDir(), "employees.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	for _, body := range []string{
		`{"username":"alice","display_name":"Alice","department":"Sales"}`,
		`{"username":"bob","display_name":"Bob","department":"Ops"}`,
	} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, newPeopleAdminRequest(t, http.MethodPost, "/api/employees", body))
		if res.Code != http.StatusCreated {
			t.Fatalf("seed status=%d body=%s", res.Code, res.Body.String())
		}
	}

	req := newPeopleAdminRequest(t, http.MethodPost, "/api/employees/groups/bulk", `{"usernames":["alice","bob"],"mode":"add","groups":["field"]}`)
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"changed":2`) {
		t.Fatalf("bulk status=%d body=%s", res.Code, res.Body.String())
	}
	listRes := httptest.NewRecorder()
	handler.ServeHTTP(listRes, newPeopleAdminRequest(t, http.MethodGet, "/api/admin/employees", ""))
	if listRes.Code != http.StatusOK {
		t.Fatalf("admin list status=%d body=%s", listRes.Code, listRes.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(listRes.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode admin list: %v", err)
	}
	if body["count"].(float64) != 2 {
		t.Fatalf("admin list body=%#v", body)
	}
	departments := body["departments"].([]any)
	if len(departments) != 2 || departments[0] != "Ops" || departments[1] != "Sales" {
		t.Fatalf("admin list departments body=%#v", body)
	}
	if strings.TrimSpace(stringFromAny(body["fetched_at"])) == "" {
		t.Fatalf("admin list missing fetched_at: %#v", body)
	}
}

func TestAdminDepartmentsHandledInGo(t *testing.T) {
	org := newFakeOrgStore()
	svc := &Service{
		config: Config{SessionSecret: "test-secret"},
		store:  NewFileEmployeeStore(filepath.Join(t.TempDir(), "employees.json")),
		org:    org,
	}
	handler := svc.Routes()

	createReq := newPeopleAdminRequest(t, http.MethodPost, "/api/admin/departments", `{"name":"Sales","key":"sales","sort_order":20}`)
	createRes := httptest.NewRecorder()
	handler.ServeHTTP(createRes, createReq)
	if createRes.Code != http.StatusCreated || !strings.Contains(createRes.Body.String(), `"name":"Sales"`) {
		t.Fatalf("create department status=%d body=%s", createRes.Code, createRes.Body.String())
	}

	listReq := newPeopleAdminRequest(t, http.MethodGet, "/api/admin/departments", "")
	listRes := httptest.NewRecorder()
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK || !strings.Contains(listRes.Body.String(), `"items"`) || !strings.Contains(listRes.Body.String(), `"tree"`) {
		t.Fatalf("list departments status=%d body=%s", listRes.Code, listRes.Body.String())
	}

	updateReq := newPeopleAdminRequest(t, http.MethodPut, "/api/admin/departments/sales", `{"lead_username":"alice","active":false}`)
	updateRes := httptest.NewRecorder()
	handler.ServeHTTP(updateRes, updateReq)
	if updateRes.Code != http.StatusOK || !strings.Contains(updateRes.Body.String(), `"lead_username":"alice"`) || !strings.Contains(updateRes.Body.String(), `"active":false`) {
		t.Fatalf("update department status=%d body=%s", updateRes.Code, updateRes.Body.String())
	}
}

func TestAdminPositionsHandledInGo(t *testing.T) {
	org := newFakeOrgStore()
	department, _ := org.CreateDepartment(context.Background(), DepartmentCreateInput{Name: "Sales", Key: "sales"})
	svc := &Service{
		config: Config{SessionSecret: "test-secret"},
		store:  NewFileEmployeeStore(filepath.Join(t.TempDir(), "employees.json")),
		org:    org,
	}
	handler := svc.Routes()

	createReq := newPeopleAdminRequest(t, http.MethodPost, "/api/admin/positions", `{"name":"Supervisor","department_id":"`+department.ID+`","sort_order":10}`)
	createRes := httptest.NewRecorder()
	handler.ServeHTTP(createRes, createReq)
	if createRes.Code != http.StatusCreated || !strings.Contains(createRes.Body.String(), `"department_id":"`+department.ID+`"`) || !strings.Contains(createRes.Body.String(), `"department_key":"sales"`) {
		t.Fatalf("create position status=%d body=%s", createRes.Code, createRes.Body.String())
	}

	listReq := newPeopleAdminRequest(t, http.MethodGet, "/api/admin/positions", "")
	listRes := httptest.NewRecorder()
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK || !strings.Contains(listRes.Body.String(), `"items"`) || !strings.Contains(listRes.Body.String(), `"Supervisor"`) {
		t.Fatalf("list positions status=%d body=%s", listRes.Code, listRes.Body.String())
	}

	updateReq := newPeopleAdminRequest(t, http.MethodPut, "/api/admin/positions/pos-1", `{"active":false,"name":"Lead"}`)
	updateRes := httptest.NewRecorder()
	handler.ServeHTTP(updateRes, updateReq)
	if updateRes.Code != http.StatusOK || !strings.Contains(updateRes.Body.String(), `"name":"Lead"`) || !strings.Contains(updateRes.Body.String(), `"active":false`) {
		t.Fatalf("update position status=%d body=%s", updateRes.Code, updateRes.Body.String())
	}
}

func TestAdminEmployeesIncludesOrgCatalogWhenAvailable(t *testing.T) {
	org := newFakeOrgStore()
	sales, _ := org.CreateDepartment(context.Background(), DepartmentCreateInput{Name: "Sales", Key: "sales", SortOrder: 10})
	inactive := false
	_, _ = org.CreateDepartment(context.Background(), DepartmentCreateInput{Name: "Archive", Key: "archive", SortOrder: 20, Active: &inactive})
	_, _ = org.CreatePosition(context.Background(), PositionCreateInput{Name: "Supervisor", DepartmentRef: sales.ID, SortOrder: 10})
	_, _ = org.CreatePosition(context.Background(), PositionCreateInput{Name: "Analyst", DepartmentRef: sales.ID, SortOrder: 20, Active: &inactive})

	svc := &Service{
		config: Config{SessionSecret: "test-secret"},
		store:  NewFileEmployeeStore(filepath.Join(t.TempDir(), "employees.json")),
		org:    org,
	}
	handler := svc.Routes()
	seedReq := newPeopleAdminRequest(t, http.MethodPost, "/api/employees", `{"username":"alice","display_name":"Alice","department":"Sales","role":"manager"}`)
	seedRes := httptest.NewRecorder()
	handler.ServeHTTP(seedRes, seedReq)
	if seedRes.Code != http.StatusCreated {
		t.Fatalf("seed employee status=%d body=%s", seedRes.Code, seedRes.Body.String())
	}

	req := newPeopleAdminRequest(t, http.MethodGet, "/api/admin/employees?active_only=1&department_key=sales", "")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("admin employees status=%d body=%s", res.Code, res.Body.String())
	}

	var body map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode admin employees: %v", err)
	}
	departmentItems := body["department_items"].([]any)
	if len(departmentItems) != 1 {
		t.Fatalf("department_items len=%d body=%#v", len(departmentItems), body)
	}
	departmentItem := departmentItems[0].(map[string]any)
	if stringFromAny(departmentItem["key"]) != "sales" {
		t.Fatalf("department_items body=%#v", body)
	}
	departmentTree := body["department_tree"].([]any)
	if len(departmentTree) != 1 {
		t.Fatalf("department_tree len=%d body=%#v", len(departmentTree), body)
	}
	positionItems := body["position_items"].([]any)
	if len(positionItems) != 1 {
		t.Fatalf("position_items len=%d body=%#v", len(positionItems), body)
	}
	positionItem := positionItems[0].(map[string]any)
	if stringFromAny(positionItem["department_key"]) != "sales" || stringFromAny(positionItem["name"]) != "Supervisor" {
		t.Fatalf("position_items body=%#v", body)
	}
}

func TestAdminPositionsSupportsDepartmentKeyAndActiveOnlyFilters(t *testing.T) {
	org := newFakeOrgStore()
	sales, _ := org.CreateDepartment(context.Background(), DepartmentCreateInput{Name: "Sales", Key: "sales"})
	ops, _ := org.CreateDepartment(context.Background(), DepartmentCreateInput{Name: "Ops", Key: "ops"})
	inactive := false
	_, _ = org.CreatePosition(context.Background(), PositionCreateInput{Name: "Supervisor", DepartmentRef: sales.ID, SortOrder: 10})
	_, _ = org.CreatePosition(context.Background(), PositionCreateInput{Name: "Analyst", DepartmentRef: sales.ID, SortOrder: 20, Active: &inactive})
	_, _ = org.CreatePosition(context.Background(), PositionCreateInput{Name: "Operator", DepartmentRef: ops.ID, SortOrder: 30})

	svc := &Service{
		config: Config{SessionSecret: "test-secret"},
		store:  NewFileEmployeeStore(filepath.Join(t.TempDir(), "employees.json")),
		org:    org,
	}

	req := newPeopleAdminRequest(t, http.MethodGet, "/api/admin/positions?department_key=sales&active_only=1", "")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("filtered positions status=%d body=%s", res.Code, res.Body.String())
	}

	var body map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode filtered positions: %v", err)
	}
	items := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("filtered items len=%d body=%#v", len(items), body)
	}
	item := items[0].(map[string]any)
	if stringFromAny(item["name"]) != "Supervisor" || stringFromAny(item["department_key"]) != "sales" {
		t.Fatalf("filtered items body=%#v", body)
	}
}

func TestPeopleAdminRoutesRejectAnonymousBeforeBodyParsing(t *testing.T) {
	svc, err := New(Config{
		EmployeesFile: filepath.Join(t.TempDir(), "employees.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	tests := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "employees list", method: http.MethodGet, path: "/api/employees"},
		{name: "admin employees", method: http.MethodGet, path: "/api/admin/employees"},
		{name: "departments list", method: http.MethodGet, path: "/api/admin/departments"},
		{name: "positions list", method: http.MethodGet, path: "/api/admin/positions"},
		{name: "employee create", method: http.MethodPost, path: "/api/employees", body: "{"},
		{name: "bulk groups", method: http.MethodPost, path: "/api/employees/groups/bulk", body: "{"},
		{name: "department create", method: http.MethodPost, path: "/api/admin/departments", body: "{"},
		{name: "position create", method: http.MethodPost, path: "/api/admin/positions", body: "{"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			if tt.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != http.StatusUnauthorized || !strings.Contains(res.Body.String(), "not authenticated") {
				t.Fatalf("status=%d body=%s, want 401 not authenticated", res.Code, res.Body.String())
			}
			if strings.Contains(res.Body.String(), "请求体不是合法 JSON") {
				t.Fatalf("anonymous request reached body parser: status=%d body=%s", res.Code, res.Body.String())
			}
		})
	}
}

func TestPeopleAdminRoutesRejectNonAdminSession(t *testing.T) {
	svc, err := New(Config{
		EmployeesFile: filepath.Join(t.TempDir(), "employees.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	tests := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "employees list", method: http.MethodGet, path: "/api/employees"},
		{name: "admin employees", method: http.MethodGet, path: "/api/admin/employees"},
		{name: "departments list", method: http.MethodGet, path: "/api/admin/departments"},
		{name: "positions list", method: http.MethodGet, path: "/api/admin/positions"},
		{name: "employee create", method: http.MethodPost, path: "/api/employees", body: "{"},
		{name: "bulk groups", method: http.MethodPost, path: "/api/employees/groups/bulk", body: "{"},
		{name: "department create", method: http.MethodPost, path: "/api/admin/departments", body: "{"},
		{name: "position create", method: http.MethodPost, path: "/api/admin/positions", body: "{"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			if tt.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			addPeopleSession(t, req, "alice", "system_user")
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "people.employee.write required") {
				t.Fatalf("status=%d body=%s, want 403 people.employee.write required", res.Code, res.Body.String())
			}
			if strings.Contains(res.Body.String(), "请求体不是合法 JSON") {
				t.Fatalf("non-admin request reached body parser: status=%d body=%s", res.Code, res.Body.String())
			}
		})
	}
}

func TestPeopleAdminResetGateUsesAuthzCapability(t *testing.T) {
	svc, err := New(Config{
		EmployeesFile: filepath.Join(t.TempDir(), "employees.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	do := func(prepare func(*http.Request)) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/reset-mm-password", strings.NewReader(`{}`))
		if prepare != nil {
			prepare(req)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}

	if res := do(func(req *http.Request) { addPeopleSession(t, req, "sunqinxue", "system_admin system_user") }); res.Code == http.StatusUnauthorized || res.Code == http.StatusForbidden {
		t.Fatalf("system_admin session should pass the gate, got %d %s", res.Code, res.Body.String())
	}

	if res := do(func(req *http.Request) { addPeopleSession(t, req, "kimura", "member system_user") }); res.Code != http.StatusForbidden {
		t.Fatalf("member session should be forbidden, got %d %s", res.Code, res.Body.String())
	}

	if res := do(func(req *http.Request) {
		req.Header.Set("X-JClaw-Username", "mallory")
		req.Header.Set("X-JClaw-Roles", "system_admin")
	}); res.Code != http.StatusUnauthorized {
		t.Fatalf("forged headers should be unauthorized, got %d %s", res.Code, res.Body.String())
	}
}

func signedPeopleSessionToken(t *testing.T, secret string, payload map[string]any) string {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal session payload: %v", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(encoded))
	return encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func TestKeywordsRejectAnonymousBeforeBodyParsing(t *testing.T) {
	svc, err := New(Config{
		EmployeesFile: filepath.Join(t.TempDir(), "employees.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	tests := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "list", method: http.MethodGet, path: "/api/keywords"},
		{name: "rename", method: http.MethodPut, path: "/api/keywords/rename", body: "{"},
		{name: "delete", method: http.MethodDelete, path: "/api/keywords/Go"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			if tt.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != http.StatusUnauthorized || !strings.Contains(res.Body.String(), "not authenticated") {
				t.Fatalf("status=%d body=%s, want 401 not authenticated", res.Code, res.Body.String())
			}
			if strings.Contains(res.Body.String(), "invalid JSON") {
				t.Fatalf("anonymous request reached body parser: status=%d body=%s", res.Code, res.Body.String())
			}
		})
	}
}

func TestKeywordsRejectNonAdminSession(t *testing.T) {
	svc, err := New(Config{
		EmployeesFile: filepath.Join(t.TempDir(), "employees.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/keywords", nil)
	addPeopleSession(t, req, "alice", "system_user")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "people.employee.write required") {
		t.Fatalf("status=%d body=%s, want 403 people.employee.write required", res.Code, res.Body.String())
	}
}

func TestKeywordsHandledInGo(t *testing.T) {
	svc, err := New(Config{
		EmployeesFile: filepath.Join(t.TempDir(), "employees.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	for _, body := range []string{
		`{"username":"alice","display_name":"Alice","skills":["Go","RN"]}`,
		`{"username":"bob","display_name":"Bob","skills":["Go","Ops"]}`,
		`{"username":"charlie","display_name":"Charlie","skills":["Go"],"active":false}`,
	} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, newPeopleAdminRequest(t, http.MethodPost, "/api/employees", body))
		if res.Code != http.StatusCreated {
			t.Fatalf("seed status=%d body=%s", res.Code, res.Body.String())
		}
	}

	listRes := httptest.NewRecorder()
	listReq := httptest.NewRequest(http.MethodGet, "/api/keywords", nil)
	addPeopleSession(t, listReq, "admin", "system_user system_admin")
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK || !strings.Contains(listRes.Body.String(), `"tag":"Go"`) || !strings.Contains(listRes.Body.String(), `"alice"`) || strings.Contains(listRes.Body.String(), `"charlie"`) {
		t.Fatalf("keywords status=%d body=%s", listRes.Code, listRes.Body.String())
	}

	renameReq := httptest.NewRequest(http.MethodPut, "/api/keywords/rename", strings.NewReader(`{"from":"Go","to":"Golang"}`))
	addPeopleSession(t, renameReq, "admin", "system_user system_admin")
	renameRes := httptest.NewRecorder()
	handler.ServeHTTP(renameRes, renameReq)
	if renameRes.Code != http.StatusOK || !strings.Contains(renameRes.Body.String(), `"renamed":3`) {
		t.Fatalf("rename status=%d body=%s", renameRes.Code, renameRes.Body.String())
	}

	deleteRes := httptest.NewRecorder()
	deleteReq := httptest.NewRequest(http.MethodDelete, "/api/keywords/Golang", nil)
	addPeopleSession(t, deleteReq, "admin", "system_user system_admin")
	handler.ServeHTTP(deleteRes, deleteReq)
	if deleteRes.Code != http.StatusOK || !strings.Contains(deleteRes.Body.String(), `"removed_from":3`) {
		t.Fatalf("delete status=%d body=%s", deleteRes.Code, deleteRes.Body.String())
	}
}

func addPeopleSession(t *testing.T, r *http.Request, username string, roles string) {
	t.Helper()
	r.AddCookie(&http.Cookie{
		Name: requestauth.SessionCookieName,
		Value: signedPeopleSessionToken(t, "test-secret", map[string]any{
			"username": username,
			"roles":    roles,
			"exp":      time.Now().Add(time.Hour).UnixMilli(),
		}),
	})
}

func writePeopleVaultKeyFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vault.key")
	if err := os.WriteFile(path, []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatalf("write vault key: %v", err)
	}
	return path
}

func newPeopleAdminRequest(t *testing.T, method string, target string, body string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	addPeopleSession(t, req, "admin", "system_admin")
	return req
}

func stringPtr(value string) *string {
	return &value
}

type fakeOrgStore struct {
	departments map[string]DepartmentRecord
	positions   map[string]PositionRecord
	deptSeq     int
	posSeq      int
}

func newFakeOrgStore() *fakeOrgStore {
	return &fakeOrgStore{
		departments: map[string]DepartmentRecord{},
		positions:   map[string]PositionRecord{},
	}
}

func (s *fakeOrgStore) ListDepartments(context.Context) ([]DepartmentRecord, error) {
	items := make([]DepartmentRecord, 0, len(s.departments))
	for _, item := range s.departments {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].SortOrder == items[j].SortOrder {
			return items[i].Name < items[j].Name
		}
		return items[i].SortOrder < items[j].SortOrder
	})
	return items, nil
}

func (s *fakeOrgStore) GetDepartment(_ context.Context, ref string) (DepartmentRecord, bool, error) {
	for _, item := range s.departments {
		if item.ID == ref || item.Key == ref {
			return item, true, nil
		}
	}
	return DepartmentRecord{}, false, nil
}

func (s *fakeOrgStore) CreateDepartment(_ context.Context, input DepartmentCreateInput) (DepartmentRecord, error) {
	s.deptSeq++
	record := DepartmentRecord{
		ID:           fmt.Sprintf("dept-%d", s.deptSeq),
		Key:          firstString(input.Key, stableOrgKey("dept", input.Name)),
		Name:         strings.TrimSpace(input.Name),
		ParentID:     "",
		LeadUsername: normalizeUsername(input.LeadUsername),
		SortOrder:    input.SortOrder,
		Active:       true,
	}
	if input.Active != nil {
		record.Active = *input.Active
	}
	if strings.TrimSpace(input.ParentRef) != "" {
		parent, ok, _ := s.GetDepartment(context.Background(), input.ParentRef)
		if !ok {
			return DepartmentRecord{}, fmt.Errorf("department not found: %s", input.ParentRef)
		}
		record.ParentID = parent.ID
		record.ParentName = parent.Name
	}
	s.departments[record.ID] = record
	return record, nil
}

func (s *fakeOrgStore) UpdateDepartment(_ context.Context, ref string, patch DepartmentPatchInput) (DepartmentRecord, bool, error) {
	record, ok, _ := s.GetDepartment(context.Background(), ref)
	if !ok {
		return DepartmentRecord{}, false, nil
	}
	if patch.Key != nil {
		record.Key = strings.TrimSpace(*patch.Key)
	}
	if patch.Name != nil {
		record.Name = strings.TrimSpace(*patch.Name)
	}
	if patch.ParentRef != nil {
		refValue := strings.TrimSpace(*patch.ParentRef)
		if refValue == "" {
			record.ParentID = ""
			record.ParentName = ""
		} else {
			parent, ok, _ := s.GetDepartment(context.Background(), refValue)
			if !ok {
				return DepartmentRecord{}, false, fmt.Errorf("department not found: %s", refValue)
			}
			record.ParentID = parent.ID
			record.ParentName = parent.Name
		}
	}
	if patch.LeadUsername != nil {
		record.LeadUsername = normalizeUsername(*patch.LeadUsername)
	}
	if patch.SortOrder != nil {
		record.SortOrder = *patch.SortOrder
	}
	if patch.Active != nil {
		record.Active = *patch.Active
	}
	s.departments[record.ID] = record
	return record, true, nil
}

func (s *fakeOrgStore) ListPositions(context.Context) ([]PositionRecord, error) {
	items := make([]PositionRecord, 0, len(s.positions))
	for _, item := range s.positions {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].SortOrder == items[j].SortOrder {
			return items[i].Name < items[j].Name
		}
		return items[i].SortOrder < items[j].SortOrder
	})
	return items, nil
}

func (s *fakeOrgStore) GetPosition(_ context.Context, ref string) (PositionRecord, bool, error) {
	for _, item := range s.positions {
		if item.ID == ref || item.Key == ref {
			return item, true, nil
		}
	}
	return PositionRecord{}, false, nil
}

func (s *fakeOrgStore) CreatePosition(_ context.Context, input PositionCreateInput) (PositionRecord, error) {
	s.posSeq++
	record := PositionRecord{
		ID:          fmt.Sprintf("pos-%d", s.posSeq),
		Key:         firstString(input.Key, stableOrgKey("pos", input.DepartmentRef+"|"+input.Name)),
		Name:        strings.TrimSpace(input.Name),
		SortOrder:   input.SortOrder,
		Active:      true,
		MemberCount: 0,
	}
	if input.Active != nil {
		record.Active = *input.Active
	}
	if strings.TrimSpace(input.DepartmentRef) != "" {
		department, ok, _ := s.GetDepartment(context.Background(), input.DepartmentRef)
		if !ok {
			return PositionRecord{}, fmt.Errorf("department not found: %s", input.DepartmentRef)
		}
		record.DepartmentID = department.ID
		record.DepartmentKey = department.Key
		record.DepartmentName = department.Name
	}
	s.positions[record.ID] = record
	return record, nil
}

func (s *fakeOrgStore) UpdatePosition(_ context.Context, ref string, patch PositionPatchInput) (PositionRecord, bool, error) {
	record, ok, _ := s.GetPosition(context.Background(), ref)
	if !ok {
		return PositionRecord{}, false, nil
	}
	if patch.Key != nil {
		record.Key = strings.TrimSpace(*patch.Key)
	}
	if patch.Name != nil {
		record.Name = strings.TrimSpace(*patch.Name)
	}
	if patch.DepartmentRef != nil {
		refValue := strings.TrimSpace(*patch.DepartmentRef)
		if refValue == "" {
			record.DepartmentID = ""
			record.DepartmentKey = ""
			record.DepartmentName = ""
		} else {
			department, ok, _ := s.GetDepartment(context.Background(), refValue)
			if !ok {
				return PositionRecord{}, false, fmt.Errorf("department not found: %s", refValue)
			}
			record.DepartmentID = department.ID
			record.DepartmentKey = department.Key
			record.DepartmentName = department.Name
		}
	}
	if patch.SortOrder != nil {
		record.SortOrder = *patch.SortOrder
	}
	if patch.Active != nil {
		record.Active = *patch.Active
	}
	s.positions[record.ID] = record
	return record, true, nil
}

func TestReadEmployeeBodyValidatesIANATimezone(t *testing.T) {
	for _, timezone := range []string{"Asia/Shanghai", "Asia/Taipei", "Asia/Tokyo"} {
		req := httptest.NewRequest(http.MethodPut, "/api/employees/alice", strings.NewReader(`{"timezone":"`+timezone+`"}`))
		res := httptest.NewRecorder()
		body, ok := readEmployeeBody(res, req)
		if !ok || body.stringValue("timezone") != timezone {
			t.Fatalf("timezone %q rejected: status=%d body=%s", timezone, res.Code, res.Body.String())
		}
	}

	req := httptest.NewRequest(http.MethodPut, "/api/employees/alice", strings.NewReader(`{"timezone":"UTC+8"}`))
	res := httptest.NewRecorder()
	if _, ok := readEmployeeBody(res, req); ok || res.Code != http.StatusBadRequest {
		t.Fatalf("invalid timezone accepted: status=%d body=%s", res.Code, res.Body.String())
	}
}
