package people

import (
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"
)

type EmployeeStore interface {
	List(ctx context.Context) (map[string]EmployeeRecord, error)
	ListVisibleTo(ctx context.Context, viewerUsername string) (map[string]EmployeeRecord, error)
	IsTestViewer(ctx context.Context, username string) (bool, error)
	Get(ctx context.Context, username string) (EmployeeRecord, bool, error)
	GetForRoster(ctx context.Context, username string) (EmployeeRecord, bool, error)
	Create(ctx context.Context, username string, patch EmployeeRecord) (EmployeeRecord, error)
	Update(ctx context.Context, username string, patch EmployeeRecord) (EmployeeRecord, bool, error)
	Offboard(ctx context.Context, username string) (EmployeeRecord, bool, error)
	BulkGroups(ctx context.Context, usernames []string, mode string, groups []string) ([]string, error)
}

type EmployeeRecord map[string]any

type FileEmployeeStore struct {
	path string
	mu   sync.Mutex
}

func employeeTestCohort(record EmployeeRecord) string {
	if cohort := strings.TrimSpace(record.stringValue("test_cohort")); cohort != "" {
		return strings.ToLower(cohort)
	}
	return strings.ToLower(strings.TrimSpace(stringFromAny(mapFromAny(record["metadata"])["test_cohort"])))
}

func NewFileEmployeeStore(path string) *FileEmployeeStore {
	return &FileEmployeeStore{path: path}
}

func (s *FileEmployeeStore) List(_ context.Context) (map[string]EmployeeRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

func (s *FileEmployeeStore) ListVisibleTo(_ context.Context, viewerUsername string) (map[string]EmployeeRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	viewer, ok := db[normalizeUsername(viewerUsername)]
	if !ok {
		return map[string]EmployeeRecord{}, nil
	}
	principalType := strings.ToLower(strings.TrimSpace(viewer.stringValue("principal_type")))
	if principalType == "" || principalType == "employee" {
		out := map[string]EmployeeRecord{}
		for username, record := range db {
			recordType := strings.ToLower(strings.TrimSpace(record.stringValue("principal_type")))
			if (recordType == "" || recordType == "employee") && record.boolValueDefault("directory_visible", true) {
				out[username] = cloneRecord(record)
			}
		}
		return out, nil
	}
	if principalType != "test" {
		return map[string]EmployeeRecord{}, nil
	}
	cohort := employeeTestCohort(viewer)
	if cohort == "" {
		return map[string]EmployeeRecord{}, nil
	}
	out := map[string]EmployeeRecord{}
	for username, record := range db {
		if strings.EqualFold(strings.TrimSpace(record.stringValue("principal_type")), "test") && employeeTestCohort(record) == cohort {
			out[username] = cloneRecord(record)
		}
	}
	return out, nil
}

func (s *FileEmployeeStore) IsTestViewer(_ context.Context, username string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return false, err
	}
	record, ok := db[normalizeUsername(username)]
	return ok && strings.EqualFold(strings.TrimSpace(record.stringValue("principal_type")), "test"), nil
}

func (s *FileEmployeeStore) Get(_ context.Context, username string) (EmployeeRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, false, err
	}
	record, ok := db[normalizeUsername(username)]
	return cloneRecord(record), ok, nil
}

func (s *FileEmployeeStore) GetForRoster(ctx context.Context, username string) (EmployeeRecord, bool, error) {
	return s.Get(ctx, username)
}

func (s *FileEmployeeStore) Create(_ context.Context, username string, patch EmployeeRecord) (EmployeeRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	username = normalizeUsername(firstString(username, patch.stringValue("username"), patch.stringValue("mm_username")))
	if username == "" {
		return nil, errors.New("username required")
	}
	if _, exists := db[username]; exists {
		return nil, errEmployeeExists
	}
	record := EmployeeRecord{"active": true}
	applyEmployeePatch(record, patch)
	record["username"] = username
	if record.stringValue("mm_username") == "" {
		record["mm_username"] = username
	}
	db[username] = record
	if err := s.saveLocked(db); err != nil {
		return nil, err
	}
	return normalizeEmployeeRecordForView(record), nil
}

func (s *FileEmployeeStore) Update(_ context.Context, username string, patch EmployeeRecord) (EmployeeRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, false, err
	}
	username = normalizeUsername(username)
	record, ok := db[username]
	if !ok {
		return nil, false, nil
	}
	applyEmployeePatch(record, patch)
	record["username"] = username
	db[username] = record
	if err := s.saveLocked(db); err != nil {
		return nil, false, err
	}
	return normalizeEmployeeRecordForView(record), true, nil
}

func (s *FileEmployeeStore) Offboard(_ context.Context, username string) (EmployeeRecord, bool, error) {
	return s.Update(context.Background(), username, EmployeeRecord{"active": false})
}

func (s *FileEmployeeStore) BulkGroups(_ context.Context, usernames []string, mode string, groups []string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	targetGroups := normalizeGroupList(groups, false)
	changed := make([]string, 0, len(usernames))
	for _, username := range uniqueUsernames(usernames) {
		record, ok := db[username]
		if !ok {
			continue
		}
		current := deriveEmployeeGroups(record, true)
		switch mode {
		case "set":
			record["groups"] = normalizeGroupList(targetGroups, true)
		case "add":
			record["groups"] = normalizeGroupList(append(current, targetGroups...), true)
		case "remove":
			remove := map[string]struct{}{}
			for _, group := range targetGroups {
				remove[group] = struct{}{}
			}
			next := make([]string, 0, len(current))
			for _, group := range current {
				if _, ok := remove[group]; !ok {
					next = append(next, group)
				}
			}
			record["groups"] = normalizeGroupList(next, true)
		default:
			return nil, errors.New("mode 必须是 add / remove / set")
		}
		db[username] = record
		changed = append(changed, username)
	}
	if err := s.saveLocked(db); err != nil {
		return nil, err
	}
	return changed, nil
}

func (s *FileEmployeeStore) loadLocked() (map[string]EmployeeRecord, error) {
	if s.path == "" {
		return map[string]EmployeeRecord{}, nil
	}
	body, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]EmployeeRecord{}, nil
		}
		return nil, err
	}
	var raw map[string]EmployeeRecord
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	for key, value := range raw {
		if value == nil {
			delete(raw, key)
		}
	}
	return raw, nil
}

func (s *FileEmployeeStore) saveLocked(db map[string]EmployeeRecord) error {
	if s.path == "" {
		return errors.New("employee file path is not configured")
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(db, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return os.WriteFile(s.path, body, 0o600)
}

type SQLEmployeeStore struct {
	db *sql.DB
}

func NewSQLEmployeeStore(db *sql.DB) *SQLEmployeeStore {
	return &SQLEmployeeStore{db: db}
}

func (s *SQLEmployeeStore) List(ctx context.Context) (map[string]EmployeeRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT
  u.username,
  COALESCE(u.email, ''),
  COALESCE(NULLIF(u.display_name, ''), u.username),
  COALESCE(u.status, 'active'),
  COALESCE(u.mattermost_user_id, ''),
  COALESCE(dept.id::text, ''),
  COALESCE(dept.key, ''),
  COALESCE(NULLIF(dept.name, ''), ep.department, ''),
  COALESCE(pos.id::text, ''),
  COALESCE(pos.key, ''),
  COALESCE(NULLIF(pos.name, ''), ep.position, ''),
  COALESCE(ep.timezone, ''),
  COALESCE(ep.holiday_country, ''),
  COALESCE(ep.active, true),
  COALESCE(ep.mattermost_username, ''),
  COALESCE(manager.username, ''),
  COALESCE(to_json(ep.groups)::text, '[]'),
  COALESCE(ep.profile, '{}'::jsonb)::text,
  COALESCE(array_to_string(array_agg(DISTINCT role.key) FILTER (WHERE role.key IS NOT NULL), ' '), ''),
  `+platformauthz.RoleNamesSQL+`
FROM users u
JOIN employee_profiles ep ON ep.user_id = u.id
LEFT JOIN users manager ON manager.id = ep.reports_to_user_id
LEFT JOIN departments dept ON dept.id = ep.department_id
LEFT JOIN positions pos ON pos.id = ep.position_id
LEFT JOIN user_roles ur ON ur.user_id = u.id
LEFT JOIN roles role ON role.id = ur.role_id
WHERE u.principal_type = 'employee'
  AND ep.directory_visible
GROUP BY
  u.username,
  u.email,
  u.display_name,
  u.status,
  u.mattermost_user_id,
  dept.id,
  dept.key,
  dept.name,
  pos.id,
  pos.key,
  pos.name,
  ep.department,
  ep.position,
  ep.timezone,
  ep.holiday_country,
  ep.active,
  ep.mattermost_username,
  manager.username,
  ep.groups,
  ep.profile
ORDER BY lower(u.username)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]EmployeeRecord{}
	for rows.Next() {
		record, err := scanEmployeeRow(rows)
		if err != nil {
			return nil, err
		}
		out[record.stringValue("username")] = normalizeEmployeeRecordForView(record)
	}
	return out, rows.Err()
}

func (s *SQLEmployeeStore) ListVisibleTo(ctx context.Context, viewerUsername string) (map[string]EmployeeRecord, error) {
	viewerUsername = normalizeUsername(viewerUsername)
	if viewerUsername == "" {
		return map[string]EmployeeRecord{}, nil
	}
	var principalType, cohort string
	var active, directoryVisible bool
	err := s.db.QueryRowContext(ctx, `
SELECT
  u.principal_type,
  COALESCE(u.metadata->>'test_cohort', ''),
  (u.status = 'active' AND ep.active),
  ep.directory_visible
FROM users u
JOIN employee_profiles ep ON ep.user_id = u.id
WHERE lower(u.username) = lower($1)
LIMIT 1`, viewerUsername).Scan(&principalType, &cohort, &active, &directoryVisible)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]EmployeeRecord{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !active {
		return map[string]EmployeeRecord{}, nil
	}
	if principalType == "employee" && directoryVisible {
		return s.List(ctx)
	}
	cohort = strings.ToLower(strings.TrimSpace(cohort))
	if principalType != "test" || cohort == "" {
		return map[string]EmployeeRecord{}, nil
	}
	return s.listTestCohort(ctx, cohort)
}

func (s *SQLEmployeeStore) IsTestViewer(ctx context.Context, username string) (bool, error) {
	var test bool
	err := s.db.QueryRowContext(ctx, `
SELECT EXISTS (
  SELECT 1 FROM users
  WHERE lower(username) = lower($1)
    AND principal_type = 'test'
)`, normalizeUsername(username)).Scan(&test)
	return test, err
}

func (s *SQLEmployeeStore) listTestCohort(ctx context.Context, cohort string) (map[string]EmployeeRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT
  u.username,
  COALESCE(u.email, ''),
  COALESCE(NULLIF(u.display_name, ''), u.username),
  COALESCE(u.status, 'active'),
  COALESCE(u.mattermost_user_id, ''),
  COALESCE(dept.id::text, ''),
  COALESCE(dept.key, ''),
  COALESCE(NULLIF(dept.name, ''), ep.department, ''),
  COALESCE(pos.id::text, ''),
  COALESCE(pos.key, ''),
  COALESCE(NULLIF(pos.name, ''), ep.position, ''),
  COALESCE(ep.timezone, ''),
  COALESCE(ep.holiday_country, ''),
  COALESCE(ep.active, true),
  COALESCE(ep.mattermost_username, ''),
  COALESCE(manager.username, ''),
  COALESCE(to_json(ep.groups)::text, '[]'),
  COALESCE(ep.profile, '{}'::jsonb)::text,
  COALESCE(array_to_string(array_agg(DISTINCT role.key) FILTER (WHERE role.key IS NOT NULL), ' '), ''),
  `+platformauthz.RoleNamesSQL+`
FROM users u
JOIN employee_profiles ep ON ep.user_id = u.id
LEFT JOIN users manager ON manager.id = ep.reports_to_user_id
LEFT JOIN departments dept ON dept.id = ep.department_id
LEFT JOIN positions pos ON pos.id = ep.position_id
LEFT JOIN user_roles ur ON ur.user_id = u.id
LEFT JOIN roles role ON role.id = ur.role_id
WHERE u.principal_type = 'test'
  AND u.status = 'active'
  AND ep.active
  AND lower(BTRIM(COALESCE(u.metadata->>'test_cohort', ''))) = $1
GROUP BY
  u.username,
  u.email,
  u.display_name,
  u.status,
  u.mattermost_user_id,
  dept.id,
  dept.key,
  dept.name,
  pos.id,
  pos.key,
  pos.name,
  ep.department,
  ep.position,
  ep.timezone,
  ep.holiday_country,
  ep.active,
  ep.mattermost_username,
  manager.username,
  ep.groups,
  ep.profile
ORDER BY lower(u.username)`, strings.TrimSpace(cohort))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]EmployeeRecord{}
	for rows.Next() {
		record, err := scanEmployeeRow(rows)
		if err != nil {
			return nil, err
		}
		out[record.stringValue("username")] = normalizeEmployeeRecordForView(record)
	}
	return out, rows.Err()
}

func (s *SQLEmployeeStore) Get(ctx context.Context, username string) (EmployeeRecord, bool, error) {
	return s.get(ctx, username, false)
}

func (s *SQLEmployeeStore) GetForRoster(ctx context.Context, username string) (EmployeeRecord, bool, error) {
	return s.get(ctx, username, true)
}

func (s *SQLEmployeeStore) get(ctx context.Context, username string, includeHiddenTest bool) (EmployeeRecord, bool, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT
  u.username,
  COALESCE(u.email, ''),
  COALESCE(NULLIF(u.display_name, ''), u.username),
  COALESCE(u.status, 'active'),
  COALESCE(u.mattermost_user_id, ''),
  COALESCE(dept.id::text, ''),
  COALESCE(dept.key, ''),
  COALESCE(NULLIF(dept.name, ''), ep.department, ''),
  COALESCE(pos.id::text, ''),
  COALESCE(pos.key, ''),
  COALESCE(NULLIF(pos.name, ''), ep.position, ''),
  COALESCE(ep.timezone, ''),
  COALESCE(ep.holiday_country, ''),
  COALESCE(ep.active, true),
  COALESCE(ep.mattermost_username, ''),
  COALESCE(manager.username, ''),
  COALESCE(to_json(ep.groups)::text, '[]'),
  COALESCE(ep.profile, '{}'::jsonb)::text,
  COALESCE(array_to_string(array_agg(DISTINCT role.key) FILTER (WHERE role.key IS NOT NULL), ' '), ''),
  `+platformauthz.RoleNamesSQL+`
FROM users u
JOIN employee_profiles ep ON ep.user_id = u.id
LEFT JOIN users manager ON manager.id = ep.reports_to_user_id
LEFT JOIN departments dept ON dept.id = ep.department_id
LEFT JOIN positions pos ON pos.id = ep.position_id
LEFT JOIN user_roles ur ON ur.user_id = u.id
LEFT JOIN roles role ON role.id = ur.role_id
WHERE lower(u.username) = lower($1)
  AND (
    (u.principal_type = 'employee' AND ep.directory_visible)
    OR ($2 AND u.principal_type = 'test')
  )
GROUP BY
  u.username,
  u.email,
  u.display_name,
  u.status,
  u.mattermost_user_id,
  dept.id,
  dept.key,
  dept.name,
  pos.id,
  pos.key,
  pos.name,
  ep.department,
  ep.position,
  ep.timezone,
  ep.holiday_country,
  ep.active,
  ep.mattermost_username,
  manager.username,
  ep.groups,
  ep.profile
LIMIT 1`, normalizeUsername(username), includeHiddenTest)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, false, rows.Err()
	}
	record, err := scanEmployeeRow(rows)
	if err != nil {
		return nil, false, err
	}
	return normalizeEmployeeRecordForView(record), true, rows.Err()
}

func (s *SQLEmployeeStore) Create(ctx context.Context, username string, patch EmployeeRecord) (EmployeeRecord, error) {
	username = normalizeUsername(firstString(username, patch.stringValue("username"), patch.stringValue("mm_username")))
	if username == "" {
		return nil, errors.New("username required")
	}
	existing, ok, err := s.GetForRoster(ctx, username)
	if err != nil {
		return nil, err
	}
	if ok && existing != nil {
		return nil, errEmployeeExists
	}
	record := EmployeeRecord{"active": true}
	applyEmployeePatch(record, patch)
	record["username"] = username
	if record.stringValue("mm_username") == "" {
		record["mm_username"] = username
	}
	if err := s.upsert(ctx, username, record); err != nil {
		return nil, err
	}
	next, _, err := s.GetForRoster(ctx, username)
	return next, err
}

func (s *SQLEmployeeStore) Update(ctx context.Context, username string, patch EmployeeRecord) (EmployeeRecord, bool, error) {
	username = normalizeUsername(username)
	current, ok, err := s.GetForRoster(ctx, username)
	if err != nil || !ok {
		return nil, ok, err
	}
	applyEmployeePatch(current, patch)
	current["username"] = username
	if current.stringValue("mm_username") == "" {
		current["mm_username"] = username
	}
	if err := s.upsertWithLifecycle(ctx, username, current, employeeLifecycleIntentFromPatch(patch)); err != nil {
		return nil, false, err
	}
	next, _, err := s.GetForRoster(ctx, username)
	return next, true, err
}

func employeeLifecycleIntentFromPatch(patch EmployeeRecord) employeeLifecycleIntent {
	raw, ok := patch["active"]
	if !ok {
		return lifecycleNone
	}
	if (EmployeeRecord{"active": raw}).boolValueDefault("active", true) {
		return lifecycleReactivate
	}
	return lifecycleOffboard
}

func (s *SQLEmployeeStore) Offboard(ctx context.Context, username string) (EmployeeRecord, bool, error) {
	return s.Update(ctx, username, EmployeeRecord{"active": false})
}

func (s *SQLEmployeeStore) BulkGroups(ctx context.Context, usernames []string, mode string, groups []string) ([]string, error) {
	targetGroups := normalizeGroupList(groups, false)
	changed := make([]string, 0, len(usernames))
	for _, username := range uniqueUsernames(usernames) {
		current, ok, err := s.Get(ctx, username)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		existing := deriveEmployeeGroups(current, true)
		switch mode {
		case "set":
			current["groups"] = normalizeGroupList(targetGroups, true)
		case "add":
			current["groups"] = normalizeGroupList(append(existing, targetGroups...), true)
		case "remove":
			remove := map[string]struct{}{}
			for _, group := range targetGroups {
				remove[group] = struct{}{}
			}
			next := make([]string, 0, len(existing))
			for _, group := range existing {
				if _, ok := remove[group]; !ok {
					next = append(next, group)
				}
			}
			current["groups"] = normalizeGroupList(next, true)
		default:
			return nil, errors.New("mode 必须是 add / remove / set")
		}
		if err := s.upsert(ctx, username, current); err != nil {
			return nil, err
		}
		changed = append(changed, username)
	}
	return changed, nil
}

func (s *SQLEmployeeStore) upsert(ctx context.Context, username string, record EmployeeRecord) error {
	return s.upsertWithLifecycle(ctx, username, record, lifecycleNone)
}

func (s *SQLEmployeeStore) upsertWithLifecycle(ctx context.Context, username string, record EmployeeRecord, lifecycle employeeLifecycleIntent) error {
	displayName := firstString(record.stringValue("display_name"), username)
	email := record.stringValue("email")
	status := "active"
	if record.boolValue("active") == false {
		status = "disabled"
	}
	reportsToUserID, err := s.resolveReportsToUserID(ctx, username, record.stringValue("reports_to"))
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	departmentID, departmentName, departmentKey, err := s.resolveDepartmentForEmployee(ctx, tx, record)
	if err != nil {
		return err
	}
	positionID, positionName, positionKey, err := s.resolvePositionForEmployee(ctx, tx, record, departmentID)
	if err != nil {
		return err
	}
	if departmentName != "" {
		record["department"] = departmentName
	}
	if departmentID != "" {
		record["department_id"] = departmentID
	}
	if departmentKey != "" {
		record["department_key"] = departmentKey
	}
	if positionName != "" {
		record["position"] = positionName
	}
	if positionID != "" {
		record["position_id"] = positionID
	}
	if positionKey != "" {
		record["position_key"] = positionKey
	}
	shadow := employeeSQLShadowRecord(record)
	metadataBody, _ := json.Marshal(shadow)
	var userID, mmUserID string
	err = tx.QueryRowContext(ctx, `
INSERT INTO users (username, email, display_name, status, source, mattermost_user_id, metadata, principal_type)
VALUES ($1, NULLIF($2, ''), $3, $4, 'people', NULLIF($5, ''), $6::jsonb, 'employee')
ON CONFLICT (username) DO UPDATE SET
  email = COALESCE(EXCLUDED.email, users.email),
  display_name = EXCLUDED.display_name,
  status = EXCLUDED.status,
  mattermost_user_id = COALESCE(EXCLUDED.mattermost_user_id, users.mattermost_user_id),
  principal_type = CASE
    WHEN users.principal_type = 'test' THEN 'test'
    ELSE 'employee'
  END,
  metadata = (users.metadata
    - 'username'
    - 'email'
    - 'display_name'
    - 'active'
    - 'department'
    - 'department_id'
    - 'department_key'
    - 'department_ref'
    - 'position'
    - 'position_id'
    - 'position_key'
    - 'position_ref'
    - 'timezone'
    - 'holiday_country'
    - 'mm_user_id'
    - 'mm_username'
    - 'reports_to'
    - 'direct_reports'
    - 'managed_usernames'
    - 'team_usernames'
    - 'groups'
    - 'role'
    - 'can_create_tasks'
    - 'can_assign_to_all'
    - 'receives_tasks') || CASE
      WHEN users.principal_type = 'test' THEN EXCLUDED.metadata - 'test_cohort'
      ELSE EXCLUDED.metadata
    END,
  updated_at = now()
RETURNING id, COALESCE(mattermost_user_id, '')`,
		username,
		email,
		displayName,
		status,
		record.stringValue("mm_user_id"),
		string(metadataBody),
	).Scan(&userID, &mmUserID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO employee_profiles (user_id, department, department_id, position, position_id, reports_to_user_id, groups, timezone, holiday_country, active, mattermost_username, profile, directory_visible)
VALUES (
  $1,
  $2,
  NULLIF($3, '')::uuid,
  $4,
  NULLIF($5, '')::uuid,
  NULLIF($6, '')::uuid,
  $7::text[],
  $8,
  $9,
  $10,
  $11,
  $12::jsonb,
  $13
)
ON CONFLICT (user_id) DO UPDATE SET
  department = EXCLUDED.department,
  department_id = EXCLUDED.department_id,
  position = EXCLUDED.position,
  position_id = EXCLUDED.position_id,
  reports_to_user_id = EXCLUDED.reports_to_user_id,
  groups = EXCLUDED.groups,
  timezone = EXCLUDED.timezone,
  holiday_country = EXCLUDED.holiday_country,
  active = EXCLUDED.active,
  mattermost_username = EXCLUDED.mattermost_username,
  profile = (employee_profiles.profile
    - 'username'
    - 'email'
    - 'display_name'
    - 'active'
    - 'department'
    - 'department_id'
    - 'department_key'
    - 'department_ref'
    - 'position'
    - 'position_id'
    - 'position_key'
    - 'position_ref'
    - 'timezone'
    - 'holiday_country'
    - 'mm_user_id'
    - 'mm_username'
    - 'reports_to'
    - 'direct_reports'
    - 'managed_usernames'
    - 'team_usernames'
    - 'groups'
    - 'role'
    - 'can_create_tasks'
    - 'can_assign_to_all'
    - 'receives_tasks') || CASE
      WHEN EXISTS (SELECT 1 FROM users WHERE users.id = employee_profiles.user_id AND users.principal_type = 'test')
        THEN EXCLUDED.profile - ARRAY['is_test_account', 'test_cohort']::text[]
      ELSE EXCLUDED.profile
    END,
  directory_visible = CASE
    WHEN EXISTS (SELECT 1 FROM users WHERE users.id = employee_profiles.user_id AND users.principal_type = 'test') THEN false
    ELSE employee_profiles.directory_visible
  END,
  updated_at = now()`,
		userID,
		departmentName,
		departmentID,
		positionName,
		positionID,
		reportsToUserID,
		postgresTextArray(record.stringSlice("groups")),
		record.stringValue("timezone"),
		strings.ToUpper(strings.TrimSpace(record.stringValue("holiday_country"))),
		record.boolValueDefault("active", true),
		firstString(record.stringValue("mm_username"), username),
		string(metadataBody),
		record.boolValueDefault("directory_visible", true),
	)
	if err != nil {
		return err
	}
	if err := ensureSQLUserRole(ctx, tx, userID, record.stringValue("role")); err != nil {
		return err
	}

	switch {
	case lifecycle == lifecycleOffboard && status == "disabled":
		if err := enqueueMMDeactivationTx(ctx, tx, userID, username, mmUserID); err != nil {
			return err
		}
	case lifecycle == lifecycleReactivate && status == "active":
		if err := cancelMMDeactivationTx(ctx, tx, userID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	platformauthz.InvalidateSummaryCache()
	return nil
}

func (s *SQLEmployeeStore) resolveReportsToUserID(ctx context.Context, username string, reportsTo string) (string, error) {
	username = normalizeUsername(username)
	reportsTo = normalizeUsername(reportsTo)
	if reportsTo == "" {
		return "", nil
	}
	if reportsTo == username {
		return "", errors.New("reports_to cannot reference self")
	}
	var managerUserID string
	err := s.db.QueryRowContext(ctx, `
SELECT id::text
FROM users
WHERE lower(username) = lower($1)
LIMIT 1`, reportsTo).Scan(&managerUserID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("reports_to user not found: %s", reportsTo)
	}
	if err != nil {
		return "", err
	}
	return managerUserID, nil
}

func (s *SQLEmployeeStore) resolveDepartmentForEmployee(ctx context.Context, tx *sql.Tx, record EmployeeRecord) (string, string, string, error) {
	if id := strings.TrimSpace(record.stringValue("department_id")); id != "" {
		dept, ok, err := s.lookupDepartmentByRefTx(ctx, tx, id)
		if err != nil {
			return "", "", "", err
		}
		if ok {
			return dept.ID, dept.Name, dept.Key, nil
		}
		return "", "", "", fmt.Errorf("department not found: %s", id)
	}
	if key := strings.TrimSpace(record.stringValue("department_key")); key != "" {
		dept, ok, err := s.lookupDepartmentByRefTx(ctx, tx, key)
		if err != nil {
			return "", "", "", err
		}
		if ok {
			return dept.ID, dept.Name, dept.Key, nil
		}
		return "", "", "", fmt.Errorf("department not found: %s", key)
	}
	if ref := strings.TrimSpace(record.stringValue("department_ref")); ref != "" {
		dept, ok, err := s.lookupDepartmentByRefTx(ctx, tx, ref)
		if err != nil {
			return "", "", "", err
		}
		if ok {
			return dept.ID, dept.Name, dept.Key, nil
		}
		return "", "", "", fmt.Errorf("department not found: %s", ref)
	}
	name := strings.TrimSpace(record.stringValue("department"))
	if name == "" {
		return "", "", "", nil
	}
	dept, err := ensureDepartmentRecordTx(ctx, tx, name)
	if err != nil {
		return "", "", "", err
	}
	return dept.ID, dept.Name, dept.Key, nil
}

func (s *SQLEmployeeStore) resolvePositionForEmployee(ctx context.Context, tx *sql.Tx, record EmployeeRecord, departmentID string) (string, string, string, error) {
	if id := strings.TrimSpace(record.stringValue("position_id")); id != "" {
		pos, ok, err := s.lookupPositionByRefTx(ctx, tx, id)
		if err != nil {
			return "", "", "", err
		}
		if ok {
			if departmentID != "" && pos.DepartmentID != "" && pos.DepartmentID != departmentID {
				return "", "", "", fmt.Errorf("position does not belong to selected department: %s", id)
			}
			return pos.ID, pos.Name, pos.Key, nil
		}
		return "", "", "", fmt.Errorf("position not found: %s", id)
	}
	if key := strings.TrimSpace(record.stringValue("position_key")); key != "" {
		pos, ok, err := s.lookupPositionByRefTx(ctx, tx, key)
		if err != nil {
			return "", "", "", err
		}
		if ok {
			if departmentID != "" && pos.DepartmentID != "" && pos.DepartmentID != departmentID {
				return "", "", "", fmt.Errorf("position does not belong to selected department: %s", key)
			}
			return pos.ID, pos.Name, pos.Key, nil
		}
		return "", "", "", fmt.Errorf("position not found: %s", key)
	}
	if ref := strings.TrimSpace(record.stringValue("position_ref")); ref != "" {
		pos, ok, err := s.lookupPositionByRefTx(ctx, tx, ref)
		if err != nil {
			return "", "", "", err
		}
		if ok {
			if departmentID != "" && pos.DepartmentID != "" && pos.DepartmentID != departmentID {
				return "", "", "", fmt.Errorf("position does not belong to selected department: %s", ref)
			}
			return pos.ID, pos.Name, pos.Key, nil
		}
		return "", "", "", fmt.Errorf("position not found: %s", ref)
	}
	name := strings.TrimSpace(record.stringValue("position"))
	if name == "" {
		return "", "", "", nil
	}
	pos, err := ensurePositionRecordTx(ctx, tx, name, departmentID)
	if err != nil {
		return "", "", "", err
	}
	return pos.ID, pos.Name, pos.Key, nil
}

func (s *SQLEmployeeStore) lookupDepartmentByRefTx(ctx context.Context, tx *sql.Tx, ref string) (DepartmentRecord, bool, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return DepartmentRecord{}, false, nil
	}
	rows, err := tx.QueryContext(ctx, `
SELECT
  d.id::text,
  d.key,
  d.name,
  COALESCE(parent.id::text, ''),
  COALESCE(parent.name, ''),
  COALESCE(lead.username, ''),
  d.sort_order,
  d.active,
  COUNT(ep.user_id) FILTER (
    WHERE COALESCE(ep.active, true)
      AND COALESCE(u.status, 'active') NOT IN ('disabled', 'deleted')
  )::int,
  d.company_id::text,
  COALESCE(co.name, '')
FROM departments d
LEFT JOIN companies co ON co.id = d.company_id
LEFT JOIN departments parent ON parent.id = d.parent_department_id
LEFT JOIN users lead ON lead.id = d.lead_user_id
LEFT JOIN employee_profiles ep ON ep.department_id = d.id
LEFT JOIN users u ON u.id = ep.user_id
WHERE `+sqlref.UUIDEq("d.id", "$1")+` OR lower(d.key) = lower($1) OR lower(d.name) = lower($1)
GROUP BY d.id, d.key, d.name, parent.id, parent.name, lead.username, d.sort_order, d.active, d.company_id, co.name
LIMIT 1`, ref)
	if err != nil {
		return DepartmentRecord{}, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return DepartmentRecord{}, false, rows.Err()
	}
	record, err := scanDepartmentRecord(rows)
	if err != nil {
		return DepartmentRecord{}, false, err
	}
	return record, true, rows.Err()
}

func (s *SQLEmployeeStore) lookupPositionByRefTx(ctx context.Context, tx *sql.Tx, ref string) (PositionRecord, bool, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return PositionRecord{}, false, nil
	}
	rows, err := tx.QueryContext(ctx, `
SELECT
  p.id::text,
  p.key,
  p.name,
  COALESCE(d.id::text, ''),
  COALESCE(d.key, ''),
  COALESCE(d.name, ''),
  p.sort_order,
  p.active,
  COUNT(ep.user_id) FILTER (
    WHERE COALESCE(ep.active, true)
      AND COALESCE(u.status, 'active') NOT IN ('disabled', 'deleted')
  )::int
FROM positions p
LEFT JOIN departments d ON d.id = p.department_id
LEFT JOIN employee_profiles ep ON ep.position_id = p.id
LEFT JOIN users u ON u.id = ep.user_id
WHERE `+sqlref.UUIDEq("p.id", "$1")+` OR lower(p.key) = lower($1) OR lower(p.name) = lower($1)
GROUP BY p.id, p.key, p.name, d.id, d.key, d.name, p.sort_order, p.active
LIMIT 1`, ref)
	if err != nil {
		return PositionRecord{}, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return PositionRecord{}, false, rows.Err()
	}
	record, err := scanPositionRecord(rows)
	if err != nil {
		return PositionRecord{}, false, err
	}
	return record, true, rows.Err()
}

func scanEmployeeRow(rows interface {
	Scan(dest ...any) error
}) (EmployeeRecord, error) {
	var username string
	var email string
	var displayName string
	var status string
	var mattermostUserID string
	var departmentID string
	var departmentKey string
	var department string
	var positionID string
	var positionKey string
	var position string
	var timezone string
	var holidayCountry string
	var active bool
	var mattermostUsername string
	var reportsToUsername string
	var groupsJSON string
	var profileJSON string
	var rolesText string
	var roleNames string
	if err := rows.Scan(&username, &email, &displayName, &status, &mattermostUserID, &departmentID, &departmentKey, &department, &positionID, &positionKey, &position, &timezone, &holidayCountry, &active, &mattermostUsername, &reportsToUsername, &groupsJSON, &profileJSON, &rolesText, &roleNames); err != nil {
		return nil, err
	}
	record := EmployeeRecord{}
	_ = json.Unmarshal([]byte(profileJSON), &record)
	clearStructuredEmployeeFields(record)
	record["username"] = username
	record["email"] = email
	record["display_name"] = displayName
	record["active"] = active && status != "disabled" && status != "deleted"
	record["department"] = department
	record["department_id"] = strings.TrimSpace(departmentID)
	record["department_key"] = strings.TrimSpace(departmentKey)
	record["position"] = position
	record["position_id"] = strings.TrimSpace(positionID)
	record["position_key"] = strings.TrimSpace(positionKey)
	record["timezone"] = timezone
	record["holiday_country"] = holidayCountry
	record["mm_user_id"] = mattermostUserID
	record["mm_username"] = firstString(mattermostUsername, username)
	record["role"] = employeePrimaryRole(rolesText, record)
	display := employeeDisplayRole(rolesText, record, platformauthz.RoleNamesFromJSON(roleNames))
	record["role_key"] = display.Key
	record["role_label"] = display.Label
	if reportsToUsername != "" {
		record["reports_to"] = reportsToUsername
	} else {
		delete(record, "reports_to")
	}
	var groups []string
	_ = json.Unmarshal([]byte(groupsJSON), &groups)
	if len(groups) > 0 {
		record["groups"] = normalizeGroupList(groups, true)
	}
	return record, nil
}

var errEmployeeExists = errors.New("employee already exists")

func applyEmployeePatch(record EmployeeRecord, patch EmployeeRecord) {
	if record == nil || patch == nil {
		return
	}
	allowed := map[string]struct{}{
		"role": {}, "skills": {}, "reports_to": {}, "direct_reports": {}, "active": {},
		"timezone": {}, "holiday_country": {}, "display_name": {}, "department": {}, "groups": {}, "position": {},
		"department_id": {}, "department_key": {}, "department_ref": {},
		"position_id": {}, "position_key": {}, "position_ref": {},
		"can_create_tasks": {}, "can_assign_to_all": {}, "receives_tasks": {},
		"email": {}, "mm_username": {}, "mm_user_id": {},
		"profile": {}, "generated_at": {}, "period": {}, "summary": {}, "keywords": {},
		"highlights": {}, "lowlights": {}, "metrics": {},
		"welcome_done": {}, "welcome_done_at": {},
		"mm_password_enc": {}, "mm_password_reset_at": {}, "session_invalidated_at": {},
		"avatar_ext": {}, "avatar_updated_at": {},
	}
	for key := range allowed {
		if _, ok := patch[key]; !ok {
			continue
		}
		if patch[key] == nil && (key == "reports_to" || key == "department" || key == "groups" || key == "department_id" || key == "department_key" || key == "department_ref" || key == "position_id" || key == "position_key" || key == "position_ref") {
			delete(record, key)
			continue
		}
		if key == "groups" {
			record[key] = normalizeGroupList(toStringSlice(patch[key]), true)
			continue
		}
		record[key] = patch[key]
	}

	clearOverriddenOrgRefs(record, patch, "department")
	clearOverriddenOrgRefs(record, patch, "position")
	if _, ok := patch["department"]; ok {
		if _, keepID := patch["department_id"]; !keepID {
			if _, keepKey := patch["department_key"]; !keepKey {
				if _, keepRef := patch["department_ref"]; !keepRef {
					delete(record, "department_id")
					delete(record, "department_key")
				}
			}
		}
	}
	if _, ok := patch["position"]; ok {
		if _, keepID := patch["position_id"]; !keepID {
			if _, keepKey := patch["position_key"]; !keepKey {
				if _, keepRef := patch["position_ref"]; !keepRef {
					delete(record, "position_id")
					delete(record, "position_key")
				}
			}
		}
	}
}

func normalizeEmployeeRecordForView(record EmployeeRecord) EmployeeRecord {
	out := cloneRecord(record)
	if out == nil {
		return nil
	}
	delete(out, "department_ref")
	delete(out, "position_ref")
	role := employeePrimaryRole("", out)
	out["role"] = role
	if _, ok := out["can_create_tasks"]; !ok {
		out["can_create_tasks"] = employeeRoleCanCreateTasks(role)
	}
	if _, ok := out["can_assign_to_all"]; !ok {
		out["can_assign_to_all"] = employeeRoleCanAssignToAll(role)
	}
	if _, ok := out["receives_tasks"]; !ok {
		out["receives_tasks"] = !strings.EqualFold(role, "bot")
	}
	out["derived_groups"] = deriveEmployeeGroups(out, true)
	if groups, ok := out["groups"]; ok {
		out["groups"] = normalizeGroupList(toStringSlice(groups), true)
	}
	return out
}

func adminMembersSnapshot(db map[string]EmployeeRecord) map[string]any {
	usernames := make([]string, 0, len(db))
	for username := range db {
		if username != "" && !strings.HasPrefix(username, "_") {
			usernames = append(usernames, username)
		}
	}
	sort.Strings(usernames)
	members := make([]EmployeeRecord, 0, len(usernames))
	seenDepartments := map[string]struct{}{}
	departments := []string{}
	for _, username := range usernames {
		record := normalizeEmployeeRecordForView(db[username])
		record["username"] = firstString(record.stringValue("username"), username)
		members = append(members, record)
		department := strings.TrimSpace(record.stringValue("department"))
		if department != "" {
			if _, ok := seenDepartments[department]; !ok {
				seenDepartments[department] = struct{}{}
				departments = append(departments, department)
			}
		}
	}
	sort.Strings(departments)
	generatedAt := time.Now().UTC().Format(time.RFC3339)
	return map[string]any{
		"generated_at": generatedAt,
		"fetched_at":   generatedAt,
		"members":      members,
		"count":        len(members),
		"departments":  departments,
	}
}

func deriveEmployeeGroups(record EmployeeRecord, includeAllStaff bool) []string {
	if groups, ok := record["groups"]; ok {
		return normalizeGroupList(toStringSlice(groups), includeAllStaff)
	}
	return normalizeGroupList(inferRoleGroups(record.stringValue("role")), includeAllStaff)
}

func inferRoleGroups(role string) []string {
	normalized := strings.ToLower(strings.TrimSpace(role))
	if normalized == "" {
		return nil
	}
	if strings.Contains(normalized, "ceo") || strings.Contains(normalized, "founder") || strings.Contains(normalized, "manager") {
		return []string{"mgmt"}
	}
	return nil
}

func clearStructuredEmployeeFields(record EmployeeRecord) {
	if record == nil {
		return
	}
	for _, key := range []string{
		"username",
		"email",
		"display_name",
		"active",
		"department",
		"department_id",
		"department_key",
		"department_ref",
		"position",
		"position_id",
		"position_key",
		"position_ref",
		"timezone",
		"holiday_country",
		"mm_user_id",
		"mm_username",
		"reports_to",
		"direct_reports",
		"managed_usernames",
		"team_usernames",
		"groups",
		"role",
		"role_key",
		"role_label",
		"can_create_tasks",
		"can_assign_to_all",
		"receives_tasks",
	} {
		delete(record, key)
	}
}

func employeeSQLShadowRecord(record EmployeeRecord) EmployeeRecord {
	out := cloneRecord(record)
	clearStructuredEmployeeFields(out)
	return out
}

func employeePrimaryRole(rolesText string, record EmployeeRecord) string {
	for _, role := range splitEmployeeRoles(rolesText) {
		if role != "system_user" && role != "system_admin" {
			return role
		}
	}
	if role := normalizeUsername(record.stringValue("role")); role != "" {
		return role
	}
	return "member"
}

func employeeDisplayRole(rolesText string, record EmployeeRecord, names map[string]string) platformauthz.DisplayRole {
	roles := splitEmployeeRoles(rolesText)
	if len(roles) == 0 {
		roles = []string{employeePrimaryRole("", record)}
	}
	return platformauthz.DisplayRoleFor(roles, names)
}

func splitEmployeeRoles(rolesText string) []string {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(rolesText)))
	if len(fields) == 0 {
		return nil
	}
	return fields
}

func employeeRoleCanCreateTasks(role string) bool {
	switch normalizeUsername(role) {
	case "super_admin", "boss", "ceo", "manager":
		return true
	default:
		return false
	}
}

func employeeRoleCanAssignToAll(role string) bool {
	switch normalizeUsername(role) {
	case "super_admin", "boss", "ceo":
		return true
	default:
		return false
	}
}

func ensureSQLUserRole(ctx context.Context, tx *sql.Tx, userID string, role string) error {
	var bound bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM user_roles WHERE user_id = $1::uuid)`, userID).Scan(&bound); err != nil {
		return err
	}
	if bound {
		return nil
	}
	role = normalizeUsername(role)
	if role == "" {
		role = "member"
	}
	result, err := tx.ExecContext(ctx, `
INSERT INTO user_roles (user_id, role_id)
SELECT $1::uuid, id
FROM roles
WHERE key = $2`, userID, role)
	if err != nil {
		return err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {

		if role != "member" {
			log.Printf("[people] 未知角色 %q(user=%s)不在 roles 表,回退为 member", role, userID)
			fallback, ferr := tx.ExecContext(ctx, `
INSERT INTO user_roles (user_id, role_id)
SELECT $1::uuid, id FROM roles WHERE key = 'member'`, userID)
			if ferr != nil {
				return ferr
			}
			if n, _ := fallback.RowsAffected(); n > 0 {
				return nil
			}
		}
		return fmt.Errorf("unknown role: %s", role)
	}
	return nil
}

func ensureDepartmentRef(ctx context.Context, tx *sql.Tx, name string) (string, error) {
	record, err := ensureDepartmentRecordTx(ctx, tx, name)
	if err != nil {
		return "", err
	}
	return record.ID, nil
}

func ensureDepartmentRecordTx(ctx context.Context, tx *sql.Tx, name string) (DepartmentRecord, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return DepartmentRecord{}, nil
	}
	record, ok, err := (&SQLEmployeeStore{}).lookupDepartmentByRefTx(ctx, tx, name)
	if err != nil {
		return DepartmentRecord{}, err
	}
	if ok {
		return record, nil
	}
	var departmentID string
	err = tx.QueryRowContext(ctx, `
INSERT INTO departments (key, name, active)
VALUES ($1, $2, true)
RETURNING id::text`, stableOrgKey("dept", name), name).Scan(&departmentID)
	if err != nil {
		return DepartmentRecord{}, err
	}
	return DepartmentRecord{ID: departmentID, Key: stableOrgKey("dept", name), Name: name, Active: true}, nil
}

func ensurePositionRef(ctx context.Context, tx *sql.Tx, name string, departmentID string) (string, error) {
	record, err := ensurePositionRecordTx(ctx, tx, name, departmentID)
	if err != nil {
		return "", err
	}
	return record.ID, nil
}

func ensurePositionRecordTx(ctx context.Context, tx *sql.Tx, name string, departmentID string) (PositionRecord, error) {
	name = strings.TrimSpace(name)
	departmentID = strings.TrimSpace(departmentID)
	if name == "" {
		return PositionRecord{}, nil
	}
	record, ok, err := (&SQLEmployeeStore{}).lookupPositionByRefTx(ctx, tx, name)
	if err != nil {
		return PositionRecord{}, err
	}
	if ok && strings.TrimSpace(record.DepartmentID) == departmentID {
		return record, nil
	}
	var positionID string
	err = tx.QueryRowContext(ctx, `
INSERT INTO positions (key, name, department_id, active)
VALUES ($1, $2, NULLIF($3, '')::uuid, true)
RETURNING id::text`, stableOrgKey("pos", departmentID+"|"+name), name, departmentID).Scan(&positionID)
	if err != nil {
		return PositionRecord{}, err
	}
	return PositionRecord{ID: positionID, Key: stableOrgKey("pos", departmentID+"|"+name), Name: name, DepartmentID: departmentID, Active: true}, nil
}

func stableOrgKey(prefix string, value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	sum := md5.Sum([]byte(prefix + "|" + value))
	return prefix + "-" + hex.EncodeToString(sum[:])[:12]
}

func normalizeGroupList(values []string, includeAllStaff bool) []string {
	seen := map[string]struct{}{}
	out := []string{}
	if includeAllStaff {
		seen["all_staff"] = struct{}{}
		out = append(out, "all_staff")
	}
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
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

func uniqueUsernames(values []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(values))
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

func cloneRecord(record EmployeeRecord) EmployeeRecord {
	if record == nil {
		return nil
	}
	out := make(EmployeeRecord, len(record))
	for key, value := range record {
		out[key] = value
	}
	return out
}

func (r EmployeeRecord) stringValue(key string) string {
	if r == nil {
		return ""
	}
	value, ok := r[key]
	if !ok || value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

func (r EmployeeRecord) boolValue(key string) bool {
	return r.boolValueDefault(key, false)
}

func (r EmployeeRecord) boolValueDefault(key string, fallback bool) bool {
	if r == nil {
		return fallback
	}
	value, ok := r[key]
	if !ok {
		return fallback
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return strings.EqualFold(typed, "true") || typed == "1"
	default:
		return fallback
	}
}

func (r EmployeeRecord) stringSlice(key string) []string {
	if r == nil {
		return nil
	}
	return toStringSlice(r[key])
}

func toStringSlice(value any) []string {
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text := strings.TrimSpace(fmt.Sprint(item)); text != "" {
				out = append(out, text)
			}
		}
		return out
	case nil:
		return nil
	default:
		text := strings.TrimSpace(fmt.Sprint(typed))
		if text == "" {
			return nil
		}
		return []string{text}
	}
}

func normalizeUsername(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func firstString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func postgresTextArray(values []string) string {
	values = normalizeGroupList(values, false)
	parts := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.ReplaceAll(value, `\`, `\\`)
		value = strings.ReplaceAll(value, `"`, `\"`)
		parts = append(parts, `"`+value+`"`)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func clearOverriddenOrgRefs(record EmployeeRecord, patch EmployeeRecord, prefix string) {
	order := []string{prefix + "_id", prefix + "_key", prefix + "_ref"}
	for i, key := range order {
		value, ok := patch[key]
		if !ok || value == nil {
			continue
		}
		for _, higher := range order[:i] {
			if _, given := patch[higher]; !given {
				delete(record, higher)
			}
		}
		return
	}
}
