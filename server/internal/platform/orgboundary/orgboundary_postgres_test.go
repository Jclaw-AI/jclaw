package orgboundary

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestResolverSnapshotPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed orgboundary test")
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
			`DELETE FROM user_permission_overrides WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'obtest_%')`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'obtest_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'obtest_%')`,
			`DELETE FROM users WHERE username LIKE 'obtest_%'`,
			`DELETE FROM departments WHERE name LIKE 'obtest_%' AND parent_department_id IS NOT NULL`,
			`DELETE FROM departments WHERE name LIKE 'obtest_%'`,
			`DELETE FROM companies WHERE code = 'obtest_x'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	const subX = "44444444-4444-4444-8444-444444444444"
	exec(`INSERT INTO companies (id, code, name, kind) VALUES ($1, 'obtest_x', '子公司X', 'subsidiary')`, subX)
	exec(`INSERT INTO departments (id, key, name, company_id) VALUES ('55555555-5555-4555-8555-000000000001', 'obtest_x_top', 'obtest_x_top', $1)`, subX)
	exec(`INSERT INTO departments (id, key, name, parent_department_id) VALUES ('55555555-5555-4555-8555-000000000002', 'obtest_x_child', 'obtest_x_child', '55555555-5555-4555-8555-000000000001')`)
	exec(`INSERT INTO departments (id, key, name, parent_department_id) VALUES ('55555555-5555-4555-8555-000000000003', 'obtest_x_grandchild', 'obtest_x_grandchild', '55555555-5555-4555-8555-000000000002')`)
	person := func(username, dept, role string) {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, username)
		if dept == "" {
			exec(`INSERT INTO employee_profiles (user_id, active) SELECT id, true FROM users WHERE username = $1`, username)
		} else {
			exec(`INSERT INTO employee_profiles (user_id, department_id, active) SELECT id, $2::uuid, true FROM users WHERE username = $1`, username, dept)
		}
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, username, role)
	}
	override := func(username, effect string) {
		exec(`INSERT INTO user_permission_overrides (user_id, permission_id, effect, updated_at)
			SELECT u.id, p.id, $2, now() FROM users u, permissions p WHERE u.username = $1 AND p.key = $3`, username, effect, PermissionViewAll)
	}

	person("obtest_deep", "55555555-5555-4555-8555-000000000003", "member")
	person("obtest_xceo", "55555555-5555-4555-8555-000000000001", "ceo")
	person("obtest_nodept", "", "member")
	person("obtest_boss", "", "boss")
	person("obtest_granted", "", "member")
	person("obtest_bossdenied", "", "boss")
	override("obtest_granted", "grant")
	override("obtest_bossdenied", "deny")

	r := New(db)
	if c, err := r.CompanyOf(ctx, "obtest_deep"); err != nil || c.ID != subX {
		t.Fatalf("孙部门应继承顶层部门的公司: %+v %v", c, err)
	}
	if c, _ := r.CompanyOf(ctx, "obtest_nodept"); c.ID != HQCompanyID {
		t.Fatalf("无部门归本部: %+v", c)
	}
	visible, err := r.VisibleCompanyUsernames(ctx, Viewer{Username: "obtest_xceo"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := visible["obtest_deep"]; !ok {
		t.Fatal("子公司社长应看到本公司孙部门的人")
	}
	if _, ok := visible["obtest_nodept"]; ok {
		t.Fatal("子公司社长(ceo,无 view_all)不应看到本部的人")
	}

	got, err := r.FilterAudience(ctx, "obtest_deep", []string{"obtest_xceo", "obtest_nodept", "obtest_boss", "obtest_granted", "obtest_bossdenied"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "obtest_xceo,obtest_boss,obtest_granted" {
		t.Fatalf("推送对象应为 同公司 + 库里持 view_all(角色 / 个人授权,个人拒绝优先), got %v", got)
	}

	for _, username := range []string{"obtest_boss", "obtest_granted", "obtest_bossdenied", "obtest_nodept"} {
		want, _, err := platformauthz.HasPermission(ctx, db, username, "", "", PermissionViewAll)
		if err != nil {
			t.Fatal(err)
		}
		r.Invalidate()
		snap, err := r.load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, inSet := snap.viewAll[username]
		if inSet != want {
			t.Fatalf("%s: 快照 view_all=%v,HasPermission=%v", username, inSet, want)
		}
	}
}

func TestCompanyTreePostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed orgboundary test")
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
			`DELETE FROM company_scope_grants WHERE note = 'obtest_t'`,
			`DELETE FROM user_permission_overrides WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'obtest_t_%')`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'obtest_t_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'obtest_t_%')`,
			`DELETE FROM users WHERE username LIKE 'obtest_t_%'`,
			`DELETE FROM departments WHERE name LIKE 'obtest_t_%'`,
			`UPDATE companies SET parent_id = '00000000-0000-4000-8000-000000000001' WHERE code LIKE 'obtest_t_%'`,
			`DELETE FROM companies WHERE code IN ('obtest_t_y', 'obtest_t_z')`,
			`DELETE FROM companies WHERE code LIKE 'obtest_t_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	var hqParentNull bool
	if err := db.QueryRowContext(ctx, `SELECT parent_id IS NULL FROM companies WHERE id = $1`, HQCompanyID).Scan(&hqParentNull); err != nil || !hqParentNull {
		t.Fatalf("本部应是根(parent_id 为空): %v %v", hqParentNull, err)
	}
	var migratedRoles string
	if err := db.QueryRowContext(ctx, `
SELECT string_agg(r.key, ',' ORDER BY r.key) FROM company_scope_grants g JOIN roles r ON r.id = g.role_id
WHERE g.subject_type = 'role' AND g.company_id = $1 AND g.level = 'admin'`, HQCompanyID).Scan(&migratedRoles); err != nil {
		t.Fatal(err)
	}
	if migratedRoles != "boss,super_admin" {
		t.Fatalf("0281 授予 view_all 的角色应迁成根授权, got %q", migratedRoles)
	}

	const (
		compX = "66666666-6666-4666-8666-00000000000a"
		compY = "66666666-6666-4666-8666-00000000000b"
		compZ = "66666666-6666-4666-8666-00000000000c"
	)
	treePGGrantNode := compX

	exec(`INSERT INTO companies (id, code, name, kind) VALUES ($1, 'obtest_t_x', '子公司X', 'subsidiary')`, compX)
	var xParent string
	if err := db.QueryRowContext(ctx, `SELECT parent_id::text FROM companies WHERE id = $1`, compX).Scan(&xParent); err != nil || xParent != HQCompanyID {
		t.Fatalf("不写 parent_id 的新公司应挂根下, got %q %v", xParent, err)
	}
	exec(`INSERT INTO companies (id, code, name, kind, parent_id) VALUES ($1, 'obtest_t_y', '分公司Y', 'branch', $2)`, compY, compX)
	exec(`INSERT INTO companies (id, code, name, kind, parent_id) VALUES ($1, 'obtest_t_z', '分公司Z', 'branch', $2)`, compZ, compX)
	if _, err := db.ExecContext(ctx, `UPDATE companies SET parent_id = id WHERE id = $1`, compY); err == nil {
		t.Fatal("节点不能挂自己")
	}
	if _, err := db.ExecContext(ctx, `UPDATE companies SET parent_id = NULL WHERE id = $1`, compY); err == nil {
		t.Fatal("非本部不能当根")
	}

	dept := func(id, company string) {
		exec(`INSERT INTO departments (id, key, name, company_id) VALUES ($1, $2, $2, $3)`, id, "obtest_t_"+id[len(id)-2:], company)
	}
	dept("77777777-7777-4777-8777-0000000000a1", compX)
	dept("77777777-7777-4777-8777-0000000000b1", compY)
	dept("77777777-7777-4777-8777-0000000000c1", compZ)
	person := func(username, dept, role string) {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, username)
		if dept == "" {
			exec(`INSERT INTO employee_profiles (user_id, active) SELECT id, true FROM users WHERE username = $1`, username)
		} else {
			exec(`INSERT INTO employee_profiles (user_id, department_id, active) SELECT id, $2::uuid, true FROM users WHERE username = $1`, username, dept)
		}
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, username, role)
	}
	person("obtest_t_xceo", "77777777-7777-4777-8777-0000000000a1", "ceo")
	person("obtest_t_y1", "77777777-7777-4777-8777-0000000000b1", "member")
	person("obtest_t_z1", "77777777-7777-4777-8777-0000000000c1", "member")
	person("obtest_t_hq", "", "member")
	person("obtest_t_mgr", "", "manager")
	person("obtest_t_bossdeny", "", "boss")
	exec(`INSERT INTO user_permission_overrides (user_id, permission_id, effect, updated_at)
		SELECT u.id, p.id, 'deny', now() FROM users u, permissions p WHERE u.username = 'obtest_t_bossdeny' AND p.key = $1`, PermissionViewAll)
	exec(`INSERT INTO company_scope_grants (subject_type, user_id, company_id, level, note)
		SELECT 'user', id, $1, 'admin', 'obtest_t' FROM users WHERE username = 'obtest_t_xceo'`, treePGGrantNode)
	exec(`INSERT INTO company_scope_grants (subject_type, role_id, company_id, level, note)
		SELECT 'role', id, $1, 'view', 'obtest_t' FROM roles WHERE key = 'manager'`, compY)

	r := New(db)
	visible, err := r.VisibleCompanyUsernames(ctx, Viewer{Username: "obtest_t_xceo"})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"obtest_t_y1", "obtest_t_z1"} {
		if _, ok := visible[u]; !ok {
			t.Fatalf("X 节点授权应覆盖子树里的 %s", u)
		}
	}
	if _, ok := visible["obtest_t_hq"]; ok {
		t.Fatal("X 节点授权不覆盖本部")
	}
	if ok, err := r.ReachableForChat(ctx, Viewer{Username: "obtest_t_y1"}, "obtest_t_xceo"); err != nil || !ok {
		t.Fatalf("沟通对称:Y 的员工能私聊覆盖 Y 的 xceo: %v %v", ok, err)
	}
	if ok, _ := r.Allows(ctx, Viewer{Username: "obtest_t_y1"}, "obtest_t_xceo"); ok {
		t.Fatal("非沟通类不对称:Y 的员工看不到 xceo 的档案")
	}

	if ok, _ := r.Allows(ctx, Viewer{Username: "obtest_t_mgr"}, "obtest_t_y1"); !ok {
		t.Fatal("manager 角色授权应覆盖 Y")
	}
	if ok, _ := r.Allows(ctx, Viewer{Username: "obtest_t_mgr"}, "obtest_t_z1"); ok {
		t.Fatal("manager 角色授权不覆盖平级 Z")
	}

	if holds, _ := r.HoldsViewAll(ctx, "obtest_t_bossdeny"); holds {
		t.Fatal("个人 deny view_all 应压掉角色带来的根授权")
	}
	if ok, _ := r.Allows(ctx, Viewer{Username: "obtest_t_bossdeny"}, "obtest_t_y1"); ok {
		t.Fatal("deny view_all 的 boss 不能跨公司")
	}
	if le, _ := r.LegalEntityOf(ctx, compY); le.ID != compX {
		t.Fatalf("Y 的法人应是子公司 X, got %+v", le)
	}

	exec(`UPDATE companies SET parent_id = $2 WHERE id = $1`, compX, compY)
	broken := New(db)
	if _, err := broken.Allows(ctx, Viewer{Username: "obtest_t_xceo"}, "obtest_t_y1"); err == nil {
		t.Fatal("公司树成环时判定必须报错(调用方按拒绝处理)")
	}
	exec(`UPDATE companies SET parent_id = $2 WHERE id = $1`, compX, HQCompanyID)
}
