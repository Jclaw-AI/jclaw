package worker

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
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

var cogapSubsidiaryCompany = "6a6a6a6a-0000-4000-8000-00000000c0a9"

func TestWorkerCompanyGapsPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed worker company gap test")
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
			`DELETE FROM tasks WHERE legacy_id LIKE 'cogap_%'`,
			`DELETE FROM user_permission_overrides WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cogap_%')`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cogap_%')`,
			`UPDATE employee_profiles SET reports_to_user_id = NULL WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cogap_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cogap_%')`,
			`DELETE FROM users WHERE username LIKE 'cogap_%'`,
			`DELETE FROM departments WHERE key LIKE 'cogap_%'`,
			`DELETE FROM companies WHERE code = 'cogap_x'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	const xID = "6a6a6a6a-0000-4000-8000-00000000c0a9"
	exec(`INSERT INTO companies (id, code, name, kind) VALUES ($1, 'cogap_x', '子公司X', 'subsidiary')`, xID)
	exec(`INSERT INTO departments (key, name) VALUES ('cogap_hq_sales', 'cogap_sales')`)
	exec(`INSERT INTO departments (key, name, company_id) VALUES ('cogap_x_sales', 'cogap_sales', $1)`, cogapSubsidiaryCompany)
	for _, u := range []struct{ name, dept, role string }{
		{"cogap_hboss", "cogap_hq_sales", "boss"}, {"cogap_hmgr", "cogap_hq_sales", "manager"}, {"cogap_hmember", "cogap_hq_sales", "member"},
		{"cogap_xceo", "cogap_x_sales", "ceo"}, {"cogap_xmember", "cogap_x_sales", "member"},
	} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u.name, u.dept)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}
	exec(`UPDATE employee_profiles SET reports_to_user_id = (SELECT id FROM users WHERE username = 'cogap_hmgr')
		WHERE user_id = (SELECT id FROM users WHERE username = 'cogap_xmember')`)

	svc := &Service{config: Config{SessionSecret: "test-secret"}, db: db, tasks: NewSQLTaskStore(db)}
	serve := func(user, roles, target string) (int, string) {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		addWorkerWebSession(t, r, user, roles)
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		return res.Code, res.Body.String()
	}

	hmgr := requestauth.Identity{Username: "cogap_hmgr", Roles: "manager"}
	if ok, err := svc.planWeekReadAllowed(ctx, hmgr, "cogap_hmgr", "cogap_xmember"); err != nil || ok {
		t.Errorf("2:本部部长不能读子公司同名部门员工的周计划: ok=%v err=%v", ok, err)
	}
	if ok, err := svc.planWeekReadAllowed(ctx, hmgr, "cogap_hmgr", "cogap_hmember"); err != nil || !ok {
		t.Errorf("2 对照组:本部部长能读本部门员工的周计划: ok=%v err=%v", ok, err)
	}
	if ok, err := svc.planWeekReadAllowed(ctx, requestauth.Identity{Username: "cogap_hboss", Roles: "boss"}, "cogap_hboss", "cogap_xmember"); err != nil || !ok {
		t.Errorf("2 对照组:view_all 的老板能读子公司员工的周计划: ok=%v err=%v", ok, err)
	}
	if code, _ := serve("cogap_hmgr", "manager", "/api/plan/week?user=cogap_xmember"); code != http.StatusForbidden {
		t.Errorf("2:/api/plan/week 跨公司应 403, got %d", code)
	}

	exec(`INSERT INTO tasks (legacy_id, title, status, priority, metadata) VALUES ('cogap_unowned', 'cogap_无主任务', 'open', 'normal', '{}'::jsonb)`)
	if _, body := serve("cogap_hmember", "member", "/api/tasks?limit=2000"); !strings.Contains(body, "cogap_无主任务") {
		t.Error("5 前提:/api/tasks 列表里本部员工看得到无主任务")
	}
	if code, body := serve("cogap_hmember", "member", "/api/tasks/page?limit=200&scope=all"); code != http.StatusOK || !strings.Contains(body, "cogap_无主任务") {
		t.Errorf("5:/api/tasks/page 本部员工应看得到无主任务: %d", code)
	}
	if _, body := serve("cogap_xmember", "member", "/api/tasks/page?limit=200&scope=all"); strings.Contains(body, "cogap_无主任务") {
		t.Error("5:/api/tasks/page 子公司员工不应看到无主任务")
	}
	if code, _ := serve("cogap_xmember", "member", "/api/tasks/cogap_unowned"); code != http.StatusForbidden {
		t.Errorf("5 对照组:子公司员工读无主任务详情应 403: %d", code)
	}
}
