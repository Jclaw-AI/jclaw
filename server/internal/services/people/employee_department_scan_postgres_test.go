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
)

func TestEmployeeWriteResolvesDepartmentPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed employee department test")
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
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'scantest_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'scantest_%')`,
			`DELETE FROM users WHERE username LIKE 'scantest_%'`,
			`DELETE FROM departments WHERE name LIKE 'scantest_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	exec(`INSERT INTO departments (key, name) VALUES ('scantest_dept', 'scantest_dept'), ('scantest_other', 'scantest_other')`)
	for _, u := range []struct{ name, role string }{{"scantest_admin", "super_admin"}, {"scantest_member", "member"}} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = 'scantest_dept'`, u.name)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}
	svc, err := New(Config{SessionSecret: "test-secret", DatabaseURL: url, EmployeesFile: t.TempDir() + "/employees.json"})
	if err != nil {
		t.Fatal(err)
	}
	put := func(body string) (int, string) {
		req := httptest.NewRequest(http.MethodPut, "/api/employees/scantest_member", strings.NewReader(body))
		addPeopleSession(t, req, "scantest_admin", "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		return res.Code, res.Body.String()
	}
	for _, body := range []string{
		`{"display_name":"改个名"}`,
		`{"department_key":"scantest_other"}`,
		`{"department":"scantest_dept"}`,
	} {
		if code, out := put(body); code != http.StatusOK || strings.Contains(out, "destination arguments") {
			t.Fatalf("PUT %s → %d %s", body, code, out)
		}
	}
	departmentOf := func() string {
		var department string
		_ = db.QueryRowContext(ctx, `SELECT d.key FROM employee_profiles ep JOIN users u ON u.id = ep.user_id JOIN departments d ON d.id = ep.department_id WHERE u.username = 'scantest_member'`).Scan(&department)
		return department
	}
	if got := departmentOf(); got != "scantest_dept" {
		t.Fatalf("按名字换回应落库: %q", got)
	}

	if code, out := put(`{"department_key":"scantest_other"}`); code != http.StatusOK {
		t.Fatalf("按 key 换部门: %d %s", code, out)
	}
	if got := departmentOf(); got != "scantest_other" {
		t.Fatalf("按 key 换部门应落库, got %q", got)
	}
}
