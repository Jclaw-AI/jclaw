package people

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

var cotcViewAllEffect = "grant"

const cotcTeamID = "cotcteam00000000000000000a"

type fakeMMTeamAPI struct {
	mu         sync.Mutex
	creates    []string
	failCreate bool
}

func (f *fakeMMTeamAPI) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer admin" {
			t.Errorf("MM 写操作应使用管理员 token: %q", r.Header.Get("Authorization"))
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/teams":
			var body struct {
				Name        string `json:"name"`
				DisplayName string `json:"display_name"`
				Type        string `json:"type"`
			}
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
			f.creates = append(f.creates, body.Name+" "+body.DisplayName+" "+body.Type)
			if f.failCreate {
				writeJSON(w, http.StatusForbidden, map[string]any{"id": "api.context.permissions.app_error", "message": "permission denied"})
				return
			}
			writeJSON(w, http.StatusCreated, map[string]any{"id": cotcTeamID, "name": body.Name, "type": body.Type})
		default:
			http.NotFound(w, r)
		}
	})
}

func (f *fakeMMTeamAPI) created() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.creates...)
}

func TestCompanyMMTeamCreatePostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed company MM team creation test")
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
			`DELETE FROM user_permission_overrides WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cotc_%')`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cotc_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cotc_%')`,
			`DELETE FROM users WHERE username LIKE 'cotc_%'`,
			`DELETE FROM departments WHERE name LIKE 'cotc_%'`,
			`DELETE FROM companies WHERE code IN ('cotc_cs', 'cotc-new', 'cotc-bad')`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	const csID = "c07c0000-0000-4000-8000-0000000000c5"
	exec(`INSERT INTO companies (id, code, name, kind) VALUES ($1, 'cotc_cs', '冲绳', 'branch')`, csID)
	exec(`INSERT INTO departments (key, name) VALUES ('cotc_hqd', 'cotc_hqd')`)
	exec(`INSERT INTO departments (key, name, company_id) VALUES ('cotc_csd', 'cotc_csd', $1)`, csID)
	for _, u := range []struct{ name, dept, role, mm string }{
		{"cotc_root", "cotc_hqd", "super_admin", "mm-cotc-root"},
		{"cotc_x1", "cotc_csd", "member", "mm-cotc-x1"},
		{"cotc_x2", "cotc_csd", "member", ""},
		{"cotc_hq", "cotc_hqd", "member", "mm-cotc-hq"},
		{"cotc_va", "cotc_hqd", "member", "mm-cotc-va"},
	} {
		exec(`INSERT INTO users (username, display_name, status, principal_type, mattermost_user_id) VALUES ($1, $1, 'active', 'employee', NULLIF($2, ''))`, u.name, u.mm)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u.name, u.dept)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}
	exec(`INSERT INTO user_permission_overrides (user_id, permission_id, effect)
		SELECT u.id, p.id, $2 FROM users u, permissions p WHERE u.username = 'cotc_va' AND p.key = $1`, orgboundary.PermissionViewAll, cotcViewAllEffect)

	api := &fakeMMTeamAPI{}
	mm := httptest.NewServer(api.handler(t))
	defer mm.Close()

	reader := &fakeTeamClient{teams: map[string][]string{
		"mm-cotc-root": {"team-hq"}, "mm-cotc-x1": {"team-hq"}, "mm-cotc-hq": {"team-hq"}, "mm-cotc-va": {"team-hq"},
	}}
	svc, err := New(Config{SessionSecret: "test-secret", DatabaseURL: url, MattermostAPIURL: mm.URL, MattermostAdminToken: "admin", MattermostTeamID: "team-hq", EmployeesFile: t.TempDir() + "/employees.json"})
	if err != nil {
		t.Fatal(err)
	}
	svc.teamClientOverride = reader
	call := func(method, target, body string) (int, map[string]any, string) {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		addPeopleSession(t, r, "cotc_root", "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		out := map[string]any{}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		return res.Code, out, res.Body.String()
	}
	strs := func(v any) string {
		list, _ := v.([]any)
		out := []string{}
		for _, item := range list {
			s, _ := item.(string)

			if strings.HasPrefix(s, "cotc_") || !strings.Contains(s, "_") {
				out = append(out, s)
			}
		}
		return strings.Join(out, ",")
	}
	member := func(team map[string]any, username string) map[string]any {
		list, _ := team["members"].([]any)
		for _, item := range list {
			m, _ := item.(map[string]any)
			if m["username"] == username {
				return m
			}
		}
		return nil
	}

	code, out, raw := call(http.MethodPost, "/api/admin/companies/cotc_cs/mm-team", `{}`)
	team, _ := out["mm_team"].(map[string]any)
	if code != http.StatusOK || team == nil || team["dry_run"] != true || team["team_name"] != "jclaw-cotc-cs" {
		t.Fatalf("dry_run: %d %s", code, raw)
	}
	if len(api.created()) != 0 || len(reader.calls) != 0 {
		t.Errorf("dry_run 不应调任何 MM 写接口: %v %v", api.created(), reader.calls)
	}
	if got := strs(team["will_leave_hq_team"]); got != "cotc_x1" {
		t.Errorf("will_leave_hq_team 只列实际会被移出本部 team 的人: %q (%s)", got, raw)
	}
	if x1 := member(team, "cotc_x1"); x1 == nil || strs(x1["teams_after"]) != "冲绳(新建)" {
		t.Errorf("冲绳员工执行后只在冲绳 team(不会一个 team 都没有): %v", x1)
	}
	va := member(team, "cotc_va")
	if va == nil || va["view_all"] != true || strs(va["leave"]) != "" || !strings.Contains(strs(va["teams_after"]), "本部") || !strings.Contains(strs(va["teams_after"]), "冲绳(新建)") {
		t.Errorf("持 view_all 的人进新 team、不被移出任何 team: %v", va)
	}
	if member(team, "cotc_hq") != nil {
		t.Errorf("本部普通员工不受影响,不应出现在清单里")
	}
	if x2 := member(team, "cotc_x2"); x2 == nil || x2["skipped"] == nil {
		t.Errorf("没有 MM 账号的冲绳员工应标 skipped: %v", x2)
	}

	code, out, raw = call(http.MethodPost, "/api/admin/companies/cotc_cs/mm-team", `{"dry_run":false}`)
	team, _ = out["mm_team"].(map[string]any)
	if code != http.StatusOK || team == nil || team["created"] != true || team["team_id"] != cotcTeamID {
		t.Fatalf("执行: %d %s", code, raw)
	}
	if got := strings.Join(api.created(), "\n"); got != "jclaw-cotc-cs 冲绳 I" {
		t.Errorf("应建 invite-only team jclaw-cotc-cs;实际:\n%s", got)
	}
	cmds := strings.Join(reader.calls, "\n")
	for _, want := range []string{
		"join " + cotcTeamID + " mm-cotc-x1",
		"leave team-hq mm-cotc-x1",
		"join " + cotcTeamID + " mm-cotc-va",
	} {
		if !strings.Contains(cmds, want) {
			t.Errorf("应执行 %q;实际:\n%s", want, cmds)
		}
	}
	if strings.Contains(cmds, "leave team-hq mm-cotc-va") || strings.Contains(cmds, "mm-cotc-hq") {
		t.Errorf("view_all 不被移出、本部普通员工不被动:\n%s", cmds)
	}
	var saved string
	_ = db.QueryRowContext(ctx, `SELECT COALESCE(mm_team_id, '') FROM companies WHERE code = 'cotc_cs'`).Scan(&saved)
	if saved != cotcTeamID {
		t.Errorf("应回写 companies.mm_team_id: %q", saved)
	}

	if code, out, _ := call(http.MethodPost, "/api/admin/companies/cotc_cs/mm-team", `{}`); code != http.StatusConflict || out["code"] != "company_has_team" {
		t.Errorf("已有 team 应 409 company_has_team: %d %v", code, out)
	}
	if code, out, _ := call(http.MethodPost, "/api/admin/companies/hq/mm-team", `{}`); code != http.StatusBadRequest || out["code"] != "company_is_hq" {
		t.Errorf("本部应 400 company_is_hq: %d %v", code, out)
	}

	code, out, raw = call(http.MethodPost, "/api/admin/companies", `{"code":"cotc-new","name":"新公司","kind":"subsidiary"}`)
	if auto, _ := out["mm_team"].(map[string]any); code != http.StatusCreated || auto == nil || auto["created"] != true {
		t.Errorf("新建公司应自动建 team: %d %s", code, raw)
	}
	api.mu.Lock()
	api.failCreate = true
	api.mu.Unlock()
	code, out, raw = call(http.MethodPost, "/api/admin/companies", `{"code":"cotc-bad","name":"建不成","kind":"branch"}`)
	auto, _ := out["mm_team"].(map[string]any)
	if code != http.StatusCreated || auto == nil || auto["created"] != false || !strings.Contains(stringFromAny(auto["warning"]), "公司已建成") {
		t.Errorf("建 team 失败时公司照常建成 + 中文 warning: %d %s", code, raw)
	}
}
