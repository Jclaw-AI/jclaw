package people

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

var codgViewAllEffect = "grant"

func TestDepartmentDirectoryPersonalViewAllGrantPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed department directory test")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.Config{Driver: "pgx", URL: url, MaxOpenConns: 4, MaxIdleConns: 2, PingTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	items, err := migrations.List()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Apply(ctx, db, items); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	if err := platformauthz.SeedDefaults(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	cleanup := func() {
		for _, stmt := range []string{
			`DELETE FROM user_permission_overrides WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'codg_%')`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'codg_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'codg_%')`,
			`DELETE FROM users WHERE username LIKE 'codg_%'`,
			`DELETE FROM departments WHERE name LIKE 'codg_%'`,
			`DELETE FROM companies WHERE code = 'codg_cs'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	const csID = "c0d60000-0000-4000-8000-0000000000c5"
	exec(`INSERT INTO companies (id, code, name, kind) VALUES ($1, 'codg_cs', '冲绳', 'branch')`, csID)
	exec(`INSERT INTO departments (key, name) VALUES ('codg_hq', 'codg_hq')`)
	exec(`INSERT INTO departments (key, name, company_id) VALUES ('codg_okinawa', 'codg_okinawa', $1)`, csID)
	for _, name := range []string{"codg_grant", "codg_hr"} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = 'codg_hq'`, name)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = 'member'`, name)
		exec(`INSERT INTO user_permission_overrides (user_id, permission_id, effect)
			SELECT u.id, p.id, 'grant' FROM users u, permissions p WHERE u.username = $1 AND p.key = 'people.employee.write'`, name)
	}
	exec(`INSERT INTO user_permission_overrides (user_id, permission_id, effect)
		SELECT u.id, p.id, $2 FROM users u, permissions p WHERE u.username = 'codg_grant' AND p.key = $1`, orgboundary.PermissionViewAll, codgViewAllEffect)

	svc, err := New(Config{SessionSecret: "test-secret", DatabaseURL: url, EmployeesFile: t.TempDir() + "/employees.json"})
	if err != nil {
		t.Fatal(err)
	}
	get := func(user, target string) (int, string) {
		r := httptest.NewRequest(http.MethodGet, target, nil)

		addPeopleSession(t, r, user, "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		return res.Code, res.Body.String()
	}
	for _, path := range []string{"/api/admin/departments", "/api/me/departments"} {
		code, body := get("codg_grant", path)
		if code != http.StatusOK || !strings.Contains(body, "codg_okinawa") || !strings.Contains(body, "codg_hq") {
			t.Errorf("%s:个人授予 view_all 的人应看到冲绳和本部的部门: %d %s", path, code, truncateForTest(body))
		}
		code, body = get("codg_hr", path)
		if code != http.StatusOK || strings.Contains(body, "codg_okinawa") || !strings.Contains(body, "codg_hq") {
			t.Errorf("%s 对照:不持 view_all 的人只看到本部的部门: %d %s", path, code, truncateForTest(body))
		}
	}
}

func truncateForTest(s string) string {
	if len(s) > 300 {
		return s[:300] + "…"
	}
	return s
}
