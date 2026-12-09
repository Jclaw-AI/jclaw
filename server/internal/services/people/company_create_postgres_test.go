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

var cocrDepartment = "cocr_x"

func TestEmployeeAccountCreateWithDepartmentPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed account-create test")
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
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cocr_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cocr_%')`,
			`DELETE FROM users WHERE username LIKE 'cocr_%'`,
			`DELETE FROM departments WHERE name LIKE 'cocr_%'`,
			`DELETE FROM companies WHERE code = 'cocr_x'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	const xID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	exec(`INSERT INTO companies (id, code, name, kind, mm_team_id) VALUES ($1, 'cocr_x', '子公司X', 'subsidiary', 'team-x')`, xID)
	exec(`INSERT INTO departments (key, name) VALUES ('cocr_hq', 'cocr_hq')`)
	exec(`INSERT INTO departments (key, name, company_id) VALUES ('cocr_x', 'cocr_x', $1)`, xID)
	exec(`INSERT INTO users (username, display_name, status, principal_type, mattermost_user_id) VALUES ('cocr_root', 'cocr_root', 'active', 'employee', 'mm-cocr_root')`)
	exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
		SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = 'cocr_root' AND d.key = 'cocr_hq'`)
	exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = 'cocr_root' AND r.key = 'super_admin'`)

	defaultTeamJoins := 0
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/users":
			if r.Header.Get("Authorization") != "Bearer admin" {
				t.Errorf("建号应使用管理员 token: %q", r.Header.Get("Authorization"))
			}
			var created struct {
				Username string `json:"username"`
			}
			_ = json.NewDecoder(r.Body).Decode(&created)
			writeJSON(w, http.StatusCreated, map[string]any{"id": "mm-" + created.Username, "username": created.Username})
		case r.URL.Path == "/api/v4/teams/team-hq/members":
			defaultTeamJoins++
			writeJSON(w, http.StatusCreated, map[string]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()

	fake := &fakeTeamClient{teams: map[string][]string{}}
	svc, err := New(Config{
		SessionSecret: "test-secret", DatabaseURL: url, EmployeesFile: t.TempDir() + "/employees.json",
		MattermostAPIURL: mm.URL, MattermostBotToken: "bot", MattermostAdminToken: "admin", MattermostTeamID: "team-hq",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.teamClientOverride = fake
	call := func(body string) (int, string) {
		r := httptest.NewRequest(http.MethodPost, "/api/employees", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		addPeopleSession(t, r, "cocr_root", "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		return res.Code, res.Body.String()
	}
	companyOf := func(user string) string {
		var code string
		_ = db.QueryRowContext(ctx, `
WITH RECURSIVE up AS (
  SELECT d.id, d.parent_department_id, d.company_id FROM employee_profiles ep JOIN users u ON u.id = ep.user_id
    JOIN departments d ON d.id = ep.department_id WHERE u.username = $1
  UNION ALL SELECT p.id, p.parent_department_id, p.company_id FROM departments p JOIN up ON p.id = up.parent_department_id)
SELECT COALESCE(c.code, '') FROM up LEFT JOIN companies c ON c.id = up.company_id WHERE up.parent_department_id IS NULL`, user).Scan(&code)
		return code
	}

	code, body := call(`{"username":"cocr_aming","email":"cocr_aming@example.com","password":"Jclaw-temp-123!","display_name":"阿明","department_key":"` + cocrDepartment + `"}`)
	if code != http.StatusOK || !strings.Contains(body, `"ok":true`) || strings.Join(fake.calls, "|") != "join team-x mm-cocr_aming" || defaultTeamJoins != 0 {
		t.Errorf("分公司新人应只进 team-x: %d %s calls=%v defaultJoins=%d", code, body, fake.calls, defaultTeamJoins)
	}
	if got := companyOf("cocr_aming"); got != "cocr_x" {
		t.Errorf("档案应落在子公司部门,公司=%q", got)
	}

	fake.calls = nil
	code, body = call(`{"username":"cocr_bob","email":"cocr_bob@example.com","password":"Jclaw-temp-123!"}`)
	if code != http.StatusOK || defaultTeamJoins != 1 || len(fake.calls) != 0 {
		t.Errorf("本部新人应沿用默认 team: %d %s calls=%v defaultJoins=%d", code, body, fake.calls, defaultTeamJoins)
	}

	code, body = call(`{"username":"cocr_ghost","email":"cocr_ghost@example.com","password":"Jclaw-temp-123!","department_key":"cocr_nope"}`)
	if code != http.StatusBadRequest || !strings.Contains(body, "部门不存在") {
		t.Errorf("部门不存在应 400: %d %s", code, body)
	}
}
