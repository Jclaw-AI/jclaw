package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

var coauthSubsidiaryCompany = "77777777-7777-4777-8777-777777777777"

func TestAuthzUsersCompanyBoundaryPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed authz users company test")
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
	svc, err := New(Config{SessionSecret: "test-secret", SessionTTL: time.Hour, DatabaseURL: url})
	if err != nil {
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
			`DELETE FROM user_permission_overrides WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'coauth_%')`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'coauth_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'coauth_%')`,
			`DELETE FROM users WHERE username LIKE 'coauth_%'`,
			`DELETE FROM departments WHERE name LIKE 'coauth_%'`,
			`DELETE FROM companies WHERE code = 'coauth_x'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	const xID = "77777777-7777-4777-8777-777777777777"
	exec(`INSERT INTO companies (id, code, name, kind) VALUES ($1, 'coauth_x', '子公司X', 'subsidiary')`, xID)
	exec(`INSERT INTO departments (key, name) VALUES ('coauth_hq', 'coauth_hq')`)
	exec(`INSERT INTO departments (key, name, company_id) VALUES ('coauth_x', 'coauth_x', $1)`, coauthSubsidiaryCompany)
	for _, u := range []struct{ name, dept, role string }{
		{"coauth_xadmin", "coauth_x", "member"}, {"coauth_xmember", "coauth_x", "member"},
		{"coauth_hmember", "coauth_hq", "member"}, {"coauth_boss", "coauth_hq", "boss"},
	} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u.name, u.dept)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}
	for _, permission := range []string{"auth.role.read", "auth.permission.assign"} {
		for _, user := range []string{"coauth_xadmin", "coauth_boss"} {
			exec(`INSERT INTO user_permission_overrides (user_id, permission_id, effect, updated_at)
				SELECT u.id, p.id, 'grant', now() FROM users u, permissions p WHERE u.username = $1 AND p.key = $2
				ON CONFLICT DO NOTHING`, user, permission)
		}
	}

	call := func(user, method, target, body string) (int, string) {
		t.Helper()
		token, err := svc.session.Sign(SessionPayload{Username: user, Roles: "system_user"})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		return res.Code, res.Body.String()
	}
	forbidden := func(code int, body string) bool {
		return code == http.StatusForbidden && strings.Contains(body, `"error":"cross_company_forbidden"`)
	}

	if code, body := call("coauth_boss", http.MethodGet, "/api/authz/users", ""); code != http.StatusOK || !strings.Contains(body, `"coauth_hmember"`) || !strings.Contains(body, `"coauth_xmember"`) {
		t.Fatalf("对照组:boss 应看到两家的人: %d", code)
	}
	if code, body := call("coauth_xadmin", http.MethodGet, "/api/authz/users", ""); code != http.StatusOK || strings.Contains(body, `"coauth_hmember"`) || !strings.Contains(body, `"company_name":"子公司X"`) {
		t.Fatalf("子公司权限管理员的人员列表应只有本公司且带公司名: %d %s", code, body)
	}

	if code, body := call("coauth_xadmin", http.MethodGet, "/api/authz/users/coauth_hmember", ""); !forbidden(code, body) {
		t.Fatalf("查看别家员工的权限应 403: %d %s", code, body)
	}
	if code, _ := call("coauth_xadmin", http.MethodGet, "/api/authz/users/coauth_xmember", ""); code != http.StatusOK {
		t.Fatalf("对照组:查看本公司员工的权限应 200: %d", code)
	}
	if code, body := call("coauth_xadmin", http.MethodPut, "/api/authz/users/coauth_hmember/roles", `{"roles":["member"]}`); !forbidden(code, body) {
		t.Fatalf("改别家员工的角色应 403: %d %s", code, body)
	}
	if code, body := call("coauth_xadmin", http.MethodPut, "/api/authz/users/coauth_hmember/permissions", `{"grants":["chat.channel.manage"]}`); !forbidden(code, body) {
		t.Fatalf("改别家员工的个人权限应 403: %d %s", code, body)
	}

	if code, body := call("coauth_xadmin", http.MethodPut, "/api/authz/users/coauth_xadmin/roles", `{"roles":["boss"]}`); code != http.StatusForbidden {
		t.Fatalf("不持 view_all 给自己挂 boss 应 403: %d %s", code, body)
	}
	if code, body := call("coauth_xadmin", http.MethodPut, "/api/authz/users/coauth_xmember/permissions", `{"grants":["org.company.view_all"]}`); code != http.StatusForbidden {
		t.Fatalf("不持 view_all 授予 view_all 应 403: %d %s", code, body)
	}
	if code, body := call("coauth_xadmin", http.MethodPut, "/api/authz/users/coauth_xmember/roles", `{"roles":["member"]}`); code != http.StatusOK {
		t.Fatalf("对照组:给本公司的人发普通角色应 200: %d %s", code, body)
	}
	if code, body := call("coauth_boss", http.MethodPut, "/api/authz/users/coauth_xmember/permissions", `{"grants":["org.company.view_all"]}`); code != http.StatusOK {
		t.Fatalf("对照组:持 view_all 的 boss 可以授予 view_all: %d %s", code, body)
	}
}
