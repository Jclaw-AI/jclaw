package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/buildinfo"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

const defaultPublicURL = "http://localhost:8080"

type Config struct {
	Addr               string
	Environment        string
	MattermostAPIURL   string
	SessionSecret      string
	SessionTTL         time.Duration
	MMLandingURL       string
	PublicURL          string
	HarnessDir         string
	EmployeesFile      string
	AuditFile          string
	VaultKey           string
	VaultKeyFile       string
	DatabaseDriver     string
	DatabaseURL        string
	QRLoginRedisURL    string
	TrustedProxyCIDRs  string
	TrustedProxyHeader string
}

type Service struct {
	config             Config
	session            *SessionManager
	mattermost         MattermostClient
	identity           IdentityRepository
	vault              *Vault
	db                 *sql.DB
	boundary           *orgboundary.Resolver
	desktop            *desktopLoginThrottle
	qrLogin            qrLoginStore
	qrSessionIssuer    func(context.Context, *http.Request, SessionPayload, loginClientFields) (string, SessionPayload, error)
	qrSessionRegistrar func(context.Context, *http.Request, SessionPayload) error
	qrSessionRevoker   func(context.Context, SessionPayload)
}

func ConfigFromEnv() Config {
	harnessDir := firstEnvValue("JCLAW_AUTH_HARNESS_DIR", "JCLAW_HARNESS_DIR")
	employeesFile := env("JCLAW_AUTH_EMPLOYEES_FILE", "")
	if employeesFile == "" && harnessDir != "" {
		employeesFile = filepath.Join(harnessDir, "data", "employees.json")
	}
	auditFile := firstEnvValue("JCLAW_AUTH_AUDIT_FILE", "JCLAW_ADMIN_AUDIT_FILE")
	if auditFile == "" && harnessDir != "" {
		auditFile = filepath.Join(harnessDir, "data", "audit-events.json")
	}
	dbConfig := database.ConfigFromEnv()
	return Config{
		Addr:               env("JCLAW_AUTH_ADDR", ":3463"),
		Environment:        firstEnvValue("JCLAW_ENV", "APP_ENV", "ENVIRONMENT"),
		MattermostAPIURL:   firstEnvValue("JCLAW_AUTH_MATTERMOST_API_URL", "JCLAW_MM_API_URL", "JCLAW_AUTH_MATTERMOST_URL", "JCLAW_MM_URL"),
		SessionSecret:      firstEnvValue("JCLAW_AUTH_SESSION_SECRET", "DASHBOARD_SESSION_SECRET"),
		SessionTTL:         sessionTTLFromEnv(),
		MMLandingURL:       env("JCLAW_MM_LANDING_URL", "/"),
		PublicURL:          firstNonEmpty(firstEnvValue("JCLAW_PUBLIC_URL", "JCLAW_PUBLIC_BASE_URL"), defaultPublicURL),
		HarnessDir:         harnessDir,
		EmployeesFile:      employeesFile,
		AuditFile:          auditFile,
		VaultKey:           env("JCLAW_VAULT_KEY", ""),
		VaultKeyFile:       env("JCLAW_AUTH_VAULT_KEY_FILE", DefaultVaultKeyFile(harnessDir)),
		DatabaseDriver:     dbConfig.Driver,
		DatabaseURL:        dbConfig.URL,
		QRLoginRedisURL:    firstEnvValue("JCLAW_AUTH_QR_REDIS_URL", "REDIS_URL"),
		TrustedProxyCIDRs:  firstEnvValue("JCLAW_AUTH_TRUSTED_PROXY_CIDRS", "JCLAW_TRUSTED_PROXY_CIDRS"),
		TrustedProxyHeader: firstNonEmpty(firstEnvValue("JCLAW_AUTH_TRUSTED_PROXY_HEADER", "JCLAW_TRUSTED_PROXY_HEADER"), "X-Forwarded-For"),
	}
}

func New(config Config) (*Service, error) {
	if err := config.ValidateRuntimeConfig(); err != nil {
		return nil, err
	}
	if config.MattermostAPIURL == "" {
		config.MattermostAPIURL = "http://127.0.0.1:8065"
	}
	if config.SessionTTL <= 0 {
		config.SessionTTL = 12 * time.Hour
	}
	session, err := NewSessionManager(config.SessionSecret, config.SessionTTL)
	if err != nil {
		return nil, err
	}

	var db *sql.DB
	var sqlRepo *SQLIdentityRepository
	if strings.TrimSpace(config.DatabaseURL) != "" {
		dbConfig := database.ConfigFromEnv()
		dbConfig.Driver = firstNonEmpty(config.DatabaseDriver, dbConfig.Driver)
		dbConfig.URL = config.DatabaseURL
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		db, err = database.Open(ctx, dbConfig)
		if err != nil {
			return nil, err
		}
		seedCtx, seedCancel := context.WithTimeout(context.Background(), 8*time.Second)
		if err := platformauthz.SeedDefaults(seedCtx, db); err != nil {
			log.Printf("seed authz defaults skipped: %v", err)
		}
		seedCancel()
		sqlRepo = NewSQLIdentityRepository(db)
	}

	var vault *Vault
	if config.VaultKey != "" || strings.TrimSpace(config.VaultKeyFile) != "" {
		loaded, err := NewVaultFromConfig(config.VaultKey, config.VaultKeyFile)
		if err != nil {
			return nil, err
		}
		vault = loaded
	}

	service := &Service{
		config:     config,
		session:    session,
		mattermost: NewHTTPMattermostClient(config.MattermostAPIURL, nil),
		identity:   NewCompositeIdentityRepository(sqlRepo, NewEmployeeFileRepository(config.EmployeesFile)),
		vault:      vault,
		db:         db,
		boundary:   orgboundary.New(db),
		desktop:    newDesktopLoginThrottle(),
	}
	service.qrLogin = newRedisQRLoginStore(config.QRLoginRedisURL)
	return service, nil
}

func (s *Service) Routes() http.Handler {
	mux := http.NewServeMux()
	authAgentCatalog.Mount(mux)
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/readyz", s.handleReady)
	mux.HandleFunc("/.well-known/jclaw-app.json", s.handleManifest)
	mux.HandleFunc("/api/auth/compat", s.handleCompat)
	mux.HandleFunc("/api/login", s.handleLogin)
	mux.HandleFunc("/api/session", s.handleSession)
	mux.HandleFunc("/api/logout", s.handleLogout)
	mux.HandleFunc("/logout", s.handleLogoutPage)
	mux.HandleFunc("/api/auth/config", s.handleAuthConfig)
	mux.HandleFunc("/api/auth/qr/challenges", s.handleQRChallenges)
	mux.HandleFunc("/api/auth/qr/challenges/", s.handleQRChallenge)
	mux.HandleFunc("/api/auth/qr/scan", s.handleQRScan)
	mux.HandleFunc("/api/auth/qr/approve", s.handleQRApprove)
	mux.HandleFunc("/api/auth/qr/deny", s.handleQRDeny)
	mux.HandleFunc("/api/desktop/login", s.handleDesktopLogin)
	mux.HandleFunc("/api/authz/me", s.handleAuthzMe)
	mux.HandleFunc("/api/authz/check", s.handleAuthzCheck)
	mux.HandleFunc("/api/authz/catalog", s.handleAuthzCatalog)
	mux.HandleFunc("/api/authz/roles", s.handleAuthzRolesRoot)
	mux.HandleFunc("/api/authz/roles/", s.handleAuthzRolesNested)
	mux.HandleFunc("/api/authz/users", s.handleAuthzUsersRoot)
	mux.HandleFunc("/api/authz/users/", s.handleAuthzUsers)
	return s.withSessionRenewal(mux)
}

func (s *Service) Close() error {
	if closer, ok := s.qrLogin.(interface{ Close() error }); ok {
		_ = closer.Close()
	}
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

var errChatSessionInit = errors.New("聊天登录态初始化失败，请稍后重试")

func isChatSessionInitError(err error) bool {
	return errors.Is(err, errChatSessionInit)
}

func (s *Service) encryptMattermostToken(token string) (string, error) {
	if strings.TrimSpace(token) == "" {
		return "", fmt.Errorf("%w: mattermost token missing", errChatSessionInit)
	}
	if s.vault == nil {
		return "", fmt.Errorf("%w: vault not initialized", errChatSessionInit)
	}
	encrypted, err := s.vault.EncryptValue(token)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errChatSessionInit, err)
	}
	if strings.TrimSpace(encrypted) == "" {
		return "", fmt.Errorf("%w: encrypted token empty", errChatSessionInit)
	}
	return encrypted, nil
}

func authBaseManifest() manifest.Manifest {
	return manifest.Manifest{
		ID:          "jclaw-auth",
		Name:        "JClaw Auth",
		Type:        manifest.TypeAPIService,
		Version:     "0.1.0",
		Description: "Auth domain facade for login, session, logout, QR login and authorization compatibility.",
		Health:      "/healthz",
		Entry:       "/api/auth/compat",
		Menus: []manifest.MenuItem{
			{Key: "auth.session.status", Label: "会话状态", Path: "/api/session", Icon: "shield-check", Permission: "auth.session", Order: 10},
			{Key: "auth.permissions.self", Label: "我的权限", Path: "/api/authz/me", Icon: "key-round", Permission: "auth.permission.read", Order: 20},
			{Key: "auth.permissions.catalog", Label: "权限字典", Path: "/api/authz/catalog", Icon: "list-checks", Permission: "auth.permission.read", Order: 30},
			{Key: "auth.roles", Label: "角色维护", Path: "/api/authz/roles", Icon: "shield-check", Permission: "auth.role.read", Order: 10, UIPath: "/vue/admin/authz", UISection: "system"},
			{Key: "auth.config", Label: "登录配置", Path: "/api/auth/config", Icon: "settings", Permission: "authz.read", Order: 50},
		},
		Permissions: []manifest.Permission{
			{Key: "auth.login", Label: "登录"},
			{Key: "auth.session", Label: "会话"},
			{Key: "auth.permission.read", Label: "查看当前账号权限"},
			{Key: "auth.role.read", Label: "查看角色"},
			{Key: "auth.role.write", Label: "管理角色"},
			{Key: "auth.permission.assign", Label: "分配权限"},
			{Key: "authz.read", Label: "查看权限"},
			{Key: "authz.write", Label: "管理权限"},
		},
		API: manifest.APIContract{OpenAPI: "/openapi.json"},
		Events: manifest.EventContract{
			Publishes: []string{
				"auth.login_succeeded",
				"auth.logout_succeeded",
				"auth.session_refreshed",
				"authz.roles_updated",
			},
			Subscribes: []string{
				"user.updated",
				"employee.deactivated",
			},
		},
	}
}

func (s *Service) Manifest() manifest.Manifest {
	return authAgentCatalog.DecorateManifest(manifest.LoadRuntime(authBaseManifest(), "JCLAW_AUTH_MANIFEST_FILE"))
}

func (s *Service) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, buildinfo.Annotate(map[string]any{
		"ok":      true,
		"service": "jclaw-auth",
		"mode":    "go-auth-owned",
	}))
}

func (s *Service) handleReady(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	failures := s.ReadinessFailures()
	status := http.StatusOK
	if len(failures) > 0 {
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, map[string]any{
		"ok":          len(failures) == 0,
		"service":     "jclaw-auth",
		"mode":        "go-auth-owned",
		"environment": normalizeRuntimeEnvironment(s.config.Environment),
		"failures":    failures,
	})
}

func (s *Service) handleManifest(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Manifest())
}

func (s *Service) handleCompat(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"service": "jclaw-auth",
		"mode":    "go-auth-owned",
		"next": []string{
			"Move authorization roles and checks into Postgres tables.",
			"Replace legacy employee permission file with Postgres people tables.",
		},
	})
}

func (s *Service) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var body struct {
		LoginID  string `json:"login_id"`
		Password string `json:"password"`
		loginClientFields
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": "请求体不是合法 JSON"})
		return
	}
	loginID := strings.TrimSpace(body.LoginID)
	if loginID == "" || body.Password == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "login_id 和 password 必填"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	login, err := s.mattermost.Login(ctx, loginID, body.Password)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	status, err := s.identity.LoginStatus(ctx, LoginIdentity{
		LoginID:          loginID,
		Username:         login.User.Username,
		Email:            login.User.Email,
		MattermostUserID: login.User.ID,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !status.Allowed {
		clearAuthCookies(w)
		writeJSON(w, http.StatusOK, map[string]any{"error": status.Error, "inactive": true})
		return
	}

	mattermostTokenEnc, err := s.encryptMattermostToken(login.Token)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": errChatSessionInit.Error()})
		return
	}
	username := normalizeUsername(firstNonEmpty(status.Username, login.User.Username, loginID))

	payload := SessionPayload{
		UID:                login.User.ID,
		Username:           username,
		Email:              login.User.Email,
		Roles:              mergeBusinessRole(login.User.Roles, status.Employee.stringValue("role")),
		MattermostTokenEnc: mattermostTokenEnc,
		AuthMethod:         "password",
		Department:         strings.TrimSpace(status.Employee.stringValue("department")),
	}
	if err := s.identity.RecordLogin(ctx, login.User, status); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	token, payload, err := s.signAndRegisterSession(ctx, r, payload, body.loginClientFields)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	setSessionCookie(w, r, token, s.session.TTL())
	if login.Token != "" {
		setMattermostCookies(w, login.Token, login.User.ID)
	}
	permission := taskPermissionFromStatus(status, login.User.Roles)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"user": map[string]any{
			"uid":               login.User.ID,
			"username":          username,
			"email":             login.User.Email,
			"is_admin":          hasSystemAdmin(login.User.Roles),
			"can_create_tasks":  permission.canCreateTasks,
			"can_assign_to_all": permission.canAssignToAll,
			"client_platform":   payload.ClientPlatform,
			"device_id":         payload.DeviceID,
		},
	})
}

func (s *Service) handleSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	payload, ok := s.sessionFromRequest(r)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
		return
	}

	if s.vault != nil && strings.TrimSpace(payload.MattermostTokenEnc) == "" {
		clearAuthCookies(w)
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": false,
			"need_relogin":  true,
			"error":         "登录状态需要升级，请重新登录",
			"reason":        "chat_credential_missing",
		})
		return
	}
	if result, err := s.activeSessionValid(r.Context(), payload); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	} else if !result.Active {
		clearAuthCookies(w)
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": false,
			"need_relogin":  true,
			"error":         activeSessionMessage(result.Reason),
			"reason":        result.Reason,
		})
		return
	}
	status, err := s.identity.LoginStatus(r.Context(), LoginIdentity{
		Username:         payload.Username,
		Email:            payload.Email,
		MattermostUserID: payload.UID,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !status.Allowed {
		clearAuthCookies(w)
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false, "inactive": true})
		return
	}
	if sessionInvalidatedByPasswordChange(payload, status.Employee) {
		clearAuthCookies(w)
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": false,
			"need_relogin":  true,
			"error":         "当前密码已修改，请重新登录",
		})
		return
	}
	info, err := s.identity.SessionInfo(r.Context(), payload)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	roles := info.Roles
	isAdmin := info.IsAdmin
	isBoss := info.IsBoss
	canViewTeam := info.CanManageTeam
	canManageTeam := info.CanManageTeam
	canManagePeople := info.CanManagePeople
	canCreateTasks := info.CanCreateTasks
	canAssignToAll := info.CanAssignToAll
	allowedAssignees := info.AllowedAssignees
	viewerScope := viewerScopeMode(info)
	scopeUsernames := info.ScopeUsernames
	teamUsernames := info.TeamUsernames
	peopleScopeUsernames := info.PeopleScopeUsernames
	managedUsernames := info.ManagedUsernames
	directReports := info.DirectReports
	departmentScopeUsernames := []string{}
	departmentTreeScopeUsernames := []string{}
	var orgScope *OrgScopeSummary
	displayRole := platformauthz.DisplayRoleFor(roles, nil)

	company := &orgboundary.Company{ID: orgboundary.HQCompanyID, Code: "hq", Name: "本部", Kind: "hq"}
	canViewAllCompanies := false
	canAdminCompanies := false
	if summary, err := s.authzSummaryFor(r.Context(), payload); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	} else if summary.Authenticated {
		roles = summary.Roles
		isAdmin = containsRole(roles, "super_admin") || containsRole(roles, "system_admin")
		primaryRole := firstBusinessRole(roles)
		if !strings.HasPrefix(summary.Source, "db-rbac") {
			primaryRole = firstNonEmpty(primaryRole, info.TaskRole)
		}

		isBoss = isBossTitleRole(primaryRole)
		canCreateTasks = summary.CanCreateTasks || hasAnyPermission(summary.Permissions, "worker.task.create", "tasks.create")
		canAssignToAll = summary.CanAssignToAll || hasAnyPermission(summary.Permissions, "worker.task.assign_all", "tasks.assign.all")
		canViewTeam = summary.CanViewTeam || hasAnyPermission(
			summary.Permissions,
			"worker.team.view",
		) || isBoss || isAdmin
		canManageTeam = canAssignToAll || hasAnyPermission(
			summary.Permissions,
			"worker.task.assign_team",
			"tasks.assign.direct_reports",
			"worker.task.manage_team",
		) || isBoss || isAdmin
		canManagePeople = isAdmin || hasAnyPermission(summary.Permissions, "people.write", "people.employee.write", "people.department.write")
		allowedAssignees = summary.AllowedAssignees
		if summary.Company != nil {
			company = summary.Company
		}
		canViewAllCompanies = summary.CanViewAllCompanies
		canAdminCompanies = summary.CanAdminCompanies
		orgScope = summary.OrgScope
		if summary.DisplayRole != nil {
			displayRole = *summary.DisplayRole
		}
		if orgScope != nil {
			viewerScope = orgScope.Mode
			scopeUsernames = orgScope.ScopeUsernames
			teamUsernames = orgScope.TeamUsernames
			peopleScopeUsernames = orgScope.PeopleScopeUsernames
			managedUsernames = orgScope.ManagedUsernames
			directReports = orgScope.DirectReports
			departmentScopeUsernames = orgScope.DepartmentScopeUsernames
			departmentTreeScopeUsernames = orgScope.DepartmentTreeScopeUsernames
			canViewTeam = canViewTeam || orgScope.CanViewTeam
			canManageTeam = canManageTeam || orgScope.CanManageTeam
			canManagePeople = canManagePeople || orgScope.CanManageDepartment
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":                   true,
		"uid":                             info.UID,
		"username":                        info.Username,
		"display_name":                    info.DisplayName,
		"email":                           info.Email,
		"is_admin":                        isAdmin,
		"is_boss":                         isBoss,
		"display_role":                    displayRole,
		"can_view_team":                   canViewTeam,
		"can_manage_team":                 canManageTeam,
		"can_manage_people":               canManagePeople,
		"direct_reports_count":            len(directReports),
		"direct_reports":                  directReports,
		"department":                      info.Department,
		"viewer_scope_mode":               viewerScope,
		"org_scope":                       orgScope,
		"scope_usernames":                 scopeUsernames,
		"team_usernames":                  teamUsernames,
		"people_scope_usernames":          peopleScopeUsernames,
		"managed_usernames":               managedUsernames,
		"department_scope_usernames":      departmentScopeUsernames,
		"department_tree_scope_usernames": departmentTreeScopeUsernames,
		"scope_count":                     len(scopeUsernames),
		"people_scope_count":              len(peopleScopeUsernames),
		"department_scope_count":          len(departmentScopeUsernames),
		"department_tree_scope_count":     len(departmentTreeScopeUsernames),
		"company":                         company,
		"can_view_all_companies":          canViewAllCompanies,
		"can_admin_companies":             canAdminCompanies,
		"task_role":                       info.TaskRole,
		"roles":                           roles,
		"can_create_tasks":                canCreateTasks,
		"can_assign_to_all":               canAssignToAll,
		"allowed_assignees":               allowedAssignees,
		"session_id":                      payload.SessionID,
		"client_platform":                 payload.ClientPlatform,
		"device_id":                       payload.DeviceID,
		"client_name":                     payload.ClientName,
		"exp":                             info.ExpiresAtUnixMillis,
	})
}

func sessionInvalidatedByPasswordChange(payload SessionPayload, employee EmployeeRecord) bool {
	invalidatedAt := parseSessionInvalidatedAt(employee.stringValue("session_invalidated_at"))
	if invalidatedAt.IsZero() {
		return false
	}
	if payload.IssuedAtUnixMillis <= 0 {
		return true
	}
	issuedAt := time.UnixMilli(payload.IssuedAtUnixMillis)
	return !issuedAt.After(invalidatedAt)
}

func parseSessionInvalidatedAt(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed
		}
	}
	if millis, err := strconv.ParseInt(value, 10, 64); err == nil && millis > 0 {
		return time.UnixMilli(millis)
	}
	return time.Time{}
}

func (s *Service) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if payload, ok := s.sessionFromRequest(r); ok {
		s.clearActiveSession(r.Context(), payload)
	}
	s.logoutMattermost(r)
	clearAuthCookies(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleLogoutPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	s.logoutMattermost(r)
	clearAuthCookies(w)
	http.Redirect(w, r, "/login?logout=1", http.StatusFound)
}

func (s *Service) handleAuthConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mm_landing_url": s.config.MMLandingURL,
	})
}

func (s *Service) handleAuthzMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	payload, ok := s.sessionFromRequest(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"authenticated": false, "error": "not authenticated"})
		return
	}
	summary, err := s.authzSummaryFor(r.Context(), payload)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !summary.Authenticated {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"authenticated": false, "error": "not authenticated"})
		return
	}
	if !authzHasPermission(summary, "auth.permission.read") {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "auth.permission.read required"})
		return
	}
	if summary.DirectGrants == nil {
		summary.DirectGrants = []string{}
	}
	if summary.DirectDenies == nil {
		summary.DirectDenies = []string{}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, summary)
}

func (s *Service) handleAuthzCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	payload, ok := s.sessionFromRequest(r)
	if !ok {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "audit.view required"})
		return
	}
	viewer, err := s.authzSummaryFor(r.Context(), payload)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !authzHasPermission(viewer, "audit.view") {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "audit.view required"})
		return
	}
	var body map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	targetUsername := normalizeUsername(stringFromAny(body["username"]))
	if targetUsername == "" {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "user not found"})
		return
	}
	target, found, err := s.lookupAuthzSummary(r.Context(), targetUsername)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "user not found"})
		return
	}
	permission := strings.TrimSpace(stringFromAny(body["permission"]))
	if permission == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "permission required"})
		return
	}
	result := explainAuthzCheck(target, permission)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"username":      target.Username,
		"permission":    permission,
		"resource_type": strings.TrimSpace(stringFromAny(body["resource_type"])),
		"resource_id":   nullableString(body["resource_id"]),
		"allowed":       result.Allowed,
		"reason":        result.Reason,
		"matched_roles": result.MatchedRoles,
		"source":        result.Source,
	})
}

func (s *Service) handleAuthzCatalog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if _, ok := s.requireAnyAuthzPermission(w, r, []string{"auth.role.read", "auth.permission.read", "authz.read"}, "auth.role.read required"); !ok {
		return
	}
	catalog, err := s.authzCatalog(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, catalog)
}

func (s *Service) handleAuthzRolesRoot(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if _, ok := s.requireAnyAuthzPermission(w, r, []string{"auth.role.read", "auth.permission.read", "authz.read"}, "auth.role.read required"); !ok {
			return
		}
		catalog, err := s.authzCatalog(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"source": catalog["source"],
			"roles":  catalog["roles"],
		})
	case http.MethodPost:
		if _, ok := s.requireAnyAuthzPermission(w, r, []string{"auth.role.write", "auth.permission.assign", "authz.write"}, "auth.role.write required"); !ok {
			return
		}
		if s.db == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "database-backed authz is required"})
			return
		}
		body, ok := decodeAuthzJSONBody(w, r)
		if !ok {
			return
		}
		role, permissions, permissionsSet, errorText := parseAuthzRoleWriteBody(body, true)
		if errorText != "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": errorText})
			return
		}
		updated, err := s.upsertAuthzRole(r.Context(), role, permissions, permissionsSet, true)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "role": updated})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleAuthzRolesNested(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/authz/roles/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		s.handleAuthzRolesRoot(w, r)
		return
	}
	roleKey, errorText := normalizeAuthzRoleKey(parts[0])
	if errorText != "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": errorText})
		return
	}
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			if _, ok := s.requireAnyAuthzPermission(w, r, []string{"auth.role.read", "auth.permission.read", "authz.read"}, "auth.role.read required"); !ok {
				return
			}
			role, found, err := s.lookupAuthzRole(r.Context(), roleKey)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			if !found {
				writeJSON(w, http.StatusNotFound, map[string]any{"error": "role not found"})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "role": role})
		case http.MethodPut:
			if _, ok := s.requireAnyAuthzPermission(w, r, []string{"auth.role.write", "auth.permission.assign", "authz.write"}, "auth.role.write required"); !ok {
				return
			}
			if s.db == nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "database-backed authz is required"})
				return
			}
			body, ok := decodeAuthzJSONBody(w, r)
			if !ok {
				return
			}
			body["key"] = roleKey
			role, permissions, permissionsSet, errorText := parseAuthzRoleWriteBody(body, false)
			if errorText != "" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": errorText})
				return
			}
			updated, err := s.upsertAuthzRole(r.Context(), role, permissions, permissionsSet, false)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					writeJSON(w, http.StatusNotFound, map[string]any{"error": "role not found"})
					return
				}
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "role": updated})
		case http.MethodDelete:
			if _, ok := s.requireAnyAuthzPermission(w, r, []string{"auth.role.write", "auth.permission.assign", "authz.write"}, "auth.role.write required"); !ok {
				return
			}
			if s.db == nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "database-backed authz is required"})
				return
			}
			if err := s.deleteAuthzRole(r.Context(), roleKey); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					writeJSON(w, http.StatusNotFound, map[string]any{"error": "role not found"})
					return
				}
				if errors.Is(err, errAuthzSystemRole) {
					writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
					return
				}
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": roleKey})
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		}
		return
	}
	if len(parts) == 2 && parts[1] == "permissions" {
		if r.Method != http.MethodPut {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		if _, ok := s.requireAnyAuthzPermission(w, r, []string{"auth.permission.assign", "auth.role.write", "authz.write"}, "auth.permission.assign required"); !ok {
			return
		}
		if s.db == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "database-backed authz is required"})
			return
		}
		body, ok := decodeAuthzJSONBody(w, r)
		if !ok {
			return
		}
		permissions, errorText := parseAuthzPermissionsBody(body)
		if errorText != "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": errorText})
			return
		}
		role, err := s.replaceAuthzRolePermissions(r.Context(), roleKey, permissions)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeJSON(w, http.StatusNotFound, map[string]any{"error": "role not found"})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "role": role})
		return
	}
	http.NotFound(w, r)
}

type authzUserListItem struct {
	Username    string   `json:"username"`
	DisplayName string   `json:"display_name,omitempty"`
	Email       string   `json:"email,omitempty"`
	Department  string   `json:"department,omitempty"`
	Role        string   `json:"role,omitempty"`
	Roles       []string `json:"roles,omitempty"`
	Status      string   `json:"status,omitempty"`
	Source      string   `json:"source,omitempty"`
	CompanyID   string   `json:"company_id,omitempty"`
	CompanyName string   `json:"company_name,omitempty"`
}

func (s *Service) handleAuthzUsersRoot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	viewer, ok := s.requireAuthzUserViewer(w, r)
	if !ok {
		return
	}
	users, err := s.listAuthzUsers(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	boundary, err := s.authzRequestBoundary(r, viewer)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"})
		return
	}
	visible := make([]authzUserListItem, 0, len(users))
	for _, user := range users {
		if !boundary.allows(user.Username) {
			continue
		}
		if company, err := s.companyResolverForAuthz().CompanyOf(r.Context(), user.Username); err == nil {
			user.CompanyID, user.CompanyName = company.ID, company.Name
		}
		visible = append(visible, user)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "users": visible})
}

func (s *Service) handleAuthzUsers(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/authz/users/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		s.handleAuthzUsersRoot(w, r)
		return
	}
	if len(parts) == 1 && parts[0] != "" {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		s.handleAuthzUserSummary(w, r, decodePathSegment(parts[0]))
		return
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "roles" {
		if r.Method != http.MethodGet && r.Method != http.MethodPut {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		s.handleAuthzUserRoles(w, r, decodePathSegment(parts[0]))
		return
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "permissions" {
		if r.Method != http.MethodGet && r.Method != http.MethodPut {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		s.handleAuthzUserPermissionOverrides(w, r, decodePathSegment(parts[0]))
		return
	}
	http.NotFound(w, r)
}

func (s *Service) handleAuthzUserSummary(w http.ResponseWriter, r *http.Request, username string) {
	viewer, ok := s.requireAuthzUserViewer(w, r)
	if !ok {
		return
	}
	if boundary, err := s.authzRequestBoundary(r, viewer); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"})
		return
	} else if !boundary.allows(username) {
		writeAuthzCrossCompany(w, "不在同一家公司,无权查看此人的权限")
		return
	}
	summary, found, err := s.lookupAuthzSummary(r.Context(), username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "user not found"})
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *Service) handleAuthzUserRoles(w http.ResponseWriter, r *http.Request, username string) {
	if r.Method == http.MethodGet {
		s.handleAuthzUserSummary(w, r, username)
		return
	}
	viewer, ok := s.requireAnyAuthzPermission(w, r, []string{"auth.permission.assign", "auth.role.write", "authz.write"}, "auth.permission.assign required")
	if !ok {
		return
	}
	body, ok := decodeAuthzJSONBody(w, r)
	if !ok {
		return
	}
	roles, errorText := parseAuthzUserRolesMutationBody(body)
	if errorText != "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": errorText})
		return
	}
	boundary, err := s.authzRequestBoundary(r, viewer)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"})
		return
	}
	if !boundary.allows(username) {
		writeAuthzCrossCompany(w, "不在同一家公司,无权修改此人的角色")
		return
	}
	if !boundary.viewAll {
		carries, err := s.rolesCarryViewAll(r.Context(), roles)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if carries {
			writeAuthzCrossCompany(w, "只有能查看全部公司的人才能授予带「查看全部公司」的角色")
			return
		}
	}
	previousRoles, found, err := s.updateEmployeeAuthzRoles(r.Context(), username, roles)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "user not found"})
		return
	}
	summary, _, err := s.lookupAuthzSummary(r.Context(), username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	actor := firstNonEmpty(viewer.Username, "unknown")
	_ = s.recordAuthzRoleAudit(r.Context(), actor, normalizeUsername(username), previousRoles, roles, stringFromAny(body["note"]))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"username":       normalizeUsername(username),
		"previous_roles": previousRoles,
		"roles":          roles,
		"authz":          summary,
	})
}

func (s *Service) handleAuthzUserPermissionOverrides(w http.ResponseWriter, r *http.Request, username string) {
	if r.Method == http.MethodGet {
		s.handleAuthzUserSummary(w, r, username)
		return
	}
	viewer, ok := s.requireAnyAuthzPermission(w, r, []string{"auth.permission.assign", "auth.role.write", "authz.write"}, "auth.permission.assign required")
	if !ok {
		return
	}
	if s.db == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "database-backed authz is required"})
		return
	}
	body, ok := decodeAuthzJSONBody(w, r)
	if !ok {
		return
	}
	grants, denies, errorText := parseAuthzUserPermissionOverridesBody(body)
	if errorText != "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": errorText})
		return
	}
	boundary, err := s.authzRequestBoundary(r, viewer)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"})
		return
	}
	if !boundary.allows(username) {
		writeAuthzCrossCompany(w, "不在同一家公司,无权修改此人的权限")
		return
	}
	if !boundary.viewAll && (containsRole(grants, orgboundary.PermissionViewAll) || containsRole(denies, orgboundary.PermissionViewAll)) {
		writeAuthzCrossCompany(w, "只有能查看全部公司的人才能授予或收回「查看全部公司」")
		return
	}
	found, err := s.replaceSQLAuthzUserPermissionOverrides(r.Context(), username, grants, denies, viewer.Username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "user not found"})
		return
	}
	summary, _, err := s.lookupAuthzSummary(r.Context(), username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"username":      normalizeUsername(username),
		"direct_grants": grants,
		"direct_denies": denies,
		"authz":         summary,
	})
}

func (s *Service) sessionFromRequest(r *http.Request) (SessionPayload, bool) {
	if token := sessionTokenFromRequestHeader(r); token != "" {
		if payload, ok := s.session.Verify(token); ok {
			return payload, true
		}
	}
	for _, cookie := range r.Cookies() {
		if cookie.Name != sessionCookieName {
			continue
		}
		if payload, ok := s.session.Verify(cookie.Value); ok {
			return payload, true
		}
	}
	return SessionPayload{}, false
}

func (s *Service) withSessionRenewal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isSessionRenewalSkipped(r) {
			if payload, ok := s.sessionFromRequest(r); ok {
				if result, err := s.activeSessionValid(r.Context(), payload); err == nil && !result.Active {
					if shouldValidateActiveSession(r) {
						clearAuthCookies(w)
						writeJSON(w, http.StatusUnauthorized, map[string]any{
							"authenticated": false,
							"need_relogin":  true,
							"error":         activeSessionMessage(result.Reason),
							"reason":        result.Reason,
						})
						return
					}
					next.ServeHTTP(w, r)
					return
				}
				payload = s.backfillSessionDepartment(w, r, payload)
				payload = s.renewSessionCookieIfNeeded(w, r, payload)
				s.touchActiveSession(r.Context(), payload)
			}
		}
		next.ServeHTTP(w, r)
	})
}

func shouldValidateActiveSession(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	switch r.URL.Path {
	case "/api/login", "/api/desktop/login", "/api/auth/config", "/api/logout", "/logout", "/healthz", "/readyz":
		return false
	default:
		return strings.HasPrefix(r.URL.Path, "/api/")
	}
}

func isSessionRenewalSkipped(r *http.Request) bool {
	if r == nil {
		return true
	}
	switch r.URL.Path {
	case "/api/logout", "/logout":
		return true
	default:
		return false
	}
}

func (s *Service) renewSessionCookieIfNeeded(w http.ResponseWriter, r *http.Request, payload SessionPayload) SessionPayload {
	if payload.ExpiresAtUnixMillis == 0 {
		return payload
	}
	if !requestauth.ShouldRenewExpiresAt(time.UnixMilli(payload.ExpiresAtUnixMillis), s.session.TTL(), time.Now()) {
		return payload
	}
	payload.ExpiresAtUnixMillis = time.Now().Add(s.session.TTL()).UnixMilli()

	if s.identity != nil {
		if info, err := s.identity.SessionInfo(r.Context(), payload); err == nil {
			if department := strings.TrimSpace(info.Department); department != "" {
				payload.Department = department
			}
		}
	}
	token, err := s.session.Sign(payload)
	if err != nil {
		return payload
	}
	setSessionCookie(w, r, token, s.session.TTL())
	return payload
}

func (s *Service) backfillSessionDepartment(w http.ResponseWriter, r *http.Request, payload SessionPayload) SessionPayload {
	if strings.TrimSpace(payload.Department) != "" || s.identity == nil {
		return payload
	}
	info, err := s.identity.SessionInfo(r.Context(), payload)
	if err != nil {
		return payload
	}
	department := strings.TrimSpace(info.Department)
	if department == "" {
		return payload
	}
	payload.Department = department
	token, err := s.session.Sign(payload)
	if err != nil {
		return payload
	}
	setSessionCookie(w, r, token, s.session.TTL())
	return payload
}

func activeSessionMessage(reason string) string {
	switch strings.TrimSpace(reason) {
	case "session_replaced":
		return "账号已在另一台同平台设备登录，请重新登录"
	case "session_revoked":
		return "当前登录已退出，请重新登录"
	case "session_expired":
		return "登录已过期，请重新登录"
	default:
		return "登录状态已失效，请重新登录"
	}
}

func sessionTokenFromRequestHeader(r *http.Request) string {
	for _, value := range []string{
		r.Header.Get("X-JClaw-Session"),
		strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "),
	} {
		token := normalizeSessionHeaderValue(value)
		if token != "" {
			return token
		}
	}
	return ""
}

func normalizeSessionHeaderValue(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.HasPrefix(value, sessionCookieName+"=") {
		value = strings.TrimSpace(strings.TrimPrefix(value, sessionCookieName+"="))
		if idx := strings.Index(value, ";"); idx >= 0 {
			value = strings.TrimSpace(value[:idx])
		}
	}
	return value
}

func (s *Service) logoutMattermost(r *http.Request) {
	cookie, err := r.Cookie("MMAUTHTOKEN")
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	_ = s.mattermost.Logout(ctx, cookie.Value)
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, ttl time.Duration) {
	requestauth.SetSessionCookie(w, r, token, ttl)
}

func secureCookieForRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	proto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")))
	return proto == "https"
}

func setMattermostCookies(w http.ResponseWriter, token string, userID string) {
	maxAge := 30 * 24 * 3600
	http.SetCookie(w, &http.Cookie{
		Name:     "MMAUTHTOKEN",
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     "MMUSERID",
		Value:    userID,
		Path:     "/",
		MaxAge:   maxAge,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     "MMCSRF",
		Value:    randomHex(16),
		Path:     "/",
		MaxAge:   maxAge,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

func clearAuthCookies(w http.ResponseWriter) {
	w.Header().Del(requestauth.RenewedSessionCookieHeader)
	w.Header().Del(requestauth.RenewedSessionTokenHeader)
	for _, cookie := range []http.Cookie{
		{Name: sessionCookieName, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode},
		{Name: "MMAUTHTOKEN", Path: "/", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode},
		{Name: "MMUSERID", Path: "/", MaxAge: -1, Secure: true, SameSite: http.SameSiteLaxMode},
		{Name: "MMCSRF", Path: "/", MaxAge: -1, Secure: true, SameSite: http.SameSiteLaxMode},
	} {
		http.SetCookie(w, &cookie)
	}
}

type taskPermission struct {
	canCreateTasks bool
	canAssignToAll bool
}

type AuthzSummary struct {
	Authenticated                bool                            `json:"authenticated"`
	Username                     string                          `json:"username,omitempty"`
	Roles                        []string                        `json:"roles,omitempty"`
	Permissions                  []string                        `json:"permissions,omitempty"`
	DirectGrants                 []string                        `json:"direct_grants"`
	DirectDenies                 []string                        `json:"direct_denies"`
	PermissionGroups             []platformauthz.PermissionGroup `json:"permission_groups,omitempty"`
	CanViewTeam                  bool                            `json:"can_view_team,omitempty"`
	CanCreateTasks               bool                            `json:"can_create_tasks,omitempty"`
	CanAssignToAll               bool                            `json:"can_assign_to_all,omitempty"`
	AllowedAssignees             []string                        `json:"allowed_assignees,omitempty"`
	OrgScope                     *OrgScopeSummary                `json:"org_scope,omitempty"`
	ScopeMode                    string                          `json:"scope_mode,omitempty"`
	ScopeUsernames               []string                        `json:"scope_usernames,omitempty"`
	TeamUsernames                []string                        `json:"team_usernames,omitempty"`
	PeopleScopeUsernames         []string                        `json:"people_scope_usernames,omitempty"`
	ManagedUsernames             []string                        `json:"managed_usernames,omitempty"`
	DirectReports                []string                        `json:"direct_reports,omitempty"`
	DepartmentScopeUsernames     []string                        `json:"department_scope_usernames,omitempty"`
	DepartmentTreeScopeUsernames []string                        `json:"department_tree_scope_usernames,omitempty"`

	Company             *orgboundary.Company `json:"company,omitempty"`
	CanViewAllCompanies bool                 `json:"can_view_all_companies"`

	CanAdminCompanies bool   `json:"can_admin_companies"`
	Source            string `json:"source,omitempty"`

	DisplayRole *platformauthz.DisplayRole `json:"display_role,omitempty"`
}

type AuthzCheckResult struct {
	Allowed      bool     `json:"allowed"`
	Reason       string   `json:"reason"`
	MatchedRoles []string `json:"matched_roles"`
	Source       string   `json:"source"`
}

type OrgScopeSummary struct {
	Mode                         string   `json:"mode"`
	Username                     string   `json:"username"`
	Department                   string   `json:"department,omitempty"`
	ScopeUsernames               []string `json:"scope_usernames"`
	PeopleScopeUsernames         []string `json:"people_scope_usernames"`
	TeamUsernames                []string `json:"team_usernames"`
	ManagedUsernames             []string `json:"managed_usernames"`
	DirectReports                []string `json:"direct_reports"`
	DepartmentScopeUsernames     []string `json:"department_scope_usernames"`
	DepartmentTreeScopeUsernames []string `json:"department_tree_scope_usernames"`
	CanManageAll                 bool     `json:"can_manage_all"`
	CanViewTeam                  bool     `json:"can_view_team"`
	CanManageTeam                bool     `json:"can_manage_team"`
	CanManageDepartment          bool     `json:"can_manage_department"`
}

var authzMutableRoles = map[string]struct{}{
	"super_admin": {},
	"boss":        {},
	"ceo":         {},
	"manager":     {},
	"member":      {},
	"bot":         {},
}

var errAuthzSystemRole = errors.New("system roles cannot be deleted")

func taskPermissionFromStatus(status LoginStatus, roles string) taskPermission {
	isAdmin := hasSystemAdmin(roles)
	roleList := uniqueStrings(append(splitRoles(roles), normalizeUsername(status.Employee.stringValue("role"))))
	permissions := platformauthz.DefaultPermissionsForRoles(roleList)
	if isAdmin {
		permissions = append(permissions, platformauthz.DefaultPermissionsForRole("super_admin")...)
	}
	permissions = uniqueStrings(permissions)
	return taskPermission{
		canCreateTasks: isAdmin || hasAnyPermission(permissions, "worker.task.create", "tasks.create"),
		canAssignToAll: isAdmin || hasAnyPermission(permissions, "worker.task.assign_all", "tasks.assign.all"),
	}
}

func (s *Service) authzSummaryFor(ctx context.Context, payload SessionPayload) (AuthzSummary, error) {
	if normalizeUsername(payload.Username) == "" && strings.TrimSpace(payload.UID) == "" {
		return AuthzSummary{Authenticated: false}, nil
	}
	info, err := s.identity.SessionInfo(ctx, payload)
	if err != nil {
		return AuthzSummary{}, err
	}
	legacy := authzSummaryFromSessionInfo(info)
	if s.db == nil {
		if legacy.Authenticated {
			display := platformauthz.DisplayRoleFor(legacy.Roles, nil)
			legacy.DisplayRole = &display
		}
		return legacy, nil
	}
	dbSummary, found, err := s.authzSummaryFromDB(ctx, info, payload)
	if err != nil {
		return AuthzSummary{}, err
	}
	if found {

		names, _ := s.roleDisplayNames(ctx)
		display := platformauthz.DisplayRoleFor(dbSummary.Roles, names)
		dbSummary.DisplayRole = &display
		return dbSummary, nil
	}
	return dbMissingUserSummary(info, payload), nil
}

func (s *Service) roleDisplayNames(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, name FROM roles`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := map[string]string{}
	for rows.Next() {
		var key, name string
		if err := rows.Scan(&key, &name); err != nil {
			return nil, err
		}
		names[normalizeUsername(key)] = name
	}
	return names, rows.Err()
}

func (s *Service) authzSummaryFromDB(ctx context.Context, info SessionInfo, payload SessionPayload) (AuthzSummary, bool, error) {
	username := firstNonEmpty(info.Username, payload.Username)
	uid := firstNonEmpty(info.UID, payload.UID)
	dbSummary, found, err := platformauthz.SummaryForPrincipal(ctx, s.db, username, uid)
	if err != nil || !found {
		return AuthzSummary{}, false, err
	}
	roles := uniqueStrings(dbSummary.Roles)
	permissions := uniqueStrings(dbSummary.Permissions)
	source := dbSummary.Source
	activeAssignees := []string(nil)
	if active, err := s.activeAuthzUsernames(ctx); err == nil && len(active) > 0 {
		activeAssignees = active
	}
	boundary, err := s.companyBoundaryFor(ctx, username, uid, payload.Roles)
	if err != nil {
		return AuthzSummary{}, false, err
	}
	activeAssignees = boundary.filter(activeAssignees)
	orgScope := s.authzOrgScope(ctx, info, username, roles, permissions, activeAssignees)
	boundary.applyToOrgScope(&orgScope)
	scopedInfo := info
	scopedInfo.ScopeUsernames = orgScope.ScopeUsernames
	scopedInfo.ManagedUsernames = orgScope.ManagedUsernames
	scopedInfo.TeamUsernames = orgScope.TeamUsernames
	canCreateTasks, canAssignToAll, allowedAssignees := authzTaskCapabilities(scopedInfo, username, permissions, activeAssignees)
	allowedAssignees = boundary.filter(allowedAssignees)
	return AuthzSummary{
		Authenticated:                true,
		Username:                     normalizeUsername(firstNonEmpty(dbSummary.Username, username)),
		Roles:                        roles,
		Permissions:                  permissions,
		DirectGrants:                 dbSummary.DirectGrants,
		DirectDenies:                 dbSummary.DirectDenies,
		PermissionGroups:             platformauthz.GroupPermissions(permissions),
		CanViewTeam:                  orgScope.CanViewTeam,
		CanCreateTasks:               canCreateTasks,
		CanAssignToAll:               canAssignToAll,
		AllowedAssignees:             allowedAssignees,
		OrgScope:                     &orgScope,
		ScopeMode:                    orgScope.Mode,
		ScopeUsernames:               orgScope.ScopeUsernames,
		TeamUsernames:                orgScope.TeamUsernames,
		PeopleScopeUsernames:         orgScope.PeopleScopeUsernames,
		ManagedUsernames:             orgScope.ManagedUsernames,
		DirectReports:                orgScope.DirectReports,
		DepartmentScopeUsernames:     orgScope.DepartmentScopeUsernames,
		DepartmentTreeScopeUsernames: orgScope.DepartmentTreeScopeUsernames,
		Company:                      boundary.company,
		CanViewAllCompanies:          boundary.viewAll,
		CanAdminCompanies:            boundary.canAdminCompanies,
		Source:                       source,
	}, true, nil
}

func (s *Service) authzOrgScope(ctx context.Context, info SessionInfo, username string, roles []string, permissions []string, activeUsers []string) OrgScopeSummary {
	info.Username = normalizeUsername(firstNonEmpty(info.Username, username))
	if s.db != nil && info.Username != "" {
		if len(info.ManagedUsernames) == 0 {
			if descendants, err := orgscope.DescendantUsernames(ctx, s.db, info.Username); err == nil {
				info.ManagedUsernames = descendants
			}
		}
	}
	departmentUsers := []string{}
	departmentTreeUsers := []string{}
	if s.db != nil && info.Username != "" {
		if users, err := orgscope.DepartmentUsernames(ctx, s.db, info.Username, false); err == nil {
			departmentUsers = users
		}
		if users, err := orgscope.DepartmentUsernames(ctx, s.db, info.Username, true); err == nil {
			departmentTreeUsers = users
		}
	}
	return orgScopeSummaryFromInfo(info, roles, permissions, activeUsers, departmentUsers, departmentTreeUsers)
}

func (s *Service) activeAuthzUsernames(ctx context.Context) ([]string, error) {
	if s.db == nil {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT u.username
FROM users u
JOIN employee_profiles ep ON ep.user_id = u.id
WHERE u.status = 'active'
  AND u.principal_type = 'employee'
  AND ep.active
  AND ep.directory_visible
ORDER BY lower(u.username)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	usernames := []string{}
	for rows.Next() {
		var username string
		if err := rows.Scan(&username); err != nil {
			return nil, err
		}
		usernames = append(usernames, normalizeUsername(username))
	}
	return uniqueStrings(usernames), rows.Err()
}

func (s *Service) authzCatalog(ctx context.Context) (map[string]any, error) {
	if s.db == nil {
		permissions := platformauthz.Permissions()
		return map[string]any{
			"ok":                     true,
			"source":                 "catalog-defaults",
			"roles":                  platformauthz.Roles(),
			"permissions":            permissions,
			"permission_groups":      platformauthz.GroupPermissions(permissionKeys(permissions)),
			"permissions_by_service": platformauthz.GroupPermissions(permissionKeys(permissions)),
		}, nil
	}
	permissions, err := s.sqlAuthzPermissions(ctx)
	if err != nil {
		return nil, err
	}
	roles, err := s.sqlAuthzRoles(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"ok":                     true,
		"source":                 "db-rbac",
		"roles":                  roles,
		"permissions":            permissions,
		"permission_groups":      platformauthz.GroupPermissions(permissionKeys(permissions)),
		"permissions_by_service": platformauthz.GroupPermissions(permissionKeys(permissions)),
	}, nil
}

func (s *Service) sqlAuthzPermissions(ctx context.Context) ([]platformauthz.Permission, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT key, COALESCE(NULLIF(service, ''), split_part(key, '.', 1)), name, description
FROM permissions
ORDER BY COALESCE(NULLIF(service, ''), split_part(key, '.', 1)), key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	permissions := []platformauthz.Permission{}
	for rows.Next() {
		var permission platformauthz.Permission
		if err := rows.Scan(&permission.Key, &permission.Service, &permission.Name, &permission.Description); err != nil {
			return nil, err
		}
		permissions = append(permissions, permission)
	}
	return permissions, rows.Err()
}

func (s *Service) sqlAuthzRoles(ctx context.Context) ([]platformauthz.Role, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT key, name, description
FROM roles
ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	roles := []platformauthz.Role{}
	for rows.Next() {
		var role platformauthz.Role
		if err := rows.Scan(&role.Key, &role.Name, &role.Description); err != nil {
			return nil, err
		}
		roles = append(roles, role)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rolePermissions, err := s.sqlAuthzRolePermissions(ctx)
	if err != nil {
		return nil, err
	}
	for i := range roles {
		roles[i].Permissions = rolePermissions[roles[i].Key]
	}
	return roles, nil
}

func (s *Service) sqlAuthzRolePermissions(ctx context.Context) (map[string][]string, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT r.key, p.key
FROM role_permissions rp
JOIN roles r ON r.id = rp.role_id
JOIN permissions p ON p.id = rp.permission_id
ORDER BY r.key, p.key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var role string
		var permission string
		if err := rows.Scan(&role, &permission); err != nil {
			return nil, err
		}
		out[role] = append(out[role], permission)
	}
	return out, rows.Err()
}

func permissionKeys(permissions []platformauthz.Permission) []string {
	keys := make([]string, 0, len(permissions))
	for _, permission := range permissions {
		keys = append(keys, permission.Key)
	}
	return keys
}

func (s *Service) requireAnyAuthzPermission(w http.ResponseWriter, r *http.Request, permissions []string, errorText string) (AuthzSummary, bool) {
	payload, ok := s.sessionFromRequest(r)
	if !ok {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": errorText})
		return AuthzSummary{}, false
	}
	viewer, err := s.authzSummaryFor(r.Context(), payload)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return AuthzSummary{}, false
	}
	if hasSystemAdmin(payload.Roles) {
		return viewer, true
	}
	for _, permission := range permissions {
		if authzHasPermission(viewer, permission) {
			return viewer, true
		}
	}
	writeJSON(w, http.StatusForbidden, map[string]any{"error": errorText})
	return AuthzSummary{}, false
}

func decodeAuthzJSONBody(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	var body map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return nil, false
	}
	if body == nil {
		body = map[string]any{}
	}
	return body, true
}

func (s *Service) lookupAuthzRole(ctx context.Context, roleKey string) (platformauthz.Role, bool, error) {
	if s.db == nil {
		for _, role := range platformauthz.Roles() {
			if role.Key == roleKey {
				return role, true, nil
			}
		}
		return platformauthz.Role{}, false, nil
	}
	var role platformauthz.Role
	err := s.db.QueryRowContext(ctx, `
SELECT key, name, description
FROM roles
WHERE key = $1
LIMIT 1`, roleKey).Scan(&role.Key, &role.Name, &role.Description)
	if err == sql.ErrNoRows {
		return platformauthz.Role{}, false, nil
	}
	if err != nil {
		return platformauthz.Role{}, false, err
	}
	rolePermissions, err := s.sqlAuthzRolePermissions(ctx)
	if err != nil {
		return platformauthz.Role{}, false, err
	}
	role.Permissions = rolePermissions[role.Key]
	return role, true, nil
}

func (s *Service) upsertAuthzRole(ctx context.Context, role platformauthz.Role, permissions []string, permissionsSet bool, createIfMissing bool) (platformauthz.Role, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return platformauthz.Role{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if !createIfMissing {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM roles WHERE key = $1)`, role.Key).Scan(&exists); err != nil {
			return platformauthz.Role{}, err
		}
		if !exists {
			return platformauthz.Role{}, sql.ErrNoRows
		}
	}
	if role.Name == "" {
		role.Name = role.Key
	}
	var updated platformauthz.Role
	err = tx.QueryRowContext(ctx, `
INSERT INTO roles (key, name, description)
VALUES ($1, $2, $3)
ON CONFLICT (key) DO UPDATE SET
  name = EXCLUDED.name,
  description = EXCLUDED.description,
  updated_at = now()
RETURNING key, name, description`, role.Key, role.Name, role.Description).Scan(&updated.Key, &updated.Name, &updated.Description)
	if err != nil {
		return platformauthz.Role{}, err
	}
	if permissionsSet {
		if err := s.replaceAuthzRolePermissionsTx(ctx, tx, updated.Key, permissions); err != nil {
			return platformauthz.Role{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return platformauthz.Role{}, err
	}
	committed = true
	platformauthz.InvalidateSummaryCache()
	found, ok, err := s.lookupAuthzRole(ctx, updated.Key)
	if err != nil || !ok {
		return updated, err
	}
	return found, nil
}

func (s *Service) replaceAuthzRolePermissions(ctx context.Context, roleKey string, permissions []string) (platformauthz.Role, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return platformauthz.Role{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := s.replaceAuthzRolePermissionsTx(ctx, tx, roleKey, permissions); err != nil {
		return platformauthz.Role{}, err
	}
	if err := tx.Commit(); err != nil {
		return platformauthz.Role{}, err
	}
	committed = true
	role, ok, err := s.lookupAuthzRole(ctx, roleKey)
	if err != nil || !ok {
		return platformauthz.Role{}, err
	}
	return role, nil
}

func (s *Service) deleteAuthzRole(ctx context.Context, roleKey string) error {
	if platformauthz.IsKnownRole(roleKey) {
		return errAuthzSystemRole
	}
	result, err := s.db.ExecContext(ctx, `DELETE FROM roles WHERE key = $1`, roleKey)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err == nil && affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Service) replaceAuthzRolePermissionsTx(ctx context.Context, tx *sql.Tx, roleKey string, permissions []string) error {
	if roleKey == "super_admin" {
		return errors.New("super_admin permissions are managed by the system")
	}
	var roleID string
	err := tx.QueryRowContext(ctx, `SELECT id::text FROM roles WHERE key = $1 LIMIT 1`, roleKey).Scan(&roleID)
	if err == sql.ErrNoRows {
		return sql.ErrNoRows
	}
	if err != nil {
		return err
	}
	permissions = uniqueStrings(permissions)
	if err := validateAuthzPermissionKeys(ctx, tx, permissions); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM role_permissions WHERE role_id = $1::uuid`, roleID); err != nil {
		return err
	}
	for _, permission := range permissions {
		_, err := tx.ExecContext(ctx, `
INSERT INTO role_permissions (role_id, permission_id)
SELECT $1::uuid, id
FROM permissions
WHERE key = $2
ON CONFLICT (role_id, permission_id) DO NOTHING`, roleID, permission)
		if err != nil {
			return err
		}
	}
	return nil
}

func validateAuthzPermissionKeys(ctx context.Context, tx *sql.Tx, permissions []string) error {
	for _, permission := range permissions {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM permissions WHERE key = $1)`, permission).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("unknown permission: %s", permission)
		}
	}
	return nil
}

func validateAuthzRoleKeys(ctx context.Context, tx *sql.Tx, roles []string) error {
	for _, role := range roles {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM roles WHERE key = $1)`, role).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("unknown role: %s", role)
		}
	}
	return nil
}

func (s *Service) lookupAuthzSummary(ctx context.Context, username string) (AuthzSummary, bool, error) {
	username = normalizeUsername(username)
	if username == "" {
		return AuthzSummary{}, false, nil
	}
	if s.db != nil {
		exists, err := s.sqlUserExists(ctx, username)
		if err != nil {
			return AuthzSummary{}, false, err
		}
		if exists {
			summary, err := s.authzSummaryFor(ctx, SessionPayload{Username: username})
			return summary, true, err
		}
		return AuthzSummary{}, false, nil
	}
	if s.config.EmployeesFile != "" {
		repo := NewEmployeeFileRepository(s.config.EmployeesFile)
		employees, err := repo.load()
		if err != nil {
			return AuthzSummary{}, false, err
		}
		record, ok := employees[username]
		if !ok || record == nil {
			return AuthzSummary{}, false, nil
		}
		return authzSummaryFromEmployeeRecord(username, record), true, nil
	}
	return AuthzSummary{}, false, nil
}

func (s *Service) requireAuthzViewer(w http.ResponseWriter, r *http.Request) (AuthzSummary, bool) {
	payload, ok := s.sessionFromRequest(r)
	if !ok {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "audit.view required"})
		return AuthzSummary{}, false
	}
	viewer, err := s.authzSummaryFor(r.Context(), payload)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return AuthzSummary{}, false
	}
	if !authzHasPermission(viewer, "audit.view") {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "audit.view required"})
		return AuthzSummary{}, false
	}
	return viewer, true
}

func (s *Service) requireAuthzUserViewer(w http.ResponseWriter, r *http.Request) (AuthzSummary, bool) {
	return s.requireAnyAuthzPermission(w, r, []string{"auth.role.read", "auth.permission.assign", "auth.role.write", "authz.write"}, "auth.role.read required")
}

func (s *Service) listAuthzUsers(ctx context.Context) ([]authzUserListItem, error) {
	if s.db != nil {
		return s.listSQLAuthzUsers(ctx)
	}
	if s.config.EmployeesFile == "" {
		return []authzUserListItem{}, nil
	}
	return s.listFileAuthzUsers()
}

func (s *Service) listSQLAuthzUsers(ctx context.Context) ([]authzUserListItem, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT
  u.username,
  COALESCE(NULLIF(u.display_name, ''), u.username),
  COALESCE(u.email, ''),
  COALESCE(ep.department, ''),
  COALESCE(NULLIF(u.status, ''), 'active'),
  COALESCE(NULLIF(u.source, ''), 'jclaw'),
  COALESCE(string_agg(DISTINCT r.key, ',' ORDER BY r.key) FILTER (WHERE r.key IS NOT NULL), '')
FROM users u
JOIN employee_profiles ep ON ep.user_id = u.id
LEFT JOIN user_roles ur ON ur.user_id = u.id
LEFT JOIN roles r ON r.id = ur.role_id
WHERE COALESCE(u.status, 'active') <> 'deleted'
  AND u.principal_type = 'employee'
  AND ep.directory_visible
  AND u.username NOT LIKE '\_%' ESCAPE '\'
GROUP BY u.id, u.username, u.display_name, u.email, ep.department, u.status, u.source
ORDER BY lower(u.username)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := []authzUserListItem{}
	for rows.Next() {
		var item authzUserListItem
		var rolesText string
		if err := rows.Scan(&item.Username, &item.DisplayName, &item.Email, &item.Department, &item.Status, &item.Source, &rolesText); err != nil {
			return nil, err
		}
		item.Username = normalizeUsername(item.Username)
		item.Roles = splitAuthzCSV(rolesText)
		item.Roles = singleAuthzRoleList(item.Roles)
		if len(item.Roles) > 0 {
			item.Role = item.Roles[0]
		}
		users = append(users, item)
	}
	return users, rows.Err()
}

func (s *Service) listFileAuthzUsers() ([]authzUserListItem, error) {
	repo := NewEmployeeFileRepository(s.config.EmployeesFile)
	employees, err := repo.load()
	if err != nil {
		return nil, err
	}
	users := make([]authzUserListItem, 0, len(employees))
	for username, record := range employees {
		username = normalizeUsername(username)
		if username == "" || strings.HasPrefix(username, "_") || record == nil {
			continue
		}
		role := normalizeUsername(record.stringValue("role"))
		roles := []string(nil)
		if role != "" {
			roles = []string{role}
		}
		status := "active"
		if record.boolValue("active") == false {
			status = "disabled"
		}
		users = append(users, authzUserListItem{
			Username:    username,
			DisplayName: firstNonEmpty(record.stringValue("display_name"), record.stringValue("nickname"), username),
			Email:       record.stringValue("email"),
			Department:  record.stringValue("department"),
			Role:        role,
			Roles:       roles,
			Status:      status,
			Source:      "employees-file",
		})
	}
	return users, nil
}

func splitAuthzCSV(value string) []string {
	items := strings.Split(value, ",")
	out := []string{}
	for _, item := range items {
		item = normalizeUsername(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return uniqueStrings(out)
}

func (s *Service) updateEmployeeAuthzRoles(ctx context.Context, username string, roles []string) ([]string, bool, error) {
	username = normalizeUsername(username)
	if username == "" {
		return nil, false, nil
	}
	roles = uniqueStrings(roles)
	if len(roles) == 0 {
		return nil, false, errors.New("at least one role required")
	}
	if len(roles) > 1 {
		return nil, false, errors.New("only one role can be assigned to an account")
	}
	if s.db != nil {
		previousRoles, found, err := s.replaceSQLAuthzUserRoles(ctx, username, roles)
		if err != nil || found {
			return previousRoles, found, err
		}
	}
	if s.config.EmployeesFile != "" {
		if len(roles) != 1 {
			return nil, false, errors.New("file-backed authz supports exactly one role")
		}
		if _, ok := authzMutableRoles[roles[0]]; !ok {
			return nil, false, errors.New("unsupported role in file-backed authz")
		}
		previousRole, found, err := s.updateFileEmployeeAuthzRole(username, roles[0])
		return nonEmptyStringList(previousRole), found, err
	}
	return nil, false, nil
}

func (s *Service) updateFileEmployeeAuthzRole(username string, role string) (string, bool, error) {
	repo := NewEmployeeFileRepository(s.config.EmployeesFile)
	employees, err := repo.load()
	if err != nil {
		return "", false, err
	}
	current, ok := employees[username]
	if !ok || current == nil {
		return "", false, nil
	}
	previousRole := normalizeUsername(firstNonEmpty(current.stringValue("role"), "member"))
	next := cloneEmployeeRecord(current)
	applyAuthzRoleToEmployee(next, role)
	next["username"] = username
	employees[username] = next
	if err := saveEmployeeFile(s.config.EmployeesFile, employees); err != nil {
		return "", false, err
	}
	return previousRole, true, nil
}

func (s *Service) replaceSQLAuthzUserRoles(ctx context.Context, username string, roles []string) ([]string, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	var userID string
	err = tx.QueryRowContext(ctx, `
SELECT u.id::text
FROM users u
JOIN employee_profiles ep ON ep.user_id = u.id
WHERE lower(u.username) = lower($1)
  AND u.principal_type = 'employee'
  AND ep.directory_visible
LIMIT 1`, username).Scan(&userID)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	previousRoles, err := sqlUserRoles(ctx, tx, userID)
	if err != nil {
		return nil, false, err
	}
	if len(previousRoles) == 0 {
		previousRoles = []string{"member"}
	}
	roles = uniqueStrings(roles)
	if err := validateAuthzRoleKeys(ctx, tx, roles); err != nil {
		return nil, false, err
	}

	_, err = tx.ExecContext(ctx, `DELETE FROM user_roles WHERE user_id = $1::uuid`, userID)
	if err != nil {
		return nil, false, err
	}
	for _, role := range roles {
		_, err = tx.ExecContext(ctx, `
	INSERT INTO user_roles (user_id, role_id)
	SELECT $1::uuid, id
	FROM roles
	WHERE key = $2
	ON CONFLICT (user_id, role_id) DO NOTHING`, userID, role)
		if err != nil {
			return nil, false, err
		}
	}

	primaryRole := firstNonEmpty(firstBusinessRole(roles), roles[0])
	active := primaryRole != "bot"
	status := "active"
	if !active {
		status = "disabled"
	}
	_, err = tx.ExecContext(ctx, `
UPDATE users
SET status = CASE WHEN users.status = 'disabled' THEN 'disabled' ELSE $2 END,
    metadata = metadata - 'role' - 'can_create_tasks' - 'can_assign_to_all' - 'receives_tasks',
    updated_at = now()
	WHERE id = $1`, userID, status)
	if err != nil {
		return nil, false, err
	}
	_, err = tx.ExecContext(ctx, `
	INSERT INTO employee_profiles (user_id, active, profile)
	VALUES ($1, $2, '{}'::jsonb)
	ON CONFLICT (user_id) DO UPDATE SET
	  profile = employee_profiles.profile - 'role' - 'can_create_tasks' - 'can_assign_to_all' - 'receives_tasks',
	  updated_at = now()`, userID, active)
	if err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	platformauthz.InvalidateSummaryCache()
	return previousRoles, true, nil
}

func (s *Service) replaceSQLAuthzUserPermissionOverrides(ctx context.Context, username string, grants []string, denies []string, actor string) (bool, error) {
	username = normalizeUsername(username)
	if username == "" {
		return false, nil
	}
	grants = uniqueStrings(grants)
	denies = uniqueStrings(denies)
	if overlap := firstOverlap(grants, denies); overlap != "" {
		return false, fmt.Errorf("permission cannot be both grant and deny: %s", overlap)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var userID string
	err = tx.QueryRowContext(ctx, `
SELECT u.id::text
FROM users u
JOIN employee_profiles ep ON ep.user_id = u.id
WHERE lower(u.username) = lower($1)
  AND u.principal_type = 'employee'
  AND ep.directory_visible
LIMIT 1`, username).Scan(&userID)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := validateAuthzPermissionKeys(ctx, tx, append(append([]string{}, grants...), denies...)); err != nil {
		return false, err
	}
	actorID := ""
	actor = normalizeUsername(actor)
	if actor != "" {
		_ = tx.QueryRowContext(ctx, `
SELECT u.id::text
FROM users u
JOIN employee_profiles ep ON ep.user_id = u.id
WHERE lower(u.username) = lower($1)
  AND u.principal_type = 'employee'
  AND ep.directory_visible
LIMIT 1`, actor).Scan(&actorID)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_permission_overrides WHERE user_id = $1::uuid`, userID); err != nil {
		return false, err
	}
	for _, permission := range grants {
		if err := insertSQLAuthzUserPermissionOverride(ctx, tx, userID, permission, "grant", actorID); err != nil {
			return false, err
		}
	}
	for _, permission := range denies {
		if err := insertSQLAuthzUserPermissionOverride(ctx, tx, userID, permission, "deny", actorID); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	platformauthz.InvalidateSummaryCache()
	return true, nil
}

func insertSQLAuthzUserPermissionOverride(ctx context.Context, tx *sql.Tx, userID string, permission string, effect string, actorID string) error {
	_, err := tx.ExecContext(ctx, `
INSERT INTO user_permission_overrides (user_id, permission_id, effect, updated_by, updated_at)
SELECT $1::uuid, p.id, $3, NULLIF($4, '')::uuid, now()
FROM permissions p
WHERE p.key = $2
ON CONFLICT (user_id, permission_id) DO UPDATE SET
  effect = EXCLUDED.effect,
  updated_by = EXCLUDED.updated_by,
  updated_at = now()`, userID, permission, effect, actorID)
	return err
}

func (s *Service) sqlUserExists(ctx context.Context, username string) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, `
SELECT EXISTS (
  SELECT 1
  FROM users u
  JOIN employee_profiles ep ON ep.user_id = u.id
  WHERE lower(u.username) = lower($1)
    AND u.principal_type = 'employee'
    AND ep.directory_visible
)`, username).Scan(&exists)
	return exists, err
}

func authzSummaryFromSessionInfo(info SessionInfo) AuthzSummary {
	username := normalizeUsername(info.Username)
	if username == "" {
		return AuthzSummary{Authenticated: false}
	}
	roles := normalizeAuthzRoles(info)
	isAdmin := info.IsAdmin || containsRole(roles, "system_admin")
	permissions := platformauthz.DefaultPermissionsForRoles(roles)
	if isAdmin {
		permissions = append(permissions, platformauthz.DefaultPermissionsForRole("super_admin")...)
	}
	permissions = uniqueStrings(permissions)
	orgScope := orgScopeSummaryFromInfo(info, roles, permissions, nil, nil, nil)
	scopedInfo := info
	scopedInfo.ScopeUsernames = orgScope.ScopeUsernames
	scopedInfo.ManagedUsernames = orgScope.ManagedUsernames
	scopedInfo.TeamUsernames = orgScope.TeamUsernames
	canCreateTasks, canAssignToAll, allowedAssignees := authzTaskCapabilities(scopedInfo, username, permissions, nil)
	return AuthzSummary{
		Authenticated:                true,
		Username:                     username,
		Roles:                        roles,
		Permissions:                  permissions,
		PermissionGroups:             platformauthz.GroupPermissions(permissions),
		CanViewTeam:                  orgScope.CanViewTeam,
		CanCreateTasks:               canCreateTasks,
		CanAssignToAll:               canAssignToAll,
		AllowedAssignees:             allowedAssignees,
		OrgScope:                     &orgScope,
		ScopeMode:                    orgScope.Mode,
		ScopeUsernames:               orgScope.ScopeUsernames,
		TeamUsernames:                orgScope.TeamUsernames,
		PeopleScopeUsernames:         orgScope.PeopleScopeUsernames,
		ManagedUsernames:             orgScope.ManagedUsernames,
		DirectReports:                orgScope.DirectReports,
		DepartmentScopeUsernames:     orgScope.DepartmentScopeUsernames,
		DepartmentTreeScopeUsernames: orgScope.DepartmentTreeScopeUsernames,
		Source:                       "go-authz",
	}
}

func dbMissingUserSummary(info SessionInfo, payload SessionPayload) AuthzSummary {
	username := normalizeUsername(firstNonEmpty(info.Username, payload.Username))
	if username == "" {
		return AuthzSummary{Authenticated: false}
	}
	info.Username = username
	info.Roles = nil
	info.IsAdmin = false
	info.IsBoss = false
	info.CanManageTeam = false
	info.CanManagePeople = false
	info.CanCreateTasks = false
	info.CanAssignToAll = false
	info.DirectReports = nil
	info.ScopeUsernames = nil
	info.TeamUsernames = nil
	info.PeopleScopeUsernames = nil
	info.ManagedUsernames = nil
	info.AllowedAssignees = nil
	orgScope := orgScopeSummaryFromInfo(info, nil, nil, nil, nil, nil)
	return AuthzSummary{
		Authenticated:                true,
		Username:                     username,
		Roles:                        []string{},
		Permissions:                  []string{},
		PermissionGroups:             []platformauthz.PermissionGroup{},
		CanViewTeam:                  false,
		CanCreateTasks:               false,
		CanAssignToAll:               false,
		AllowedAssignees:             []string{},
		OrgScope:                     &orgScope,
		ScopeMode:                    orgScope.Mode,
		ScopeUsernames:               orgScope.ScopeUsernames,
		TeamUsernames:                orgScope.TeamUsernames,
		PeopleScopeUsernames:         orgScope.PeopleScopeUsernames,
		ManagedUsernames:             orgScope.ManagedUsernames,
		DirectReports:                orgScope.DirectReports,
		DepartmentScopeUsernames:     orgScope.DepartmentScopeUsernames,
		DepartmentTreeScopeUsernames: orgScope.DepartmentTreeScopeUsernames,
		Source:                       "db-rbac-user-missing",
	}
}

func orgScopeSummaryFromInfo(info SessionInfo, roles []string, permissions []string, activeUsers []string, departmentUsers []string, departmentTreeUsers []string) OrgScopeSummary {
	username := normalizeUsername(info.Username)
	activeUsers = uniqueSessionUsernames(activeUsers...)
	if len(activeUsers) == 0 && len(info.ScopeUsernames) > 0 {
		activeUsers = uniqueSessionUsernames(info.ScopeUsernames...)
	}
	if len(activeUsers) == 0 && username != "" {
		activeUsers = []string{username}
	}
	directReports := uniqueSessionUsernames(info.DirectReports...)
	managedUsernames := uniqueSessionUsernames(info.ManagedUsernames...)
	if len(managedUsernames) == 0 {
		managedUsernames = uniqueSessionUsernames(info.TeamUsernames...)
	}
	if len(managedUsernames) == 0 {
		managedUsernames = directReports
	}
	departmentUsers = uniqueSessionUsernames(departmentUsers...)
	departmentTreeUsers = uniqueSessionUsernames(departmentTreeUsers...)
	canManageAll := containsRole(roles, "super_admin") ||
		containsRole(roles, "system_admin") ||
		isBossRole(firstBusinessRole(roles)) ||
		hasAnyPermission(permissions,
			"worker.task.assign_all",
			"worker.task.manage_all",
			"tasks.assign.all",
			"tasks.manage.all",
			"people.write",
			"people.employee.write",
			"people.department.write",
			"admin.system.write",
		)
	canManageTeam := hasAnyPermission(permissions,
		"worker.task.assign_team",
		"tasks.assign.direct_reports",
		"worker.task.manage_team",
	) || len(managedUsernames) > 0 || len(directReports) > 0
	canViewTeam := canManageAll || canManageTeam || hasAnyPermission(permissions,
		"worker.team.view",
	)
	canManageDepartment := canManageAll || hasAnyPermission(permissions,
		"people.department.read",
		"people.department.write",
	) && len(departmentTreeUsers) > 0
	mode := "self"
	scopeUsernames := []string{}
	switch {
	case canManageAll:
		mode = "all"
		scopeUsernames = activeUsers
	case canManageTeam:
		mode = "direct_reports"
		scopeUsernames = uniqueSessionUsernames(append([]string{username}, managedUsernames...)...)
	case canManageDepartment:
		mode = "department_tree"
		scopeUsernames = uniqueSessionUsernames(append([]string{username}, departmentTreeUsers...)...)
	default:
		if username != "" {
			scopeUsernames = []string{username}
		}
	}
	if len(scopeUsernames) == 0 && username != "" {
		scopeUsernames = []string{username}
	}
	visibleDepartmentUsers := []string{}
	visibleDepartmentTreeUsers := []string{}
	if canManageDepartment {
		visibleDepartmentUsers = departmentUsers
		visibleDepartmentTreeUsers = departmentTreeUsers
	}
	teamUsernames := withoutUsername(scopeUsernames, username)
	return OrgScopeSummary{
		Mode:                         mode,
		Username:                     username,
		Department:                   strings.TrimSpace(info.Department),
		ScopeUsernames:               uniqueSessionUsernames(scopeUsernames...),
		PeopleScopeUsernames:         uniqueSessionUsernames(scopeUsernames...),
		TeamUsernames:                teamUsernames,
		ManagedUsernames:             teamUsernames,
		DirectReports:                directReports,
		DepartmentScopeUsernames:     visibleDepartmentUsers,
		DepartmentTreeScopeUsernames: visibleDepartmentTreeUsers,
		CanManageAll:                 canManageAll,
		CanViewTeam:                  canViewTeam,
		CanManageTeam:                canManageTeam,
		CanManageDepartment:          canManageDepartment,
	}
}

func authzTaskCapabilities(info SessionInfo, username string, permissions []string, allAssignees []string) (bool, bool, []string) {
	username = normalizeUsername(username)
	canCreateTasks := hasAnyPermission(permissions, "worker.task.create", "tasks.create")
	canAssignToAll := hasAnyPermission(permissions, "worker.task.assign_all", "tasks.assign.all")
	allowedAssignees := uniqueStrings(info.AllowedAssignees)
	if canAssignToAll {
		if len(allAssignees) > 0 {
			allowedAssignees = uniqueStrings(allAssignees)
		}
	} else if canCreateTasks && len(allowedAssignees) == 0 {
		if hasAnyPermission(permissions, "worker.task.assign_team", "tasks.assign.direct_reports") && len(info.ScopeUsernames) > 0 {
			allowedAssignees = uniqueStrings(info.ScopeUsernames)
		} else if username != "" {
			allowedAssignees = []string{username}
		}
	} else if !canCreateTasks {
		allowedAssignees = []string{}
	}
	return canCreateTasks, canAssignToAll, allowedAssignees
}

func explainAuthzCheck(summary AuthzSummary, permission string) AuthzCheckResult {
	permission = strings.TrimSpace(permission)
	if permission == "" {
		return AuthzCheckResult{Allowed: false, Reason: "permission required", MatchedRoles: []string{}, Source: "go-authz"}
	}
	allowed := authzHasPermission(summary, permission)
	matchedRoles := []string{}
	if allowed {
		if permission == "auth.session.read" {
			matchedRoles = append(matchedRoles, "authenticated")
		} else if role := firstRole(summary.Roles); role != "" {
			matchedRoles = append(matchedRoles, role)
		}
		if containsRole(summary.Roles, "system_admin") {
			matchedRoles = append([]string{"system_admin"}, matchedRoles...)
		}
	}
	reason := "denied by current authz summary"
	if allowed {
		reason = "granted by current authz summary"
		if len(matchedRoles) > 0 {
			reason = "granted by " + matchedRoles[0]
		}
	}
	return AuthzCheckResult{Allowed: allowed, Reason: reason, MatchedRoles: matchedRoles, Source: "go-authz"}
}

func authzHasPermission(summary AuthzSummary, permission string) bool {
	return containsString(summary.Permissions, strings.TrimSpace(permission))
}

func authzSummaryFromEmployeeRecord(username string, employee EmployeeRecord) AuthzSummary {
	info := mergeSessionInfo(SessionInfo{
		DisplayName:      employee.stringValue("display_name"),
		Department:       employee.stringValue("department"),
		TaskRole:         firstNonEmpty(employee.stringValue("role"), "member"),
		DirectReports:    employee.stringSlice("direct_reports"),
		AllowedAssignees: employee.stringSlice("allowed_assignees"),
	}, SessionPayload{Username: username})
	if info.IsAdmin || isBossRole(info.TaskRole) {
		info.CanCreateTasks = true
		info.CanAssignToAll = true
	}
	return authzSummaryFromSessionInfo(info)
}

func viewerScopeMode(info SessionInfo) string {
	if info.IsBoss {
		return "all"
	}
	if info.CanManageTeam {
		return "managed"
	}
	return "self"
}

func normalizeAuthzRoles(info SessionInfo) []string {
	roles := uniqueStrings(info.Roles)
	if len(roles) == 0 && info.TaskRole != "" && info.TaskRole != "unknown" {
		roles = []string{info.TaskRole}
	}
	if len(roles) == 0 {
		roles = []string{"member"}
	}
	return roles
}

func uniqueStrings(values []string) []string {
	seen := map[string]struct{}{}
	out := []string{}
	for _, value := range values {
		value = normalizeUsername(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func containsString(values []string, target string) bool {
	target = strings.TrimSpace(target)
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func hasAnyPermission(values []string, targets ...string) bool {
	for _, target := range targets {
		if containsString(values, target) {
			return true
		}
	}
	return false
}

func containsRole(values []string, target string) bool {
	target = normalizeUsername(target)
	for _, value := range values {
		if normalizeUsername(value) == target {
			return true
		}
	}
	return false
}

func firstRole(values []string) string {
	for _, value := range values {
		value = normalizeUsername(value)
		if value != "" && value != "system_user" {
			return value
		}
	}
	if len(values) > 0 {
		return normalizeUsername(values[0])
	}
	return ""
}

func firstBusinessRole(values []string) string {
	for _, value := range values {
		value = normalizeUsername(value)
		if value != "" && value != "system_user" && value != "system_admin" {
			return value
		}
	}
	return ""
}

func mergeBusinessRole(systemRoles, employeeRole string) string {
	business := firstNonEmpty(normalizeUsername(employeeRole), "member")
	return strings.Join(uniqueStrings(append(splitRoles(systemRoles), business)), " ")
}

func isBossTitleRole(role string) bool {
	switch normalizeUsername(role) {
	case "boss", "ceo":
		return true
	default:
		return false
	}
}

func isBossRole(role string) bool {
	switch normalizeUsername(role) {
	case "super_admin", "boss", "ceo":
		return true
	default:
		return false
	}
}

func parseAuthzRoleWriteBody(body map[string]any, keyRequired bool) (platformauthz.Role, []string, bool, string) {
	key, errorText := normalizeAuthzRoleKey(stringFromAny(body["key"]))
	if errorText != "" {
		if keyRequired {
			return platformauthz.Role{}, nil, false, errorText
		}
		return platformauthz.Role{}, nil, false, "role key required"
	}
	name := strings.TrimSpace(stringFromAny(body["name"]))
	description := strings.TrimSpace(stringFromAny(body["description"]))
	permissionsSet := false
	permissions := []string{}
	if value, ok := body["permissions"]; ok {
		permissionsSet = true
		normalized, errorText := normalizeAuthzPermissionKeys(stringListFromAny(value))
		if errorText != "" {
			return platformauthz.Role{}, nil, false, errorText
		}
		permissions = normalized
	}
	return platformauthz.Role{
		Key:         key,
		Name:        firstNonEmpty(name, key),
		Description: description,
	}, permissions, permissionsSet, ""
}

func parseAuthzPermissionsBody(body map[string]any) ([]string, string) {
	values, ok := body["permissions"]
	if !ok {
		return nil, "permissions required"
	}
	return normalizeAuthzPermissionKeys(stringListFromAny(values))
}

func normalizeAuthzRoleKey(value string) (string, string) {
	value = normalizeUsername(value)
	if value == "" {
		return "", "role key required"
	}
	if value == "system_admin" || value == "system_user" {
		return "", "Mattermost roles are not JClaw business roles"
	}
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '_' || r == '-' || r == '.' || r == ':':
		default:
			return "", "role key must use lowercase letters, digits, dot, colon, underscore or dash"
		}
	}
	return value, ""
}

func normalizeAuthzPermissionKeys(values []string) ([]string, string) {
	out := []string{}
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" {
			continue
		}
		for _, r := range value {
			switch {
			case r >= 'a' && r <= 'z':
			case r >= '0' && r <= '9':
			case r == '_' || r == '-' || r == '.':
			default:
				return nil, "permission key must use lowercase letters, digits, dot, underscore or dash"
			}
		}
		out = append(out, value)
	}
	return uniqueStrings(out), ""
}

func parseAuthzUserRolesMutationBody(body map[string]any) ([]string, string) {
	rawRoles := []string{}
	if values, ok := body["roles"]; ok {
		rawRoles = append(rawRoles, stringListFromAny(values)...)
	} else if value, ok := body["role"]; ok {
		rawRoles = append(rawRoles, stringFromAny(value))
	}
	roles := []string{}
	for _, raw := range rawRoles {
		role, errorText := normalizeAuthzRoleKey(raw)
		if errorText != "" {
			return nil, errorText
		}
		roles = append(roles, role)
	}
	roles = uniqueStrings(roles)
	if len(roles) > 1 {
		return nil, "only one role can be assigned to an account"
	}
	if len(roles) == 0 {
		return nil, "at least one role required"
	}
	return roles, ""
}

func singleAuthzRoleList(roles []string) []string {
	seen := map[string]bool{}
	for _, role := range roles {
		role = normalizeUsername(role)
		if role != "" {
			seen[role] = true
		}
	}
	for _, role := range []string{"super_admin", "boss", "ceo", "manager", "member", "bot"} {
		if seen[role] {
			return []string{role}
		}
	}
	for role := range seen {
		return []string{role}
	}
	return []string{}
}

func parseAuthzUserPermissionOverridesBody(body map[string]any) ([]string, []string, string) {
	grants, grantError := normalizeAuthzPermissionKeys(stringListFromAny(firstPresentAny(body, "direct_grants", "grants", "grant")))
	if grantError != "" {
		return nil, nil, grantError
	}
	denies, denyError := normalizeAuthzPermissionKeys(stringListFromAny(firstPresentAny(body, "direct_denies", "denies", "deny")))
	if denyError != "" {
		return nil, nil, denyError
	}
	if overlap := firstOverlap(grants, denies); overlap != "" {
		return nil, nil, "permission cannot be both grant and deny: " + overlap
	}
	return grants, denies, ""
}

func firstPresentAny(body map[string]any, keys ...string) any {
	for _, key := range keys {
		if value, ok := body[key]; ok {
			return value
		}
	}
	return nil
}

func firstOverlap(left []string, right []string) string {
	set := map[string]struct{}{}
	for _, value := range left {
		value = normalizeUsername(value)
		if value != "" {
			set[value] = struct{}{}
		}
	}
	for _, value := range right {
		value = normalizeUsername(value)
		if _, ok := set[value]; ok {
			return value
		}
	}
	return ""
}

func stringListFromAny(value any) []string {
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			out = append(out, stringFromAny(item))
		}
		return out
	case string:
		return []string{typed}
	default:
		return nil
	}
}

func nonEmptyStringList(value string) []string {
	value = normalizeUsername(value)
	if value == "" {
		return []string{}
	}
	return []string{value}
}

func decodePathSegment(value string) string {
	decoded, err := url.PathUnescape(value)
	if err != nil {
		return value
	}
	return decoded
}

func cloneEmployeeRecord(record EmployeeRecord) EmployeeRecord {
	if record == nil {
		return nil
	}
	out := make(EmployeeRecord, len(record))
	for key, value := range record {
		out[key] = value
	}
	return out
}

func authzRoleEmployeePatch(role string) EmployeeRecord {
	patch := EmployeeRecord{"role": role}
	switch role {
	case "super_admin", "boss", "ceo":
		patch["active"] = true
		patch["can_create_tasks"] = true
		patch["can_assign_to_all"] = true
	case "manager":
		patch["active"] = true
		patch["can_create_tasks"] = true
		patch["can_assign_to_all"] = false
	case "bot":
		patch["active"] = false
		patch["receives_tasks"] = false
	default:
		patch["active"] = true
	}
	return patch
}

func applyAuthzRoleToEmployee(record EmployeeRecord, role string) {
	if record == nil {
		return
	}
	record["role"] = role
	switch role {
	case "super_admin", "boss", "ceo":
		record["active"] = true
		record["can_create_tasks"] = true
		record["can_assign_to_all"] = true
	case "manager":
		record["active"] = true
		record["can_create_tasks"] = true
		record["can_assign_to_all"] = false
	case "member":
		record["active"] = true
		delete(record, "can_create_tasks")
		delete(record, "can_assign_to_all")
	case "bot":
		record["active"] = false
		delete(record, "can_create_tasks")
		delete(record, "can_assign_to_all")
		record["receives_tasks"] = false
	}
}

func saveEmployeeFile(path string, employees map[string]EmployeeRecord) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(employees, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return os.WriteFile(path, body, 0o600)
}

func sqlUserRoles(ctx context.Context, tx *sql.Tx, userID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `
	SELECT r.key
	FROM user_roles ur
	JOIN roles r ON r.id = ur.role_id
	WHERE ur.user_id = $1
	ORDER BY r.key`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	roles := []string{}
	for rows.Next() {
		var role string
		if err := rows.Scan(&role); err != nil {
			return nil, err
		}
		roles = append(roles, role)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return singleAuthzRoleList(roles), nil
}

func (s *Service) recordAuthzRoleAudit(ctx context.Context, actor string, username string, previousRoles []string, roles []string, note string) error {
	metadata := map[string]any{
		"previous_role":  firstBusinessRole(previousRoles),
		"previous_roles": previousRoles,
		"new_role":       firstBusinessRole(roles),
		"new_roles":      roles,
		"note_present":   strings.TrimSpace(note) != "",
	}
	if s.db != nil {
		if err := s.recordSQLAuthzAudit(ctx, actor, username, note, metadata); err == nil {
			return nil
		}
	}
	if s.config.AuditFile != "" {
		return appendAuthzAuditFile(s.config.AuditFile, map[string]any{
			"actor":         actor,
			"action":        "permission.roles.updated",
			"resource_type": "principal",
			"resource_id":   username,
			"reason":        note,
			"metadata":      metadata,
			"created_at":    time.Now().UTC().Format(time.RFC3339),
		})
	}
	return nil
}

func (s *Service) recordSQLAuthzAudit(ctx context.Context, actor string, username string, note string, metadata map[string]any) error {
	var actorID any
	actor = normalizeUsername(actor)
	if actor != "" && actor != "unknown" {
		var id string
		if err := s.db.QueryRowContext(ctx, `SELECT id::text FROM users WHERE lower(username) = lower($1) LIMIT 1`, actor).Scan(&id); err == nil {
			actorID = id
		}
	}
	body, _ := json.Marshal(metadata)
	_, err := s.db.ExecContext(ctx, `
INSERT INTO audit_events (actor_user_id, action, target_type, target_id, reason, metadata, created_at)
VALUES ($1, 'permission.roles.updated', 'principal', $2, $3, $4::jsonb, now())`,
		actorID,
		username,
		strings.TrimSpace(note),
		string(body),
	)
	return err
}

func appendAuthzAuditFile(path string, event map[string]any) error {
	events := []map[string]any{}
	if body, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(body))) > 0 {
		_ = json.Unmarshal(body, &events)
	}
	if event["id"] == nil {
		event["id"] = "audit-" + strings.ReplaceAll(time.Now().UTC().Format("20060102-150405.000000000"), ".", "-")
	}
	events = append(events, event)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(events, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return os.WriteFile(path, body, 0o600)
}

func stringFromAny(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	case nil:
		return ""
	default:
		return strings.Trim(strings.TrimSpace(toJSON(typed)), `"`)
	}
}

func nullableString(value any) any {
	if value == nil {
		return nil
	}
	text := strings.TrimSpace(stringFromAny(value))
	if text == "" {
		return nil
	}
	return text
}

func toJSON(value any) string {
	body, _ := json.Marshal(value)
	return string(body)
}

func randomHex(bytesLen int) string {
	buf := make([]byte, bytesLen)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	return hex.EncodeToString(buf)
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func firstEnvValue(keys ...string) string {
	for _, key := range keys {
		if value := os.Getenv(key); value != "" {
			return value
		}
	}
	return ""
}

func sessionTTLFromEnv() time.Duration {
	raw := firstEnvValue("JCLAW_AUTH_SESSION_TTL_HOURS", "DASHBOARD_SESSION_TTL_HOURS")
	if raw == "" {
		return 12 * time.Hour
	}
	hours, err := strconv.Atoi(raw)
	if err != nil || hours <= 0 {
		return 12 * time.Hour
	}
	return time.Duration(hours) * time.Hour
}

func fileExists(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}
