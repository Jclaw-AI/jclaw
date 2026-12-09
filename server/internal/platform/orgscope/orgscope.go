package orgscope

import (
	"context"
	"database/sql"
	"sort"
	"strings"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
)

type Employee struct {
	Username    string
	DisplayName string
	Department  string
	Position    string
	Role        string

	RoleKey   string
	RoleLabel string
	ReportsTo string
	Timezone  string

	HolidayCountry string
	Active         bool
}

func directoryFromDB(ctx context.Context, db *sql.DB) (map[string]Employee, error) {
	rows, err := db.QueryContext(ctx, `
SELECT
  u.username,
  COALESCE(NULLIF(u.display_name, ''), u.username),
  COALESCE(NULLIF(dept.name, ''), ep.department, ''),
  COALESCE(NULLIF(pos.name, ''), ep.position, ''),
  COALESCE(NULLIF(array_to_string(array_agg(DISTINCT role.key) FILTER (WHERE role.key IS NOT NULL AND role.key NOT IN ('system_user', 'system_admin')), ' '), ''), 'member'),
  COALESCE(manager.username, ''),
  COALESCE(ep.timezone, ''),
  COALESCE(ep.holiday_country, ''),
  COALESCE(ep.active, true),
  COALESCE(u.status, 'active'),
  `+platformauthz.RoleNamesSQL+`
FROM users u
LEFT JOIN employee_profiles ep ON ep.user_id = u.id
LEFT JOIN departments dept ON dept.id = ep.department_id
LEFT JOIN positions pos ON pos.id = ep.position_id
LEFT JOIN users manager ON manager.id = ep.reports_to_user_id
LEFT JOIN user_roles ur ON ur.user_id = u.id
LEFT JOIN roles role ON role.id = ur.role_id
WHERE u.principal_type = 'employee'
GROUP BY
  u.username,
  u.display_name,
  dept.name,
  ep.department,
  pos.name,
  ep.position,
  manager.username,
  ep.timezone,
  ep.holiday_country,
  ep.active,
  u.status
ORDER BY lower(u.username)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Employee{}
	for rows.Next() {
		var employee Employee
		var status string
		var roleNames string
		if err := rows.Scan(
			&employee.Username,
			&employee.DisplayName,
			&employee.Department,
			&employee.Position,
			&employee.Role,
			&employee.ReportsTo,
			&employee.Timezone,
			&employee.HolidayCountry,
			&employee.Active,
			&status,
			&roleNames,
		); err != nil {
			return nil, err
		}
		employee.Username = normalizeUsername(employee.Username)
		employee.DisplayName = firstNonEmpty(strings.TrimSpace(employee.DisplayName), employee.Username)
		employee.Department = strings.TrimSpace(employee.Department)
		employee.Position = strings.TrimSpace(employee.Position)
		employee.Role = firstNonEmpty(normalizeUsername(employee.Role), "member")
		display := platformauthz.DisplayRoleFor(strings.Fields(employee.Role), platformauthz.RoleNamesFromJSON(roleNames))
		employee.RoleKey, employee.RoleLabel = display.Key, display.Label
		employee.ReportsTo = normalizeUsername(employee.ReportsTo)
		employee.Timezone = strings.TrimSpace(employee.Timezone)
		employee.HolidayCountry = strings.ToUpper(strings.TrimSpace(employee.HolidayCountry))
		employee.Active = employee.Active && status != "disabled" && status != "deleted"
		if employee.Username == "" || strings.HasPrefix(employee.Username, "_") {
			continue
		}
		out[employee.Username] = employee
	}
	return out, rows.Err()
}

func DescendantUsernames(ctx context.Context, db *sql.DB, actor string) ([]string, error) {
	actor = normalizeUsername(actor)
	if actor == "" {
		return []string{}, nil
	}
	rows, err := db.QueryContext(ctx, `
WITH RECURSIVE report_tree(user_id, username) AS (
  SELECT child.id, child.username
  FROM users parent
  JOIN employee_profiles child_ep ON child_ep.reports_to_user_id = parent.id
  JOIN users child ON child.id = child_ep.user_id
  WHERE lower(parent.username) = lower($1)
    AND child.status NOT IN ('disabled', 'deleted')
    AND COALESCE(child_ep.active, true)
  UNION
  SELECT child.id, child.username
  FROM report_tree tree
  JOIN employee_profiles child_ep ON child_ep.reports_to_user_id = tree.user_id
  JOIN users child ON child.id = child_ep.user_id
  WHERE child.status NOT IN ('disabled', 'deleted')
    AND COALESCE(child_ep.active, true)
)
SELECT username
FROM report_tree
ORDER BY lower(username)`, actor)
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
		if username == "" || username == actor {
			continue
		}
		out = append(out, username)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(out)
	return uniqueUsernames(out), nil
}

func DepartmentUsernames(ctx context.Context, db *sql.DB, actor string, includeChildren bool) ([]string, error) {
	actor = normalizeUsername(actor)
	if actor == "" {
		return []string{}, nil
	}
	query := `
WITH actor_department(id) AS (
  SELECT ep.department_id
  FROM users u
  JOIN employee_profiles ep ON ep.user_id = u.id
  WHERE lower(u.username) = lower($1)
    AND ep.department_id IS NOT NULL
  LIMIT 1
)
SELECT u.username
FROM actor_department ad
JOIN employee_profiles ep ON ep.department_id = ad.id
JOIN users u ON u.id = ep.user_id
WHERE u.status NOT IN ('disabled', 'deleted')
  AND COALESCE(ep.active, true)
ORDER BY lower(u.username)`
	if includeChildren {
		query = `
WITH RECURSIVE actor_department(id) AS (
  SELECT ep.department_id
  FROM users u
  JOIN employee_profiles ep ON ep.user_id = u.id
  WHERE lower(u.username) = lower($1)
    AND ep.department_id IS NOT NULL
  LIMIT 1
),
department_tree(id) AS (
  SELECT id FROM actor_department
  UNION
  SELECT child.id
  FROM departments child
  JOIN department_tree parent ON child.parent_department_id = parent.id
)
SELECT u.username
FROM department_tree dt
JOIN employee_profiles ep ON ep.department_id = dt.id
JOIN users u ON u.id = ep.user_id
WHERE u.status NOT IN ('disabled', 'deleted')
  AND COALESCE(ep.active, true)
ORDER BY lower(u.username)`
	}
	rows, err := db.QueryContext(ctx, query, actor)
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
		if username == "" {
			continue
		}
		out = append(out, username)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(out)
	return uniqueUsernames(out), nil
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

func normalizeUsername(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
