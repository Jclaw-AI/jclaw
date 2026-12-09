package authz

import (
	"context"
	"database/sql"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"

	_ "modernc.org/sqlite"
)

func TestSummaryForPrincipalDoesNotDefaultActiveUserWithoutRoles(t *testing.T) {
	db := newAuthzTestDB(t)
	mustExecAuthzTest(t, db, `INSERT INTO users (id, username, status) VALUES ('u1', 'zck-zr', 'active')`)

	summary, found, err := SummaryForPrincipal(context.Background(), db, "zck-zr", "")
	if err != nil {
		t.Fatalf("SummaryForPrincipal returned error: %v", err)
	}
	if !found {
		t.Fatal("SummaryForPrincipal found=false, want true")
	}
	if len(summary.Roles) != 0 {
		t.Fatalf("roles = %#v, want none without DB role assignment", summary.Roles)
	}
	if len(summary.Permissions) != 0 {
		t.Fatalf("permissions = %#v, want none without DB role assignment", summary.Permissions)
	}
	if summary.Source != "db-rbac-unassigned" {
		t.Fatalf("source = %q, want db-rbac-unassigned", summary.Source)
	}
}

func TestSummaryForPrincipalDoesNotUseEmployeePositionAsRole(t *testing.T) {
	db := newAuthzTestDB(t)
	mustExecAuthzTest(t, db, `INSERT INTO users (id, username, status) VALUES ('u1', 'tanaka', 'active')`)
	mustExecAuthzTest(t, db, `INSERT INTO employee_profiles (user_id, position) VALUES ('u1', 'Manager')`)

	summary, found, err := SummaryForPrincipal(context.Background(), db, "tanaka", "")
	if err != nil {
		t.Fatalf("SummaryForPrincipal returned error: %v", err)
	}
	if !found {
		t.Fatal("SummaryForPrincipal found=false, want true")
	}
	if len(summary.Roles) != 0 {
		t.Fatalf("roles = %#v, want no implicit role from employee position", summary.Roles)
	}
	if contains(summary.Permissions, "tasks.assign.direct_reports") {
		t.Fatalf("permissions include manager-only permission from employee position: %#v", summary.Permissions)
	}
	if summary.Source != "db-rbac-unassigned" {
		t.Fatalf("source = %q, want db-rbac-unassigned", summary.Source)
	}
}

func TestSummaryForPrincipalDoesNotDefaultDisabledUser(t *testing.T) {
	db := newAuthzTestDB(t)
	mustExecAuthzTest(t, db, `INSERT INTO users (id, username, status) VALUES ('u1', 'disabled-user', 'disabled')`)

	summary, found, err := SummaryForPrincipal(context.Background(), db, "disabled-user", "")
	if err != nil {
		t.Fatalf("SummaryForPrincipal returned error: %v", err)
	}
	if !found {
		t.Fatal("SummaryForPrincipal found=false, want true")
	}
	if len(summary.Roles) != 0 || len(summary.Permissions) != 0 {
		t.Fatalf("disabled summary = %#v, want no roles/permissions", summary)
	}
}

func TestSummaryForPrincipalDoesNotDefaultMissingDBUser(t *testing.T) {
	db := newAuthzTestDB(t)

	summary, found, err := SummaryForPrincipal(context.Background(), db, "mattermost-user", "")
	if err != nil {
		t.Fatalf("SummaryForPrincipal returned error: %v", err)
	}
	if found {
		t.Fatalf("SummaryForPrincipal found=true summary=%#v, want missing user to fall back outside DB RBAC", summary)
	}
}

func TestSummaryForPrincipalAllowsExplicitGrantWithoutRole(t *testing.T) {
	db := newAuthzTestDB(t)
	mustExecAuthzTest(t, db, `INSERT INTO users (id, username, status) VALUES ('u1', 'alice', 'active')`)
	mustExecAuthzTest(t, db, `INSERT INTO permissions (id, key) VALUES ('p1', 'chat.read')`)
	mustExecAuthzTest(t, db, `INSERT INTO user_permission_overrides (user_id, permission_id, effect) VALUES ('u1', 'p1', 'grant')`)

	summary, found, err := SummaryForPrincipal(context.Background(), db, "alice", "")
	if err != nil {
		t.Fatalf("SummaryForPrincipal returned error: %v", err)
	}
	if !found {
		t.Fatal("SummaryForPrincipal found=false, want true")
	}
	if len(summary.Roles) != 0 {
		t.Fatalf("roles = %#v, want no role", summary.Roles)
	}
	if !contains(summary.Permissions, "chat.read") || !contains(summary.DirectGrants, "chat.read") {
		t.Fatalf("summary permissions=%#v grants=%#v, want explicit grant", summary.Permissions, summary.DirectGrants)
	}
	if summary.Source != "db-rbac-unassigned" {
		t.Fatalf("source = %q, want db-rbac-unassigned", summary.Source)
	}
}

func TestSummaryForPrincipalAppliesUserPermissionOverrides(t *testing.T) {
	db := newAuthzTestDB(t)
	mustExecAuthzTest(t, db, `INSERT INTO users (id, username, status) VALUES ('u1', 'alice', 'active')`)
	mustExecAuthzTest(t, db, `INSERT INTO roles (id, key) VALUES ('r1', 'member')`)
	mustExecAuthzTest(t, db, `INSERT INTO permissions (id, key) VALUES ('p1', 'chat.read'), ('p2', 'resource.read'), ('p3', 'admin.logs')`)
	mustExecAuthzTest(t, db, `INSERT INTO user_roles (user_id, role_id) VALUES ('u1', 'r1')`)
	mustExecAuthzTest(t, db, `INSERT INTO role_permissions (role_id, permission_id) VALUES ('r1', 'p1'), ('r1', 'p2')`)
	mustExecAuthzTest(t, db, `INSERT INTO user_permission_overrides (user_id, permission_id, effect) VALUES ('u1', 'p2', 'deny'), ('u1', 'p3', 'grant')`)

	summary, found, err := SummaryForPrincipal(context.Background(), db, "alice", "")
	if err != nil {
		t.Fatalf("SummaryForPrincipal returned error: %v", err)
	}
	if !found {
		t.Fatal("SummaryForPrincipal found=false, want true")
	}
	if !contains(summary.Permissions, "chat.read") || !contains(summary.Permissions, "admin.logs") {
		t.Fatalf("permissions missing expected grants: %#v", summary.Permissions)
	}
	if contains(summary.Permissions, "resource.read") {
		t.Fatalf("permissions include denied resource.read: %#v", summary.Permissions)
	}
	if !contains(summary.DirectGrants, "admin.logs") || !contains(summary.DirectDenies, "resource.read") {
		t.Fatalf("direct overrides = grants %#v denies %#v", summary.DirectGrants, summary.DirectDenies)
	}
}

func TestSummaryForPrincipalCollapsesLegacyMultiRoleRowsToPrimaryRole(t *testing.T) {
	db := newAuthzTestDB(t)
	mustExecAuthzTest(t, db, `INSERT INTO users (id, username, status) VALUES ('u1', 'alice', 'active')`)
	mustExecAuthzTest(t, db, `INSERT INTO roles (id, key) VALUES ('r1', 'member'), ('r2', 'manager')`)
	mustExecAuthzTest(t, db, `INSERT INTO permissions (id, key) VALUES ('p1', 'worker.tasks'), ('p2', 'tasks.assign.direct_reports')`)
	mustExecAuthzTest(t, db, `INSERT INTO user_roles (user_id, role_id) VALUES ('u1', 'r1'), ('u1', 'r2')`)
	mustExecAuthzTest(t, db, `INSERT INTO role_permissions (role_id, permission_id) VALUES ('r1', 'p1'), ('r2', 'p2')`)

	summary, found, err := SummaryForPrincipal(context.Background(), db, "alice", "")
	if err != nil {
		t.Fatalf("SummaryForPrincipal returned error: %v", err)
	}
	if !found {
		t.Fatal("SummaryForPrincipal found=false, want true")
	}
	if len(summary.Roles) != 1 || summary.Roles[0] != "manager" {
		t.Fatalf("roles = %#v, want manager only", summary.Roles)
	}
	if !contains(summary.Permissions, "tasks.assign.direct_reports") {
		t.Fatalf("permissions missing manager permission: %#v", summary.Permissions)
	}
	if contains(summary.Permissions, "worker.tasks") {
		t.Fatalf("permissions should not merge lower-priority member role: %#v", summary.Permissions)
	}
}

func TestSyncManifestPermissionsUpsertsManifestDeclaredKeys(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	mustExecAuthzTest(t, db, `CREATE TABLE permissions (key text PRIMARY KEY, name text, description text, service text NOT NULL DEFAULT '')`)

	items := []manifest.Manifest{
		{
			ID:   "jclaw-crm",
			Name: "CRM",
			Permissions: []manifest.Permission{
				{Key: "crm.read", Label: "查看客户"},
			},
			Menus: []manifest.MenuItem{
				{Key: "crm.customers", Label: "客户", Path: "/customers", Permission: "crm.read"},
				{Key: "crm.followups", Label: "跟进", Path: "/followups", Permission: "crm.write"},
			},
		},
	}
	if err := SyncManifestPermissions(context.Background(), db, items); err != nil {
		t.Fatalf("SyncManifestPermissions returned error: %v", err)
	}

	rows, err := db.Query(`SELECT key, name, service FROM permissions ORDER BY key`)
	if err != nil {
		t.Fatalf("query permissions: %v", err)
	}
	defer rows.Close()

	type row struct {
		key     string
		name    string
		service string
	}
	got := []row{}
	for rows.Next() {
		var item row
		if err := rows.Scan(&item.key, &item.name, &item.service); err != nil {
			t.Fatalf("scan permission: %v", err)
		}
		got = append(got, item)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows error: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("permissions len = %d, want 2; got=%#v", len(got), got)
	}
	if got[0].key != "crm.read" || got[0].name != "查看客户" || got[0].service != "crm" {
		t.Fatalf("first permission = %#v, want crm.read/查看客户/crm", got[0])
	}
	if got[1].key != "crm.write" || got[1].name != "跟进" || got[1].service != "crm" {
		t.Fatalf("second permission = %#v, want crm.write/跟进/crm", got[1])
	}
}

func newAuthzTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, stmt := range []string{
		`CREATE TABLE users (id text PRIMARY KEY, username text NOT NULL, status text NOT NULL DEFAULT 'active', mattermost_user_id text)`,
		`CREATE TABLE roles (id text PRIMARY KEY, key text NOT NULL)`,
		`CREATE TABLE permissions (id text PRIMARY KEY, key text NOT NULL)`,
		`CREATE TABLE employee_profiles (user_id text NOT NULL, position text)`,
		`CREATE TABLE user_roles (user_id text NOT NULL, role_id text NOT NULL)`,
		`CREATE TABLE role_permissions (role_id text NOT NULL, permission_id text NOT NULL)`,
		`CREATE TABLE user_permission_overrides (user_id text NOT NULL, permission_id text NOT NULL, effect text NOT NULL)`,
	} {
		mustExecAuthzTest(t, db, stmt)
	}
	return db
}

func mustExecAuthzTest(t *testing.T, db *sql.DB, stmt string) {
	t.Helper()
	if _, err := db.Exec(stmt); err != nil {
		t.Fatalf("exec %q: %v", stmt, err)
	}
}
