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

var cotmSubsidiaryCompany = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"

var cotmGrantCompany = "hq"

func TestCompanyTeamsPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed MM team test")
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
			`DELETE FROM company_scope_grants WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cotm_%')`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cotm_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cotm_%')`,
			`DELETE FROM users WHERE username LIKE 'cotm_%'`,
			`DELETE FROM departments WHERE name LIKE 'cotm_%'`,
			`DELETE FROM companies WHERE code = 'cotm_x'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	const xID = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	exec(`INSERT INTO companies (id, code, name, kind, mm_team_id) VALUES ($1, 'cotm_x', '子公司X', 'subsidiary', 'team-x')`, xID)
	exec(`INSERT INTO departments (key, name) VALUES ('cotm_hq', 'cotm_hq'), ('cotm_hq2', 'cotm_hq2')`)
	exec(`INSERT INTO departments (key, name, company_id) VALUES ('cotm_x', 'cotm_x', $1)`, cotmSubsidiaryCompany)
	for _, u := range []struct{ name, dept, role string }{
		{"cotm_root", "cotm_hq", "super_admin"}, {"cotm_sam", "cotm_x", "member"},
		{"cotm_bob", "cotm_hq", "member"}, {"cotm_dan", "cotm_hq2", "member"}, {"cotm_eve", "cotm_hq", "member"},
	} {
		exec(`INSERT INTO users (username, display_name, status, principal_type, mattermost_user_id) VALUES ($1, $1, 'active', 'employee', 'mm-' || $1)`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u.name, u.dept)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}

	fake := &fakeTeamClient{teams: map[string][]string{}}
	for _, name := range []string{"cotm_root", "cotm_sam", "cotm_bob", "cotm_dan", "cotm_eve"} {
		fake.teams["mm-"+name] = []string{"team-hq"}
	}
	svc, err := New(Config{SessionSecret: "test-secret", DatabaseURL: url, MattermostTeamID: "team-hq", EmployeesFile: t.TempDir() + "/employees.json"})
	if err != nil {
		t.Fatal(err)
	}
	svc.teamClientOverride = fake
	call := func(method, target, body string) (int, string) {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		addPeopleSession(t, r, "cotm_root", "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		return res.Code, res.Body.String()
	}
	callsFor := func(user string) string {
		out := []string{}
		for _, call := range fake.calls {
			if strings.HasSuffix(call, " mm-"+user) {
				out = append(out, call)
			}
		}
		return strings.Join(out, "|")
	}

	code, body := call(http.MethodPost, "/api/admin/companies/mm-sync", `{"dry_run":true}`)
	if code != http.StatusOK || !strings.Contains(body, `"username":"cotm_sam"`) || !strings.Contains(body, `"add":["team-x"]`) || len(fake.calls) != 0 {
		t.Errorf("dry-run 应列出 sam 进 team-x、离开 team-hq,且不调 MM: %d %s calls=%v", code, body, fake.calls)
	}
	if strings.Contains(body, `"username":"cotm_bob"`) {
		t.Errorf("对照:本部员工无需调整,不应出现在清单里: %s", body)
	}
	if code, _ := call(http.MethodPost, "/api/admin/companies/mm-sync", `{"dry_run":false}`); code != http.StatusOK || callsFor("cotm_sam") != "join team-x mm-cotm_sam|leave team-hq mm-cotm_sam" {
		t.Errorf("执行应先加 team-x 再离开 team-hq: %d calls=%v", code, fake.calls)
	}
	if strings.Contains(callsFor("cotm_root"), "leave") {
		t.Errorf("view_all 的人只加不离: %v", callsFor("cotm_root"))
	}

	fake.calls = nil
	if code, body := call(http.MethodPut, "/api/employees/cotm_bob", `{"department_key":"cotm_x"}`); code != http.StatusOK || callsFor("cotm_bob") != "join team-x mm-cotm_bob|leave team-hq mm-cotm_bob" {
		t.Errorf("改部门到子公司应换 team: %d %s calls=%v", code, body, fake.calls)
	}

	fake.calls = nil
	if code, body := call(http.MethodPut, "/api/admin/departments/cotm_hq2", `{"company_code":"cotm_x"}`); code != http.StatusOK || callsFor("cotm_dan") != "join team-x mm-cotm_dan|leave team-hq mm-cotm_dan" {
		t.Errorf("部门换公司应带着部门里的人换 team: %d %s calls=%v", code, body, fake.calls)
	}

	fake.calls = nil
	code, body = call(http.MethodPost, "/api/admin/companies/"+cotmGrantCompany+"/grants", `{"username":"cotm_eve","level":"view"}`)
	if eve := callsFor("cotm_eve"); code != http.StatusOK || !strings.Contains(eve, "join team-x mm-cotm_eve") || strings.Contains(eve, "leave") {
		t.Errorf("授予根授权后应进全部公司 team: %d %s calls=%v", code, body, fake.calls)
	}
	var grantID string
	if err := db.QueryRowContext(ctx, `SELECT g.id::text FROM company_scope_grants g JOIN users u ON u.id = g.user_id WHERE u.username = 'cotm_eve'`).Scan(&grantID); err != nil {
		t.Fatal(err)
	}
	fake.teams["mm-cotm_eve"] = []string{"team-hq", "team-x"}
	fake.calls = nil
	code, body = call(http.MethodDelete, "/api/admin/companies/"+cotmGrantCompany+"/grants/"+grantID, "")
	if eve := callsFor("cotm_eve"); code != http.StatusOK || !strings.Contains(eve, "leave team-x mm-cotm_eve") || strings.Contains(eve, "join") || strings.Contains(eve, "team-hq") {
		t.Errorf("撤销根授权后应离开别家公司 team: %d %s calls=%v", code, body, fake.calls)
	}

	if code, body := call(http.MethodPatch, "/api/admin/companies/cotm_x", `{"mm_team_id":"team-x2"}`); code != http.StatusOK || !strings.Contains(body, `"mm_team_id":"team-x2"`) {
		t.Errorf("应能设置公司的 mm_team_id: %d %s", code, body)
	}
}
