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

var cowkSubsidiaryCompany = "88888888-8888-4888-8888-888888888888"

func TestWorkerCompanyBoundaryPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed worker company boundary test")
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
			`DELETE FROM tasks WHERE title LIKE 'cowk_%'`,
			`DELETE FROM user_permission_overrides WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cowk_%')`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cowk_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cowk_%')`,
			`DELETE FROM users WHERE username LIKE 'cowk_%'`,
			`DELETE FROM departments WHERE name LIKE 'cowk_%'`,
			`DELETE FROM companies WHERE code = 'cowk_x'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	const xID = "88888888-8888-4888-8888-888888888888"
	exec(`INSERT INTO companies (id, code, name, kind) VALUES ($1, 'cowk_x', '子公司X', 'subsidiary')`, xID)
	exec(`INSERT INTO departments (key, name) VALUES ('cowk_hq', 'cowk_hq')`)
	exec(`INSERT INTO departments (key, name, company_id) VALUES ('cowk_x', 'cowk_x', $1)`, cowkSubsidiaryCompany)
	for _, u := range []struct{ name, dept, role string }{
		{"cowk_hboss", "cowk_hq", "boss"}, {"cowk_hmember", "cowk_hq", "member"},
		{"cowk_xceo", "cowk_x", "ceo"}, {"cowk_xmember", "cowk_x", "member"},
	} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u.name, u.dept)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}
	for _, permission := range []string{"worker.task.read"} {
		exec(`INSERT INTO user_permission_overrides (user_id, permission_id, effect, updated_at)
			SELECT u.id, p.id, 'grant', now() FROM users u, permissions p WHERE u.username IN ('cowk_xceo', 'cowk_hboss') AND p.key = $1
			ON CONFLICT DO NOTHING`, permission)
	}

	svc := &Service{config: Config{SessionSecret: "test-secret"}, db: db, tasks: NewSQLTaskStore(db)}
	request := func(user string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		addWorkerWebSession(t, r, user, "system_user")
		return r
	}
	has := func(set map[string]struct{}, name string) bool { _, ok := set[name]; return ok }

	xceoSet, _, err := svc.teamVisibleUsernames("cowk_xceo")
	if err != nil || !has(xceoSet, "cowk_xmember") || has(xceoSet, "cowk_hmember") {
		t.Errorf("A:子公司社长应只看到本公司: %v %v", xceoSet, err)
	}
	if bossSet, _, _ := svc.teamVisibleUsernames("cowk_hboss"); !has(bossSet, "cowk_xmember") {
		t.Errorf("A 对照组:view_all 的老板看得到子公司的人: %v", bossSet)
	}

	if svc.canManagePlanOf(request("cowk_xceo"), "cowk_xceo", "cowk_hmember") {
		t.Error("B:子公司社长不能改本部员工的计划")
	}
	if !svc.canManagePlanOf(request("cowk_xceo"), "cowk_xceo", "cowk_xmember") {
		t.Error("B 对照组:子公司社长能改本公司员工的计划")
	}

	vis, err := svc.taskStatsVisibilityFor(ctx, requestauth.Identity{Username: "cowk_xceo"})
	if err != nil || !containsWorkerUsername(vis.usernames, "cowk_xmember") || containsWorkerUsername(vis.usernames, "cowk_hmember") {
		t.Errorf("C:任务统计范围应只有本公司: %v %v", vis.usernames, err)
	}
	if bossVis, _ := svc.taskStatsVisibilityFor(ctx, requestauth.Identity{Username: "cowk_hboss"}); !containsWorkerUsername(bossVis.usernames, "cowk_xmember") {
		t.Errorf("C 对照组:老板的范围含子公司: %v", bossVis.usernames)
	}

	all := taskCreateAuthorization{CanCreate: true, CanAssignAll: true}
	if ok, _ := svc.taskCreateTargetsAllowed(ctx, all, "cowk_xceo", []string{"cowk_hmember"}); ok {
		t.Error("D:子公司社长不能给本部员工派活")
	}
	if ok, err := svc.taskCreateTargetsAllowed(ctx, all, "cowk_xceo", []string{"cowk_xmember"}); !ok || err != nil {
		t.Errorf("D 对照组:给本公司员工派活应放行: %v", err)
	}

	people, err := svc.listTaskAssignablePeople(ctx, requestauth.Identity{Username: "cowk_xceo"}, all, "cowk_", 20)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, person := range people {
		names = append(names, person.Username)
	}
	if containsWorkerUsername(names, "cowk_hmember") || !containsWorkerUsername(names, "cowk_xmember") {
		t.Errorf("E:可指派的人应只有本公司: %v", names)
	}

	hTask, err := svc.tasks.Create(ctx, TaskRecord{Title: "cowk_本部任务", Status: "open", Priority: "normal", Creator: "cowk_hmember", Assignee: "cowk_hmember"})
	if err != nil {
		t.Fatal(err)
	}
	xTask, err := svc.tasks.Create(ctx, TaskRecord{Title: "cowk_子公司任务", Status: "open", Priority: "normal", Creator: "cowk_xmember", Assignee: "cowk_xmember"})
	if err != nil {
		t.Fatal(err)
	}
	get := func(user, target string) (int, string) {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		addWorkerWebSession(t, r, user, "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		return res.Code, res.Body.String()
	}
	if code, body := get("cowk_xceo", "/api/tasks/"+hTask.ID); code != http.StatusForbidden || !strings.Contains(body, "cross_company_forbidden") {
		t.Errorf("别家公司的任务详情应 403: %d %s", code, body)
	}
	if code, _ := get("cowk_xceo", "/api/tasks/"+xTask.ID); code != http.StatusOK {
		t.Errorf("对照组:本公司任务详情应 200: %d", code)
	}
	if code, body := get("cowk_xceo", "/api/tasks/page?limit=200"); code != http.StatusOK || strings.Contains(body, "cowk_本部任务") || !strings.Contains(body, "cowk_子公司任务") {
		t.Errorf("任务分页应只有本公司的任务: %d %s", code, body)
	}
	if _, body := get("cowk_hboss", "/api/tasks/page?limit=200"); !strings.Contains(body, "cowk_子公司任务") {
		t.Errorf("任务分页对照组:view_all 看得到子公司任务")
	}

	post := func(user, target, body string) (int, string) {
		r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		addWorkerWebSession(t, r, user, "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		return res.Code, res.Body.String()
	}
	for _, action := range []string{"done", "playbook"} {
		if code, body := post("cowk_xceo", "/api/tasks/"+hTask.ID+"/"+action, `{}`); code != http.StatusForbidden || !strings.Contains(body, "cross_company_forbidden") {
			t.Errorf("对别家公司的任务 %s 应 403: %d %s", action, code, body)
		}
		if code, body := post("cowk_xceo", "/api/tasks/"+xTask.ID+"/"+action, `{}`); strings.Contains(body, "cross_company_forbidden") {
			t.Errorf("对照组:对本公司任务 %s 不应被公司闸拦: %d %s", action, code, body)
		}
	}
}
