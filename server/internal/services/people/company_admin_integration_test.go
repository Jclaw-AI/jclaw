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

func TestCompanyAdminAndDepartmentCompanyPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed company admin test")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.Config{Driver: "pgx", URL: url, MaxOpenConns: 4, MaxIdleConns: 2, PingTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("open db: %v", err)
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
		t.Fatalf("seed: %v", err)
	}
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	cleanup := func() {
		for _, stmt := range []string{
			`DELETE FROM user_permission_overrides WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cotest2_%')`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cotest2_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cotest2_%')`,
			`DELETE FROM users WHERE username LIKE 'cotest2_%'`,
			`DELETE FROM departments WHERE name LIKE 'cotest2_%' AND parent_department_id IS NOT NULL`,
			`DELETE FROM departments WHERE name LIKE 'cotest2_%'`,
			`DELETE FROM companies WHERE code = 'cotest_y'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	svc, err := New(Config{SessionSecret: "test-secret", DatabaseURL: url, EmployeesFile: t.TempDir() + "/employees.json"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for _, u := range []struct{ name, role string }{{"cotest2_root", "super_admin"}, {"cotest2_yadmin", "member"}, {"cotest2_s", "member"}} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, active, directory_visible) SELECT id, true, true FROM users WHERE username = $1`, u.name)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}
	exec(`INSERT INTO user_permission_overrides (user_id, permission_id, effect, updated_at)
		SELECT u.id, p.id, 'grant', now() FROM users u, permissions p
		WHERE u.username = 'cotest2_yadmin' AND p.key = 'people.employee.write'`)
	exec(`INSERT INTO departments (key, name) VALUES ('cotest2_hq', 'cotest2_hq')`)

	call := func(user, method, target, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		addPeopleSession(t, req, user, "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		out := map[string]any{}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		return res.Code, out
	}
	deptCompany := func(name string) string {
		t.Helper()
		var id string
		if err := db.QueryRowContext(ctx, `SELECT company_id::text FROM departments WHERE name = $1`, name).Scan(&id); err != nil {
			t.Fatalf("company of %s: %v", name, err)
		}
		return id
	}
	deptID := func(name string) string {
		t.Helper()
		var id string
		if err := db.QueryRowContext(ctx, `SELECT id::text FROM departments WHERE name = $1`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}

	if code, body := call("cotest2_yadmin", http.MethodGet, "/api/admin/companies", ""); code != http.StatusForbidden {
		t.Fatalf("无 view_all 列公司应 403, got %d %v", code, body)
	}
	code, body := call("cotest2_root", http.MethodPost, "/api/admin/companies", `{"code":"cotest_y","name":"子公司Y","kind":"subsidiary"}`)
	if code != http.StatusCreated {
		t.Fatalf("建公司 got %d %v", code, body)
	}
	yID := body["company"].(map[string]any)["id"].(string)
	if code, _ := call("cotest2_root", http.MethodPost, "/api/admin/companies", `{"code":"cotest_hq2","name":"x","kind":"hq"}`); code != http.StatusBadRequest {
		t.Fatalf("接口不许再建本部, got %d", code)
	}

	if code, body := call("cotest2_root", http.MethodPost, "/api/admin/departments", `{"name":"cotest2_y_top","key":"cotest2_y_top","company_code":"cotest_y"}`); code != http.StatusCreated || deptCompany("cotest2_y_top") != yID {
		t.Fatalf("顶层部门挂 Y got %d %v", code, body)
	}
	if code, body := call("cotest2_root", http.MethodPost, "/api/admin/departments", `{"name":"cotest2_y_child","key":"cotest2_y_child","parent_key":"cotest2_y_top","company_code":"hq"}`); code != http.StatusBadRequest || body["error"] != "company_inherited" { // gitleaks:allow (test fixture)
		t.Fatalf("子部门指定公司应 400 company_inherited, got %d %v", code, body)
	}
	if code, body := call("cotest2_root", http.MethodPost, "/api/admin/departments", `{"name":"cotest2_y_child","key":"cotest2_y_child","parent_key":"cotest2_y_top"}`); code != http.StatusCreated || deptCompany("cotest2_y_child") != yID { // gitleaks:allow (test fixture)
		t.Fatalf("子部门应继承 Y got %d %v company=%s", code, body, deptCompany("cotest2_y_child"))
	}
	exec(`UPDATE employee_profiles SET department_id = $1::uuid WHERE user_id IN (SELECT id FROM users WHERE username IN ('cotest2_s', 'cotest2_yadmin'))`, deptID("cotest2_y_child"))
	svc.companyResolver().Invalidate()

	names := func(user string) string {
		t.Helper()
		code, body := call(user, http.MethodGet, "/api/admin/departments", "")
		if code != http.StatusOK {
			t.Fatalf("list departments %s: %d %v", user, code, body)
		}
		raw, _ := json.Marshal(body)
		return string(raw)
	}
	if all := names("cotest2_root"); !strings.Contains(all, "cotest2_hq") || !strings.Contains(all, "cotest2_y_top") {
		t.Fatalf("对照组失效:view_all 应看到两家的部门: %s", all)
	}
	if mine := names("cotest2_yadmin"); strings.Contains(mine, "cotest2_hq") || !strings.Contains(mine, "cotest2_y_top") {
		t.Fatalf("子公司管理员的部门目录应只有 Y: %s", mine)
	}
	if code, _ := call("cotest2_yadmin", http.MethodGet, "/api/admin/departments/cotest2_hq", ""); code != http.StatusNotFound {
		t.Fatalf("别家公司的部门详情应 404, got %d", code)
	}

	if code, body := call("cotest2_yadmin", http.MethodPut, "/api/admin/departments/cotest2_y_child", `{"sort_order":3}`); code != http.StatusOK {
		t.Fatalf("改本公司部门应 200, got %d %v", code, body)
	}
	if code, body := call("cotest2_yadmin", http.MethodPut, "/api/admin/departments/cotest2_hq", `{"sort_order":3}`); code != http.StatusForbidden || body["error"] != orgboundary.ErrorCode {
		t.Fatalf("改别家部门应 403 cross_company_forbidden, got %d %v", code, body)
	}
	if code, body := call("cotest2_yadmin", http.MethodPut, "/api/admin/departments/cotest2_y_top", `{"company_code":"hq"}`); code != http.StatusForbidden || deptCompany("cotest2_y_top") != yID {
		t.Fatalf("无 view_all 不能把部门挪去别家, got %d %v", code, body)
	}
	if code, body := call("cotest2_yadmin", http.MethodPut, "/api/admin/departments/cotest2_y_child", `{"parent_key":"cotest2_hq"}`); code != http.StatusForbidden || deptCompany("cotest2_y_child") != yID {
		t.Fatalf("挂到别家部门下面等于换公司,也应 403, got %d %v", code, body)
	}

	code, body = call("cotest2_root", http.MethodPost, "/api/admin/companies/hq/assign-preview",
		`{"department_ids":["cotest2_y_top","cotest2_y_child"]}`)
	raw, _ := json.Marshal(body)
	if code != http.StatusOK || body["moving_count"] != float64(2) || !strings.Contains(string(raw), "cotest2_s") || !strings.Contains(string(raw), `"error":"company_inherited"`) {
		t.Fatalf("assign-preview got %d %s", code, raw)
	}
	if deptCompany("cotest2_y_top") != yID {
		t.Fatal("assign-preview 不许写库")
	}

	if code, body := call("cotest2_root", http.MethodPut, "/api/admin/departments/cotest2_y_top", `{"company_code":"hq"}`); code != http.StatusOK {
		t.Fatalf("view_all 换公司 got %d %v", code, body)
	}
	if deptCompany("cotest2_y_top") != orgboundary.HQCompanyID || deptCompany("cotest2_y_child") != orgboundary.HQCompanyID {
		t.Fatalf("子树应一起换到本部: top=%s child=%s", deptCompany("cotest2_y_top"), deptCompany("cotest2_y_child"))
	}

	if code, _ := call("cotest2_root", http.MethodPatch, "/api/admin/companies/hq", `{"active":false}`); code != http.StatusBadRequest {
		t.Fatalf("本部停用应 400, got %d", code)
	}
	if code, body := call("cotest2_root", http.MethodPatch, "/api/admin/companies/cotest_y", `{"name":"子公司Y2"}`); code != http.StatusOK || body["company"].(map[string]any)["name"] != "子公司Y2" {
		t.Fatalf("改名 got %d %v", code, body)
	}
}
