package people

import (
	"bytes"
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

var cosWriteTarget = "cos_sub"

func TestCompanySettingsAPIPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed company settings API test")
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
			`DELETE FROM company_settings WHERE company_id IN (SELECT id FROM companies WHERE code LIKE 'cos_%')`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cos_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cos_%')`,
			`DELETE FROM users WHERE username LIKE 'cos_%'`,
			`DELETE FROM departments WHERE name LIKE 'cos_%'`,
			`DELETE FROM companies WHERE code = 'cos_br'`,
			`DELETE FROM companies WHERE code = 'cos_sub'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	const (
		hqID  = "00000000-0000-4000-8000-000000000001"
		subID = "c05e0000-0000-4000-8000-0000000000a1"
		brID  = "c05e0000-0000-4000-8000-0000000000a2"
	)
	exec(`INSERT INTO companies (id, code, name, kind, parent_id) VALUES ($1, 'cos_sub', 'cos子公司', 'subsidiary', $2)`, subID, hqID)
	exec(`INSERT INTO companies (id, code, name, kind, parent_id) VALUES ($1, 'cos_br', 'cos支店', 'branch', $2)`, brID, subID)
	exec(`INSERT INTO departments (key, name) VALUES ('cos_hq', 'cos_hq')`)
	for _, u := range []struct{ name, role string }{{"cos_root", "super_admin"}, {"cos_member", "member"}} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = 'cos_hq'`, u.name)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}

	svc, err := New(Config{SessionSecret: "test-secret", DatabaseURL: url, EmployeesFile: t.TempDir() + "/employees.json"})
	if err != nil {
		t.Fatal(err)
	}
	call := func(user, method, target string, body any) (int, map[string]any) {
		t.Helper()
		var reader *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			reader = bytes.NewReader(raw)
		} else {
			reader = bytes.NewReader(nil)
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
	put := func(code string, settings map[string]any) (int, map[string]any) {
		return call("cos_root", http.MethodPut, "/api/admin/companies/"+code+"/settings", map[string]any{"settings": settings})
	}

	if code, _ := call("cos_member", http.MethodGet, "/api/admin/companies/cos_sub/settings", nil); code != http.StatusForbidden {
		t.Fatalf("member GET = %d,应 403", code)
	}
	if code, _ := call("cos_member", http.MethodPut, "/api/admin/companies/cos_sub/settings", map[string]any{"settings": map[string]any{"attendance.timezone": "Asia/Taipei"}}); code != http.StatusForbidden {
		t.Fatalf("member PUT = %d,应 403", code)
	}

	for _, bad := range []map[string]any{
		{"attendance.timezone": "Taipei"},
		{"attendance.timezone": "Mars/Base"},
		{"attendance.holiday_country": "US"},
		{"attendance.default_rule_id": "00000000-0000-4000-8000-00000000dead"},
		{"finance.whatever": "x"},
		{"attendance.timezone": "Asia/Taipei", "attendance.holiday_country": 7},
	} {
		if code, payload := put("cos_sub", bad); code != http.StatusBadRequest {
			t.Errorf("PUT %v = %d %v,应 400", bad, code, payload)
		}
	}
	var n int
	_ = db.QueryRowContext(ctx, `SELECT count(*) FROM company_settings WHERE company_id IN ($1::uuid, $2::uuid)`, subID, brID).Scan(&n)
	if n != 0 {
		t.Fatalf("坏请求后 company_settings 应为空,实际 %d 行", n)
	}

	if code, payload := put(cosWriteTarget, map[string]any{"attendance.timezone": " Asia/Taipei ", "attendance.holiday_country": "tw"}); code != http.StatusOK {
		t.Fatalf("PUT 合法设置 = %d %v", code, payload)
	}
	effectiveOf := func(payload map[string]any, key string) map[string]any {
		eff, _ := payload["effective"].(map[string]any)
		item, _ := eff[key].(map[string]any)
		return item
	}

	_, sub := call("cos_root", http.MethodGet, "/api/admin/companies/cos_sub/settings", nil)
	own, _ := sub["own"].(map[string]any)
	if own["attendance.timezone"] != "Asia/Taipei" || own["attendance.holiday_country"] != "TW" || own["attendance.default_rule_id"] != nil {
		t.Errorf("子公司 own = %v", own)
	}

	_, br := call("cos_root", http.MethodGet, "/api/admin/companies/"+brID+"/settings", nil)
	if brOwn, _ := br["own"].(map[string]any); len(brOwn) != 0 {
		t.Errorf("支店 own 应为空,实际 %v", brOwn)
	}
	for _, key := range []string{"attendance.timezone", "attendance.holiday_country"} {
		item := effectiveOf(br, key)
		if item["source_company_id"] != subID || item["inherited"] != true || item["source_company_name"] != "cos子公司" {
			t.Errorf("支店 effective[%s] = %v,应继承自子公司", key, item)
		}
	}

	if code, payload := put("cos_br", map[string]any{"attendance.timezone": "Asia/Tokyo"}); code != http.StatusOK {
		t.Fatalf("PUT 支店 = %d %v", code, payload)
	}
	_, br = call("cos_root", http.MethodGet, "/api/admin/companies/cos_br/settings", nil)
	if item := effectiveOf(br, "attendance.timezone"); item["value"] != "Asia/Tokyo" || item["inherited"] != false {
		t.Errorf("支店自设后 effective tz = %v", item)
	}
	if code, payload := put("cos_br", map[string]any{"attendance.timezone": nil}); code != http.StatusOK {
		t.Fatalf("PUT 支店 null = %d %v", code, payload)
	}
	_, br = call("cos_root", http.MethodGet, "/api/admin/companies/cos_br/settings", nil)
	if item := effectiveOf(br, "attendance.timezone"); item["value"] != "Asia/Taipei" || item["inherited"] != true {
		t.Errorf("支店删掉后 effective tz = %v,应回到继承子公司", item)
	}
	var updatedBy string
	_ = db.QueryRowContext(ctx, `SELECT COALESCE(u.username, '') FROM company_settings s LEFT JOIN users u ON u.id = s.updated_by
		WHERE s.company_id = $1::uuid AND s.key = 'attendance.timezone'`, subID).Scan(&updatedBy)
	if updatedBy != "cos_root" {
		t.Errorf("updated_by = %q,应为 cos_root", updatedBy)
	}
}
