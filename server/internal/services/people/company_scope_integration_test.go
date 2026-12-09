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
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

var cotest3SubsidiaryDepartmentCompany = "66666666-6666-4666-8666-666666666666"

func TestPeopleCompanyScopePostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed people company scope test")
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
			`DELETE FROM user_permission_overrides WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cotest3_%')`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cotest3_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cotest3_%')`,
			`DELETE FROM users WHERE username LIKE 'cotest3_%'`,
			`DELETE FROM departments WHERE name LIKE 'cotest3_%'`,
			`DELETE FROM companies WHERE code = 'cotest3_y'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	const yID = "66666666-6666-4666-8666-666666666666"
	exec(`INSERT INTO companies (id, code, name, kind) VALUES ($1, 'cotest3_y', '子公司Y', 'subsidiary')`, yID)
	exec(`INSERT INTO departments (key, name) VALUES ('cotest3_hq', 'cotest3_hq')`)
	exec(`INSERT INTO departments (key, name, company_id) VALUES ('cotest3_y', 'cotest3_y', $1)`, cotest3SubsidiaryDepartmentCompany)
	for _, u := range []struct{ name, dept, role string }{
		{"cotest3_root", "cotest3_hq", "super_admin"}, {"cotest3_yadmin", "cotest3_y", "member"},
		{"cotest3_s", "cotest3_y", "member"}, {"cotest3_h", "cotest3_hq", "member"},
		{"cotest3_yceo", "cotest3_y", "ceo"},
	} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u.name, u.dept)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}
	exec(`INSERT INTO user_permission_overrides (user_id, permission_id, effect, updated_at)
		SELECT u.id, p.id, 'grant', now() FROM users u, permissions p
		WHERE u.username = 'cotest3_yadmin' AND p.key = 'people.employee.write'`)

	svc, err := New(Config{SessionSecret: "test-secret", DatabaseURL: url, EmployeesFile: t.TempDir() + "/employees.json"})
	if err != nil {
		t.Fatal(err)
	}
	call := func(user, method, target, body string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		addPeopleSession(t, req, user, "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		return res.Code, res.Body.String()
	}
	forbidden := func(code int, body string) bool {
		return code == http.StatusForbidden && strings.Contains(body, `"error":"cross_company_forbidden"`)
	}

	if code, body := call("cotest3_root", http.MethodGet, "/api/employees", ""); code != http.StatusOK || !strings.Contains(body, `"cotest3_h"`) || !strings.Contains(body, `"cotest3_s"`) {
		t.Fatalf("对照组:view_all 应看到两家的人: %d", code)
	}
	code, body := call("cotest3_yadmin", http.MethodGet, "/api/employees", "")
	if code != http.StatusOK || strings.Contains(body, `"cotest3_h"`) || !strings.Contains(body, `"cotest3_s"`) {
		t.Fatalf("子公司人事的员工列表应只有本公司: %d %s", code, body)
	}
	var list map[string]map[string]any
	_ = json.Unmarshal([]byte(body), &list)
	if list["cotest3_s"]["company_id"] != yID || list["cotest3_s"]["company_name"] != "子公司Y" {
		t.Fatalf("列表项应带 company_id / company_name: %v", list["cotest3_s"])
	}
	if code, body := call("cotest3_yadmin", http.MethodGet, "/api/admin/employees", ""); code != http.StatusOK || strings.Contains(body, `"cotest3_h"`) || strings.Contains(body, `"cotest3_hq"`) || !strings.Contains(body, `"company_name":"子公司Y"`) {
		t.Fatalf("管理后台人员列表应只有本公司的人与部门,且带公司名: %d %s", code, body)
	}
	if code, body := call("cotest3_s", http.MethodGet, "/api/me/departments", ""); code != http.StatusOK || strings.Contains(body, `"cotest3_hq"`) || !strings.Contains(body, `"cotest3_y"`) {
		t.Fatalf("我的部门目录应只有本公司部门: %d %s", code, body)
	}

	if code, body := call("cotest3_yadmin", http.MethodGet, "/api/employees/cotest3_h", ""); !forbidden(code, body) {
		t.Fatalf("读别家员工应 403: %d %s", code, body)
	}
	if code, body := call("cotest3_yadmin", http.MethodGet, "/api/employees/cotest3_s", ""); code != http.StatusOK || !strings.Contains(body, yID) {
		t.Fatalf("读本公司员工应 200 且带公司: %d %s", code, body)
	}
	if code, body := call("cotest3_yadmin", http.MethodPut, "/api/employees/cotest3_h", `{"display_name":"x"}`); !forbidden(code, body) {
		t.Fatalf("改别家员工应 403: %d %s", code, body)
	}

	if code, body := call("cotest3_yadmin", http.MethodPut, "/api/employees/cotest3_s", `{"department_key":"cotest3_hq"}`); !forbidden(code, body) {
		t.Fatalf("把人挪去别家部门应 403: %d %s", code, body)
	}
	if code, body := call("cotest3_yadmin", http.MethodPut, "/api/employees/cotest3_s", `{"department":"cotest3_新部门"}`); !forbidden(code, body) {
		t.Fatalf("写不存在的部门名(会新建在本部)应 403: %d %s", code, body)
	}
	if code, body := call("cotest3_yadmin", http.MethodPut, "/api/employees/cotest3_s", `{"display_name":"S2"}`); code != http.StatusOK {
		t.Fatalf("对照组:改本公司员工的普通字段应 200: %d %s", code, body)
	}
	if code, body := call("cotest3_yadmin", http.MethodPost, "/api/employees/groups/bulk", `{"usernames":["cotest3_s","cotest3_h"],"mode":"add","groups":["g"]}`); !forbidden(code, body) {
		t.Fatalf("批量分组含别家的人应 403: %d %s", code, body)
	}

	if _, body := call("cotest3_s", http.MethodGet, "/api/agent-actions/people/search?q=cotest3_h", ""); strings.Contains(body, `"username":"cotest3_h"`) {
		t.Fatalf("找人不应找到别家的人: %s", body)
	}
	if _, body := call("cotest3_s", http.MethodGet, "/api/agent-actions/people/search?q=cotest3_yadmin", ""); !strings.Contains(body, `"username":"cotest3_yadmin"`) {
		t.Fatalf("对照组:同公司同部门的人找得到: %s", body)
	}
	_ = orgboundary.HQCompanyID
}
