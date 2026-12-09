package people

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/buildinfo"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

type Config struct {
	Addr               string
	Environment        string
	EmployeesFile      string
	AvatarDir          string
	SessionSecret      string
	VaultKey           string
	VaultKeyFile       string
	MattermostAPIURL   string
	MattermostBotToken string

	MattermostAdminToken string
	MattermostTeamID     string
	ChatURL              string
	InternalEventToken   string
	DatabaseDriver       string
	DatabaseURL          string
}

type Service struct {
	config Config
	store  EmployeeStore
	org    OrgStore
	db     *sql.DB

	boundary *orgboundary.Resolver

	teamClientOverride teamMembershipClient

	groupClientOverride groupMembershipClient

	mmDeactivatorOverride mmAccountDeactivator
	mmDeactivationTimeout time.Duration
	mmDeactivationPoll    time.Duration
}

func ConfigFromEnv() Config {
	harnessDir := firstEnv("JCLAW_PEOPLE_HARNESS_DIR", "JCLAW_HARNESS_DIR")
	employeesFile := env("JCLAW_PEOPLE_EMPLOYEES_FILE", "")
	if employeesFile == "" && harnessDir != "" {
		employeesFile = filepath.Join(harnessDir, "data", "employees.json")
	}
	if employeesFile == "" {
		employeesFile = filepath.Join("data", "employees.json")
	}
	dbConfig := database.ConfigFromEnv()
	return Config{
		Addr:                 env("JCLAW_PEOPLE_ADDR", ":3465"),
		Environment:          firstNonEmpty(firstEnv("JCLAW_ENV", "APP_ENV", "ENVIRONMENT"), "development"),
		EmployeesFile:        employeesFile,
		AvatarDir:            env("JCLAW_PEOPLE_AVATAR_DIR", filepath.Join(filepath.Dir(employeesFile), "avatars")),
		SessionSecret:        firstEnv("JCLAW_PEOPLE_SESSION_SECRET", "JCLAW_AUTH_SESSION_SECRET", "DASHBOARD_SESSION_SECRET"),
		VaultKey:             firstEnv("JCLAW_VAULT_KEY", "JCLAW_PEOPLE_VAULT_KEY"),
		VaultKeyFile:         firstNonEmpty(firstEnv("JCLAW_PEOPLE_VAULT_KEY_FILE", "JCLAW_AUTH_VAULT_KEY_FILE"), peopleDefaultVaultKeyFile(harnessDir)),
		MattermostAPIURL:     firstEnv("JCLAW_PEOPLE_MATTERMOST_API_URL", "JCLAW_MM_API_URL", "JCLAW_PEOPLE_MATTERMOST_URL", "JCLAW_MM_URL"),
		MattermostBotToken:   firstEnv("JCLAW_PEOPLE_MATTERMOST_BOT_TOKEN", "MATTERMOST_BOT_TOKEN", "JCLAW_BOT_TOKEN", "MM_TOKEN"),
		MattermostAdminToken: firstEnv("JCLAW_PEOPLE_MATTERMOST_ADMIN_TOKEN", "JCLAW_MM_ADMIN_TOKEN"),
		MattermostTeamID:     firstEnv("JCLAW_PEOPLE_MATTERMOST_TEAM_ID", "JCLAW_MM_TEAM_ID", "MM_TEAM_ID"),
		ChatURL:              firstNonEmpty(firstEnv("JCLAW_PEOPLE_CHAT_URL", "JCLAW_CHAT_URL", "CHAT_URL"), "http://127.0.0.1:3464"),
		InternalEventToken:   firstEnv("JCLAW_INTERNAL_EVENT_TOKEN", "JCLAW_CALLS_BRIDGE_SHARED_TOKEN", "CALLS_BRIDGE_SHARED_TOKEN", "CHAT_TOKEN"),
		DatabaseDriver:       dbConfig.Driver,
		DatabaseURL:          dbConfig.URL,
	}
}

func New(config Config) (*Service, error) {
	if err := config.ValidateRuntimeConfig(); err != nil {
		return nil, err
	}
	if config.AvatarDir == "" {
		if config.EmployeesFile != "" {
			config.AvatarDir = filepath.Join(filepath.Dir(config.EmployeesFile), "avatars")
		} else {
			config.AvatarDir = filepath.Join("data", "avatars")
		}
	}
	var err error
	var db *sql.DB
	var store EmployeeStore
	var orgStore OrgStore
	if strings.TrimSpace(config.DatabaseURL) != "" {
		dbConfig := database.ConfigFromEnv()
		dbConfig.Driver = firstNonEmpty(config.DatabaseDriver, dbConfig.Driver)
		dbConfig.URL = config.DatabaseURL
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		db, err = database.Open(ctx, dbConfig)
		if err != nil {
			return nil, err
		}
		store = NewSQLEmployeeStore(db)
		orgStore = NewSQLOrgStore(db)
	} else {
		store = NewFileEmployeeStore(config.EmployeesFile)
	}
	return &Service{config: config, store: store, org: orgStore, db: db, boundary: orgboundary.New(db)}, nil
}

func (s *Service) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/readyz", s.handleReady)
	mux.HandleFunc("/.well-known/jclaw-app.json", s.handleManifest)
	peopleAgentCatalog.Mount(mux)
	mux.HandleFunc("/api/agent-actions/people/search", s.handleAgentPeopleSearch)
	mux.HandleFunc("/api/agent-actions/people/display-name", s.handleAgentSetDisplayName)
	mux.HandleFunc("/api/agent-actions/people/avatar", s.handleAgentSetDefaultAvatar)
	mux.HandleFunc("/api/people/compat", s.handleCompat)
	mux.HandleFunc("/api/me/departments", s.handleMyDepartments)
	mux.HandleFunc("/api/me/display-name", s.handleMyDisplayName)
	mux.HandleFunc("/api/me/avatars", s.handleMyAvatars)
	mux.HandleFunc("/api/me/avatar", s.handleMyAvatar)
	mux.HandleFunc("/api/welcome/done", s.handleWelcomeDone)
	mux.HandleFunc("/api/keywords", s.peopleAdminOnly(s.handleKeywords))
	mux.HandleFunc("/api/keywords/rename", s.peopleAdminOnly(s.handleKeywordsRename))
	mux.HandleFunc("/api/keywords/", s.peopleAdminOnly(s.handleKeywordsNested))
	mux.HandleFunc("/api/employees", s.peopleAdminOnly(s.handleEmployeesRoot))
	mux.HandleFunc("/api/employees/", s.peopleAdminOnly(s.handleEmployeesNested))
	mux.HandleFunc("/api/admin/employees", s.peopleAdminOnly(s.handleAdminEmployees))
	mux.HandleFunc("/api/admin/departments", s.peopleAdminOnly(s.handleAdminDepartmentsRoot))
	mux.HandleFunc("/api/admin/departments/", s.peopleAdminOnly(s.handleAdminDepartmentsNested))
	mux.HandleFunc("/api/admin/companies", s.companiesAdminGate(s.handleAdminCompaniesRoot))
	mux.HandleFunc("/api/admin/companies/", s.companiesAdminGate(s.handleAdminCompaniesNested))
	mux.HandleFunc("/api/admin/positions", s.peopleAdminOnly(s.handleAdminPositionsRoot))
	mux.HandleFunc("/api/admin/positions/", s.peopleAdminOnly(s.handleAdminPositionsNested))

	mux.HandleFunc("/api/admin/reset-mm-password", s.peopleAdminOnly(s.handleAdminResetMMPassword))
	mux.HandleFunc("/api/me/reset-mm-password", s.handleMeResetMMPassword)
	return mux
}

func (s *Service) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

func peopleBaseManifest() manifest.Manifest {
	return manifest.Manifest{
		ID:          "jclaw-people",
		Name:        "JClaw People",
		Type:        manifest.TypeAPIService,
		Version:     "0.1.0",
		Description: "People domain facade for employee records, departments and Mattermost account maintenance.",
		Health:      "/healthz",
		Entry:       "/api/people/compat",
		Menus: []manifest.MenuItem{
			{Key: "people.employees", Label: "员工", Path: "/api/employees", Icon: "users", Permission: "people.read", Order: 10, UIPath: "/vue/admin?tab=members", UISection: "staff"},
			{Key: "people.departments", Label: "组织部门", Path: "/api/me/departments", Icon: "building-2", Permission: "people.read", Order: 40, UIPath: "/vue/admin?tab=org", UISection: "staff"},
			{Key: "people.avatars", Label: "头像", Path: "/api/me/avatars", Icon: "circle-user-round", Permission: "people.read", Order: 30, UIPath: "/vue/admin?tab=members", UISection: "staff"},
		},
		Permissions: []manifest.Permission{
			{Key: "people.read", Label: "查看员工"},
			{Key: "people.write", Label: "编辑员工"},
			{Key: "people.employee.read", Label: "查看员工", Description: "查看员工档案和通讯录"},
			{Key: "people.admin", Label: "人员管理"},
		},
		API: manifest.APIContract{OpenAPI: "/openapi.json"},
		Events: manifest.EventContract{
			Publishes: []string{
				"employee.created",
				"employee.updated",
				"employee.offboarded",
			},
			Subscribes: []string{
				"auth.login_succeeded",
				"mattermost.user.updated",
			},
		},
	}
}

func (s *Service) Manifest() manifest.Manifest {
	return peopleAgentCatalog.DecorateManifest(manifest.LoadRuntime(peopleBaseManifest(), "JCLAW_PEOPLE_MANIFEST_FILE"))
}

func (s *Service) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, buildinfo.Annotate(map[string]any{
		"ok":      true,
		"service": "jclaw-people",
		"mode":    "go-people-owned",
	}))
}

func (s *Service) handleManifest(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Manifest())
}

func (s *Service) handleCompat(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"service": "jclaw-people",
		"mode":    "go-people-owned",
		"next": []string{
			"Move Mattermost account sync into a dedicated adapter.",
			"Expose stable people events for auth, worker and chat services.",
		},
	})
}

func (s *Service) handleEmployeesRoot(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		employees, err := s.store.List(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		scope, err := s.requestCompanyScope(r)
		if writePeopleCompanyError(w, err) {
			return
		}
		employees = scope.filterEmployees(employees)
		out := make(map[string]EmployeeRecord, len(employees))
		for username, record := range employees {
			if strings.HasPrefix(username, "_") {
				out[username] = record
				continue
			}
			out[username] = normalizeEmployeeRecordForView(record)
		}
		s.decorateCompanies(r.Context(), out)
		writeJSON(w, http.StatusOK, out)
	case http.MethodPost:
		body, ok := readEmployeeBody(w, r)
		if !ok {
			return
		}
		scope, err := s.requestCompanyScope(r)
		if writePeopleCompanyError(w, err) {
			return
		}
		if writePeopleCompanyError(w, s.ensureEmployeeWriteAllowed(r.Context(), scope, "", body)) {
			return
		}
		if s.employeeAccountRequest(body) || body.stringValue("username") == "" {
			s.handleEmployeeAccountCreate(w, r, body)
			return
		}
		username := body.stringValue("username")
		record, err := s.store.Create(r.Context(), username, body)
		if errors.Is(err, errEmployeeExists) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "employee already exists"})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "username": record.stringValue("username"), "employee": record})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleEmployeesNested(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/employees/")
	if rest == "sync" {
		s.handleEmployeesSync(w, r)
		return
	}
	if rest == "groups/bulk" {
		s.handleBulkGroups(w, r)
		return
	}
	username := normalizeUsername(strings.Trim(rest, "/"))
	if username == "" || strings.Contains(username, "/") {
		http.NotFound(w, r)
		return
	}
	scope, err := s.requestCompanyScope(r)
	if writePeopleCompanyError(w, err) {
		return
	}
	if !scope.allows(username) {
		writePeopleCompanyError(w, ErrCrossCompanyDepartment)
		return
	}
	switch r.Method {
	case http.MethodGet:
		record, ok, err := s.store.Get(r.Context(), username)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "employee not found"})
			return
		}
		view := normalizeEmployeeRecordForView(record)
		s.decorateCompanies(r.Context(), map[string]EmployeeRecord{username: view})

		if syncStatus, err := s.mmDeactivationStatusFor(r.Context(), username); err == nil && syncStatus != nil {
			view["mm_deactivation"] = syncStatus
		}
		writeJSON(w, http.StatusOK, view)
	case http.MethodPut:
		body, ok := readEmployeeBody(w, r)
		if !ok {
			return
		}
		if writePeopleCompanyError(w, s.ensureEmployeeWriteAllowed(r.Context(), scope, username, body)) {
			return
		}

		var companyBefore map[string]string
		if employeeBodyTouchesDepartment(body) {
			s.companyResolver().Invalidate()
			if companies, err := s.companiesOf(r.Context(), []string{username}); err == nil {
				companyBefore = companies
			}
		}
		before, _, _ := s.store.Get(r.Context(), username)
		record, found, err := s.store.Update(r.Context(), username, body)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !found {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "employee not found; sync MM first"})
			return
		}
		activeChanged := before != nil && before.boolValueDefault("active", true) != record.boolValueDefault("active", true)
		var teamPlan *companyTeamPlan
		teamWarning := ""
		groupPlans := []companyGroupPlan{}
		if employeeBodyTouchesDepartment(body) {

			plan, warning := s.reconcileUserTeams(r.Context(), username, record.stringValue("mm_user_id"))
			teamPlan, teamWarning = &plan, warning
			if companyBefore != nil {

				_, groupPlans = s.handleCompanyMoves(r.Context(), companyBefore, false)
			}
		}
		response := map[string]any{
			"ok":               true,
			"username":         username,
			"employee":         record,
			"active_changed":   activeChanged,
			"mm_teams":         teamPlan,
			"mm_team_warning":  teamWarning,
			"mm_groups":        groupPlans,
			"active":           record.boolValueDefault("active", true),
			"lifecycle_action": "unchanged",
		}
		if _, explicit := body["active"]; explicit {
			if record.boolValueDefault("active", true) {
				response["lifecycle_action"] = "reactivated"
				activated, warning := s.activateMattermostUser(r.Context(), record)
				response["mm_activated"] = activated
				if warning != "" {
					response["mm_warning"] = warning
				}
			} else {
				response["lifecycle_action"] = "offboarded"
				deactivated, warning, syncStatus := s.offboardMattermost(r.Context(), record)
				response["mm_deactivated"] = deactivated
				if syncStatus != nil {
					response["mm_deactivation"] = syncStatus
				}
				if warning != "" {
					response["mm_warning"] = warning
				}
			}
			invalidated, warning := s.invalidateChatPeopleCache(r.Context(), username)
			response["contacts_cache_invalidated"] = invalidated
			if warning != "" {
				response["cache_warning"] = warning
			}
		}
		writeJSON(w, http.StatusOK, response)
	case http.MethodDelete:
		before, _, _ := s.store.Get(r.Context(), username)
		record, found, err := s.store.Offboard(r.Context(), username)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !found {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "employee not found"})
			return
		}

		mmDeactivated, mmWarning, mmSyncStatus := s.offboardMattermost(r.Context(), record)
		cacheInvalidated, cacheWarning := s.invalidateChatPeopleCache(r.Context(), username)
		activeChanged := before != nil && before.boolValueDefault("active", true)
		response := map[string]any{"ok": true, "username": username, "active": false, "active_changed": activeChanged, "employee": record, "lifecycle_action": "offboarded", "mm_deactivated": mmDeactivated, "contacts_cache_invalidated": cacheInvalidated}
		if mmSyncStatus != nil {
			response["mm_deactivation"] = mmSyncStatus
		}
		if mmWarning != "" {
			response["mm_warning"] = mmWarning
		}
		if cacheWarning != "" {
			response["cache_warning"] = cacheWarning
		}
		writeJSON(w, http.StatusOK, response)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) activateMattermostUser(ctx context.Context, record EmployeeRecord) (bool, string) {
	if record == nil {
		return false, ""
	}
	mmID := strings.TrimSpace(record.stringValue("mm_user_id"))
	if mmID == "" {
		return false, ""
	}
	client := s.mattermostAdminClient()
	if client == nil {
		return false, ""
	}
	if err := client.Activate(ctx, mmID); err != nil {
		return false, "MM 激活失败:" + err.Error() + "(jclaw 已记 active,可重试复职或在 MM 管理后台手动激活)"
	}

	if _, warning := s.reconcileUserTeams(ctx, record.stringValue("username"), mmID); warning != "" {
		return true, "MM 已激活," + warning
	}
	return true, ""
}

func (s *Service) employeeAccountRequest(body EmployeeRecord) bool {
	return body.stringValue("password") != "" || body.stringValue("team_name") != ""
}

func (s *Service) deactivateMattermostUser(ctx context.Context, record EmployeeRecord) (bool, string) {
	if record == nil {
		return false, ""
	}
	mmID := strings.TrimSpace(record.stringValue("mm_user_id"))
	if mmID == "" {
		return false, ""
	}
	client := s.mattermostAdminClient()
	if client == nil {
		return false, ""
	}
	if err := client.Deactivate(ctx, mmID); err != nil {
		return false, "MM 停用失败:" + err.Error() + "(jclaw 已记 disabled,可在 MM 管理后台手动停用)"
	}
	return true, ""
}

func (s *Service) handleEmployeeAccountCreate(w http.ResponseWriter, r *http.Request, body EmployeeRecord) {
	username := normalizeUsername(body.stringValue("username"))
	email := strings.TrimSpace(body.stringValue("email"))
	password := strings.TrimSpace(body.stringValue("password"))
	displayName := normalizeDisplayName(body.stringValue("display_name"))
	if username == "" || email == "" || password == "" {
		writeEmployeeCreateError(w, username, http.StatusBadRequest, "invalid_input", "username / email / password 必填", nil)
		return
	}
	if !validMattermostUsername(username) {
		writeEmployeeCreateError(w, username, http.StatusBadRequest, "invalid_input", "username 必须 3-22 字符、仅小写英数 . _ -", nil)
		return
	}
	if len(password) < 10 {
		writeEmployeeCreateError(w, username, http.StatusBadRequest, "invalid_input", "密码至少 10 字符（MM 强制）", nil)
		return
	}

	withDepartment := employeeBodyTouchesDepartment(body)
	if withDepartment && s.org != nil && departmentRefGiven(body) {
		if _, specified, err := s.targetDepartmentCompany(r.Context(), body); err != nil {
			writeEmployeeCreateError(w, username, http.StatusInternalServerError, "department_lookup_failed", "部门校验失败", err)
			return
		} else if !specified {
			writeEmployeeCreateError(w, username, http.StatusBadRequest, "invalid_input", "部门不存在", nil)
			return
		}
	}

	createCtx, cancelCreate := context.WithTimeout(r.Context(), peopleMMCreateBudget)
	createdUser, err := s.createMattermostUser(createCtx, username, email, password, displayName)
	cancelCreate()
	if err != nil {
		status, code, message := classifyMattermostCreateError(err)
		writeEmployeeCreateError(w, username, status, code, message, err)
		return
	}
	mmUserID := stringFromAny(createdUser["id"])

	postCtx, cancelPost := context.WithTimeout(context.WithoutCancel(r.Context()), peopleMMPostCreateBudget)
	defer cancelPost()
	var teamJoined any
	teamWarning := ""
	if !withDepartment {
		teamJoined, teamWarning = s.joinMattermostTeam(postCtx, mmUserID)
	}
	patch := EmployeeRecord{
		"username":     username,
		"email":        email,
		"display_name": firstNonEmpty(displayName, username),
		"active":       true,
		"mm_user_id":   mmUserID,
		"source":       "mattermost",
	}
	for _, key := range []string{"department", "department_id", "department_key", "department_ref"} {
		if value, ok := body[key]; ok {
			patch[key] = value
		}
	}
	storeCtx, cancelStore := context.WithTimeout(context.WithoutCancel(r.Context()), peopleLocalStoreBudget)
	defer cancelStore()
	record, err := s.store.Create(storeCtx, username, patch)
	if errors.Is(err, errEmployeeExists) {
		record, _, err = s.store.Update(storeCtx, username, patch)
	}
	if err != nil {
		log.Printf("[people] create employee %s: MM account created but local sync failed: %v", username, err)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"warning": "MM 用户已建，但本地员工同步失败：" + err.Error() + "。可在「员工」tab 点同步重试。",
			"user":    map[string]any{"id": createdUser["id"], "username": username, "email": email},
		})
		return
	}
	var teamPlan *companyTeamPlan
	if withDepartment {
		teamCtx, cancelTeam := context.WithTimeout(context.WithoutCancel(r.Context()), peopleMMPostCreateBudget)
		defer cancelTeam()
		plan, warning := s.reconcileUserTeams(teamCtx, username, mmUserID)
		teamPlan, teamWarning = &plan, warning
		teamJoined = plan.Error == "" && len(plan.Add) > 0
		if plan.Skipped != "" && plan.Error == "" {

			joined, joinWarning := s.joinMattermostTeam(teamCtx, mmUserID)
			teamJoined = joined
			teamWarning = firstNonEmpty(joinWarning, warning)
		}
	}
	response := map[string]any{
		"ok":          true,
		"user":        map[string]any{"id": createdUser["id"], "username": username, "email": email},
		"team_joined": teamJoined,
		"sync":        map[string]any{"source": "go-people", "updated": 1, "employee": record},
	}
	if teamPlan != nil {
		response["mm_teams"] = teamPlan
	}
	if teamWarning != "" {
		response["warning"] = teamWarning
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Service) createMattermostUser(ctx context.Context, username string, email string, password string, displayName string) (map[string]any, error) {
	apiURL := normalizePeopleMattermostAPIURL(s.config.MattermostAPIURL)
	token := s.mattermostAdminToken()
	if apiURL == "" || token == "" {
		return nil, errors.New("Mattermost 创建用户未配置：JCLAW_PEOPLE_MATTERMOST_API_URL/JCLAW_MM_API_URL 和 JCLAW_PEOPLE_MATTERMOST_ADMIN_TOKEN/JCLAW_MM_ADMIN_TOKEN(system_admin token)必填")
	}
	names := strings.Fields(displayName)
	firstName := ""
	lastName := ""
	if len(names) > 0 {
		firstName = names[0]
	}
	if len(names) > 1 {
		lastName = strings.Join(names[1:], " ")
	}

	payload := map[string]any{
		"username":   username,
		"email":      email,
		"password":   password,
		"first_name": firstName,
		"last_name":  lastName,
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL+"/users", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := peopleMattermostHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("MM API err: %w", err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		raw, _ := json.Marshal(out)
		hint := ""
		if res.StatusCode == http.StatusForbidden {
			hint = "\nMattermost token 需要 system_admin 权限才能建用户(配置 JCLAW_PEOPLE_MATTERMOST_ADMIN_TOKEN)。"
		}
		return nil, errors.New("MM 创建用户失败：" + strconv.Itoa(res.StatusCode) + " " + truncatePeopleText(string(raw), 200) + hint)
	}
	return out, nil
}

func (s *Service) joinMattermostTeam(ctx context.Context, userID string) (any, string) {
	apiURL := normalizePeopleMattermostAPIURL(s.config.MattermostAPIURL)
	token := s.mattermostAdminToken()
	teamID := strings.TrimSpace(s.config.MattermostTeamID)
	if apiURL == "" || token == "" || teamID == "" || userID == "" {
		return nil, ""
	}
	payload := map[string]any{"team_id": teamID, "user_id": userID}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL+"/teams/"+url.PathEscape(teamID)+"/members", bytes.NewReader(body))
	if err != nil {
		return false, "MM 用户已建，但加入 team 请求创建失败：" + err.Error()
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := peopleMattermostHTTPClient.Do(req)
	if err != nil {
		return false, "MM 用户已建，但加入 team 失败：" + err.Error()
	}
	defer res.Body.Close()
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return true, ""
	}
	return false, "MM 用户已建，但加入 team 失败：HTTP " + strconv.Itoa(res.StatusCode)
}

func (s *Service) patchMattermostUserName(ctx context.Context, mmUserID string, displayName string) error {
	apiURL := normalizePeopleMattermostAPIURL(s.config.MattermostAPIURL)
	token := s.mattermostAdminToken()
	mmUserID = strings.TrimSpace(mmUserID)
	if apiURL == "" || token == "" {
		return errors.New("Mattermost 改名同步未配置：JCLAW_PEOPLE_MATTERMOST_API_URL/JCLAW_MM_API_URL 和 JCLAW_PEOPLE_MATTERMOST_ADMIN_TOKEN(或 MATTERMOST_BOT_TOKEN)必填")
	}
	if mmUserID == "" {
		return errors.New("缺少 mattermost_user_id，无法同步改名")
	}
	names := strings.Fields(displayName)
	firstName := ""
	lastName := ""
	if len(names) > 0 {
		firstName = names[0]
	}
	if len(names) > 1 {
		lastName = strings.Join(names[1:], " ")
	}
	payload := map[string]any{
		"first_name": firstName,
		"last_name":  lastName,
		"nickname":   displayName,
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, apiURL+"/users/"+url.PathEscape(mmUserID)+"/patch", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := peopleMattermostHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("MM API err: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		raw, _ := json.Marshal(out)
		hint := ""
		if res.StatusCode == http.StatusForbidden {
			hint = "（MM token 需 system_admin / edit_other_users 权限才能改显示名）"
		}
		return errors.New("MM 改名失败：" + strconv.Itoa(res.StatusCode) + " " + truncatePeopleText(string(raw), 200) + hint)
	}
	return nil
}

func truncatePeopleText(value string, limit int) string {
	runes := []rune(strings.TrimSpace(value))
	if limit <= 0 {
		return ""
	}
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit])
}

func (s *Service) handleBulkGroups(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var body struct {
		Usernames []string `json:"usernames"`
		Mode      string   `json:"mode"`
		Groups    []string `json:"groups"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON"})
		return
	}
	usernames := uniqueUsernames(body.Usernames)
	scope, err := s.requestCompanyScope(r)
	if writePeopleCompanyError(w, err) {
		return
	}
	for _, username := range usernames {
		if !scope.allows(username) {
			writePeopleCompanyError(w, ErrCrossCompanyDepartment)
			return
		}
	}
	mode := strings.ToLower(strings.TrimSpace(body.Mode))
	if len(usernames) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "usernames 不能为空"})
		return
	}
	changed, err := s.store.BulkGroups(r.Context(), usernames, mode, body.Groups)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "changed": len(changed), "usernames": changed})
}

func (s *Service) handleAdminEmployees(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	employees, err := s.store.List(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	scope, err := s.requestCompanyScope(r)
	if writePeopleCompanyError(w, err) {
		return
	}
	employees = scope.filterEmployees(employees)
	payload := adminMembersSnapshot(employees)
	if members, ok := payload["members"].([]EmployeeRecord); ok {
		byUsername := make(map[string]EmployeeRecord, len(members))
		for _, member := range members {
			byUsername[normalizeUsername(member.stringValue("username"))] = member
		}
		s.decorateCompanies(r.Context(), byUsername)
	}
	if s.org != nil {
		if departments, err := s.org.ListDepartments(r.Context()); err == nil {
			departments = filterDepartmentsForGuard(departments, scope.guard)
			payload["department_items"] = mapDepartmentRecords(filterActiveDepartments(departments, adminActiveOnlyQuery(r)))
			payload["department_tree"] = buildDepartmentTree(anySliceToMaps(payload["department_items"]))
		}
		if positions, err := s.org.ListPositions(r.Context()); err == nil {
			positions = filterPositionsForQuery(positions, firstOptionalQuery(r, "department_id", "department_key", "department_ref"), adminActiveOnlyQuery(r))
			payload["position_items"] = mapPositionRecords(positions)
		}
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Service) handleAdminDepartmentsRoot(w http.ResponseWriter, r *http.Request) {
	if !s.orgStoreAvailable(w) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		items, err := s.org.ListDepartments(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		guard, err := s.departmentGuard(r)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not resolve company boundary"})
			return
		}
		items = filterDepartmentsForGuard(items, guard)
		items = filterActiveDepartments(items, adminActiveOnlyQuery(r))
		payload := departmentCatalogPayload(items)
		writeJSON(w, http.StatusOK, payload)
	case http.MethodPost:
		body, ok := readEmployeeBody(w, r)
		if !ok {
			return
		}
		input, err := parseDepartmentCreateInput(body)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if input.Guard, err = s.departmentGuard(r); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not resolve company boundary"})
			return
		}
		record, err := s.org.CreateDepartment(r.Context(), input)
		if err != nil {
			departmentWriteError(w, err)
			return
		}
		s.companyResolver().Invalidate()
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "department": departmentRecordToMap(record)})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleAdminDepartmentsNested(w http.ResponseWriter, r *http.Request) {
	if !s.orgStoreAvailable(w) {
		return
	}
	ref := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/admin/departments/"))
	if ref == "" || strings.Contains(ref, "/") {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		record, ok, err := s.org.GetDepartment(r.Context(), ref)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if ok {
			guard, err := s.departmentGuard(r)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not resolve company boundary"})
				return
			}
			ok = guard.allows(record.CompanyID)
		}
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "department not found"})
			return
		}
		writeJSON(w, http.StatusOK, departmentRecordToMap(record))
	case http.MethodPut:
		body, ok := readEmployeeBody(w, r)
		if !ok {
			return
		}
		patch, err := parseDepartmentPatchInput(body)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if patch.Guard, err = s.departmentGuard(r); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not resolve company boundary"})
			return
		}

		var companyBefore map[string]string
		if (patch.CompanyRef != nil || patch.ParentRef != nil) && s.db != nil {
			if current, ok, err := s.org.GetDepartment(r.Context(), ref); err == nil && ok {
				if users, err := s.departmentTreeUsernames(r.Context(), current.ID); err == nil {
					s.companyResolver().Invalidate()
					companyBefore, _ = s.companiesOf(r.Context(), users)
				}
			}
		}
		record, found, err := s.org.UpdateDepartment(r.Context(), ref, patch)
		if err != nil {
			departmentWriteError(w, err)
			return
		}
		s.companyResolver().Invalidate()
		var teamPlans []companyTeamPlan
		groupPlans := []companyGroupPlan{}
		if found && companyBefore != nil {

			teamPlans, groupPlans = s.handleCompanyMoves(r.Context(), companyBefore, true)
		}
		if !found {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "department not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "department": departmentRecordToMap(record), "mm_teams": teamPlans, "mm_groups": groupPlans})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleAdminPositionsRoot(w http.ResponseWriter, r *http.Request) {
	if !s.orgStoreAvailable(w) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		items, err := s.org.ListPositions(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		items = filterPositionsForQuery(items, firstOptionalQuery(r, "department_id", "department_key", "department_ref"), adminActiveOnlyQuery(r))
		writeJSON(w, http.StatusOK, positionCatalogPayload(items))
	case http.MethodPost:
		body, ok := readEmployeeBody(w, r)
		if !ok {
			return
		}
		input, err := parsePositionCreateInput(body)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		record, err := s.org.CreatePosition(r.Context(), input)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "position": positionRecordToMap(record)})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleAdminPositionsNested(w http.ResponseWriter, r *http.Request) {
	if !s.orgStoreAvailable(w) {
		return
	}
	ref := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/admin/positions/"))
	if ref == "" || strings.Contains(ref, "/") {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		record, ok, err := s.org.GetPosition(r.Context(), ref)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "position not found"})
			return
		}
		writeJSON(w, http.StatusOK, positionRecordToMap(record))
	case http.MethodPut:
		body, ok := readEmployeeBody(w, r)
		if !ok {
			return
		}
		patch, err := parsePositionPatchInput(body)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		record, found, err := s.org.UpdatePosition(r.Context(), ref, patch)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if !found {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "position not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "position": positionRecordToMap(record)})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleWelcomeDone(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	current, found, err := s.store.Get(r.Context(), identity.Username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "employee not found（先 sync MM）"})
		return
	}
	if current.boolValue("welcome_done") {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "already": true})
		return
	}
	doneAt := time.Now().UTC().Format(time.RFC3339)
	_, _, err = s.store.Update(r.Context(), identity.Username, EmployeeRecord{
		"welcome_done":    true,
		"welcome_done_at": doneAt,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "welcome_done_at": doneAt})
}

func (s *Service) handleMyDisplayName(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	var body map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": "invalid JSON"})
		return
	}
	resp, failure := s.updateOwnDisplayName(r.Context(), identity.Username, stringFromAny(body["display_name"]))
	if failure != nil {

		status := http.StatusOK
		if failure.kind == displayNameStoreFailed {
			status = http.StatusInternalServerError
		}
		writeJSON(w, status, map[string]any{"error": failure.legacy})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

type displayNameFailureKind int

const (
	displayNameInvalid displayNameFailureKind = iota
	displayNameEmployeeMissing
	displayNameStoreFailed
)

type displayNameFailure struct {
	kind    displayNameFailureKind
	legacy  string
	message string
}

func (s *Service) updateOwnDisplayName(ctx context.Context, username string, raw string) (map[string]any, *displayNameFailure) {
	displayName := normalizeDisplayName(raw)
	if displayName == "" {
		return nil, &displayNameFailure{kind: displayNameInvalid, legacy: "display_name required", message: "新显示名不能为空"}
	}
	if count := len([]rune(displayName)); count < 2 || count > 80 {
		return nil, &displayNameFailure{kind: displayNameInvalid, legacy: "display_name must be 2-80 chars", message: "显示名要 2 到 80 个字"}
	}
	employee, found, err := s.store.Update(ctx, username, EmployeeRecord{"display_name": displayName})
	if err != nil {
		return nil, &displayNameFailure{kind: displayNameStoreFailed, legacy: err.Error(), message: "显示名暂时保存不了，请稍后再试"}
	}
	if !found {
		return nil, &displayNameFailure{kind: displayNameEmployeeMissing, legacy: "employee not found; sync MM first", message: "员工名册里还没有你的档案，请联系管理员同步后再改"}
	}

	resp := map[string]any{
		"ok":           true,
		"username":     username,
		"display_name": displayName,
		"employee":     employee,
	}

	if mmUserID := firstString(stringFromAny(employee["mm_user_id"]), stringFromAny(employee["mm_uid"])); mmUserID != "" {
		syncCtx, cancelSync := context.WithTimeout(context.WithoutCancel(ctx), peopleMMRenameSyncBudget)
		err := s.patchMattermostUserName(syncCtx, mmUserID, displayName)
		cancelSync()
		resp["mm_sync"] = mmSyncStatus(err)
		if err != nil {
			resp["mm_warning"] = err.Error()
		}
	} else {
		resp["mm_sync"] = map[string]any{"status": "skipped"}
	}
	return resp, nil
}

func (s *Service) handleMyDepartments(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return
	}
	isTest, err := s.store.IsTestViewer(r.Context(), identity.Username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify principal boundary"})
		return
	}
	var items []map[string]any
	var departments []string
	if isTest {
		items, departments, err = s.listVisibleDepartmentCatalog(r.Context(), identity)
	} else {
		items, departments, err = s.listDepartmentCatalog(r.Context())
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"departments": []string{}, "items": []map[string]any{}, "note": "fallback empty"})
		return
	}
	scope, err := s.companyScopeFor(r.Context(), identity)
	if writePeopleCompanyError(w, err) {
		return
	}
	items, departments = filterDepartmentItemsForGuard(items, departments, scope.guard)
	writeJSON(w, http.StatusOK, map[string]any{
		"departments": departments,
		"items":       items,
		"tree":        buildDepartmentTree(items),
		"fetched_at":  time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Service) listVisibleDepartmentCatalog(ctx context.Context, identity requestauth.Identity) ([]map[string]any, []string, error) {
	employees, err := s.visibleEmployees(ctx, identity)
	if err != nil {
		return nil, nil, err
	}
	type bucket struct {
		name        string
		memberCount int
	}
	seen := map[string]*bucket{}
	for username, record := range employees {
		if !activePeopleRecord(username, record) {
			continue
		}
		department := strings.TrimSpace(record.stringValue("department"))
		if department == "" {
			continue
		}
		entry := seen[department]
		if entry == nil {
			entry = &bucket{name: department}
			seen[department] = entry
		}
		entry.memberCount++
	}
	names := make([]string, 0, len(seen))
	items := make([]map[string]any, 0, len(seen))
	for _, entry := range seen {
		names = append(names, entry.name)
		items = append(items, map[string]any{
			"id": "", "key": stableOrgKey("dept", entry.name), "name": entry.name,
			"parent_id": "", "parent_name": "", "lead_username": "",
			"sort_order": 0, "active": true, "member_count": entry.memberCount,
		})
	}
	sort.Strings(names)
	sort.Slice(items, func(i, j int) bool { return stringFromAny(items[i]["name"]) < stringFromAny(items[j]["name"]) })
	return items, names, nil
}

func (s *Service) listDepartmentCatalog(ctx context.Context) ([]map[string]any, []string, error) {
	if s.org != nil {
		items, err := s.org.ListDepartments(ctx)
		if err == nil && len(items) > 0 {
			mapped := make([]map[string]any, 0, len(items))
			names := make([]string, 0, len(items))
			for _, item := range items {

				if !item.Active {
					continue
				}
				mapped = append(mapped, departmentRecordToMap(item))
				if name := strings.TrimSpace(item.Name); name != "" {
					names = append(names, name)
				}
			}
			sort.Strings(names)
			return mapped, names, nil
		}
	}
	employees, err := s.store.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	type bucket struct {
		name        string
		memberCount int
	}
	seen := map[string]*bucket{}
	for username, record := range employees {
		if !activePeopleRecord(username, record) {
			continue
		}
		department := strings.TrimSpace(record.stringValue("department"))
		if department == "" {
			continue
		}
		entry := seen[department]
		if entry == nil {
			entry = &bucket{name: department}
			seen[department] = entry
		}
		entry.memberCount++
	}
	names := make([]string, 0, len(seen))
	items := make([]map[string]any, 0, len(seen))
	for _, entry := range seen {
		names = append(names, entry.name)
		items = append(items, map[string]any{
			"id":            "",
			"key":           stableOrgKey("dept", entry.name),
			"name":          entry.name,
			"parent_id":     "",
			"parent_name":   "",
			"lead_username": "",
			"sort_order":    0,
			"active":        true,
			"member_count":  entry.memberCount,
		})
	}
	sort.Strings(names)
	sort.Slice(items, func(i, j int) bool {
		return stringFromAny(items[i]["name"]) < stringFromAny(items[j]["name"])
	})
	return items, names, nil
}

func buildDepartmentTree(items []map[string]any) []map[string]any {
	nodes := map[string]map[string]any{}
	roots := []map[string]any{}
	for _, item := range items {
		if item == nil {
			continue
		}
		node := map[string]any{
			"id":            stringFromAny(item["id"]),
			"key":           stringFromAny(item["key"]),
			"name":          stringFromAny(item["name"]),
			"parent_id":     stringFromAny(item["parent_id"]),
			"parent_name":   stringFromAny(item["parent_name"]),
			"lead_username": stringFromAny(item["lead_username"]),
			"sort_order":    item["sort_order"],
			"active":        item["active"],
			"member_count":  item["member_count"],
			"children":      []map[string]any{},
		}
		nodeID := firstString(stringFromAny(item["id"]), stringFromAny(item["key"]), stringFromAny(item["name"]))
		nodes[nodeID] = node
	}
	for _, node := range nodes {
		parentID := stringFromAny(node["parent_id"])
		if parentID == "" {
			roots = append(roots, node)
			continue
		}
		parent := nodes[parentID]
		if parent == nil {
			roots = append(roots, node)
			continue
		}
		children, _ := parent["children"].([]map[string]any)
		parent["children"] = append(children, node)
	}
	sortDepartmentTreeNodes(roots)
	return roots
}

func sortDepartmentTreeNodes(nodes []map[string]any) {
	sort.Slice(nodes, func(i, j int) bool {
		leftOrder, _ := nodes[i]["sort_order"].(int)
		rightOrder, _ := nodes[j]["sort_order"].(int)
		if leftOrder == rightOrder {
			return stringFromAny(nodes[i]["name"]) < stringFromAny(nodes[j]["name"])
		}
		return leftOrder < rightOrder
	})
	for _, node := range nodes {
		children, _ := node["children"].([]map[string]any)
		if len(children) > 0 {
			sortDepartmentTreeNodes(children)
		}
	}
}

func (s *Service) handleKeywords(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	employees, err := s.store.List(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	type keywordBucket struct {
		Tag   string   `json:"tag"`
		Users []string `json:"users"`
	}
	byTag := map[string]*keywordBucket{}
	for username, record := range employees {
		if !activePeopleRecord(username, record) {
			continue
		}
		for _, tag := range record.stringSlice("skills") {
			tag = strings.TrimSpace(tag)
			if tag == "" {
				continue
			}
			bucket := byTag[tag]
			if bucket == nil {
				bucket = &keywordBucket{Tag: tag, Users: []string{}}
				byTag[tag] = bucket
			}
			bucket.Users = append(bucket.Users, normalizeUsername(username))
		}
	}
	keywords := make([]keywordBucket, 0, len(byTag))
	for _, bucket := range byTag {
		sort.Strings(bucket.Users)
		keywords = append(keywords, *bucket)
	}
	sort.Slice(keywords, func(i, j int) bool {
		if len(keywords[i].Users) == len(keywords[j].Users) {
			return keywords[i].Tag < keywords[j].Tag
		}
		return len(keywords[i].Users) > len(keywords[j].Users)
	})
	writeJSON(w, http.StatusOK, map[string]any{"keywords": keywords})
}

func (s *Service) handleKeywordsRename(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var body map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": "invalid JSON"})
		return
	}
	from := strings.TrimSpace(stringFromAny(body["from"]))
	to := strings.TrimSpace(stringFromAny(body["to"]))
	if from == "" || to == "" || from == to {
		writeJSON(w, http.StatusOK, map[string]any{"error": "from / to required and distinct"})
		return
	}
	changed, err := s.replaceKeyword(r.Context(), from, to)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "renamed": changed, "from": from, "to": to})
}

func (s *Service) handleKeywordsNested(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	tag := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/keywords/"))
	if tag == "" || strings.Contains(tag, "/") {
		http.NotFound(w, r)
		return
	}
	decoded, err := urlPathUnescape(tag)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid tag"})
		return
	}
	changed, err := s.removeKeyword(r.Context(), decoded)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed_from": changed, "tag": decoded})
}

func (s *Service) replaceKeyword(ctx context.Context, from string, to string) (int, error) {
	employees, err := s.store.List(ctx)
	if err != nil {
		return 0, err
	}
	changed := 0
	for username, record := range employees {
		if strings.HasPrefix(username, "_") || record == nil {
			continue
		}
		skills := record.stringSlice("skills")
		if len(skills) == 0 {
			continue
		}
		next := make([]string, 0, len(skills))
		touched := false
		for _, skill := range skills {
			if skill == from {
				next = append(next, to)
				touched = true
				continue
			}
			next = append(next, skill)
		}
		if !touched {
			continue
		}
		next = uniqueSkillList(next)
		if _, _, err := s.store.Update(ctx, username, EmployeeRecord{"skills": next}); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}

func (s *Service) removeKeyword(ctx context.Context, tag string) (int, error) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return 0, nil
	}
	employees, err := s.store.List(ctx)
	if err != nil {
		return 0, err
	}
	changed := 0
	for username, record := range employees {
		if strings.HasPrefix(username, "_") || record == nil {
			continue
		}
		skills := record.stringSlice("skills")
		if len(skills) == 0 {
			continue
		}
		next := make([]string, 0, len(skills))
		for _, skill := range skills {
			if skill != tag {
				next = append(next, skill)
			}
		}
		if len(next) == len(skills) {
			continue
		}
		if _, _, err := s.store.Update(ctx, username, EmployeeRecord{"skills": uniqueSkillList(next)}); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}

func activePeopleRecord(username string, record EmployeeRecord) bool {
	username = normalizeUsername(firstString(record.stringValue("username"), username))
	if username == "" || strings.HasPrefix(username, "_") || record == nil {
		return false
	}
	if strings.EqualFold(record.stringValue("role"), "bot") {
		return false
	}
	return record.boolValueDefault("active", true)
}

func mapFromAny(value any) map[string]any {
	switch typed := value.(type) {
	case map[string]any:
		return typed
	case EmployeeRecord:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[key] = item
		}
		return out
	default:
		return map[string]any{}
	}
}

func stringFromAny(value any) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

func normalizeDisplayName(value string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
}

func uniqueSkillList(values []string) []string {
	seen := map[string]struct{}{}
	out := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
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

func urlPathUnescape(value string) (string, error) {
	decoded, err := url.PathUnescape(value)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(decoded), nil
}

func (s *Service) orgStoreAvailable(w http.ResponseWriter) bool {
	if s.org != nil {
		return true
	}
	writeJSON(w, http.StatusNotImplemented, map[string]any{"error": "formal org store requires database-backed people service"})
	return false
}

func departmentCatalogPayload(items []DepartmentRecord) map[string]any {
	mapped := make([]map[string]any, 0, len(items))
	for _, item := range items {
		mapped = append(mapped, departmentRecordToMap(item))
	}
	return map[string]any{
		"items":      mapped,
		"tree":       buildDepartmentTree(mapped),
		"count":      len(mapped),
		"fetched_at": time.Now().UTC().Format(time.RFC3339),
	}
}

func positionCatalogPayload(items []PositionRecord) map[string]any {
	mapped := make([]map[string]any, 0, len(items))
	for _, item := range items {
		mapped = append(mapped, positionRecordToMap(item))
	}
	return map[string]any{
		"items":      mapped,
		"count":      len(mapped),
		"fetched_at": time.Now().UTC().Format(time.RFC3339),
	}
}

func mapDepartmentRecords(items []DepartmentRecord) []map[string]any {
	mapped := make([]map[string]any, 0, len(items))
	for _, item := range items {
		mapped = append(mapped, departmentRecordToMap(item))
	}
	return mapped
}

func mapPositionRecords(items []PositionRecord) []map[string]any {
	mapped := make([]map[string]any, 0, len(items))
	for _, item := range items {
		mapped = append(mapped, positionRecordToMap(item))
	}
	return mapped
}

func filterActiveDepartments(items []DepartmentRecord, activeOnly bool) []DepartmentRecord {
	if !activeOnly {
		return items
	}
	filtered := make([]DepartmentRecord, 0, len(items))
	for _, item := range items {
		if item.Active {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func filterPositionsForQuery(items []PositionRecord, departmentRef string, activeOnly bool) []PositionRecord {
	departmentRef = strings.TrimSpace(departmentRef)
	filtered := make([]PositionRecord, 0, len(items))
	for _, item := range items {
		if activeOnly && !item.Active {
			continue
		}
		if departmentRef != "" && !positionMatchesDepartmentRef(item, departmentRef) {
			continue
		}
		filtered = append(filtered, item)
	}
	return filtered
}

func positionMatchesDepartmentRef(item PositionRecord, ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return true
	}
	return strings.EqualFold(item.DepartmentID, ref) ||
		strings.EqualFold(item.DepartmentKey, ref) ||
		strings.EqualFold(item.DepartmentName, ref)
}

func adminActiveOnlyQuery(r *http.Request) bool {
	value := strings.TrimSpace(strings.ToLower(r.URL.Query().Get("active_only")))
	return value == "1" || value == "true" || value == "yes"
}

func firstOptionalQuery(r *http.Request, keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(r.URL.Query().Get(key)); value != "" {
			return value
		}
	}
	return ""
}

func anySliceToMaps(value any) []map[string]any {
	items, _ := value.([]map[string]any)
	return items
}

func departmentRecordToMap(record DepartmentRecord) map[string]any {
	return map[string]any{
		"id":            record.ID,
		"key":           record.Key,
		"name":          record.Name,
		"parent_id":     record.ParentID,
		"parent_name":   record.ParentName,
		"lead_username": record.LeadUsername,
		"sort_order":    record.SortOrder,
		"active":        record.Active,
		"member_count":  record.MemberCount,
		"company_id":    record.CompanyID,
		"company_name":  record.CompanyName,
	}
}

func positionRecordToMap(record PositionRecord) map[string]any {
	return map[string]any{
		"id":              record.ID,
		"key":             record.Key,
		"name":            record.Name,
		"department_id":   record.DepartmentID,
		"department_key":  record.DepartmentKey,
		"department_name": record.DepartmentName,
		"sort_order":      record.SortOrder,
		"active":          record.Active,
		"member_count":    record.MemberCount,
	}
}

func parseDepartmentCreateInput(body EmployeeRecord) (DepartmentCreateInput, error) {
	name := strings.TrimSpace(body.stringValue("name"))
	if name == "" {
		return DepartmentCreateInput{}, errors.New("name required")
	}
	input := DepartmentCreateInput{
		Key:          strings.TrimSpace(body.stringValue("key")),
		Name:         name,
		ParentRef:    firstOptionalString(body, "parent_id", "parent_key", "parent_ref"),
		LeadUsername: normalizeUsername(body.stringValue("lead_username")),
		SortOrder:    intFromAny(body["sort_order"]),
		CompanyRef:   firstOptionalString(body, "company_id", "company_code"),
	}
	if _, ok := body["active"]; ok {
		active := boolFromAny(body["active"])
		input.Active = &active
	}
	return input, nil
}

func parseDepartmentPatchInput(body EmployeeRecord) (DepartmentPatchInput, error) {
	patch := DepartmentPatchInput{}
	if value, ok := optionalBodyString(body, "key"); ok {
		patch.Key = &value
	}
	if value, ok := optionalBodyString(body, "name"); ok {
		if strings.TrimSpace(value) == "" {
			return DepartmentPatchInput{}, errors.New("name required")
		}
		patch.Name = &value
	}
	if value, ok := optionalBodyString(body, "lead_username"); ok {
		normalized := normalizeUsername(value)
		patch.LeadUsername = &normalized
	}
	if value, ok := optionalBodyMultiString(body, "parent_id", "parent_key", "parent_ref"); ok {
		patch.ParentRef = &value
	}
	if value, ok := optionalBodyMultiString(body, "company_id", "company_code"); ok {
		patch.CompanyRef = &value
	}
	if _, ok := body["sort_order"]; ok {
		value := intFromAny(body["sort_order"])
		patch.SortOrder = &value
	}
	if _, ok := body["active"]; ok {
		value := boolFromAny(body["active"])
		patch.Active = &value
	}
	return patch, nil
}

func parsePositionCreateInput(body EmployeeRecord) (PositionCreateInput, error) {
	name := strings.TrimSpace(body.stringValue("name"))
	if name == "" {
		return PositionCreateInput{}, errors.New("name required")
	}
	input := PositionCreateInput{
		Key:           strings.TrimSpace(body.stringValue("key")),
		Name:          name,
		DepartmentRef: firstOptionalString(body, "department_id", "department_key", "department_ref"),
		SortOrder:     intFromAny(body["sort_order"]),
	}
	if _, ok := body["active"]; ok {
		active := boolFromAny(body["active"])
		input.Active = &active
	}
	return input, nil
}

func parsePositionPatchInput(body EmployeeRecord) (PositionPatchInput, error) {
	patch := PositionPatchInput{}
	if value, ok := optionalBodyString(body, "key"); ok {
		patch.Key = &value
	}
	if value, ok := optionalBodyString(body, "name"); ok {
		if strings.TrimSpace(value) == "" {
			return PositionPatchInput{}, errors.New("name required")
		}
		patch.Name = &value
	}
	if value, ok := optionalBodyMultiString(body, "department_id", "department_key", "department_ref"); ok {
		patch.DepartmentRef = &value
	}
	if _, ok := body["sort_order"]; ok {
		value := intFromAny(body["sort_order"])
		patch.SortOrder = &value
	}
	if _, ok := body["active"]; ok {
		value := boolFromAny(body["active"])
		patch.Active = &value
	}
	return patch, nil
}

func firstOptionalString(body EmployeeRecord, keys ...string) string {
	for _, key := range keys {
		if value, ok := optionalBodyString(body, key); ok {
			return value
		}
	}
	return ""
}

func optionalBodyMultiString(body EmployeeRecord, keys ...string) (string, bool) {
	for _, key := range keys {
		if value, ok := optionalBodyString(body, key); ok {
			return value, true
		}
	}
	return "", false
}

func optionalBodyString(body EmployeeRecord, key string) (string, bool) {
	value, ok := body[key]
	if !ok {
		return "", false
	}
	return strings.TrimSpace(stringFromAny(value)), true
}

func intFromAny(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int32:
		return int(typed)
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case float32:
		return int(typed)
	case json.Number:
		number, _ := typed.Int64()
		return int(number)
	case string:
		number, _ := strconv.Atoi(strings.TrimSpace(typed))
		return number
	default:
		return 0
	}
}

func boolFromAny(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		trimmed := strings.TrimSpace(strings.ToLower(typed))
		return trimmed == "true" || trimmed == "1" || trimmed == "yes"
	case float64:
		return typed != 0
	case int:
		return typed != 0
	default:
		return false
	}
}

func readEmployeeBody(w http.ResponseWriter, r *http.Request) (EmployeeRecord, bool) {
	var body EmployeeRecord
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON"})
		return nil, false
	}
	if raw, exists := body["timezone"]; exists {
		timezone := strings.TrimSpace(stringFromAny(raw))
		if timezone != "" {
			if _, err := time.LoadLocation(timezone); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "timezone 必须是有效的 IANA 时区，例如 Asia/Shanghai、Asia/Taipei 或 Asia/Tokyo"})
				return nil, false
			}
			body["timezone"] = timezone
		}
	}

	if raw, exists := body["holiday_country"]; exists {
		country := strings.ToUpper(strings.TrimSpace(stringFromAny(raw)))
		switch country {
		case "", "CN", "JP", "TW":
			body["holiday_country"] = country
		default:
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "holiday_country 只能是 CN、JP、TW 或留空（留空按 timezone 推断）"})
			return nil, false
		}
	}
	return body, true
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func firstEnv(keys ...string) string {
	for _, key := range keys {
		if value := os.Getenv(key); value != "" {
			return value
		}
	}
	return ""
}

func intEnv(key string, fallback int) int {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		if n, err := strconv.Atoi(value); err == nil {
			return n
		}
	}
	return fallback
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func writeEmployeeCreateError(w http.ResponseWriter, username string, status int, code, message string, cause error) {
	detail := ""
	if cause != nil {
		detail = ": " + truncatePeopleText(cause.Error(), 300)
	}
	log.Printf("[people] create employee %q failed: status=%d code=%s%s", username, status, code, detail)
	writeJSON(w, status, map[string]any{"ok": false, "error": message, "code": code, "message": message})
}

func classifyMattermostCreateError(err error) (int, string, string) {
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "email_exists") || (strings.Contains(text, "email") && strings.Contains(text, "already exists")):
		return http.StatusConflict, "mm_email_taken", "该邮箱已被其他 Mattermost 账号使用，请换一个邮箱，或先在「员工」tab 同步已有账号。"
	case strings.Contains(text, "username_exists") || (strings.Contains(text, "username") && strings.Contains(text, "already exists")):
		return http.StatusConflict, "mm_username_taken", "该用户名已被其他 Mattermost 账号使用，请换一个用户名。"
	case strings.Contains(text, "already exists"):
		return http.StatusConflict, "mm_account_conflict", "Mattermost 里已有冲突的账号：" + truncatePeopleText(err.Error(), 200)
	case strings.Contains(text, "未配置"):
		return http.StatusServiceUnavailable, "mm_not_configured", err.Error()
	case isPeopleTimeout(err) || strings.Contains(text, "deadline exceeded") || strings.Contains(text, "timeout"):

		return http.StatusGatewayTimeout, "mm_create_unknown", "聊天账号创建超时，结果暂时无法确认。请先不要重复提交：稍后在「员工」tab 点同步，看到该账号即已创建成功；看不到再重新创建。"
	default:
		return http.StatusBadGateway, "mm_create_failed", err.Error()
	}
}
