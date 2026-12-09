package people

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func withShortMMTimeouts(t *testing.T) {
	t.Helper()
	prev := []time.Duration{peopleMMDialTimeout, peopleMMResponseHeaderTimeout, peopleMMClientTimeout, peopleMMRenameSyncBudget, peopleMMCreateBudget, peopleMMPostCreateBudget, peopleLocalStoreBudget}
	prevClient := peopleMattermostHTTPClient
	peopleMMDialTimeout = 200 * time.Millisecond
	peopleMMResponseHeaderTimeout = 200 * time.Millisecond
	peopleMMClientTimeout = 400 * time.Millisecond
	peopleMMRenameSyncBudget = 300 * time.Millisecond
	peopleMMCreateBudget = 500 * time.Millisecond
	peopleMMPostCreateBudget = 300 * time.Millisecond
	peopleLocalStoreBudget = 300 * time.Millisecond
	peopleMattermostHTTPClient = newPeopleMattermostHTTPClient()
	t.Cleanup(func() {
		peopleMMDialTimeout, peopleMMResponseHeaderTimeout, peopleMMClientTimeout = prev[0], prev[1], prev[2]
		peopleMMRenameSyncBudget, peopleMMCreateBudget, peopleMMPostCreateBudget, peopleLocalStoreBudget = prev[3], prev[4], prev[5], prev[6]
		peopleMattermostHTTPClient = prevClient
	})
}

func TestPeopleMattermostClientHasExplicitTimeouts(t *testing.T) {
	client := newPeopleMattermostHTTPClient()
	if client.Timeout <= 0 {
		t.Fatalf("client.Timeout=%s, want >0", client.Timeout)
	}
	transport, ok := client.Transport.(*http.Transport)
	if !ok || transport.ResponseHeaderTimeout <= 0 || transport.TLSHandshakeTimeout <= 0 {
		t.Fatalf("transport timeouts missing: %#v", client.Transport)
	}

	if peopleMMCreateBudget+peopleMMPostCreateBudget+peopleLocalStoreBudget >= 15*time.Second || peopleMMRenameSyncBudget >= 15*time.Second {
		t.Fatalf("people MM budgets exceed client 15s: create=%s post=%s store=%s rename=%s", peopleMMCreateBudget, peopleMMPostCreateBudget, peopleLocalStoreBudget, peopleMMRenameSyncBudget)
	}
	src, err := os.ReadFile("service.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "http.DefaultClient") {
		t.Fatalf("service.go must not call MM through http.DefaultClient (no timeout)")
	}
}

func TestDisplayNameReturnsSavedWithTimeoutWhenMMHangs(t *testing.T) {
	withShortMMTimeouts(t)
	mm := newHangingMM(t)
	mm.hangPaths["PUT /api/v4/users/mm-alice/patch"] = true
	svc, err := New(Config{EmployeesFile: filepath.Join(t.TempDir(), "employees.json"), SessionSecret: "test-secret", MattermostAPIURL: mm.server.URL, MattermostBotToken: "mm-admin-token"})
	if err != nil {
		t.Fatal(err)
	}
	handler := svc.Routes()
	seed := httptest.NewRecorder()
	handler.ServeHTTP(seed, newPeopleAdminRequest(t, http.MethodPost, "/api/employees", `{"username":"alice","display_name":"Alice","mm_user_id":"mm-alice"}`))
	if seed.Code != http.StatusCreated {
		t.Fatalf("seed status=%d body=%s", seed.Code, seed.Body.String())
	}
	req := httptest.NewRequest(http.MethodPut, "/api/me/display-name", strings.NewReader(`{"display_name":"Alice Zhang"}`))
	addPeopleSession(t, req, "alice", "system_user")
	res := httptest.NewRecorder()
	start := time.Now()
	handler.ServeHTTP(res, req)
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("display-name took %s with hanging MM, want bounded by budget", elapsed)
	}
	var body struct {
		OK          bool           `json:"ok"`
		DisplayName string         `json:"display_name"`
		MMSync      map[string]any `json:"mm_sync"`
		MMWarning   string         `json:"mm_warning"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v body=%s", err, res.Body.String())
	}
	if res.Code != http.StatusOK || !body.OK || body.DisplayName != "Alice Zhang" || body.MMSync["status"] != "timeout" || body.MMSync["retryable"] != true || body.MMWarning == "" {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	rec, _, _ := svc.store.Get(context.Background(), "alice")
	if rec.stringValue("display_name") != "Alice Zhang" {
		t.Fatalf("local display_name=%q, want saved", rec.stringValue("display_name"))
	}
}

func TestDisplayNameReportsMMSyncOK(t *testing.T) {
	withShortMMTimeouts(t)
	mm := newHangingMM(t)
	mm.handlers["PUT /api/v4/users/mm-alice/patch"] = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"id": "mm-alice"})
	}
	svc, err := New(Config{EmployeesFile: filepath.Join(t.TempDir(), "employees.json"), SessionSecret: "test-secret", MattermostAPIURL: mm.server.URL, MattermostBotToken: "mm-admin-token"})
	if err != nil {
		t.Fatal(err)
	}
	handler := svc.Routes()
	handler.ServeHTTP(httptest.NewRecorder(), newPeopleAdminRequest(t, http.MethodPost, "/api/employees", `{"username":"alice","display_name":"Alice","mm_user_id":"mm-alice"}`))
	req := httptest.NewRequest(http.MethodPut, "/api/me/display-name", strings.NewReader(`{"display_name":"Alice Zhang"}`))
	addPeopleSession(t, req, "alice", "system_user")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"mm_sync":{"status":"ok"}`) || strings.Contains(res.Body.String(), "mm_warning") {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestEmployeeCreateReturns504UnknownWhenMMCreateHangs(t *testing.T) {
	withShortMMTimeouts(t)
	mm := newHangingMM(t)
	mm.hangPaths["POST /api/v4/users"] = true
	svc, err := New(Config{EmployeesFile: filepath.Join(t.TempDir(), "employees.json"), SessionSecret: "test-secret", MattermostAPIURL: mm.server.URL, MattermostBotToken: "mm-admin-token", MattermostTeamID: "team-1"})
	if err != nil {
		t.Fatal(err)
	}
	res := httptest.NewRecorder()
	start := time.Now()
	svc.Routes().ServeHTTP(res, newPeopleAdminRequest(t, http.MethodPost, "/api/employees", `{"username":"newmate","email":"newmate@example.com","password":"Jclaw-temp-123!","display_name":"New Mate"}`))
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("create took %s with hanging MM", elapsed)
	}
	if res.Code != http.StatusGatewayTimeout || !strings.Contains(res.Body.String(), `"code":"mm_create_unknown"`) || !strings.Contains(res.Body.String(), "不要重复提交") {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	if _, found, _ := svc.store.Get(context.Background(), "newmate"); found {
		t.Fatalf("local employee must not be saved when MM create result is unknown")
	}
}

func TestEmployeeCreateSavesLocallyWhenClientLeavesDuringTeamJoin(t *testing.T) {
	withShortMMTimeouts(t)
	mm := newHangingMM(t)
	mm.handlers["POST /api/v4/users"] = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusCreated, map[string]any{"id": "mm-user-1", "username": "newmate", "email": "newmate@example.com"})
	}
	mm.hangPaths["POST /api/v4/teams/team-1/members"] = true
	svc, err := New(Config{EmployeesFile: filepath.Join(t.TempDir(), "employees.json"), SessionSecret: "test-secret", MattermostAPIURL: mm.server.URL, MattermostBotToken: "mm-admin-token", MattermostTeamID: "team-1"})
	if err != nil {
		t.Fatal(err)
	}
	svc.store = ctxStore{svc.store}
	req := newPeopleAdminRequest(t, http.MethodPost, "/api/employees", `{"username":"newmate","email":"newmate@example.com","password":"Jclaw-temp-123!","display_name":"New Mate"}`)
	ctx, cancel := context.WithCancel(req.Context())
	mm.onArrive = func(key string) {
		if key == "POST /api/v4/teams/team-1/members" {
			cancel()
		}
	}
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req.WithContext(ctx))
	if _, found, _ := svc.store.Get(context.Background(), "newmate"); !found {
		t.Fatalf("MM account exists but local employee not saved (orphan): status=%d body=%s", res.Code, res.Body.String())
	}
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"ok":true`) || !strings.Contains(res.Body.String(), "加入 team 失败") {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
}
