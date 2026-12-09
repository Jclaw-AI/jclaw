package people

import (
	"context"
	"encoding/json"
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

func TestEmployeeProfileSaveKeepsBoundRolePostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed role-preserve test")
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
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'rkeep_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'rkeep_%')`,
			`DELETE FROM users WHERE username LIKE 'rkeep_%'`,
			`DELETE FROM departments WHERE name LIKE 'rkeep_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	defer cleanup()
	exec(`INSERT INTO departments (key, name) VALUES ('rkeep_hq', 'rkeep_hq')`)
	for _, u := range []struct{ name, role string }{
		{"rkeep_root", "super_admin"}, {"rkeep_admin", "super_admin"}, {"rkeep_boss", "boss"}, {"rkeep_staff", "member"},
	} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = 'rkeep_hq'`, u.name)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}

	svc, err := New(Config{SessionSecret: "test-secret", DatabaseURL: url, EmployeesFile: t.TempDir() + "/employees.json"})
	if err != nil {
		t.Fatal(err)
	}
	svc.teamClientOverride = &fakeTeamClient{teams: map[string][]string{}}
	call := func(method, target, body string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		addPeopleSession(t, r, "rkeep_root", "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		return res.Code, res.Body.String()
	}
	roleOf := func(username string) string {
		t.Helper()
		var keys string
		if err := db.QueryRowContext(ctx, `SELECT coalesce(string_agg(r.key, ',' ORDER BY r.key), '') FROM users u
			JOIN user_roles ur ON ur.user_id = u.id JOIN roles r ON r.id = ur.role_id WHERE u.username = $1`, username).Scan(&keys); err != nil {
			t.Fatal(err)
		}
		return keys
	}

	code, raw := call(http.MethodPut, "/api/employees/rkeep_admin", `{"display_name":"Admin Renamed","role":"Member","position":"Member","timezone":"Asia/Tokyo","groups":[],"skills":[]}`)
	if code != http.StatusOK {
		t.Fatalf("profile save: %d %s", code, raw)
	}
	if got := roleOf("rkeep_admin"); got != "super_admin" {
		t.Fatalf("员工档案保存不应改角色:want super_admin got %q", got)
	}
	var out struct {
		Employee map[string]any `json:"employee"`
	}
	_ = json.Unmarshal([]byte(raw), &out)
	if out.Employee["display_name"] != "Admin Renamed" || out.Employee["role"] != "super_admin" {
		t.Fatalf("资料应照常写入且回显绑定角色: %v", out.Employee)
	}

	if code, raw := call(http.MethodPut, "/api/employees/rkeep_boss", `{"role":"Founder / CEO","position":"Founder / CEO"}`); code != http.StatusOK {
		t.Fatalf("boss profile save: %d %s", code, raw)
	}
	if got := roleOf("rkeep_boss"); got != "boss" {
		t.Fatalf("未知岗位名不应把 boss 降级:got %q", got)
	}

	if code, raw := call(http.MethodPut, "/api/employees/rkeep_staff", `{"role":"super_admin"}`); code != http.StatusOK {
		t.Fatalf("staff profile save: %d %s", code, raw)
	}
	if got := roleOf("rkeep_staff"); got != "member" {
		t.Fatalf("人员接口不应改动已有角色绑定:got %q", got)
	}

	if code, raw := call(http.MethodPut, "/api/employees/rkeep_admin", `{"active":false}`); code != http.StatusOK {
		t.Fatalf("offboard: %d %s", code, raw)
	}
	if got := roleOf("rkeep_admin"); got != "super_admin" {
		t.Fatalf("离职不应改角色绑定:got %q", got)
	}

	if code, raw := call(http.MethodPost, "/api/employees", `{"username":"rkeep_newmgr","display_name":"New Mgr","department":"rkeep_hq","role":"manager"}`); code != http.StatusCreated {
		t.Fatalf("create manager: %d %s", code, raw)
	}
	if got := roleOf("rkeep_newmgr"); got != "manager" {
		t.Fatalf("新账号应按 role 绑定初始角色:got %q", got)
	}
	if code, raw := call(http.MethodPost, "/api/employees", `{"username":"rkeep_newdev","display_name":"New Dev","department":"rkeep_hq","role":"Developer"}`); code != http.StatusCreated {
		t.Fatalf("create developer: %d %s", code, raw)
	}
	if got := roleOf("rkeep_newdev"); got != "member" {
		t.Fatalf("新账号未知角色应回退 member:got %q", got)
	}
}
