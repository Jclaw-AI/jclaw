package authz

import (
	"context"
	"database/sql"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
)

type Summary struct {
	Authenticated    bool              `json:"authenticated"`
	Username         string            `json:"username,omitempty"`
	Roles            []string          `json:"roles,omitempty"`
	Permissions      []string          `json:"permissions,omitempty"`
	DirectGrants     []string          `json:"direct_grants,omitempty"`
	DirectDenies     []string          `json:"direct_denies,omitempty"`
	PermissionGroups []PermissionGroup `json:"permission_groups,omitempty"`
	Source           string            `json:"source,omitempty"`
}

func summaryForPrincipalUncached(ctx context.Context, db *sql.DB, username string, mattermostUserID string) (Summary, bool, error) {
	if db == nil {
		return Summary{}, false, nil
	}
	username = normalizePrincipal(username)
	mattermostUserID = strings.TrimSpace(mattermostUserID)
	if username == "" && mattermostUserID == "" {
		return Summary{}, false, nil
	}
	var userID string
	var dbUsername string
	var status string
	err := db.QueryRowContext(ctx, `
	SELECT CAST(u.id AS text), u.username, COALESCE(NULLIF(u.status, ''), 'active')
	FROM users u
	WHERE ($1 <> '' AND lower(u.username) = lower($1))
	   OR ($2 <> '' AND u.mattermost_user_id = $2)
	LIMIT 1`, username, mattermostUserID).Scan(&userID, &dbUsername, &status)
	if err == sql.ErrNoRows {
		return Summary{}, false, nil
	}
	if err != nil {
		return Summary{}, false, err
	}
	if isDisabledStatus(status) {
		return Summary{
			Authenticated: true,
			Username:      normalizePrincipal(dbUsername),
			Roles:         []string{},
			Permissions:   []string{},
			Source:        "db-rbac-disabled-user",
		}, true, nil
	}
	roles, err := rolesForUserID(ctx, db, userID)
	if err != nil {
		return Summary{}, false, err
	}
	permissions, err := permissionsForUserID(ctx, db, userID, roles)
	if err != nil {
		return Summary{}, false, err
	}
	roles = uniqueKeys(roles)
	permissions = uniqueKeys(permissions)
	grants, denies, err := permissionOverridesForUserID(ctx, db, userID)
	if err != nil {
		return Summary{}, false, err
	}
	if len(roles) == 0 && len(permissions) == 0 {
		permissions = applyPermissionOverrides([]string{}, grants, denies)
		return Summary{
			Authenticated:    true,
			Username:         normalizePrincipal(dbUsername),
			Roles:            []string{},
			Permissions:      permissions,
			DirectGrants:     grants,
			DirectDenies:     denies,
			PermissionGroups: GroupPermissions(permissions),
			Source:           "db-rbac-unassigned",
		}, true, nil
	}
	permissions = applyPermissionOverrides(permissions, grants, denies)
	return Summary{
		Authenticated:    true,
		Username:         normalizePrincipal(dbUsername),
		Roles:            roles,
		Permissions:      permissions,
		DirectGrants:     grants,
		DirectDenies:     denies,
		PermissionGroups: GroupPermissions(permissions),
		Source:           "db-rbac",
	}, true, nil
}

func defaultMemberSummary(username string, source string) Summary {
	return defaultRoleSummary(username, "member", source)
}

func defaultRoleSummary(username string, role string, source string) Summary {
	role = fallbackBusinessRole(role)
	permissions := DefaultPermissionsForRole(role)
	return Summary{
		Authenticated:    true,
		Username:         normalizePrincipal(username),
		Roles:            []string{role},
		Permissions:      permissions,
		PermissionGroups: GroupPermissions(permissions),
		Source:           source,
	}
}

func fallbackBusinessRole(role string) string {
	role = normalizeKey(role)
	if role == "" || !IsKnownRole(role) {
		return "member"
	}
	return role
}

func isDisabledStatus(status string) bool {
	switch normalizeKey(status) {
	case "disabled", "deleted":
		return true
	default:
		return false
	}
}

func HasPermission(ctx context.Context, db *sql.DB, username string, mattermostUserID string, sessionRoles string, permission string) (bool, Summary, error) {
	permission = normalizeKey(permission)
	if permission == "" {
		return false, Summary{}, nil
	}
	if HasSessionRole(sessionRoles, "system_admin") && permission != "agent.hermes.use" {
		summary := Summary{
			Authenticated:    true,
			Username:         normalizePrincipal(username),
			Roles:            []string{"system_admin"},
			Permissions:      allPermissionKeys(),
			PermissionGroups: GroupPermissions(allPermissionKeys()),
			Source:           "mattermost-system-admin-compat",
		}
		return true, summary, nil
	}
	summary, found, err := SummaryForPrincipal(ctx, db, username, mattermostUserID)
	if err != nil || !found {
		return false, summary, err
	}
	return contains(summary.Permissions, permission), summary, nil
}

func SeedDefaults(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	for _, permission := range Permissions() {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO permissions (key, name, description, service)
VALUES ($1, $2, $3, $4)
ON CONFLICT (key) DO UPDATE SET
  name = EXCLUDED.name,
  description = EXCLUDED.description,
  service = EXCLUDED.service`, permission.Key, permission.Name, permission.Description, permission.Service); err != nil {
			return err
		}
	}
	for _, role := range Roles() {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO roles (key, name, description)
VALUES ($1, $2, $3)
ON CONFLICT (key) DO UPDATE SET
  name = EXCLUDED.name,
  description = EXCLUDED.description,
  updated_at = now()`, role.Key, role.Name, role.Description); err != nil {
			return err
		}
		for _, permission := range role.Permissions {
			if _, err := tx.ExecContext(ctx, `
INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id
FROM roles r
JOIN permissions p ON p.key = $2
WHERE r.key = $1
ON CONFLICT (role_id, permission_id) DO NOTHING`, role.Key, permission); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

func SyncManifestPermissions(ctx context.Context, db *sql.DB, manifests []manifest.Manifest) error {
	if db == nil || len(manifests) == 0 {
		return nil
	}
	permissions := ManifestPermissions(manifests)
	if len(permissions) == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	for _, permission := range permissions {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO permissions (key, name, description, service)
VALUES ($1, $2, $3, $4)
ON CONFLICT (key) DO UPDATE SET
  name = EXCLUDED.name,
  description = EXCLUDED.description,
  service = EXCLUDED.service`, permission.Key, permission.Name, permission.Description, permission.Service); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

func rolesForUserID(ctx context.Context, db *sql.DB, userID string) ([]string, error) {
	rows, err := db.QueryContext(ctx, `
SELECT DISTINCT r.key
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
	if role := primaryAuthzRole(roles); role != "" {
		return []string{role}, nil
	}
	return []string{}, nil
}

func permissionsForUserID(ctx context.Context, db *sql.DB, userID string, roles []string) ([]string, error) {
	role := primaryAuthzRole(roles)
	if role == "" {
		return []string{}, nil
	}
	rows, err := db.QueryContext(ctx, `
SELECT DISTINCT p.key
FROM user_roles ur
JOIN role_permissions rp ON rp.role_id = ur.role_id
JOIN permissions p ON p.id = rp.permission_id
JOIN roles r ON r.id = ur.role_id
WHERE ur.user_id = $1 AND r.key = $2
ORDER BY p.key`, userID, role)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	permissions := []string{}
	for rows.Next() {
		var permission string
		if err := rows.Scan(&permission); err != nil {
			return nil, err
		}
		permissions = append(permissions, permission)
	}
	return permissions, rows.Err()
}

func primaryAuthzRole(roles []string) string {
	seen := map[string]bool{}
	for _, role := range roles {
		role = normalizeKey(role)
		if role != "" {
			seen[role] = true
		}
	}
	for _, role := range []string{"super_admin", "boss", "ceo", "manager", "member", "bot"} {
		if seen[role] {
			return role
		}
	}
	for role := range seen {
		return role
	}
	return ""
}

func permissionOverridesForUserID(ctx context.Context, db *sql.DB, userID string) ([]string, []string, error) {
	rows, err := db.QueryContext(ctx, `
SELECT p.key, upo.effect
FROM user_permission_overrides upo
JOIN permissions p ON p.id = upo.permission_id
WHERE upo.user_id = $1
ORDER BY p.key`, userID)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "user_permission_overrides") {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	defer rows.Close()
	grants := []string{}
	denies := []string{}
	for rows.Next() {
		var permission string
		var effect string
		if err := rows.Scan(&permission, &effect); err != nil {
			return nil, nil, err
		}
		switch normalizeKey(effect) {
		case "grant":
			grants = append(grants, permission)
		case "deny":
			denies = append(denies, permission)
		}
	}
	return uniqueKeys(grants), uniqueKeys(denies), rows.Err()
}

func applyPermissionOverrides(base []string, grants []string, denies []string) []string {
	set := map[string]struct{}{}
	for _, permission := range base {
		permission = normalizeKey(permission)
		if permission != "" {
			set[permission] = struct{}{}
		}
	}
	for _, permission := range grants {
		permission = normalizeKey(permission)
		if permission != "" {
			set[permission] = struct{}{}
		}
	}
	for _, permission := range denies {
		delete(set, normalizeKey(permission))
	}
	out := make([]string, 0, len(set))
	for permission := range set {
		out = append(out, permission)
	}
	return uniqueKeys(out)
}

func HasSessionRole(roles string, want string) bool {
	want = normalizeKey(want)
	for _, role := range strings.FieldsFunc(strings.ToLower(roles), func(r rune) bool {
		return r == ' ' || r == ',' || r == ';' || r == '\t' || r == '\n'
	}) {
		if normalizeKey(role) == want {
			return true
		}
	}
	return false
}

func contains(values []string, target string) bool {
	target = normalizeKey(target)
	for _, value := range values {
		if normalizeKey(value) == target {
			return true
		}
	}
	return false
}

func normalizePrincipal(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}
