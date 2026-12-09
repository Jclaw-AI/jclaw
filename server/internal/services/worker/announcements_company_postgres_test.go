package worker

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
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

var coannSubsidiaryCompany = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"

func TestAnnouncementCompanyBoundaryPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed announcement company test")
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
			`DELETE FROM notifications WHERE kind = 'announcement_published' AND lower(recipient) LIKE 'coann_%'`,
			`DELETE FROM announcements WHERE created_by LIKE 'coann_%'`,
			`DELETE FROM user_permission_overrides WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'coann_%')`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'coann_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'coann_%')`,
			`DELETE FROM users WHERE username LIKE 'coann_%'`,
			`DELETE FROM departments WHERE name LIKE 'coann_%'`,
			`DELETE FROM companies WHERE code = 'coann_x'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	const xID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	exec(`INSERT INTO companies (id, code, name, kind) VALUES ($1, 'coann_x', '子公司X', 'subsidiary')`, xID)
	exec(`INSERT INTO departments (key, name) VALUES ('coann_hq', 'coann_hq')`)
	exec(`INSERT INTO departments (key, name, company_id) VALUES ('coann_x', 'coann_x', $1)`, coannSubsidiaryCompany)
	for _, u := range []struct{ name, dept, role string }{
		{"coann_hboss", "coann_hq", "boss"}, {"coann_hpub", "coann_hq", "member"}, {"coann_hmember", "coann_hq", "member"},
		{"coann_xpub", "coann_x", "member"}, {"coann_xmember", "coann_x", "member"},
	} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u.name, u.dept)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}
	exec(`INSERT INTO user_permission_overrides (user_id, permission_id, effect, updated_at)
		SELECT u.id, p.id, 'grant', now() FROM users u, permissions p
		WHERE u.username IN ('coann_hboss', 'coann_hpub', 'coann_xpub') AND p.key = 'announcement.publish'
		ON CONFLICT DO NOTHING`)

	svc, err := New(Config{SessionSecret: "test-secret", DatabaseURL: url, TasksFile: t.TempDir() + "/tasks.jsonl"})
	if err != nil {
		t.Fatal(err)
	}
	call := func(user, method, target, body string) (int, map[string]any, string) {
		t.Helper()
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		addWorkerWebSession(t, r, user, "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		out := map[string]any{}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		return res.Code, out, res.Body.String()
	}
	create := func(user, title, targets string) (int, string, string) {
		t.Helper()
		body := `{"title":"` + title + `","content_md":"正文","status":"published"`
		if targets != "" {
			body += `,"target_company_ids":` + targets
		}
		code, out, raw := call(user, http.MethodPost, "/api/announcements", body+"}")
		id := ""
		if item, ok := out["announcement"].(map[string]any); ok {
			id, _ = item["id"].(string)
		}
		return code, id, raw
	}

	if code, _, raw := create("coann_xpub", "coann_越权全集团", `["*"]`); code != http.StatusForbidden || !strings.Contains(raw, "cross_company_forbidden") {
		t.Errorf("不持 view_all 发全集团应 403: %d %s", code, raw)
	}
	if code, _, raw := create("coann_xpub", "coann_越权发本部", `["`+orgboundary.HQCompanyID+`"]`); code != http.StatusForbidden {
		t.Errorf("不持 view_all 发别家公司应 403: %d %s", code, raw)
	}
	_, hpubID, _ := create("coann_hpub", "coann_本部公告", "")
	_, xpubID, _ := create("coann_xpub", "coann_子公司公告", "")
	if code, _, raw := create("coann_hboss", "coann_全集团公告", `["*"]`); code != http.StatusOK {
		t.Errorf("对照组:view_all 可发全集团: %d %s", code, raw)
	}
	if code, _, raw := create("coann_hboss", "coann_指定子公司公告", `["`+xID+`"]`); code != http.StatusOK {
		t.Errorf("对照组:view_all 可指定公司: %d %s", code, raw)
	}
	if hpubID == "" || xpubID == "" {
		t.Fatalf("新建公告失败: hpub=%q xpub=%q", hpubID, xpubID)
	}

	titles := func(user string) string {
		_, _, raw := call(user, http.MethodGet, "/api/announcements?limit=50", "")
		return raw
	}
	x := titles("coann_xmember")
	if strings.Contains(x, "coann_本部公告") || !strings.Contains(x, "coann_子公司公告") || !strings.Contains(x, "coann_全集团公告") || !strings.Contains(x, "coann_指定子公司公告") {
		t.Errorf("子公司员工应看本公司 + 全集团 + 指定给本公司的,不看本部的: %s", x)
	}
	h := titles("coann_hmember")
	if !strings.Contains(h, "coann_本部公告") || strings.Contains(h, "coann_子公司公告") || !strings.Contains(h, "coann_全集团公告") || strings.Contains(h, "coann_指定子公司公告") {
		t.Errorf("本部员工应看本部 + 全集团的,不看子公司的与只指定给子公司的: %s", h)
	}
	if code, _, _ := call("coann_xmember", http.MethodGet, "/api/announcements/"+hpubID, ""); code != http.StatusNotFound {
		t.Errorf("别家公司的公告详情应 404: %d", code)
	}
	if code, _, _ := call("coann_xmember", http.MethodGet, "/api/announcements/"+xpubID, ""); code != http.StatusOK {
		t.Errorf("对照组:本公司公告详情应 200: %d", code)
	}

	if code, _, raw := call("coann_xpub", http.MethodPatch, "/api/announcements/"+hpubID, `{"title":"改别家"}`); code != http.StatusForbidden || !strings.Contains(raw, "cross_company_forbidden") {
		t.Errorf("编辑别家公司的公告应 403: %d %s", code, raw)
	}
	if code, _, raw := call("coann_xpub", http.MethodPatch, "/api/announcements/"+xpubID, `{"title":"coann_子公司公告(改)"}`); code != http.StatusOK {
		t.Errorf("对照组:编辑本公司公告应 200: %d %s", code, raw)
	}
	if code, _, raw := call("coann_xpub", http.MethodPost, "/api/announcements/"+hpubID+"/revoke", ``); code != http.StatusForbidden {
		t.Errorf("撤回别家公司的公告应 403: %d %s", code, raw)
	}
	if code, _, raw := call("coann_xpub", http.MethodPost, "/api/announcements/"+xpubID+"/revoke", ``); code != http.StatusOK {
		t.Errorf("对照组:撤回本公司公告应 200: %d %s", code, raw)
	}

	recipients := map[string]bool{}
	rows, err := db.QueryContext(ctx, `SELECT lower(recipient) FROM notifications WHERE kind = 'announcement_published' AND ref_id = $1`, hpubID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name string
		_ = rows.Scan(&name)
		recipients[name] = true
	}
	rows.Close()
	if recipients["coann_xmember"] || !recipients["coann_hmember"] {
		t.Errorf("本部公告只推本部的人: %v", recipients)
	}

	var legacyID string
	if err := db.QueryRowContext(ctx, `
INSERT INTO announcements (title, content_md, status, created_by)
VALUES ('coann_存量本部公告', '正文', 'published', 'coann_hpub') RETURNING CAST(id AS text)`).Scan(&legacyID); err != nil {
		t.Fatalf("insert legacy announcement: %v", err)
	}
	if x := titles("coann_xmember"); strings.Contains(x, "coann_存量本部公告") {
		t.Errorf("子公司员工不应看到 NULL 目标的本部存量公告: %s", x)
	}
	if h := titles("coann_hmember"); !strings.Contains(h, "coann_存量本部公告") {
		t.Errorf("对照:本部员工看得到本部存量公告: %s", h)
	}
	if code, _, _ := call("coann_xmember", http.MethodGet, "/api/announcements/"+legacyID, ""); code != http.StatusNotFound {
		t.Errorf("子公司员工读本部存量公告详情应 404: %d", code)
	}

	if _, out, raw := call("coann_xmember", http.MethodGet, "/api/announcements?limit=1", ""); func() bool {
		items, _ := out["items"].([]any)
		return len(items) != 1 || strings.Contains(raw, "coann_存量本部公告")
	}() {
		t.Errorf("子公司员工第一页应正好一条本公司可见的公告: %s", raw)
	}

	exec(`UPDATE employee_profiles SET department_id = (SELECT id FROM departments WHERE key = 'coann_x'), department = 'coann_x'
		WHERE user_id = (SELECT id FROM users WHERE username = 'coann_hpub')`)
	svc, err = New(Config{SessionSecret: "test-secret", DatabaseURL: url, TasksFile: t.TempDir() + "/tasks.jsonl"})
	if err != nil {
		t.Fatal(err)
	}
	if h, x := titles("coann_hmember"), titles("coann_xmember"); !strings.Contains(h, "coann_存量本部公告") || strings.Contains(x, "coann_存量本部公告") {
		t.Errorf("发布者调动后旧公告应留在本部: 本部=%s 子公司=%s", h, x)
	}
	exec(`UPDATE employee_profiles SET department_id = (SELECT id FROM departments WHERE key = 'coann_hq'), department = 'coann_hq'
		WHERE user_id = (SELECT id FROM users WHERE username = 'coann_hpub')`)

	var hqUnread int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM notifications
WHERE lower(recipient) = 'coann_xmember' AND kind = 'announcement_published' AND read_at IS NULL AND ref_id IN ($1, $2)`, hpubID, legacyID).Scan(&hqUnread); err != nil {
		t.Fatal(err)
	}
	_, unreadOut, _ := call("coann_xmember", http.MethodGet, "/api/announcements/unread-count", "")
	var xNotified int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM notifications WHERE lower(recipient) = 'coann_xmember' AND kind = 'announcement_published' AND read_at IS NULL`).Scan(&xNotified); err != nil {
		t.Fatal(err)
	}
	if hqUnread != 0 || unreadOut["unread"] != float64(xNotified) || xNotified == 0 {
		t.Errorf("子公司员工的未读红点只含发给本公司 / 全集团的公告: 本部公告未读=%d 接口=%v 本人通知=%d", hqUnread, unreadOut["unread"], xNotified)
	}
}
