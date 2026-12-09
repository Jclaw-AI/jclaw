package auth

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

func TestAuthzSummaryAppliesCompanyBoundary(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed company boundary test")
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
	svc, err := New(Config{SessionSecret: "test-secret", SessionTTL: time.Hour, DatabaseURL: url})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	const subX = "22222222-2222-4222-8222-222222222222"
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	cleanup := func() {
		for _, stmt := range []string{
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cotest_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cotest_%')`,
			`DELETE FROM users WHERE username LIKE 'cotest_%'`,
			`DELETE FROM departments WHERE name LIKE 'cotest_%'`,
			`DELETE FROM companies WHERE code = 'cotest_x'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	exec(`INSERT INTO departments (id, key, name) VALUES
		('33333333-3333-4333-8333-000000000001', 'cotest_hq', 'cotest_hq'),
		('33333333-3333-4333-8333-000000000002', 'cotest_x_top', 'cotest_x_top')`)
	exec(`INSERT INTO departments (id, key, name, parent_department_id) VALUES
		('33333333-3333-4333-8333-000000000003', 'cotest_x_child', 'cotest_x_child', '33333333-3333-4333-8333-000000000002')`)
	type person struct{ username, dept, role string }
	people := []person{
		{"cotest_boss", "33333333-3333-4333-8333-000000000001", "boss"},
		{"cotest_h1", "33333333-3333-4333-8333-000000000001", "member"},
		{"cotest_sceo", "33333333-3333-4333-8333-000000000002", "ceo"},
		{"cotest_s1", "33333333-3333-4333-8333-000000000003", "member"},
	}
	for _, p := range people {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, p.username)
		exec(`INSERT INTO employee_profiles (user_id, department_id, active, directory_visible)
			SELECT id, $2::uuid, true, true FROM users WHERE username = $1`, p.username, p.dept)
		exec(`INSERT INTO user_roles (user_id, role_id)
			SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, p.username, p.role)
	}

	summaryOf := func(username string) AuthzSummary {
		t.Helper()
		svc.boundary.Invalidate()
		summary, err := svc.authzSummaryFor(ctx, SessionPayload{Username: username, Roles: "system_user"})
		if err != nil || !summary.Authenticated {
			t.Fatalf("authzSummaryFor(%s): %+v err=%v", username, summary, err)
		}
		return summary
	}
	allLists := func(s AuthzSummary) []string {
		out := slices.Concat(s.ScopeUsernames, s.TeamUsernames, s.PeopleScopeUsernames, s.ManagedUsernames,
			s.DirectReports, s.DepartmentScopeUsernames, s.DepartmentTreeScopeUsernames, s.AllowedAssignees)
		if s.OrgScope != nil {
			out = slices.Concat(out, s.OrgScope.ScopeUsernames, s.OrgScope.PeopleScopeUsernames, s.OrgScope.TeamUsernames)
		}
		return out
	}

	before := summaryOf("cotest_sceo")
	if !slices.Contains(allLists(before), "cotest_h1") || !slices.Contains(allLists(before), "cotest_boss") {
		t.Fatalf("对照组失效:建公司之前 ceo 的名单就看不到本部的人,下面的断言证明不了任何事: %v", allLists(before))
	}
	if before.Company == nil || before.Company.ID != orgboundary.HQCompanyID {
		t.Fatalf("建公司之前所有人都在本部, got %+v", before.Company)
	}

	exec(`INSERT INTO companies (id, code, name, kind) VALUES ($1, 'cotest_x', '子公司X', 'subsidiary')`, subX)
	exec(`UPDATE departments SET company_id = $1 WHERE id = '33333333-3333-4333-8333-000000000002'`, subX)

	sceo := summaryOf("cotest_sceo")
	if sceo.Company == nil || sceo.Company.ID != subX || sceo.Company.Kind != "subsidiary" {
		t.Fatalf("sceo.company = %+v", sceo.Company)
	}
	if sceo.CanViewAllCompanies {
		t.Fatal("ceo 角色不得跨公司(只看权限位)")
	}
	for _, u := range allLists(sceo) {
		if u == "cotest_h1" || u == "cotest_boss" {
			t.Fatalf("子公司社长的名单里出现了本部的 %s: %v", u, allLists(sceo))
		}
	}
	if !slices.Contains(allLists(sceo), "cotest_s1") {
		t.Fatalf("子部门的 s1 应跟顶层部门归 X,在 ceo 的名单里: %v", allLists(sceo))
	}

	if s1 := summaryOf("cotest_s1"); s1.Company == nil || s1.Company.ID != subX {
		t.Fatalf("子部门员工应继承顶层部门的公司, got %+v", s1.Company)
	}

	boss := summaryOf("cotest_boss")
	if !boss.CanViewAllCompanies {
		t.Fatal("boss 应持 org.company.view_all")
	}
	if boss.Company == nil || boss.Company.ID != orgboundary.HQCompanyID {
		t.Fatalf("boss.company = %+v", boss.Company)
	}
	if !slices.Contains(allLists(boss), "cotest_s1") {
		t.Fatalf("view_all 的老板名单里应看得到子公司的人: %v", allLists(boss))
	}
}
