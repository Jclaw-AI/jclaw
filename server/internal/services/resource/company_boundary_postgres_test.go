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

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

var coresSubsidiaryCompany = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"

func TestResourceFolderCompanyBoundaryPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed resource folder company test")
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
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	cleanup := func() {
		for _, stmt := range []string{
			`DELETE FROM resource_folders WHERE owner LIKE 'cores_%'`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cores_%')`,
			`DELETE FROM users WHERE username LIKE 'cores_%'`,
			`DELETE FROM departments WHERE name LIKE 'cores_%'`,
			`DELETE FROM companies WHERE code = 'cores_x'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	const xID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	exec(`INSERT INTO companies (id, code, name, kind) VALUES ($1, 'cores_x', '子公司X', 'subsidiary')`, xID)
	exec(`INSERT INTO departments (key, name) VALUES ('cores_hq', 'cores_hq')`)
	exec(`INSERT INTO departments (key, name, company_id) VALUES ('cores_x', 'cores_x', $1)`, coresSubsidiaryCompany)
	for _, u := range []struct{ name, dept string }{{"cores_alice", "cores_hq"}, {"cores_bob", "cores_hq"}, {"cores_sam", "cores_x"}} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u.name, u.dept)
	}

	svc, err := New(Config{SessionSecret: "test-secret", DatabaseURL: url})
	if err != nil {
		t.Fatal(err)
	}
	call := func(user, method, target, body string) (int, string) {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		addResourceWebSession(t, r, user, "")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		return res.Code, res.Body.String()
	}
	forbidden := func(code int, body string) bool {
		return code == http.StatusForbidden && strings.Contains(body, "cross_company_forbidden")
	}

	if code, body := call("cores_alice", http.MethodPost, "/api/resource-folders", `{"name":"cores_跨公司授人","acl":{"users":["cores_sam"]}}`); !forbidden(code, body) {
		t.Errorf("新建文件夹授给别家公司的人应 403: %d %s", code, body)
	}
	if code, body := call("cores_alice", http.MethodPost, "/api/resource-folders", `{"name":"cores_跨公司授部门","acl":{"departments":["cores_x"]}}`); !forbidden(code, body) {
		t.Errorf("新建文件夹授给别家公司的部门应 403: %d %s", code, body)
	}
	code, body := call("cores_alice", http.MethodPost, "/api/resource-folders", `{"name":"cores_本公司","visibility":"company","acl":{"users":["cores_bob"],"departments":["cores_hq"]}}`)
	if code != http.StatusCreated {
		t.Fatalf("对照:授给本公司的人与部门应 201: %d %s", code, body)
	}
	var created struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(body), &created)
	if code, body := call("cores_alice", http.MethodPatch, "/api/resource-folders/"+created.ID, `{"acl":{"users":["cores_sam"]}}`); !forbidden(code, body) {
		t.Errorf("编辑文件夹授给别家公司的人应 403: %d %s", code, body)
	}
	if code, body := call("cores_alice", http.MethodPatch, "/api/resource-folders/"+created.ID, `{"visibility":"group"}`); code != http.StatusForbidden {
		t.Errorf("不持 view_all 改成全集团可见应 403: %d %s", code, body)
	}

	if code, _ := call("cores_bob", http.MethodGet, "/api/resource-folders/"+created.ID, ""); code != http.StatusOK {
		t.Errorf("对照:同公司看得到「公司」可见的文件夹: %d", code)
	}
	if code, body := call("cores_sam", http.MethodGet, "/api/resource-folders/"+created.ID, ""); code == http.StatusOK {
		t.Errorf("别家公司看不到「公司」可见的文件夹: %d %s", code, body)
	}
}
