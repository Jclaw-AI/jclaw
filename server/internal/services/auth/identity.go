package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
)

type IdentityRepository interface {
	LoginStatus(ctx context.Context, identity LoginIdentity) (LoginStatus, error)
	RecordLogin(ctx context.Context, user MattermostUser, status LoginStatus) error
	SessionInfo(ctx context.Context, payload SessionPayload) (SessionInfo, error)
}

type LoginIdentity struct {
	LoginID          string
	Username         string
	Email            string
	MattermostUserID string
	AllowProvision   bool
}

type LoginStatus struct {
	Allowed       bool
	Inactive      bool
	Username      string
	PrincipalType string
	Employee      EmployeeRecord
	Error         string
}

type SessionInfo struct {
	UID                  string
	Username             string
	DisplayName          string
	Email                string
	Department           string
	Roles                []string
	IsAdmin              bool
	IsBoss               bool
	CanManageTeam        bool
	CanManagePeople      bool
	DirectReports        []string
	ScopeUsernames       []string
	TeamUsernames        []string
	PeopleScopeUsernames []string
	ManagedUsernames     []string
	TaskRole             string
	CanCreateTasks       bool
	CanAssignToAll       bool
	AllowedAssignees     []string
	ExpiresAtUnixMillis  int64
}

type EmployeeRecord map[string]any

type CompositeIdentityRepository struct {
	sql    *SQLIdentityRepository
	legacy *EmployeeFileRepository
}

func NewCompositeIdentityRepository(sqlRepo *SQLIdentityRepository, legacy *EmployeeFileRepository) *CompositeIdentityRepository {
	return &CompositeIdentityRepository{sql: sqlRepo, legacy: legacy}
}

func (r *CompositeIdentityRepository) LoginStatus(ctx context.Context, identity LoginIdentity) (LoginStatus, error) {
	if r.sql != nil {
		return r.sql.LoginStatus(ctx, identity)
	}
	if r.legacy != nil {
		return r.legacy.LoginStatus(ctx, identity)
	}
	return LoginStatus{Allowed: true, Username: normalizeUsername(firstNonEmpty(identity.Username, identity.LoginID))}, nil
}

func (r *CompositeIdentityRepository) RecordLogin(ctx context.Context, user MattermostUser, status LoginStatus) error {
	if r.sql != nil {
		return r.sql.RecordLogin(ctx, user, status)
	}
	return nil
}

func (r *CompositeIdentityRepository) SessionInfo(ctx context.Context, payload SessionPayload) (SessionInfo, error) {
	if r.sql != nil {
		info, err := r.sql.SessionInfo(ctx, payload)
		if err == nil {
			return mergeSessionInfo(info, payload), nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return SessionInfo{}, err
		}
		return mergeSessionInfo(SessionInfo{}, payload), nil
	}
	if r.legacy != nil {
		return r.legacy.SessionInfo(ctx, payload)
	}
	return mergeSessionInfo(SessionInfo{}, payload), nil
}

type EmployeeFileRepository struct {
	path string
}

func NewEmployeeFileRepository(path string) *EmployeeFileRepository {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	return &EmployeeFileRepository{path: path}
}

func (r *EmployeeFileRepository) LoginStatus(_ context.Context, identity LoginIdentity) (LoginStatus, error) {
	employees, err := r.load()
	if err != nil {
		return LoginStatus{}, err
	}
	username, employee, ok := findEmployeeForLogin(employees, identity)
	if !ok {
		return LoginStatus{Allowed: true, Username: normalizeUsername(firstNonEmpty(identity.Username, identity.LoginID))}, nil
	}
	if employee.boolValue("active") == false {
		return LoginStatus{
			Allowed:  false,
			Inactive: true,
			Username: username,
			Employee: employee,
			Error:    "该账号已离职，不能登录 JClaw。请联系管理员。",
		}, nil
	}
	return LoginStatus{Allowed: true, Username: username, Employee: employee}, nil
}

func (r *EmployeeFileRepository) RecordLogin(context.Context, MattermostUser, LoginStatus) error {
	return nil
}

func (r *EmployeeFileRepository) SessionInfo(_ context.Context, payload SessionPayload) (SessionInfo, error) {
	employees, err := r.load()
	if err != nil {
		return SessionInfo{}, err
	}
	employee := EmployeeRecord(nil)
	if username, found, ok := findEmployeeForLogin(employees, LoginIdentity{
		Username:         payload.Username,
		Email:            payload.Email,
		MattermostUserID: payload.UID,
	}); ok {
		payload.Username = username
		employee = found
	}
	info := mergeSessionInfo(SessionInfo{
		DisplayName:      employee.stringValue("display_name"),
		Department:       employee.stringValue("department"),
		TaskRole:         firstNonEmpty(employee.stringValue("role"), "member"),
		DirectReports:    employee.stringSlice("direct_reports"),
		ManagedUsernames: collectSessionDescendants(payload.Username, employees),
		AllowedAssignees: employee.stringSlice("allowed_assignees"),
	}, payload)
	applySessionScopes(&info, activeEmployeeUsernames(employees), info.DirectReports)
	return info, nil
}

func (r *EmployeeFileRepository) load() (map[string]EmployeeRecord, error) {
	body, err := os.ReadFile(r.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]EmployeeRecord{}, nil
		}
		return nil, err
	}
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, err
	}
	employees := make(map[string]EmployeeRecord, len(root))
	for key, value := range root {
		if strings.HasPrefix(key, "_") || value == nil {
			continue
		}
		record, ok := value.(map[string]any)
		if !ok {
			continue
		}
		employees[key] = EmployeeRecord(record)
	}
	return employees, nil
}

type SQLIdentityRepository struct {
	db *sql.DB
}

func NewSQLIdentityRepository(db *sql.DB) *SQLIdentityRepository {
	if db == nil {
		return nil
	}
	return &SQLIdentityRepository{db: db}
}

func (r *SQLIdentityRepository) LoginStatus(ctx context.Context, identity LoginIdentity) (LoginStatus, error) {
	username := normalizeUsername(firstNonEmpty(identity.Username, identity.LoginID))
	email := strings.ToLower(strings.TrimSpace(identity.Email))
	mmUserID := strings.TrimSpace(identity.MattermostUserID)
	var status string
	var active bool
	var displayName string
	var department string
	var position string
	var storedEmail string
	var mattermostUsername string
	var sessionInvalidatedAt string
	var principalType string
	var directoryVisible bool
	employee := EmployeeRecord{}
	sessionInvalidatedExpr := "''"
	if r.employeeProfilesHasColumn(ctx, "profile") {
		sessionInvalidatedExpr = "COALESCE(ep.profile->>'session_invalidated_at', '')"
	}
	err := r.db.QueryRowContext(ctx, `
SELECT
  u.username,
  u.status,
  COALESCE(ep.active, true),
  COALESCE(NULLIF(u.display_name, ''), u.username),
  COALESCE(ep.department, ''),
  COALESCE(ep.position, ''),
  COALESCE(u.email, ''),
  COALESCE(ep.mattermost_username, ''),
  `+sessionInvalidatedExpr+`,
  COALESCE(u.principal_type, 'placeholder'),
  COALESCE(ep.directory_visible, false)
FROM users u
LEFT JOIN employee_profiles ep ON ep.user_id = u.id
WHERE ($1 <> '' AND u.mattermost_user_id = $1)
   OR ($2 <> '' AND lower(u.email) = lower($2))
   OR ($3 <> '' AND lower(u.username) = lower($3))
   OR ($3 <> '' AND lower(ep.mattermost_username) = lower($3))
LIMIT 1`, mmUserID, email, username).Scan(
		&username,
		&status,
		&active,
		&displayName,
		&department,
		&position,
		&storedEmail,
		&mattermostUsername,
		&sessionInvalidatedAt,
		&principalType,
		&directoryVisible,
	)
	if errors.Is(err, sql.ErrNoRows) {
		if identity.AllowProvision {
			return LoginStatus{Allowed: true, Username: username, PrincipalType: "employee"}, nil
		}
		return LoginStatus{
			Allowed:  false,
			Username: username,
			Error:    "该账号未加入 JClaw 员工名册，请联系管理员。",
		}, nil
	}
	if err != nil {
		return LoginStatus{}, err
	}
	if principalType == "service" {
		return LoginStatus{
			Allowed:       false,
			Username:      username,
			PrincipalType: principalType,
			Error:         "该账号不能用于交互式登录。",
		}, nil
	}
	employee["display_name"] = displayName
	employee["department"] = department
	employee["position"] = position
	employee["email"] = storedEmail
	employee["mm_username"] = mattermostUsername
	employee["session_invalidated_at"] = sessionInvalidatedAt
	if !active || status == "disabled" || status == "deleted" {
		return LoginStatus{
			Allowed:       false,
			Inactive:      true,
			Username:      username,
			PrincipalType: principalType,
			Employee:      employee,
			Error:         "该账号已离职，不能登录 JClaw。请联系管理员。",
		}, nil
	}
	if !identity.AllowProvision {
		if principalType != "test" && (principalType != "employee" || !directoryVisible) {
			return LoginStatus{
				Allowed:       false,
				Username:      username,
				PrincipalType: principalType,
				Employee:      employee,
				Error:         "该账号未加入 JClaw 员工名册，请联系管理员。",
			}, nil
		}
	}
	return LoginStatus{
		Allowed:       true,
		Username:      username,
		PrincipalType: principalType,
		Employee:      employee,
	}, nil
}

func (r *SQLIdentityRepository) employeeProfilesHasColumn(ctx context.Context, column string) bool {
	if r == nil || r.db == nil {
		return false
	}
	column = strings.TrimSpace(column)
	if column == "" || strings.ContainsAny(column, " \t\r\n\"'`;,.()") {
		return false
	}
	rows, err := r.db.QueryContext(ctx, "SELECT ep."+column+" FROM employee_profiles ep LIMIT 0")
	if err != nil {
		return false
	}
	_ = rows.Close()
	return true
}

func (r *SQLIdentityRepository) RecordLogin(ctx context.Context, user MattermostUser, status LoginStatus) error {
	if !status.Allowed {
		return errors.New("refusing to record denied login")
	}
	username := normalizeUsername(firstNonEmpty(status.Username, user.Username))
	if username == "" {
		return nil
	}
	principalType, directoryVisible, err := loginPrincipalBoundary(status.PrincipalType)
	if err != nil {
		return err
	}
	rosterName := strings.TrimSpace(status.Employee.stringValue("display_name"))
	displayName := firstNonEmpty(rosterName, user.Nickname, strings.TrimSpace(user.FirstName+" "+user.LastName), username)
	statusValue := "active"
	if status.Inactive || user.DeleteAt > 0 {
		statusValue = "disabled"
	}
	metadata, _ := json.Marshal(map[string]any{
		"mattermost_roles": user.Roles,
		"mattermost_user": map[string]any{
			"username": user.Username,
			"position": user.Position,
		},
	})
	var userID string
	err = r.db.QueryRowContext(ctx, `
INSERT INTO users (username, email, display_name, status, source, mattermost_user_id, metadata, last_login_at, principal_type)
VALUES ($1, NULLIF($2, ''), $3, $4, 'mattermost', NULLIF($5, ''), $6::jsonb, now(), $8)
ON CONFLICT (username) DO UPDATE SET
  email = COALESCE(EXCLUDED.email, users.email),
  -- 花名册(employees.json,即用户/管理员在 /api/me/display-name 设的显示名)是权威源:
  --   有 → 直接覆盖 users.display_name(修正被 chat/activity ensureUser 种下的用户名、并把改名传导进来);
  --   花名册没有 → 保留已有非空 display_name(#6:不被 MM 旧名覆盖);再退 MM 名兜底。
  display_name = COALESCE(NULLIF($7, ''), NULLIF(users.display_name, ''), EXCLUDED.display_name),
  status = EXCLUDED.status,
  mattermost_user_id = COALESCE(EXCLUDED.mattermost_user_id, users.mattermost_user_id),
  metadata = users.metadata || EXCLUDED.metadata,
  principal_type = EXCLUDED.principal_type,
  last_login_at = now(),
  updated_at = now()
RETURNING id`, username, user.Email, displayName, statusValue, user.ID, string(metadata), rosterName, principalType).Scan(&userID)
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `
INSERT INTO employee_profiles (user_id, department, position, active, mattermost_username, profile, directory_visible)
VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7)
ON CONFLICT (user_id) DO UPDATE SET
  department = EXCLUDED.department,
  position = EXCLUDED.position,
  active = EXCLUDED.active,
  mattermost_username = EXCLUDED.mattermost_username,
  profile = employee_profiles.profile || EXCLUDED.profile,
  directory_visible = CASE
    WHEN EXCLUDED.directory_visible THEN employee_profiles.directory_visible
    ELSE false
  END,
  updated_at = now()`,
		userID,
		status.Employee.stringValue("department"),
		firstNonEmpty(status.Employee.stringValue("position"), user.Position),
		!status.Inactive,
		user.Username,
		employeeProfileJSON(status.Employee),
		directoryVisible,
	)
	return err
}

func loginPrincipalBoundary(principalType string) (string, bool, error) {
	switch strings.ToLower(strings.TrimSpace(principalType)) {
	case "", "employee":
		return "employee", true, nil
	case "test":
		return "test", false, nil
	default:
		return "", false, errors.New("refusing to record unsupported login principal type")
	}
}

func (r *SQLIdentityRepository) SessionInfo(ctx context.Context, payload SessionPayload) (SessionInfo, error) {
	var info SessionInfo
	var dbUserID string
	var mattermostUserID string
	var active bool
	err := r.db.QueryRowContext(ctx, `
SELECT
  CAST(u.id AS TEXT),
  COALESCE(u.mattermost_user_id, ''),
  u.username,
  COALESCE(u.email, ''),
  COALESCE(NULLIF(u.display_name, ''), u.username),
  COALESCE(ep.department, ''),
  COALESCE(ep.position, ''),
  COALESCE(ep.active, true)
FROM users u
LEFT JOIN employee_profiles ep ON ep.user_id = u.id
WHERE ($1 <> '' AND u.mattermost_user_id = $1)
   OR ($2 <> '' AND lower(u.username) = lower($2))
LIMIT 1`,
		payload.UID, payload.Username,
	).Scan(&dbUserID, &mattermostUserID, &info.Username, &info.Email, &info.DisplayName, &info.Department, &info.TaskRole, &active)
	if err != nil {
		return SessionInfo{}, err
	}
	roles, err := r.roleKeysForUserID(ctx, dbUserID)
	if err != nil {
		return SessionInfo{}, err
	}
	rolesText := strings.Join(roles, " ")
	info.UID = sessionClientUID(mattermostUserID, payload.UID, dbUserID)
	if rolesText == "" {
		rolesText = payload.Roles
	}
	info.Roles = splitRoles(rolesText)
	info.IsAdmin = hasSystemAdmin(rolesText)
	info.TaskRole = firstNonEmpty(info.TaskRole, "member")
	activeUsers, err := r.activeSessionUsernames(ctx)
	if err != nil {
		return SessionInfo{}, err
	}
	if len(activeUsers) == 0 && info.Username != "" {
		activeUsers = []string{info.Username}
	}
	directReports, err := r.directReportUsernames(ctx, dbUserID)
	if err != nil {
		return SessionInfo{}, err
	}
	info.DirectReports = directReports
	descendants, err := orgscope.DescendantUsernames(ctx, r.db, info.Username)
	if err != nil {
		return SessionInfo{}, err
	}
	info.ManagedUsernames = descendants
	applySessionScopes(&info, activeUsers, directReports)
	return info, nil
}

func sessionClientUID(mattermostUserID string, payloadUID string, dbUserID string) string {
	return firstNonEmpty(mattermostUserID, payloadUID, dbUserID)
}

func (r *SQLIdentityRepository) activeSessionUsernames(ctx context.Context) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `
SELECT u.username
FROM users u
JOIN employee_profiles ep ON ep.user_id = u.id
WHERE COALESCE(u.username, '') <> ''
  AND u.status NOT IN ('disabled', 'deleted')
  AND u.principal_type = 'employee'
  AND ep.active
  AND ep.directory_visible
ORDER BY lower(u.username)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var username string
		if err := rows.Scan(&username); err != nil {
			return nil, err
		}
		username = normalizeUsername(username)
		if username == "" || strings.HasPrefix(username, "_") {
			continue
		}
		out = append(out, username)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return uniqueSessionUsernames(out...), nil
}

func (r *SQLIdentityRepository) directReportUsernames(ctx context.Context, dbUserID string) ([]string, error) {
	dbUserID = strings.TrimSpace(dbUserID)
	if dbUserID == "" {
		return []string{}, nil
	}
	rows, err := r.db.QueryContext(ctx, `
SELECT child.username
FROM users child
JOIN employee_profiles child_ep ON child_ep.user_id = child.id
WHERE child_ep.reports_to_user_id = $1
  AND child.status NOT IN ('disabled', 'deleted')
  AND COALESCE(child_ep.active, true)
ORDER BY lower(child.username)`, dbUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var username string
		if err := rows.Scan(&username); err != nil {
			return nil, err
		}
		out = append(out, username)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return uniqueSessionUsernames(out...), nil
}

func (r *SQLIdentityRepository) roleKeysForUserID(ctx context.Context, userID string) ([]string, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, nil
	}
	rows, err := r.db.QueryContext(ctx, `
SELECT DISTINCT r.key
FROM user_roles ur
JOIN roles r ON r.id = ur.role_id
WHERE ur.user_id = $1
  AND COALESCE(r.key, '') <> ''
ORDER BY r.key`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func findEmployeeForLogin(employees map[string]EmployeeRecord, identity LoginIdentity) (string, EmployeeRecord, bool) {
	username := normalizeUsername(firstNonEmpty(identity.Username, identity.LoginID))
	email := strings.ToLower(strings.TrimSpace(identity.Email))
	mmUserID := strings.TrimSpace(identity.MattermostUserID)
	if username != "" {
		if employee, ok := employees[username]; ok {
			return username, employee, true
		}
	}
	for key, employee := range employees {
		if employee == nil {
			continue
		}
		if mmUserID != "" && employee.stringValue("mm_user_id") == mmUserID {
			return key, employee, true
		}
		if email != "" && strings.ToLower(employee.stringValue("email")) == email {
			return key, employee, true
		}
		if username != "" && normalizeUsername(employee.stringValue("mm_username")) == username {
			return key, employee, true
		}
	}
	return "", nil, false
}

func activeEmployeeUsernames(employees map[string]EmployeeRecord) []string {
	out := make([]string, 0, len(employees))
	for username, employee := range employees {
		if username == "" || strings.HasPrefix(username, "_") || employee.boolValue("active") == false {
			continue
		}
		out = append(out, normalizeUsername(username))
	}
	sort.Strings(out)
	return out
}

func mergeSessionInfo(info SessionInfo, payload SessionPayload) SessionInfo {
	info.UID = firstNonEmpty(info.UID, payload.UID)
	info.Username = normalizeUsername(firstNonEmpty(info.Username, payload.Username))
	info.Email = firstNonEmpty(info.Email, payload.Email)
	info.DisplayName = firstNonEmpty(info.DisplayName, info.Username)
	if len(info.Roles) == 0 {
		info.Roles = splitRoles(payload.Roles)
	}
	info.IsAdmin = info.IsAdmin || hasSystemAdmin(strings.Join(info.Roles, " "))
	info.TaskRole = firstNonEmpty(info.TaskRole, "member")
	info.ExpiresAtUnixMillis = payload.ExpiresAtUnixMillis
	normalizeSessionScopeArrays(&info)
	return info
}

func applySessionScopes(info *SessionInfo, activeUsers []string, directReports []string) {
	if info == nil {
		return
	}
	activeUsers = uniqueSessionUsernames(activeUsers...)
	if len(activeUsers) == 0 && info.Username != "" {
		activeUsers = []string{info.Username}
	}
	info.DirectReports = uniqueSessionUsernames(directReports...)
	info.IsBoss = info.IsAdmin || sessionHasBusinessRole(info, "super_admin", "boss", "ceo")
	isManager := sessionHasBusinessRole(info, "manager") || len(info.DirectReports) > 0
	info.CanCreateTasks = info.CanCreateTasks || info.IsAdmin || info.IsBoss || isManager
	info.CanAssignToAll = info.CanAssignToAll || info.IsAdmin || info.IsBoss
	info.CanManageTeam = info.CanManageTeam || info.IsBoss || isManager
	info.CanManagePeople = info.CanManagePeople || info.CanManageTeam
	managedScope := uniqueSessionUsernames(info.ManagedUsernames...)
	if len(managedScope) == 0 {
		managedScope = append([]string(nil), info.DirectReports...)
	}
	switch {
	case info.IsBoss:
		info.ScopeUsernames = activeUsers
	case isManager:
		info.ScopeUsernames = uniqueSessionUsernames(append([]string{info.Username}, managedScope...)...)
	default:
		info.ScopeUsernames = []string{info.Username}
	}
	info.TeamUsernames = withoutUsername(info.ScopeUsernames, info.Username)
	info.PeopleScopeUsernames = append([]string(nil), info.ScopeUsernames...)
	info.ManagedUsernames = append([]string(nil), info.TeamUsernames...)
	if info.CanAssignToAll {
		info.AllowedAssignees = append([]string(nil), activeUsers...)
	} else if len(info.AllowedAssignees) == 0 && info.CanCreateTasks {
		info.AllowedAssignees = append([]string(nil), info.ScopeUsernames...)
	}
	normalizeSessionScopeArrays(info)
}

func normalizeSessionScopeArrays(info *SessionInfo) {
	if info == nil {
		return
	}
	info.DirectReports = uniqueSessionUsernames(info.DirectReports...)
	if len(info.ScopeUsernames) == 0 && info.Username != "" {
		info.ScopeUsernames = []string{info.Username}
	}
	info.ScopeUsernames = uniqueSessionUsernames(info.ScopeUsernames...)
	if len(info.TeamUsernames) == 0 && len(info.ScopeUsernames) > 0 {
		info.TeamUsernames = withoutUsername(info.ScopeUsernames, info.Username)
	} else {
		info.TeamUsernames = uniqueSessionUsernames(info.TeamUsernames...)
	}
	if len(info.PeopleScopeUsernames) == 0 && len(info.ScopeUsernames) > 0 {
		info.PeopleScopeUsernames = append([]string(nil), info.ScopeUsernames...)
	} else {
		info.PeopleScopeUsernames = uniqueSessionUsernames(info.PeopleScopeUsernames...)
	}
	if len(info.ManagedUsernames) == 0 && len(info.TeamUsernames) > 0 {
		info.ManagedUsernames = append([]string(nil), info.TeamUsernames...)
	} else {
		info.ManagedUsernames = uniqueSessionUsernames(info.ManagedUsernames...)
	}
	info.AllowedAssignees = uniqueSessionUsernames(info.AllowedAssignees...)
	if info.DirectReports == nil {
		info.DirectReports = []string{}
	}
	if info.ScopeUsernames == nil {
		info.ScopeUsernames = []string{}
	}
	if info.TeamUsernames == nil {
		info.TeamUsernames = []string{}
	}
	if info.PeopleScopeUsernames == nil {
		info.PeopleScopeUsernames = []string{}
	}
	if info.ManagedUsernames == nil {
		info.ManagedUsernames = []string{}
	}
	if info.AllowedAssignees == nil {
		info.AllowedAssignees = []string{}
	}
}

func collectSessionDescendants(actor string, employees map[string]EmployeeRecord) []string {
	actor = normalizeUsername(actor)
	if actor == "" {
		return nil
	}
	out := map[string]struct{}{}
	queue := []string{actor}
	seen := map[string]struct{}{}
	for len(queue) > 0 {
		current := normalizeUsername(queue[0])
		queue = queue[1:]
		if current == "" {
			continue
		}
		if _, ok := seen[current]; ok {
			continue
		}
		seen[current] = struct{}{}
		for username, employee := range employees {
			username = normalizeUsername(username)
			if username == "" || username == actor {
				continue
			}
			if normalizeUsername(employee.stringValue("reports_to")) == current {
				if _, ok := out[username]; !ok {
					out[username] = struct{}{}
					queue = append(queue, username)
				}
			}
		}
		for _, username := range employees[current].stringSlice("direct_reports") {
			username = normalizeUsername(username)
			if username == "" || username == actor {
				continue
			}
			if _, ok := out[username]; !ok {
				out[username] = struct{}{}
				queue = append(queue, username)
			}
		}
	}
	usernames := make([]string, 0, len(out))
	for username := range out {
		usernames = append(usernames, username)
	}
	sort.Strings(usernames)
	return usernames
}

func (e EmployeeRecord) stringValue(key string) string {
	if e == nil {
		return ""
	}
	return strings.TrimSpace(toString(e[key]))
}

func (e EmployeeRecord) boolValue(key string) bool {
	if e == nil {
		return false
	}
	value, ok := e[key]
	if !ok {
		return false
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return strings.EqualFold(typed, "true") || typed == "1"
	default:
		return false
	}
}

func (e EmployeeRecord) stringSlice(key string) []string {
	if e == nil {
		return nil
	}
	switch typed := e[key].(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if value := strings.TrimSpace(toString(item)); value != "" {
				out = append(out, normalizeUsername(value))
			}
		}
		return out
	default:
		return nil
	}
}

func employeeProfileJSON(employee EmployeeRecord) string {
	if employee == nil {
		return "{}"
	}
	shadow := map[string]any{}
	for key, value := range employee {
		switch key {
		case "username", "email", "display_name", "active", "department", "position", "timezone", "holiday_country",
			"mm_user_id", "mm_username", "reports_to", "direct_reports", "managed_usernames", "team_usernames",
			"groups", "role", "can_create_tasks", "can_assign_to_all", "receives_tasks":
			continue
		default:
			shadow[key] = value
		}
	}
	body, err := json.Marshal(shadow)
	if err != nil {
		return "{}"
	}
	return string(body)
}

func splitRoles(roles string) []string {
	fields := strings.Fields(roles)
	if len(fields) == 0 {
		return nil
	}
	return fields
}

func hasSystemAdmin(roles string) bool {
	for _, role := range splitRoles(roles) {
		if role == "system_admin" {
			return true
		}
	}
	return false
}

func sessionHasBusinessRole(info *SessionInfo, roles ...string) bool {
	if info == nil {
		return false
	}
	values := append([]string{info.TaskRole}, info.Roles...)
	for _, value := range values {
		value = normalizeUsername(value)
		for _, role := range roles {
			if value == normalizeUsername(role) {
				return true
			}
		}
	}
	return false
}

func normalizeUsername(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			return value
		}
	}
	return ""
}

func toString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	default:
		return ""
	}
}

func withoutUsername(values []string, username string) []string {
	username = normalizeUsername(username)
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = normalizeUsername(value)
		if value != "" && value != username {
			out = append(out, value)
		}
	}
	return out
}

func uniqueSessionUsernames(values ...string) []string {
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
	sort.Strings(out)
	return out
}
