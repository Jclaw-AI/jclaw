package resource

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
)

var corbManagerRole = "manager"

func TestResourceTeamReadAllRBACPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed manager team read test")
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
			`DELETE FROM resources WHERE owner LIKE 'corb_%'`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'corb_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'corb_%')`,
			`DELETE FROM users WHERE username LIKE 'corb_%'`,
			`DELETE FROM departments WHERE name LIKE 'corb_%'`,
			`DELETE FROM companies WHERE code = 'corb_x'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	const xID = "c0bbbbbb-0000-4000-8000-0000000000aa"
	exec(`INSERT INTO companies (id, code, name, kind) VALUES ($1, 'corb_x', '子公司X', 'subsidiary')`, xID)
	exec(`INSERT INTO departments (key, name) VALUES ('corb_sales', 'corb_sales'), ('corb_ops', 'corb_ops')`)
	exec(`INSERT INTO departments (key, name, company_id) VALUES ('corb_x', 'corb_x', $1)`, xID)
	for _, u := range []struct{ name, dept, role string }{
		{"corb_alice", "corb_sales", "member"},
		{"corb_mgr", "corb_ops", corbManagerRole},
		{"corb_ceo", "corb_ops", "ceo"},
		{"corb_mem", "corb_ops", "member"},
		{"corb_mgr_x", "corb_x", "manager"},
	} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u.name, u.dept)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}

	svc, err := New(Config{SessionSecret: "test-secret", DatabaseURL: url})
	if err != nil {
		t.Fatal(err)
	}
	call := func(user, method, target, body string) (int, string) {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		addResourceWebSession(t, r, user, "member")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		return res.Code, res.Body.String()
	}
	code, body := call("corb_alice", http.MethodPost, "/api/resources", `{"title":"corb 团队资料","category":"note","visibility":"team"}`)
	if code != http.StatusCreated {
		t.Fatalf("seed: %d %s", code, body)
	}
	var created struct {
		Resource struct {
			ID string `json:"id"`
		} `json:"resource"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil || created.Resource.ID == "" {
		t.Fatalf("seed id: %v %s", err, body)
	}
	for user, want := range map[string]bool{"corb_mgr": true, "corb_ceo": true, "corb_mem": false, "corb_mgr_x": false} {
		code, body := call(user, http.MethodGet, "/api/resources?q=corb", "")
		if code != http.StatusOK {
			t.Fatalf("list %s: %d %s", user, code, body)
		}
		if got := strings.Contains(body, "corb 团队资料"); got != want {
			t.Errorf("%s 列表里是否看得到 team 资料 = %v,应为 %v: %s", user, got, want, body)
		}
		detailCode, _ := call(user, http.MethodGet, "/api/resources/"+created.Resource.ID, "")
		if (detailCode == http.StatusOK) != want {
			t.Errorf("%s 读详情 = %d,应%s", user, detailCode, map[bool]string{true: "可读", false: "404"}[want])
		}
	}
}
