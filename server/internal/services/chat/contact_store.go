package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"strings"
	"sync"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/hotcache"
)

type ContactDirectory interface {
	List(ctx context.Context) ([]ContactRecord, error)
	Get(ctx context.Context, username string) (ContactRecord, bool, error)
}

type ScopedContactDirectory interface {
	ListVisibleTo(ctx context.Context, viewerUsername string) ([]ContactRecord, error)
	GetVisibleTo(ctx context.Context, viewerUsername string, username string) (ContactRecord, bool, error)
}

type ChannelScopeDirectory interface {
	SharesScope(ctx context.Context, viewerUsername string, targetUsername string) (bool, error)
}

type ContactRecord struct {
	Username    string
	DisplayName string
	Role        string

	RoleKey          string
	RoleLabel        string
	Position         string
	Department       string
	Email            string
	MattermostUserID string
	Active           bool
}

type FileContactDirectory struct {
	path string
	mu   sync.Mutex
}

func NewFileContactDirectory(path string) *FileContactDirectory {
	return &FileContactDirectory{path: path}
}

func (d *FileContactDirectory) List(_ context.Context) ([]ContactRecord, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	records, err := d.loadLocked()
	if err != nil {
		return nil, err
	}
	out := make([]ContactRecord, 0, len(records))
	for username, record := range records {
		contact := contactFromMap(username, record)
		if contact.Username == "" || strings.HasPrefix(contact.Username, "_") {
			continue
		}
		out = append(out, contact)
	}
	sortContacts(out)
	return out, nil
}

func (d *FileContactDirectory) Get(ctx context.Context, username string) (ContactRecord, bool, error) {
	contacts, err := d.List(ctx)
	if err != nil {
		return ContactRecord{}, false, err
	}
	username = normalizeUsername(username)
	for _, contact := range contacts {
		if contact.Username == username {
			return contact, true, nil
		}
	}
	return ContactRecord{}, false, nil
}

func (d *FileContactDirectory) loadLocked() (map[string]map[string]any, error) {
	if d.path == "" {
		return map[string]map[string]any{}, nil
	}
	body, err := os.ReadFile(d.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]map[string]any{}, nil
		}
		return nil, err
	}
	raw := map[string]any{}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	out := map[string]map[string]any{}
	for key, value := range raw {
		record, ok := value.(map[string]any)
		if !ok || record == nil {
			continue
		}
		out[key] = record
	}
	return out, nil
}

type SQLContactDirectory struct {
	db         *sql.DB
	scopeCache *hotcache.Cache[struct{}, scopeUserSnapshot]
}

func NewSQLContactDirectory(db *sql.DB) *SQLContactDirectory {
	return &SQLContactDirectory{db: db, scopeCache: newScopeUserCache()}
}

func (d *SQLContactDirectory) List(ctx context.Context) ([]ContactRecord, error) {
	rows, err := d.db.QueryContext(ctx, `
SELECT
  u.username,
  COALESCE(NULLIF(u.display_name, ''), u.username),
  COALESCE(u.email, ''),
  COALESCE(NULLIF(array_to_string(array_agg(DISTINCT role.key) FILTER (WHERE role.key IS NOT NULL AND role.key NOT IN ('system_user', 'system_admin')), ' '), ''), 'member'),
  COALESCE(NULLIF(dept.name, ''), ep.department, ''),
  COALESCE(u.mattermost_user_id, ''),
  ep.active,
  COALESCE(u.status, 'active'),
  COALESCE(NULLIF(pos.name, ''), ep.position, ''),
  `+platformauthz.RoleNamesSQL+`
FROM users u
JOIN employee_profiles ep ON ep.user_id = u.id
LEFT JOIN departments dept ON dept.id = ep.department_id
LEFT JOIN positions pos ON pos.id = ep.position_id
LEFT JOIN user_roles ur ON ur.user_id = u.id
LEFT JOIN roles role ON role.id = ur.role_id
WHERE u.principal_type = 'employee'
  AND ep.directory_visible
GROUP BY
  u.username,
  u.display_name,
  u.email,
  dept.name,
  ep.department,
  u.mattermost_user_id,
  ep.active,
  u.status,
  pos.name,
  ep.position
ORDER BY lower(u.username)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ContactRecord{}
	for rows.Next() {
		var contact ContactRecord
		var status string
		var roleNames string
		if err := rows.Scan(&contact.Username, &contact.DisplayName, &contact.Email, &contact.Role, &contact.Department, &contact.MattermostUserID, &contact.Active, &status, &contact.Position, &roleNames); err != nil {
			return nil, err
		}
		contact = withContactDisplayRole(contact, platformauthz.RoleNamesFromJSON(roleNames))
		contact = normalizeContact(contact)
		contact.Active = contact.Active && status != "disabled" && status != "deleted"
		if contact.Username == "" || strings.HasPrefix(contact.Username, "_") {
			continue
		}
		out = append(out, contact)
	}
	sortContacts(out)
	return out, rows.Err()
}

func (d *SQLContactDirectory) Get(ctx context.Context, username string) (ContactRecord, bool, error) {
	username = normalizeUsername(username)
	if username == "" {
		return ContactRecord{}, false, nil
	}
	rows, err := d.List(ctx)
	if err != nil {
		return ContactRecord{}, false, err
	}
	for _, contact := range rows {
		if contact.Username == username {
			return contact, true, nil
		}
	}
	return ContactRecord{}, false, nil
}

func (d *SQLContactDirectory) listVisibleToSQL(ctx context.Context, viewerUsername string, includeInactive bool) ([]ContactRecord, error) {
	rows, err := d.db.QueryContext(ctx, `
WITH viewer AS (
  SELECT
    u.principal_type,
    lower(BTRIM(COALESCE(u.metadata->>'test_cohort', ''))) AS test_cohort,
    COALESCE(u.status, 'active') AS status,
    ep.active,
    ep.directory_visible
  FROM users u
  JOIN employee_profiles ep ON ep.user_id = u.id
  WHERE lower(u.username) = lower($1)
  LIMIT 1
)
SELECT
  u.username,
  COALESCE(NULLIF(u.display_name, ''), u.username),
  COALESCE(u.email, ''),
  COALESCE(NULLIF(array_to_string(array_agg(DISTINCT role.key) FILTER (WHERE role.key IS NOT NULL AND role.key NOT IN ('system_user', 'system_admin')), ' '), ''), 'member'),
  COALESCE(NULLIF(dept.name, ''), ep.department, ''),
  COALESCE(u.mattermost_user_id, ''),
  ep.active,
  COALESCE(u.status, 'active'),
  COALESCE(NULLIF(pos.name, ''), ep.position, ''),
  `+platformauthz.RoleNamesSQL+`
FROM users u
JOIN employee_profiles ep ON ep.user_id = u.id
LEFT JOIN departments dept ON dept.id = ep.department_id
LEFT JOIN positions pos ON pos.id = ep.position_id
LEFT JOIN user_roles ur ON ur.user_id = u.id
LEFT JOIN roles role ON role.id = ur.role_id
CROSS JOIN viewer v
WHERE v.status = 'active'
  AND v.active
  AND ($2::boolean OR (COALESCE(u.status, 'active') = 'active' AND ep.active))
  AND (
    (v.principal_type = 'employee' AND v.directory_visible
      AND u.principal_type = 'employee' AND ep.directory_visible)
    OR
    (v.principal_type = 'test' AND v.test_cohort <> ''
      AND u.principal_type = 'test'
      AND lower(BTRIM(COALESCE(u.metadata->>'test_cohort', ''))) = v.test_cohort)
  )
GROUP BY
  u.username,
  u.display_name,
  u.email,
  dept.name,
  ep.department,
  u.mattermost_user_id,
  ep.active,
  u.status,
  pos.name,
  ep.position
ORDER BY lower(u.username)`, viewerUsername, includeInactive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ContactRecord{}
	for rows.Next() {
		var contact ContactRecord
		var status string
		var roleNames string
		if err := rows.Scan(&contact.Username, &contact.DisplayName, &contact.Email, &contact.Role, &contact.Department, &contact.MattermostUserID, &contact.Active, &status, &contact.Position, &roleNames); err != nil {
			return nil, err
		}
		contact = withContactDisplayRole(contact, platformauthz.RoleNamesFromJSON(roleNames))
		contact = normalizeContact(contact)
		contact.Active = contact.Active && status == "active"
		if contact.Username == "" || strings.HasPrefix(contact.Username, "_") {
			continue
		}
		out = append(out, contact)
	}
	sortContacts(out)
	return out, rows.Err()
}

func (d *SQLContactDirectory) GetVisibleTo(ctx context.Context, viewerUsername string, username string) (ContactRecord, bool, error) {
	username = normalizeUsername(username)
	if username == "" {
		return ContactRecord{}, false, nil
	}
	contacts, err := d.ListVisibleTo(ctx, viewerUsername)
	if err != nil {
		return ContactRecord{}, false, err
	}
	for _, contact := range contacts {
		if contact.Username == username {
			return contact, true, nil
		}
	}
	return ContactRecord{}, false, nil
}

func (d *SQLContactDirectory) sharesScopeSQL(ctx context.Context, viewerUsername string, targetUsername string) (bool, error) {
	viewerUsername = normalizeUsername(viewerUsername)
	targetUsername = normalizeUsername(targetUsername)
	if viewerUsername == "" || targetUsername == "" {
		return false, nil
	}
	var shared bool
	err := d.db.QueryRowContext(ctx, `
SELECT EXISTS (
  SELECT 1
  FROM users viewer
  JOIN users target ON lower(target.username) = lower($2)
  WHERE lower(viewer.username) = lower($1)
    AND (
      (viewer.principal_type = 'employee' AND target.principal_type = 'employee')
      OR
      (viewer.principal_type = 'test'
        AND target.principal_type = 'test'
        AND BTRIM(COALESCE(viewer.metadata->>'test_cohort', '')) <> ''
        AND lower(BTRIM(COALESCE(viewer.metadata->>'test_cohort', ''))) = lower(BTRIM(COALESCE(target.metadata->>'test_cohort', ''))))
    )
)`, viewerUsername, targetUsername).Scan(&shared)
	return shared, err
}

func contactFromMap(username string, record map[string]any) ContactRecord {
	contact := ContactRecord{
		Username:         firstString(anyString(record["username"]), username),
		DisplayName:      anyString(record["display_name"]),
		Role:             anyString(record["role"]),
		RoleKey:          anyString(record["role_key"]),
		RoleLabel:        anyString(record["role_label"]),
		Position:         anyString(record["position"]),
		Department:       anyString(record["department"]),
		Email:            anyString(record["email"]),
		MattermostUserID: firstString(anyString(record["mm_user_id"]), anyString(record["mm_uid"])),
		Active:           anyBoolDefault(record["active"], true),
	}
	return normalizeContact(contact)
}

func normalizeContact(contact ContactRecord) ContactRecord {
	contact.Username = normalizeUsername(contact.Username)
	contact.DisplayName = strings.TrimSpace(contact.DisplayName)
	if contact.DisplayName == "" {
		contact.DisplayName = contact.Username
	}
	contact.Role = firstString(strings.TrimSpace(contact.Role), "member")
	if contact.RoleKey == "" || contact.RoleLabel == "" {
		contact = withContactDisplayRole(contact, nil)
	}
	contact.Position = strings.TrimSpace(contact.Position)
	contact.Department = strings.TrimSpace(contact.Department)
	contact.Email = strings.TrimSpace(contact.Email)
	contact.MattermostUserID = strings.TrimSpace(contact.MattermostUserID)
	return contact
}

func withContactDisplayRole(contact ContactRecord, names map[string]string) ContactRecord {
	display := platformauthz.DisplayRoleFor(strings.Fields(contact.Role), names)
	contact.RoleKey, contact.RoleLabel = display.Key, display.Label
	return contact
}

func sortContacts(contacts []ContactRecord) {
	sort.Slice(contacts, func(i, j int) bool {
		return contacts[i].Username < contacts[j].Username
	})
}

func anyString(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case nil:
		return ""
	default:
		body, _ := json.Marshal(typed)
		return strings.Trim(strings.TrimSpace(string(body)), `"`)
	}
}

func anyBoolDefault(value any, fallback bool) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return typed == "true" || typed == "1" || typed == "yes"
	case nil:
		return fallback
	default:
		return fallback
	}
}
