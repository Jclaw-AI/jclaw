package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

const testVaultKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" // gitleaks:allow (test fixture)

type staticIdentityRepository struct {
	info SessionInfo
	err  error
}

func (r staticIdentityRepository) LoginStatus(ctx context.Context, identity LoginIdentity) (LoginStatus, error) {
	return LoginStatus{Allowed: true, Username: normalizeUsername(identity.Username)}, nil
}

func (r staticIdentityRepository) RecordLogin(ctx context.Context, user MattermostUser, status LoginStatus) error {
	return nil
}

func (r staticIdentityRepository) SessionInfo(ctx context.Context, payload SessionPayload) (SessionInfo, error) {
	if r.err != nil {
		return SessionInfo{}, r.err
	}
	return r.info, nil
}

func TestManifest(t *testing.T) {
	svc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	m := svc.Manifest()
	if m.ID != "jclaw-auth" {
		t.Fatalf("manifest ID = %q, want jclaw-auth", m.ID)
	}
	if len(m.Menus) == 0 {
		t.Fatal("manifest menus are empty")
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest Validate() returned error: %v", err)
	}
}

func TestConfigFromEnvPublicURLUsesPublicBaseURL(t *testing.T) {
	t.Setenv("JCLAW_PUBLIC_URL", "")
	t.Setenv("JCLAW_PUBLIC_BASE_URL", "https://jclaw.example.com")

	cfg := ConfigFromEnv()
	if cfg.PublicURL != "https://jclaw.example.com" {
		t.Fatalf("PublicURL = %q", cfg.PublicURL)
	}
}

func TestConfigFromEnvUsesCanonicalProductionPublicURLByDefault(t *testing.T) {
	t.Setenv("JCLAW_PUBLIC_URL", "")
	t.Setenv("JCLAW_PUBLIC_BASE_URL", "")

	cfg := ConfigFromEnv()
	if cfg.PublicURL != defaultPublicURL {
		t.Fatalf("PublicURL = %q, want %q", cfg.PublicURL, defaultPublicURL)
	}
}

func TestVaultKeyFileIsGeneratedWhenMissing(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "data", ".vault-key.bin")
	vault, err := NewVaultFromConfig("", keyFile)
	if err != nil {
		t.Fatalf("NewVaultFromConfig() returned error: %v", err)
	}
	if stat, err := os.Stat(keyFile); err != nil || stat.Size() != vaultKeyBytes {
		t.Fatalf("generated key stat=(%v, %v), want %d bytes", stat, err, vaultKeyBytes)
	}
	encrypted, err := vault.EncryptValue("mm-token-123")
	if err != nil {
		t.Fatalf("EncryptValue() returned error: %v", err)
	}
	decrypted, err := vault.DecryptValue(encrypted)
	if err != nil || decrypted != "mm-token-123" {
		t.Fatalf("DecryptValue() = %q, %v", decrypted, err)
	}
}

func TestProductionRuntimeConfigValidation(t *testing.T) {
	cfg := validProductionRuntimeConfig(t)
	if err := cfg.ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error: %v", err)
	}

	cases := []struct {
		name       string
		mutate     func(*Config)
		wantReason string
	}{
		{
			name:       "missing session secret",
			mutate:     func(c *Config) { c.SessionSecret = "" },
			wantReason: "session_secret_required",
		},
		{
			name:       "missing mattermost API URL",
			mutate:     func(c *Config) { c.MattermostAPIURL = "" },
			wantReason: "mattermost_api_url_required",
		},
		{
			name:       "missing database URL",
			mutate:     func(c *Config) { c.DatabaseURL = "" },
			wantReason: "database_url_required",
		},
		{
			name: "unreadable employees file",
			mutate: func(c *Config) {
				c.EmployeesFile = filepath.Join(t.TempDir(), "missing-employees.json")
			},
			wantReason: "employees_file_unreadable",
		},
		{
			name:       "missing vault key",
			mutate:     func(c *Config) { c.VaultKeyFile = "" },
			wantReason: "vault_key_required",
		},
		{
			name:       "invalid vault key",
			mutate:     func(c *Config) { c.VaultKey = "not-valid-base64" },
			wantReason: "vault_key_invalid",
		},
		{
			name: "wrong vault file size",
			mutate: func(c *Config) {
				path := filepath.Join(t.TempDir(), "vault.key")
				if err := os.WriteFile(path, []byte("short"), 0o600); err != nil {
					t.Fatal(err)
				}
				c.VaultKeyFile = path
			},
			wantReason: "vault_key_file_wrong_size",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validProductionRuntimeConfig(t)
			tt.mutate(&cfg)
			err := cfg.ValidateRuntimeConfig()
			if err == nil {
				t.Fatal("ValidateRuntimeConfig() returned nil, want error")
			}
			if !strings.Contains(err.Error(), tt.wantReason) {
				t.Fatalf("error = %q, want reason %q", err.Error(), tt.wantReason)
			}
		})
	}
}

func TestDevRuntimeConfigKeepsLooseDefaults(t *testing.T) {
	if err := (Config{Environment: "dev"}).ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error in dev mode: %v", err)
	}
	if _, err := New(Config{Environment: "dev"}); err != nil {
		t.Fatalf("New() returned error in dev mode: %v", err)
	}
}

func TestNewFailsFastInProductionWhenRuntimeConfigMissing(t *testing.T) {
	_, err := New(Config{Environment: "production"})
	if err == nil {
		t.Fatal("New() returned nil error, want production runtime config failure")
	}
	if !strings.Contains(err.Error(), "session_secret_required") ||
		!strings.Contains(err.Error(), "vault_key_required") {
		t.Fatalf("error = %q, want production runtime config reasons", err.Error())
	}
}

func TestReadyzReportsOKAndProductionFailures(t *testing.T) {
	svc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	okReq := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	okRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(okRes, okReq)
	if okRes.Code != http.StatusOK || !strings.Contains(okRes.Body.String(), "\"ok\":true") {
		t.Fatalf("readyz ok status=%d body=%s", okRes.Code, okRes.Body.String())
	}

	prodSvc := &Service{config: Config{Environment: "production"}}
	failReq := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	failRes := httptest.NewRecorder()
	prodSvc.Routes().ServeHTTP(failRes, failReq)
	if failRes.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz failure status=%d body=%s", failRes.Code, failRes.Body.String())
	}
	if !strings.Contains(failRes.Body.String(), "session_secret_required") ||
		!strings.Contains(failRes.Body.String(), "vault_key_required") {
		t.Fatalf("readyz failure body=%s, want config failure reasons", failRes.Body.String())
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
	if err := CheckReady(context.Background(), readyServer.Listener.Addr().String()); err != nil {
		t.Fatalf("CheckReady() returned error: %v", err)
	}

	notReadyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "failures": []string{"vault_key_required"}})
	}))
	defer notReadyServer.Close()
	if err := CheckReady(context.Background(), notReadyServer.Listener.Addr().String()); err == nil {
		t.Fatal("CheckReady() returned nil, want non-ready error")
	}
}

func TestReadyURLFromAddr(t *testing.T) {
	cases := map[string]string{
		":3463":             "http://127.0.0.1:3463/readyz",
		"0.0.0.0:3463":      "http://127.0.0.1:3463/readyz",
		"127.0.0.1:3463":    "http://127.0.0.1:3463/readyz",
		"http://test:3463/": "http://test:3463/readyz",
	}
	for input, want := range cases {
		if got := ReadyURLFromAddr(input); got != want {
			t.Fatalf("ReadyURLFromAddr(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestSessionClientUIDPrefersMattermostID(t *testing.T) {
	if got := sessionClientUID("mm-user-1", "payload-user", "db-user-1"); got != "mm-user-1" {
		t.Fatalf("sessionClientUID() = %q, want Mattermost id", got)
	}
	if got := sessionClientUID("", "payload-user", "db-user-1"); got != "payload-user" {
		t.Fatalf("sessionClientUID() = %q, want payload id", got)
	}
	if got := sessionClientUID("", "", "db-user-1"); got != "db-user-1" {
		t.Fatalf("sessionClientUID() = %q, want db id fallback", got)
	}
}

func TestCompatStatus(t *testing.T) {
	svc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/auth/compat", nil)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "go-auth-owned") {
		t.Fatalf("body = %q, want go-auth-owned", res.Body.String())
	}
}

func TestPasswordLoginSessionAndLogoutAreHandledInGo(t *testing.T) {
	logoutCalled := false
	mattermost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v4/users/login":
			if r.Method != http.MethodPost {
				t.Fatalf("login method = %s, want POST", r.Method)
			}
			w.Header().Set("Token", "mm-token-123")
			writeJSON(w, http.StatusOK, map[string]any{
				"id":       "mm-user-1",
				"username": "alice",
				"email":    "alice@example.com",
				"roles":    "system_user system_admin",
			})
		case "/api/v4/users/logout":
			logoutCalled = true
			if r.Header.Get("Authorization") != "Bearer mm-token-123" {
				t.Fatalf("logout authorization = %q", r.Header.Get("Authorization"))
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mattermost.Close()

	svc, err := New(Config{
		MattermostAPIURL: mattermost.URL,
		SessionSecret:    "test-secret",
		SessionTTL:       time.Hour,
		VaultKey:         testVaultKey,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	loginReq := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"login_id":"alice","password":"secret"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRes := httptest.NewRecorder()
	handler.ServeHTTP(loginRes, loginReq)
	if loginRes.Code != http.StatusOK {
		t.Fatalf("login status=%d body=%s", loginRes.Code, loginRes.Body.String())
	}
	if !strings.Contains(loginRes.Body.String(), `"ok":true`) || !strings.Contains(loginRes.Body.String(), `"is_admin":true`) {
		t.Fatalf("login body=%s", loginRes.Body.String())
	}
	cookies := loginRes.Result().Cookies()
	sessionCookie := findCookie(cookies, sessionCookieName)
	if sessionCookie == nil {
		t.Fatalf("login did not set %s cookie: %#v", sessionCookieName, cookies)
	}
	payload, ok := svc.session.Verify(sessionCookie.Value)
	if !ok || payload.MattermostTokenEnc == "" {
		t.Fatalf("login session missing mm_token_enc: ok=%v payload=%#v", ok, payload)
	}
	if findCookie(cookies, "MMAUTHTOKEN") == nil {
		t.Fatalf("login did not set Mattermost cookie: %#v", cookies)
	}

	sessionReq := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	sessionReq.AddCookie(sessionCookie)
	sessionRes := httptest.NewRecorder()
	handler.ServeHTTP(sessionRes, sessionReq)
	if sessionRes.Code != http.StatusOK || !strings.Contains(sessionRes.Body.String(), `"authenticated":true`) {
		t.Fatalf("session status=%d body=%s", sessionRes.Code, sessionRes.Body.String())
	}

	headerSessionReq := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	headerSessionReq.Header.Set("X-JClaw-Session", sessionCookie.Value)
	headerSessionRes := httptest.NewRecorder()
	handler.ServeHTTP(headerSessionRes, headerSessionReq)
	if headerSessionRes.Code != http.StatusOK || !strings.Contains(headerSessionRes.Body.String(), `"authenticated":true`) {
		t.Fatalf("header session status=%d body=%s", headerSessionRes.Code, headerSessionRes.Body.String())
	}

	duplicateCookieReq := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	duplicateCookieReq.Header.Set("Cookie", sessionCookieName+"=stale."+sessionCookieName+"; "+sessionCookieName+"="+sessionCookie.Value)
	duplicateCookieRes := httptest.NewRecorder()
	handler.ServeHTTP(duplicateCookieRes, duplicateCookieReq)
	if duplicateCookieRes.Code != http.StatusOK || !strings.Contains(duplicateCookieRes.Body.String(), `"authenticated":true`) {
		t.Fatalf("duplicate cookie session status=%d body=%s", duplicateCookieRes.Code, duplicateCookieRes.Body.String())
	}

	logoutReq := httptest.NewRequest(http.MethodPost, "/api/logout", nil)
	logoutReq.AddCookie(sessionCookie)
	logoutReq.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "mm-token-123"})
	logoutRes := httptest.NewRecorder()
	handler.ServeHTTP(logoutRes, logoutReq)
	if logoutRes.Code != http.StatusOK || !logoutCalled {
		t.Fatalf("logout status=%d called=%v body=%s", logoutRes.Code, logoutCalled, logoutRes.Body.String())
	}
}

func TestSessionScopeRulesHandledInGo(t *testing.T) {
	admin := SessionInfo{Username: "han", IsAdmin: true, TaskRole: "member"}
	applySessionScopes(&admin, []string{"han", "aki", "bai"}, nil)
	if !admin.IsBoss ||
		viewerScopeMode(admin) != "all" ||
		len(admin.ScopeUsernames) != 3 ||
		len(admin.PeopleScopeUsernames) != 3 ||
		len(admin.ManagedUsernames) != 2 ||
		len(admin.AllowedAssignees) != 3 {
		t.Fatalf("admin scope = %#v", admin)
	}

	manager := SessionInfo{Username: "mika", TaskRole: "manager"}
	applySessionScopes(&manager, []string{"mika", "aki", "bai", "han"}, []string{"aki", "bai"})
	if manager.IsBoss ||
		!manager.CanManageTeam ||
		len(manager.ScopeUsernames) != 3 ||
		len(manager.PeopleScopeUsernames) != 3 ||
		len(manager.ManagedUsernames) != 2 ||
		len(manager.AllowedAssignees) != 3 {
		t.Fatalf("manager scope = %#v", manager)
	}
}

func TestSessionRequiresReloginWhenLegacyChatCredentialIsMissing(t *testing.T) {
	mattermost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer mattermost.Close()

	svc, err := New(Config{
		MattermostAPIURL: mattermost.URL,
		SessionSecret:    "test-secret",
		SessionTTL:       time.Hour,
		VaultKey:         testVaultKey,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	token, err := svc.session.Sign(SessionPayload{Username: "alice", AuthMethod: "password"})
	if err != nil {
		t.Fatalf("sign legacy session: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"need_relogin":true`) ||
		!strings.Contains(res.Body.String(), `"reason":"chat_credential_missing"`) {
		t.Fatalf("legacy session status=%d body=%s", res.Code, res.Body.String())
	}
	for _, cookie := range res.Result().Cookies() {
		if cookie.Name == sessionCookieName && cookie.MaxAge < 0 {
			return
		}
	}
	t.Fatal("legacy session response did not clear the session cookie")
}

func TestSessionWithChatCredentialRemainsAuthenticated(t *testing.T) {
	mattermost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer mattermost.Close()

	svc, err := New(Config{
		MattermostAPIURL: mattermost.URL,
		SessionSecret:    "test-secret",
		SessionTTL:       time.Hour,
		VaultKey:         testVaultKey,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	token, err := svc.session.Sign(SessionPayload{
		Username: "alice", MattermostTokenEnc: "encrypted-mm-token", AuthMethod: "password",
	})
	if err != nil {
		t.Fatalf("sign current session: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"authenticated":true`) {
		t.Fatalf("current session status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestApplySessionScopesPrefersManagedUsernames(t *testing.T) {
	manager := SessionInfo{
		Username:         "mika",
		TaskRole:         "manager",
		DirectReports:    []string{"aki"},
		ManagedUsernames: []string{"aki", "bai", "zoe"},
	}
	applySessionScopes(&manager, []string{"mika", "aki", "bai", "zoe"}, manager.DirectReports)
	if len(manager.DirectReports) != 1 {
		t.Fatalf("direct reports = %#v, want one direct report preserved", manager.DirectReports)
	}
	if len(manager.ScopeUsernames) != 4 || len(manager.ManagedUsernames) != 3 || len(manager.AllowedAssignees) != 4 {
		t.Fatalf("manager scope with managed usernames = %#v", manager)
	}
}

func TestTaskPermissionFromStatusUsesRoleDefaults(t *testing.T) {
	memberOverride := taskPermissionFromStatus(LoginStatus{
		Employee: EmployeeRecord{
			"role":              "member",
			"can_create_tasks":  true,
			"can_assign_to_all": true,
		},
	}, "system_user")
	if memberOverride.canCreateTasks || memberOverride.canAssignToAll {
		t.Fatalf("member override permission = %#v, want role-based deny", memberOverride)
	}

	managerByRole := taskPermissionFromStatus(LoginStatus{
		Employee: EmployeeRecord{
			"role":              "manager",
			"can_create_tasks":  false,
			"can_assign_to_all": false,
		},
	}, "system_user")
	if !managerByRole.canCreateTasks || managerByRole.canAssignToAll {
		t.Fatalf("manager role permission = %#v, want create=true assign_all=false", managerByRole)
	}
}

func TestAuthzSummaryFromSessionInfoUsesRoleDefaultsNotLegacyTaskFlags(t *testing.T) {
	summary := authzSummaryFromSessionInfo(SessionInfo{
		Username:         "alice",
		TaskRole:         "member",
		Roles:            []string{"member"},
		CanCreateTasks:   true,
		CanAssignToAll:   true,
		AllowedAssignees: []string{"alice", "bob"},
	})
	if summary.CanCreateTasks || summary.CanAssignToAll {
		t.Fatalf("summary task flags = %#v, want role-based deny", summary)
	}
	if containsString(summary.Permissions, "tasks.create") || containsString(summary.Permissions, "tasks.assign.all") {
		t.Fatalf("summary permissions unexpectedly include legacy task grants: %#v", summary.Permissions)
	}
	if len(summary.AllowedAssignees) != 0 {
		t.Fatalf("allowed assignees = %#v, want empty without task-create permission", summary.AllowedAssignees)
	}
}

func TestAuthzSummaryForDBUnassignedUserDoesNotFallbackToLegacyRoles(t *testing.T) {
	db := newAuthzServiceTestDB(t)
	mustExecAuthServiceTest(t, db, `INSERT INTO users (id, username, status) VALUES ('u1', 'alice', 'active')`)
	svc := &Service{
		db: db,
		identity: staticIdentityRepository{info: SessionInfo{
			Username:         "alice",
			TaskRole:         "manager",
			Roles:            []string{"manager"},
			CanCreateTasks:   true,
			CanAssignToAll:   true,
			AllowedAssignees: []string{"alice", "bob"},
		}},
	}

	summary, err := svc.authzSummaryFor(context.Background(), SessionPayload{Username: "alice"})
	if err != nil {
		t.Fatalf("authzSummaryFor returned error: %v", err)
	}
	if summary.Source != "db-rbac-unassigned" {
		t.Fatalf("source = %q, want db-rbac-unassigned", summary.Source)
	}
	if len(summary.Roles) != 0 || len(summary.Permissions) != 0 {
		t.Fatalf("summary roles=%#v permissions=%#v, want DB RBAC to control unassigned user", summary.Roles, summary.Permissions)
	}
	if summary.CanCreateTasks || summary.CanAssignToAll || len(summary.AllowedAssignees) != 0 {
		t.Fatalf("task capabilities = create:%v assignAll:%v assignees:%#v, want none", summary.CanCreateTasks, summary.CanAssignToAll, summary.AllowedAssignees)
	}
}

func TestAuthzSummaryForDBMissingUserDoesNotFallbackToSessionRoles(t *testing.T) {
	db := newAuthzServiceTestDB(t)
	svc := &Service{
		db: db,
		identity: staticIdentityRepository{info: SessionInfo{
			Username:         "ghost",
			TaskRole:         "manager",
			Roles:            []string{"manager"},
			CanCreateTasks:   true,
			CanAssignToAll:   true,
			AllowedAssignees: []string{"ghost", "bob"},
		}},
	}

	summary, err := svc.authzSummaryFor(context.Background(), SessionPayload{Username: "ghost", Roles: "system_user manager"})
	if err != nil {
		t.Fatalf("authzSummaryFor returned error: %v", err)
	}
	if summary.Source != "db-rbac-user-missing" {
		t.Fatalf("source = %q, want db-rbac-user-missing", summary.Source)
	}
	if len(summary.Roles) != 0 || len(summary.Permissions) != 0 {
		t.Fatalf("summary roles=%#v permissions=%#v, want no inferred role/permission fallback", summary.Roles, summary.Permissions)
	}
	if summary.CanCreateTasks || summary.CanAssignToAll || len(summary.AllowedAssignees) != 0 {
		t.Fatalf("task capabilities = create:%v assignAll:%v assignees:%#v, want none", summary.CanCreateTasks, summary.CanAssignToAll, summary.AllowedAssignees)
	}
	if summary.OrgScope == nil || summary.OrgScope.Mode != "self" {
		t.Fatalf("org scope = %#v, want self", summary.OrgScope)
	}
}

func TestLookupAuthzSummaryWithDBDoesNotFallbackToEmployeesFile(t *testing.T) {
	db := newAuthzServiceTestDB(t)
	dir := t.TempDir()
	employeesPath := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesPath, []byte(`{
		"legacy":{"active":true,"display_name":"Legacy","role":"manager"}
	}`), 0o600); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	svc := &Service{
		db:     db,
		config: Config{EmployeesFile: employeesPath},
	}

	summary, found, err := svc.lookupAuthzSummary(context.Background(), "legacy")
	if err != nil {
		t.Fatalf("lookupAuthzSummary returned error: %v", err)
	}
	if found {
		t.Fatalf("lookupAuthzSummary found=%v summary=%#v, want DB-backed authz to ignore employees file fallback", found, summary)
	}
}

func TestAuthzSummaryForDBOrgScopeCombinesRolePermissionAndOrgData(t *testing.T) {
	db := newAuthzServiceTestDB(t)
	mustExecAuthServiceTest(t, db, `INSERT INTO users (id, username, status) VALUES
		('u1', 'manager', 'active'),
		('u2', 'direct', 'active'),
		('u3', 'grandchild', 'active'),
		('u4', 'peer', 'active'),
		('u5', 'outside', 'active')`)
	mustExecAuthServiceTest(t, db, `INSERT INTO departments (id, name, parent_department_id) VALUES
		('d1', 'Sales', NULL),
		('d2', 'Sales East', 'd1'),
		('d3', 'Ops', NULL)`)
	mustExecAuthServiceTest(t, db, `INSERT INTO employee_profiles (user_id, active, reports_to_user_id, department_id) VALUES
		('u1', true, NULL, 'd1'),
		('u2', true, 'u1', 'd1'),
		('u3', true, 'u2', 'd2'),
		('u4', true, NULL, 'd1'),
		('u5', true, NULL, 'd3')`)
	mustExecAuthServiceTest(t, db, `INSERT INTO roles (id, key) VALUES ('r-manager', 'manager'), ('r-member', 'member'), ('r-boss', 'boss')`)
	mustExecAuthServiceTest(t, db, `INSERT INTO permissions (id, key) VALUES
		('p-create', 'worker.task.create'),
		('p-team', 'tasks.assign.direct_reports'),
		('p-dept', 'people.department.read'),
		('p-member', 'chat.read'),
		('p-all', 'tasks.assign.all')`)
	mustExecAuthServiceTest(t, db, `INSERT INTO user_roles (user_id, role_id) VALUES
		('u1', 'r-manager'),
		('u4', 'r-member'),
		('u5', 'r-boss')`)
	mustExecAuthServiceTest(t, db, `INSERT INTO role_permissions (role_id, permission_id) VALUES
		('r-manager', 'p-create'),
		('r-manager', 'p-team'),
		('r-manager', 'p-dept'),
		('r-member', 'p-member'),
		('r-boss', 'p-all')`)
	svc := &Service{
		db:       db,
		identity: staticIdentityRepository{info: SessionInfo{}},
	}

	manager, err := svc.authzSummaryFor(context.Background(), SessionPayload{Username: "manager"})
	if err != nil {
		t.Fatalf("manager authzSummaryFor returned error: %v", err)
	}
	if manager.OrgScope == nil || manager.OrgScope.Mode != "direct_reports" {
		t.Fatalf("manager org scope = %#v, want direct_reports", manager.OrgScope)
	}
	if got := strings.Join(manager.ScopeUsernames, ","); got != "direct,grandchild,manager" {
		t.Fatalf("manager scope = %q, want direct,grandchild,manager", got)
	}
	if got := strings.Join(manager.DepartmentScopeUsernames, ","); got != "direct,manager,peer" {
		t.Fatalf("manager department scope = %q, want direct,manager,peer", got)
	}
	if got := strings.Join(manager.DepartmentTreeScopeUsernames, ","); got != "direct,grandchild,manager,peer" {
		t.Fatalf("manager department tree = %q, want direct,grandchild,manager,peer", got)
	}
	if got := strings.Join(manager.AllowedAssignees, ","); got != "direct,grandchild,manager" {
		t.Fatalf("manager allowed assignees = %q, want direct,grandchild,manager", got)
	}

	member, err := svc.authzSummaryFor(context.Background(), SessionPayload{Username: "peer"})
	if err != nil {
		t.Fatalf("member authzSummaryFor returned error: %v", err)
	}
	if member.OrgScope == nil || member.OrgScope.Mode != "self" {
		t.Fatalf("member org scope = %#v, want self", member.OrgScope)
	}
	if got := strings.Join(member.ScopeUsernames, ","); got != "peer" {
		t.Fatalf("member scope = %q, want peer", got)
	}
	if len(member.DepartmentScopeUsernames) != 0 || len(member.DepartmentTreeScopeUsernames) != 0 {
		t.Fatalf("member department scopes leaked: direct=%#v tree=%#v", member.DepartmentScopeUsernames, member.DepartmentTreeScopeUsernames)
	}

	boss, err := svc.authzSummaryFor(context.Background(), SessionPayload{Username: "outside"})
	if err != nil {
		t.Fatalf("boss authzSummaryFor returned error: %v", err)
	}
	if boss.OrgScope == nil || boss.OrgScope.Mode != "all" {
		t.Fatalf("boss org scope = %#v, want all", boss.OrgScope)
	}
	if got := strings.Join(boss.ScopeUsernames, ","); got != "direct,grandchild,manager,outside,peer" {
		t.Fatalf("boss scope = %q, want all active users", got)
	}
}

func TestSessionPayloadUsesAuthzRoleDefaults(t *testing.T) {
	dir := t.TempDir()
	employeesPath := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesPath, []byte(`{
		"alice":{"active":true,"display_name":"Alice","role":"member","can_create_tasks":true,"can_assign_to_all":true}
	}`), 0o600); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	svc, err := New(Config{
		SessionSecret: "test-secret",
		SessionTTL:    time.Hour,
		EmployeesFile: employeesPath,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	token, err := svc.session.Sign(SessionPayload{Username: "alice", Roles: "system_user member"})
	if err != nil {
		t.Fatalf("sign session: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("session status=%d body=%s", res.Code, res.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	if body["can_create_tasks"] != false || body["can_assign_to_all"] != false {
		t.Fatalf("session task flags = %#v, want role-based member defaults", body)
	}
	if assignees, ok := body["allowed_assignees"].([]any); !ok || len(assignees) != 0 {
		t.Fatalf("allowed_assignees = %#v, want empty array", body["allowed_assignees"])
	}
}

func newAuthzServiceTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, stmt := range []string{
		`CREATE TABLE users (id text PRIMARY KEY, username text NOT NULL, status text NOT NULL DEFAULT 'active', mattermost_user_id text, principal_type text NOT NULL DEFAULT 'employee')`,
		`CREATE TABLE roles (id text PRIMARY KEY, key text NOT NULL, name text NOT NULL DEFAULT '')`,
		`CREATE TABLE permissions (id text PRIMARY KEY, key text NOT NULL)`,
		`CREATE TABLE departments (id text PRIMARY KEY, name text NOT NULL DEFAULT '', parent_department_id text)`,
		`CREATE TABLE employee_profiles (user_id text NOT NULL, active bool, reports_to_user_id text, department_id text, directory_visible bool NOT NULL DEFAULT true)`,
		`CREATE TABLE user_roles (user_id text NOT NULL, role_id text NOT NULL)`,
		`CREATE TABLE role_permissions (role_id text NOT NULL, permission_id text NOT NULL)`,
		`CREATE TABLE user_permission_overrides (user_id text NOT NULL, permission_id text NOT NULL, effect text NOT NULL)`,
	} {
		mustExecAuthServiceTest(t, db, stmt)
	}
	return db
}

func mustExecAuthServiceTest(t *testing.T, db *sql.DB, stmt string) {
	t.Helper()
	if _, err := db.Exec(stmt); err != nil {
		t.Fatalf("exec %q: %v", stmt, err)
	}
}

func TestSessionReturnsLegacyScopeArraysHandledInGo(t *testing.T) {
	dir := t.TempDir()
	employeesPath := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesPath, []byte(`{
		"han":{"active":true,"display_name":"Han","role":"ceo"},
		"aki":{"active":true,"display_name":"Aki","role":"member"},
		"bai":{"active":true,"display_name":"Bai","role":"manager"},
		"old":{"active":false,"display_name":"Old"}
	}`), 0o600); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	svc, err := New(Config{
		SessionSecret: "test-secret",
		SessionTTL:    time.Hour,
		EmployeesFile: employeesPath,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	token, err := svc.session.Sign(SessionPayload{Username: "han", Roles: "system_user system_admin"})
	if err != nil {
		t.Fatalf("sign session: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("session status=%d body=%s", res.Code, res.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	if body["viewer_scope_mode"] != "all" || body["is_admin"] != true || body["is_boss"] != true {
		t.Fatalf("session role/scope flags = %#v", body)
	}
	if display, _ := body["display_role"].(map[string]any); display["key"] != "super_admin" || display["label"] != "超级管理员" {
		t.Fatalf("display_role = %#v, want super_admin (system_admin outranks ceo)", body["display_role"])
	}
	for _, key := range []string{"scope_usernames", "people_scope_usernames", "team_usernames", "managed_usernames", "allowed_assignees"} {
		if _, ok := body[key].([]any); !ok {
			t.Fatalf("%s = %#v, want array", key, body[key])
		}
	}
	if got := len(body["scope_usernames"].([]any)); got != 3 {
		t.Fatalf("scope_usernames len=%d body=%#v", got, body)
	}
	if got := len(body["people_scope_usernames"].([]any)); got != 3 {
		t.Fatalf("people_scope_usernames len=%d body=%#v", got, body)
	}
	if body["scope_count"] != float64(3) || body["people_scope_count"] != float64(3) {
		t.Fatalf("scope counts = %#v / %#v", body["scope_count"], body["people_scope_count"])
	}
}

func TestInactiveEmployeeCannotLogin(t *testing.T) {
	mattermost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Token", "mm-token")
		writeJSON(w, http.StatusOK, map[string]any{
			"id":       "mm-user-1",
			"username": "alice",
			"email":    "alice@example.com",
			"roles":    "system_user",
		})
	}))
	defer mattermost.Close()

	dir := t.TempDir()
	employeesPath := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesPath, []byte(`{"_comment":"managed by legacy sync","alice":{"active":false,"display_name":"Alice"}}`), 0o600); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	svc, err := New(Config{
		MattermostAPIURL: mattermost.URL,
		SessionSecret:    "test-secret",
		SessionTTL:       time.Hour,
		EmployeesFile:    employeesPath,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"login_id":"alice","password":"secret"}`))
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"inactive":true`) {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	if cookie := findCookie(res.Result().Cookies(), sessionCookieName); cookie != nil && cookie.Value != "" {
		t.Fatalf("inactive login set session cookie: %#v", cookie)
	}
}

func TestDesktopLoginHandledInGo(t *testing.T) {
	mattermost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v4/users/login" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Token", "mm-token-123")
		writeJSON(w, http.StatusOK, map[string]any{
			"id":       "mm-user-1",
			"username": "alice",
			"email":    "alice@example.com",
			"roles":    "system_user system_admin",
		})
	}))
	defer mattermost.Close()
	svc, err := New(Config{
		MattermostAPIURL: mattermost.URL,
		SessionSecret:    "test-secret",
		SessionTTL:       2 * time.Hour,
		PublicURL:        "https://jclaw.example.com",
		VaultKey:         testVaultKey,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	loginReq := httptest.NewRequest(http.MethodPost, "/api/desktop/login", strings.NewReader(`{"login_id":"alice","password":"secret"}`))
	loginRes := httptest.NewRecorder()
	handler.ServeHTTP(loginRes, loginReq)
	if loginRes.Code != http.StatusOK ||
		!strings.Contains(loginRes.Body.String(), `"cookie":"jclaw_admin=`) ||
		!strings.Contains(loginRes.Body.String(), `"api_base":"https://jclaw.example.com"`) ||
		!strings.Contains(loginRes.Body.String(), `"_generated_for":"alice"`) {
		t.Fatalf("desktop login status=%d body=%s", loginRes.Code, loginRes.Body.String())
	}
	if findCookie(loginRes.Result().Cookies(), sessionCookieName) == nil {
		t.Fatalf("desktop login did not set %s cookie: %#v", sessionCookieName, loginRes.Result().Cookies())
	}
	body := loginRes.Body.String()
	start := strings.Index(body, `"cookie":"jclaw_admin=`)
	if start < 0 {
		t.Fatalf("missing cookie body=%s", body)
	}
	start += len(`"cookie":"jclaw_admin=`)
	end := strings.Index(body[start:], `"`)
	token := body[start : start+end]
	payload, ok := svc.session.Verify(token)
	if !ok || payload.MattermostTokenEnc == "" {
		t.Fatalf("desktop login session missing mm_token_enc: ok=%v payload=%#v", ok, payload)
	}
}

func TestDesktopLoginWithoutMattermostTokenDoesNotIssueSession(t *testing.T) {
	mattermost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v4/users/login" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":       "mm-user-1",
			"username": "alice",
			"email":    "alice@example.com",
			"roles":    "system_user",
		})
	}))
	defer mattermost.Close()
	svc, err := New(Config{
		MattermostAPIURL: mattermost.URL,
		SessionSecret:    "test-secret",
		SessionTTL:       2 * time.Hour,
		PublicURL:        "https://jclaw.example.com",
		VaultKey:         testVaultKey,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	loginReq := httptest.NewRequest(http.MethodPost, "/api/desktop/login", strings.NewReader(`{"login_id":"alice","password":"secret"}`))
	loginRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(loginRes, loginReq)
	if loginRes.Code != http.StatusBadGateway ||
		!strings.Contains(loginRes.Body.String(), "聊天登录态初始化失败") {
		t.Fatalf("desktop login status=%d body=%s", loginRes.Code, loginRes.Body.String())
	}
	if findCookie(loginRes.Result().Cookies(), sessionCookieName) != nil {
		t.Fatalf("desktop login issued session cookie without MM token: %#v", loginRes.Result().Cookies())
	}
}

func TestAuthConfigIsHandledInGo(t *testing.T) {
	svc, err := New(Config{
		MMLandingURL:  "/jclaw/channels/dev",
		SessionSecret: "test-secret",
		SessionTTL:    time.Hour,
		VaultKey:      testVaultKey,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/auth/config", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["mm_landing_url"] != "/jclaw/channels/dev" {
		t.Fatalf("body=%#v", body)
	}
	for key := range body {
		if strings.HasPrefix(key, "google_") {
			t.Fatalf("auth config still advertises %q: %#v", key, body)
		}
	}
}

func TestAuthzMeAndCheckHandledInGo(t *testing.T) {
	dir := t.TempDir()
	employeesPath := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesPath, []byte(`{
		"alice":{"active":true,"display_name":"Alice","role":"ceo","can_create_tasks":true,"can_assign_to_all":true},
		"bob":{"active":true,"display_name":"Bob","role":"member"}
	}`), 0o600); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	svc, err := New(Config{
		SessionSecret: "test-secret",
		SessionTTL:    time.Hour,
		EmployeesFile: employeesPath,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	token, err := svc.session.Sign(SessionPayload{Username: "alice", Roles: "system_user system_admin"})
	if err != nil {
		t.Fatalf("sign session: %v", err)
	}
	cookie := &http.Cookie{Name: sessionCookieName, Value: token}

	meReq := httptest.NewRequest(http.MethodGet, "/api/authz/me", nil)
	meReq.AddCookie(cookie)
	meRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(meRes, meReq)
	if meRes.Code != http.StatusOK || !strings.Contains(meRes.Body.String(), `"authenticated":true`) || !strings.Contains(meRes.Body.String(), `"audit.view"`) {
		t.Fatalf("authz me status=%d body=%s", meRes.Code, meRes.Body.String())
	}

	checkReq := httptest.NewRequest(http.MethodPost, "/api/authz/check", strings.NewReader(`{"username":"bob","permission":"auth.session.read"}`))
	checkReq.AddCookie(cookie)
	checkRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(checkRes, checkReq)
	if checkRes.Code != http.StatusOK || !strings.Contains(checkRes.Body.String(), `"ok":true`) || !strings.Contains(checkRes.Body.String(), `"allowed":true`) || !strings.Contains(checkRes.Body.String(), `"authenticated"`) {
		t.Fatalf("authz check status=%d body=%s", checkRes.Code, checkRes.Body.String())
	}

	missingReq := httptest.NewRequest(http.MethodPost, "/api/authz/check", strings.NewReader(`{"username":"missing","permission":"auth.session.read"}`))
	missingReq.AddCookie(cookie)
	missingRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(missingRes, missingReq)
	if missingRes.Code != http.StatusNotFound {
		t.Fatalf("missing authz check status=%d body=%s", missingRes.Code, missingRes.Body.String())
	}

	userReq := httptest.NewRequest(http.MethodGet, "/api/authz/users/bob", nil)
	userReq.AddCookie(cookie)
	userRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(userRes, userReq)
	if userRes.Code != http.StatusOK || !strings.Contains(userRes.Body.String(), `"username":"bob"`) {
		t.Fatalf("authz user status=%d body=%s", userRes.Code, userRes.Body.String())
	}

	usersReq := httptest.NewRequest(http.MethodGet, "/api/authz/users/", nil)
	usersReq.AddCookie(cookie)
	usersRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(usersRes, usersReq)
	if usersRes.Code != http.StatusOK || !strings.Contains(usersRes.Body.String(), `"users"`) || !strings.Contains(usersRes.Body.String(), `"username":"bob"`) {
		t.Fatalf("authz users trailing slash status=%d body=%s", usersRes.Code, usersRes.Body.String())
	}

	roleReq := httptest.NewRequest(http.MethodPut, "/api/authz/users/bob/roles", strings.NewReader(`{"role":"manager","note":"promoted"}`))
	roleReq.AddCookie(cookie)
	roleRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(roleRes, roleReq)
	if roleRes.Code != http.StatusOK || !strings.Contains(roleRes.Body.String(), `"roles":["manager"]`) || !strings.Contains(roleRes.Body.String(), `"tasks.create"`) {
		t.Fatalf("authz role update status=%d body=%s", roleRes.Code, roleRes.Body.String())
	}
	body, err := os.ReadFile(employeesPath)
	if err != nil {
		t.Fatalf("read employees: %v", err)
	}
	if !strings.Contains(string(body), `"role": "manager"`) || !strings.Contains(string(body), `"can_create_tasks": true`) {
		t.Fatalf("employees file was not updated: %s", string(body))
	}
}

func TestParseAuthzUserRolesMutationBodyRejectsMultipleRoles(t *testing.T) {
	roles, errorText := parseAuthzUserRolesMutationBody(map[string]any{
		"roles": []any{"member", "manager"},
	})
	if errorText != "only one role can be assigned to an account" {
		t.Fatalf("errorText = %q, want single-role validation error", errorText)
	}
	if roles != nil {
		t.Fatalf("roles = %#v, want nil on invalid input", roles)
	}
}

func TestSingleAuthzRoleListPrefersBusinessPrimaryRole(t *testing.T) {
	roles := singleAuthzRoleList([]string{"member", "manager", "ceo"})
	if len(roles) != 1 || roles[0] != "ceo" {
		t.Fatalf("roles = %#v, want ceo only", roles)
	}
}

func TestSingleAuthzRoleListKeepsUnassignedEmpty(t *testing.T) {
	roles := singleAuthzRoleList(nil)
	if len(roles) != 0 {
		t.Fatalf("roles = %#v, want empty for unassigned account", roles)
	}
}

func TestAuthzCatalogAndRoleWriteRoutes(t *testing.T) {
	svc, err := New(Config{
		SessionSecret: "test-secret",
		SessionTTL:    time.Hour,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	unauthCatalogReq := httptest.NewRequest(http.MethodGet, "/api/authz/catalog", nil)
	unauthCatalogRes := httptest.NewRecorder()
	handler.ServeHTTP(unauthCatalogRes, unauthCatalogReq)
	if unauthCatalogRes.Code != http.StatusForbidden {
		t.Fatalf("unauth catalog status=%d body=%s", unauthCatalogRes.Code, unauthCatalogRes.Body.String())
	}

	token, err := svc.session.Sign(SessionPayload{Username: "admin", Roles: "system_user system_admin"})
	if err != nil {
		t.Fatalf("sign session: %v", err)
	}
	cookie := &http.Cookie{Name: sessionCookieName, Value: token}

	catalogReq := httptest.NewRequest(http.MethodGet, "/api/authz/catalog", nil)
	catalogReq.AddCookie(cookie)
	catalogRes := httptest.NewRecorder()
	handler.ServeHTTP(catalogRes, catalogReq)
	if catalogRes.Code != http.StatusOK ||
		!strings.Contains(catalogRes.Body.String(), `"roles"`) ||
		!strings.Contains(catalogRes.Body.String(), `"permission_groups"`) ||
		!strings.Contains(catalogRes.Body.String(), `"worker.task.create"`) {
		t.Fatalf("catalog status=%d body=%s", catalogRes.Code, catalogRes.Body.String())
	}

	rolesReq := httptest.NewRequest(http.MethodGet, "/api/authz/roles/", nil)
	rolesReq.AddCookie(cookie)
	rolesRes := httptest.NewRecorder()
	handler.ServeHTTP(rolesRes, rolesReq)
	if rolesRes.Code != http.StatusOK ||
		!strings.Contains(rolesRes.Body.String(), `"roles"`) ||
		!strings.Contains(rolesRes.Body.String(), `"member"`) {
		t.Fatalf("roles trailing slash status=%d body=%s", rolesRes.Code, rolesRes.Body.String())
	}

	roleReq := httptest.NewRequest(http.MethodPost, "/api/authz/roles", strings.NewReader(`{"key":"finance_admin","name":"财务管理员","permissions":["resource.file.read"]}`))
	roleReq.AddCookie(cookie)
	roleRes := httptest.NewRecorder()
	handler.ServeHTTP(roleRes, roleReq)
	if roleRes.Code != http.StatusServiceUnavailable || !strings.Contains(roleRes.Body.String(), "database-backed authz is required") {
		t.Fatalf("role write without db status=%d body=%s", roleRes.Code, roleRes.Body.String())
	}
}

func TestAuthzRoleKeyRejectsMattermostRoles(t *testing.T) {
	if _, errText := normalizeAuthzRoleKey("system_admin"); errText == "" {
		t.Fatal("system_admin role key was accepted")
	}
	if _, errText := normalizeAuthzRoleKey("system_user"); errText == "" {
		t.Fatal("system_user role key was accepted")
	}
	if got, errText := normalizeAuthzRoleKey("Finance_Admin"); errText != "" || got != "finance_admin" {
		t.Fatalf("normalizeAuthzRoleKey() = %q, %q; want finance_admin, empty error", got, errText)
	}
}

func TestAuthzUserRoleMutationBodyAllowsOnlyOneJClawRole(t *testing.T) {
	roles, errText := parseAuthzUserRolesMutationBody(map[string]any{
		"roles": []any{"Finance_Admin", "Finance_Admin"},
	})
	if errText != "" {
		t.Fatalf("parseAuthzUserRolesMutationBody returned error: %s", errText)
	}
	if got := strings.Join(roles, ","); got != "finance_admin" {
		t.Fatalf("roles = %q, want finance_admin", got)
	}
	if _, errText := parseAuthzUserRolesMutationBody(map[string]any{"roles": []any{"manager", "finance_admin"}}); errText == "" {
		t.Fatal("multiple JClaw roles were accepted")
	}
	if _, errText := parseAuthzUserRolesMutationBody(map[string]any{"roles": []any{"member", "system_admin"}}); errText == "" {
		t.Fatal("Mattermost role was accepted in JClaw user roles")
	}
}

func TestAuthzSystemRolesCannotBeDeleted(t *testing.T) {
	svc := &Service{}
	if err := svc.deleteAuthzRole(context.Background(), "manager"); !errors.Is(err, errAuthzSystemRole) {
		t.Fatalf("deleteAuthzRole(manager) error = %v, want errAuthzSystemRole", err)
	}
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, cookie := range cookies {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func validProductionRuntimeConfig(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	employeesFile := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesFile, []byte("{\"han\":{\"active\":true}}"), 0o600); err != nil {
		t.Fatal(err)
	}
	vaultKeyFile := filepath.Join(dir, "vault.key")
	if err := os.WriteFile(vaultKeyFile, []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	return Config{
		Environment:      "production",
		MattermostAPIURL: "http://mattermost.test",
		SessionSecret:    "test-session-secret",
		DatabaseURL:      "postgres://jclaw:test@db.example/jclaw", // trufflehog:ignore (test fixture)
		EmployeesFile:    employeesFile,
		VaultKeyFile:     vaultKeyFile,
	}
}

func TestAuthzSummaryForDBDisplayRoleUsesBoundRoleAndCatalogName(t *testing.T) {
	db := newAuthzServiceTestDB(t)
	mustExecAuthServiceTest(t, db, `INSERT INTO users (id, username, status) VALUES ('u1', 'zck-zr', 'active'), ('u2', 'aki', 'active'), ('u3', 'staff', 'active')`)
	mustExecAuthServiceTest(t, db, `INSERT INTO employee_profiles (user_id, active) VALUES ('u1', true), ('u2', true), ('u3', true)`)
	mustExecAuthServiceTest(t, db, `INSERT INTO roles (id, key, name) VALUES ('r-sa', 'super_admin', '超级管理员'), ('r-boss', 'boss', ''), ('r-member', 'member', '社员')`)
	mustExecAuthServiceTest(t, db, `INSERT INTO user_roles (user_id, role_id) VALUES ('u1', 'r-sa'), ('u2', 'r-boss'), ('u3', 'r-member')`)
	svc := &Service{db: db, identity: staticIdentityRepository{info: SessionInfo{}}}
	for username, want := range map[string]string{
		"zck-zr": "super_admin/超级管理员",
		"aki":    "boss/老板/经营层",
		"staff":  "member/社员",
	} {
		summary, err := svc.authzSummaryFor(context.Background(), SessionPayload{Username: username})
		if err != nil {
			t.Fatalf("%s authzSummaryFor: %v", username, err)
		}
		if summary.DisplayRole == nil {
			t.Fatalf("%s display_role missing", username)
		}
		if got := summary.DisplayRole.Key + "/" + summary.DisplayRole.Label; got != want {
			t.Fatalf("%s display_role = %q, want %q", username, got, want)
		}
	}
}

func TestSessionIsBossExcludesSuperAdminButKeepsTeamVisibility(t *testing.T) {
	if isBossTitleRole("super_admin") || !isBossTitleRole("boss") || !isBossTitleRole("ceo") || isBossTitleRole("manager") {
		t.Fatal("isBossTitleRole must accept boss/ceo only")
	}

	if !isBossRole("super_admin") {
		t.Fatal("isBossRole(super_admin) must stay true for scope decisions")
	}
}
