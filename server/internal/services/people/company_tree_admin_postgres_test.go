package people

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

var ctaSubAdminGrantNode = "cta_sub"

func TestCompanyTreeAdminPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed company tree admin test")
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
			`DELETE FROM company_scope_grants WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cta_%')`,
			`DELETE FROM user_permission_overrides WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cta_%')`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cta_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cta_%')`,
			`DELETE FROM users WHERE username LIKE 'cta_%'`,
			`DELETE FROM departments WHERE name LIKE 'cta_%'`,
			`UPDATE companies SET parent_id = '00000000-0000-4000-8000-000000000001' WHERE code LIKE 'cta_%'`,
			`DELETE FROM companies WHERE code LIKE 'cta_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	const (
		hqID  = "00000000-0000-4000-8000-000000000001"
		subID = "c7a00000-0000-4000-8000-0000000000a1"
		br1ID = "c7a00000-0000-4000-8000-0000000000a2"
		br2ID = "c7a00000-0000-4000-8000-0000000000a3"
	)
	exec(`INSERT INTO companies (id, code, name, kind, parent_id) VALUES ($1, 'cta_sub', 'cta子公司', 'subsidiary', $2)`, subID, hqID)
	exec(`INSERT INTO companies (id, code, name, kind, parent_id) VALUES ($1, 'cta_br1', 'cta支店1', 'branch', $2)`, br1ID, subID)
	exec(`INSERT INTO companies (id, code, name, kind, parent_id) VALUES ($1, 'cta_br2', 'cta支店2', 'branch', $2)`, br2ID, hqID)
	exec(`INSERT INTO departments (key, name, company_id) VALUES ('cta_hq', 'cta_hq', $1), ('cta_sub', 'cta_sub', $2), ('cta_br1', 'cta_br1', $3), ('cta_br2', 'cta_br2', $4)`, hqID, subID, br1ID, br2ID)
	for _, u := range []struct{ name, dept, role string }{
		{"cta_root", "cta_hq", "super_admin"},
		{"cta_sub_admin", "cta_sub", "member"},
		{"cta_viewer", "cta_sub", "member"},
		{"cta_member", "cta_sub", "member"},
		{"cta_br1p", "cta_br1", "member"},
		{"cta_hq", "cta_hq", "member"},
	} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u.name, u.dept)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}
	grant := func(username, code, level string) {
		exec(`INSERT INTO company_scope_grants (subject_type, user_id, company_id, level)
			SELECT 'user', u.id, c.id, $3 FROM users u, companies c WHERE u.username = $1 AND c.code = $2`, username, code, level)
	}
	grant("cta_sub_admin", ctaSubAdminGrantNode, "admin")
	grant("cta_viewer", "cta_sub", "view")
	exec(`INSERT INTO company_scope_grants (subject_type, user_id, company_id, level) SELECT 'user', id, $1, 'view' FROM users WHERE username = 'cta_hq'`, hqID)
	exec(`INSERT INTO user_permission_overrides (user_id, permission_id, effect, updated_at)
		SELECT u.id, p.id, 'grant', now() FROM users u, permissions p WHERE u.username = 'cta_sub_admin' AND p.key = 'people.employee.write'`)

	svc, err := New(Config{SessionSecret: "test-secret", DatabaseURL: url, EmployeesFile: t.TempDir() + "/employees.json"})
	if err != nil {
		t.Fatal(err)
	}
	call := func(user, method, target string, body any) (int, map[string]any) {
		t.Helper()
		reader := bytes.NewReader(nil)
		if body != nil {
			raw, _ := json.Marshal(body)
			reader = bytes.NewReader(raw)
		}
		r := httptest.NewRequest(method, target, reader)
		r.Header.Set("Content-Type", "application/json")
		addPeopleSession(t, r, user, "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		var payload map[string]any
		_ = json.Unmarshal(res.Body.Bytes(), &payload)
		return res.Code, payload
	}
	codesOf := func(payload map[string]any) []string {
		out := []string{}
		list, _ := payload["items"].([]any)
		for _, raw := range list {
			item, _ := raw.(map[string]any)
			if code, _ := item["code"].(string); strings.HasPrefix(code, "cta_") || code == "hq" {
				out = append(out, code)
			}
		}
		sort.Strings(out)
		return out
	}
	expect := func(label string, gotCode, wantCode int, payload map[string]any) {
		t.Helper()
		if gotCode != wantCode {
			t.Fatalf("%s = %d %v,应 %d", label, gotCode, payload, wantCode)
		}
	}

	for _, u := range []string{"cta_member", "cta_viewer"} {
		code, payload := call(u, http.MethodGet, "/api/admin/companies", nil)
		expect(u+" GET", code, http.StatusForbidden, payload)
	}

	code, payload := call("cta_sub_admin", http.MethodGet, "/api/admin/companies", nil)
	expect("sub_admin GET", code, http.StatusOK, payload)
	if got := strings.Join(codesOf(payload), ","); got != "cta_br1,cta_sub" {
		t.Fatalf("子树管理员应只看到 cta_sub/cta_br1,got %s", got)
	}
	if _, ok := payload["view_all_holders"]; ok {
		t.Fatal("子树管理员不应拿到 view_all_holders")
	}
	if scope, _ := payload["viewer_scope"].(map[string]any); scope["all"] != false {
		t.Fatalf("viewer_scope.all 应为 false: %v", scope)
	}
	code, payload = call("cta_root", http.MethodGet, "/api/admin/companies", nil)
	expect("root GET", code, http.StatusOK, payload)
	if got := strings.Join(codesOf(payload), ","); got != "cta_br1,cta_br2,cta_sub,hq" {
		t.Fatalf("集团管理员应看到全部,got %s", got)
	}
	if _, ok := payload["view_all_holders"]; !ok {
		t.Fatal("集团管理员应拿到 view_all_holders")
	}

	code, payload = call("cta_sub_admin", http.MethodPatch, "/api/admin/companies/cta_br2", map[string]any{"name": "x"})
	expect("sub_admin PATCH br2", code, http.StatusNotFound, payload)
	code, payload = call("cta_sub_admin", http.MethodPatch, "/api/admin/companies/cta_br1", map[string]any{"name": "cta支店1改"})
	expect("sub_admin PATCH br1 name", code, http.StatusOK, payload)
	code, payload = call("cta_sub_admin", http.MethodPatch, "/api/admin/companies/cta_br1", map[string]any{"mm_team_id": "team-x"})
	expect("sub_admin PATCH mm_team_id", code, http.StatusForbidden, payload)
	code, payload = call("cta_sub_admin", http.MethodPatch, "/api/admin/companies/cta_br1", map[string]any{"kind": "subsidiary"})
	expect("sub_admin PATCH kind", code, http.StatusForbidden, payload)
	code, payload = call("cta_sub_admin", http.MethodPost, "/api/admin/companies/mm-sync", map[string]any{})
	expect("sub_admin mm-sync", code, http.StatusForbidden, payload)
	code, payload = call("cta_root", http.MethodPatch, "/api/admin/companies/hq", map[string]any{"kind": "branch"})
	expect("root PATCH hq kind", code, http.StatusBadRequest, payload)

	code, payload = call("cta_sub_admin", http.MethodPost, "/api/admin/companies", map[string]any{"code": "cta_new", "name": "cta新支店", "kind": "branch", "parent_id": "cta_sub"})
	expect("sub_admin create under sub", code, http.StatusCreated, payload)
	if company, _ := payload["company"].(map[string]any); company["parent_id"] != subID {
		t.Fatalf("新节点应挂在 cta_sub 下: %v", company)
	}
	code, payload = call("cta_sub_admin", http.MethodPost, "/api/admin/companies", map[string]any{"code": "cta_new2", "name": "x", "kind": "branch"})
	expect("sub_admin create no parent", code, http.StatusBadRequest, payload)
	code, payload = call("cta_sub_admin", http.MethodPost, "/api/admin/companies", map[string]any{"code": "cta_new3", "name": "x", "kind": "subsidiary", "parent_id": "cta_sub"})
	expect("sub_admin create subsidiary", code, http.StatusForbidden, payload)
	code, payload = call("cta_sub_admin", http.MethodPost, "/api/admin/companies", map[string]any{"code": "cta_new4", "name": "x", "kind": "branch", "parent_id": "cta_br2"})
	expect("sub_admin create under br2", code, http.StatusForbidden, payload)

	code, payload = call("cta_sub_admin", http.MethodPatch, "/api/admin/companies/cta_new", map[string]any{"parent_id": br1ID})
	expect("sub_admin move new→br1", code, http.StatusOK, payload)
	code, payload = call("cta_root", http.MethodPatch, "/api/admin/companies/cta_sub", map[string]any{"parent_id": "cta_new"})
	expect("root move sub under its grandchild", code, http.StatusBadRequest, payload)
	if payload["error"] != "company_cycle" {
		t.Fatalf("应报 company_cycle: %v", payload)
	}
	code, payload = call("cta_sub_admin", http.MethodPatch, "/api/admin/companies/cta_br1", map[string]any{"parent_id": br2ID})
	expect("sub_admin move br1→br2", code, http.StatusForbidden, payload)
	code, payload = call("cta_root", http.MethodPatch, "/api/admin/companies/cta_br1", map[string]any{"kind": "subsidiary"})
	expect("root br1→subsidiary", code, http.StatusOK, payload)
	code, payload = call("cta_sub_admin", http.MethodPatch, "/api/admin/companies/cta_new", map[string]any{"parent_id": subID})
	expect("sub_admin move new across legal entity", code, http.StatusForbidden, payload)
	if payload["error"] != "company_root_admin_required" {
		t.Fatalf("跨法人挪应报 company_root_admin_required: %v", payload)
	}
	code, payload = call("cta_root", http.MethodPatch, "/api/admin/companies/cta_br1", map[string]any{"kind": "branch"})
	expect("root br1→branch", code, http.StatusOK, payload)

	exec(`UPDATE employee_profiles SET department_id = NULL WHERE user_id = (SELECT id FROM users WHERE username = 'cta_br1p')`)
	exec(`DELETE FROM departments WHERE key = 'cta_br1'`)
	code, payload = call("cta_sub_admin", http.MethodPatch, "/api/admin/companies/cta_br1", map[string]any{"active": false})
	expect("deactivate br1 with child", code, http.StatusConflict, payload)
	exec(`INSERT INTO departments (key, name, company_id) VALUES ('cta_br1', 'cta_br1', $1)`, br1ID)
	exec(`UPDATE employee_profiles SET department_id = (SELECT id FROM departments WHERE key = 'cta_br1') WHERE user_id = (SELECT id FROM users WHERE username = 'cta_br1p')`)

	svc.companyResolver().Invalidate()

	code, payload = call("cta_sub_admin", http.MethodPost, "/api/admin/companies/cta_br1/grants", map[string]any{"username": "cta_br1p", "level": "admin"})
	expect("grant br1p admin@br1", code, http.StatusOK, payload)
	code, payload = call("cta_sub_admin", http.MethodPost, "/api/admin/companies/cta_br2/grants", map[string]any{"username": "cta_br1p", "level": "view"})
	expect("grant on br2", code, http.StatusNotFound, payload)
	code, payload = call("cta_sub_admin", http.MethodPost, "/api/admin/companies/cta_br1/grants", map[string]any{"username": "cta_hq", "level": "view"})
	expect("grant to invisible hq user", code, http.StatusForbidden, payload)
	code, payload = call("cta_sub_admin", http.MethodPost, "/api/admin/companies/cta_br1/grants", map[string]any{"username": "cta_br1p", "level": "owner"})
	expect("grant bad level", code, http.StatusBadRequest, payload)
	code, payload = call("cta_sub_admin", http.MethodGet, "/api/admin/companies/cta_br1/grants", nil)
	expect("list br1 grants", code, http.StatusOK, payload)
	var br1pGrantID, ownGrantID string
	raw, _ := json.Marshal(payload["items"])
	if strings.Contains(string(raw), "cta_hq") {
		t.Fatalf("上级节点上别家公司的个人授权不应露名字: %s", raw)
	}
	if hidden, _ := payload["hidden_inherited_count"].(float64); hidden < 1 {
		t.Fatalf("hidden_inherited_count 应 ≥1: %v", payload["hidden_inherited_count"])
	}
	for _, rawItem := range payload["items"].([]any) {
		item := rawItem.(map[string]any)
		switch {
		case item["username"] == "cta_br1p" && item["inherited"] == false:
			br1pGrantID, _ = item["id"].(string)
		case item["username"] == "cta_sub_admin" && item["inherited"] == true:
			ownGrantID, _ = item["id"].(string)
		}
	}
	if br1pGrantID == "" || ownGrantID == "" {
		t.Fatalf("应列出本节点的 br1p 授权和继承来的 sub_admin 授权: %s", raw)
	}

	code, payload = call("cta_br1p", http.MethodGet, "/api/admin/companies", nil)
	expect("br1p GET", code, http.StatusOK, payload)
	if got := strings.Join(codesOf(payload), ","); got != "cta_br1,cta_new" {
		t.Fatalf("br1p 应只看到 cta_br1 子树,got %s", got)
	}
	code, payload = call("cta_sub_admin", http.MethodDelete, "/api/admin/companies/cta_sub/grants/"+ownGrantID, nil)
	expect("revoke own grant", code, http.StatusBadRequest, payload)
	code, payload = call("cta_sub_admin", http.MethodDelete, "/api/admin/companies/cta_br1/grants/"+br1pGrantID, nil)
	expect("revoke br1p grant", code, http.StatusOK, payload)
	code, payload = call("cta_br1p", http.MethodGet, "/api/admin/companies", nil)
	expect("br1p GET after revoke", code, http.StatusForbidden, payload)
	var roleGrantID string
	if err := db.QueryRowContext(ctx, `SELECT id::text FROM company_scope_grants WHERE subject_type = 'role' AND company_id = $1 LIMIT 1`, hqID).Scan(&roleGrantID); err != nil {
		t.Fatal(err)
	}
	code, payload = call("cta_root", http.MethodDelete, "/api/admin/companies/hq/grants/"+roleGrantID, nil)
	expect("revoke role grant", code, http.StatusBadRequest, payload)

	code, payload = call("cta_sub_admin", http.MethodPost, "/api/admin/departments", map[string]any{"name": "cta_d_br1", "key": "cta_d_br1", "company_code": "cta_br1"})
	expect("dept in br1", code, http.StatusCreated, payload)
	code, payload = call("cta_sub_admin", http.MethodPost, "/api/admin/departments", map[string]any{"name": "cta_d_br2", "key": "cta_d_br2", "company_code": "cta_br2"})
	expect("dept in br2", code, http.StatusForbidden, payload)
}
