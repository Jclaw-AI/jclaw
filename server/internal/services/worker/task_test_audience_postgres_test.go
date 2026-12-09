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
)

func TestTaskTestAudienceIsolationPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed task audience isolation test")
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
			`DELETE FROM tasks WHERE title LIKE 'tqa_%'`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'tqa_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'tqa_%')`,
			`DELETE FROM users WHERE username LIKE 'tqa_%'`,
			`DELETE FROM departments WHERE key LIKE 'tqa_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	defer cleanup()

	exec(`INSERT INTO departments (key, name) VALUES ('tqa_hq', 'tqa_hq')`)
	type persona struct{ name, kind, cohort, dept, role string }
	personas := []persona{
		{"tqa_t1", "test", "tqa-core", "", "member"},
		{"tqa_t2", "test", "tqa-core", "", "member"},
		{"tqa_tother", "test", "tqa-other", "", "member"},
		{"tqa_emp", "employee", "", "tqa_hq", "member"},
		{"tqa_boss", "employee", "", "tqa_hq", "boss"},
		{"tqa_super", "employee", "", "tqa_hq", "super_admin"},
	}
	for _, p := range personas {
		metadata := `{}`
		if p.cohort != "" {
			metadata = `{"test_cohort":"` + p.cohort + `"}`
		}
		exec(`INSERT INTO users (username, display_name, status, principal_type, metadata) VALUES ($1, $1, 'active', $2, $3::jsonb)`, p.name, p.kind, metadata)
		if p.dept == "" {
			exec(`INSERT INTO employee_profiles (user_id, active, directory_visible) SELECT id, true, false FROM users WHERE username = $1`, p.name)
		} else {
			exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
				SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, p.name, p.dept)
		}
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, p.name, p.role)
	}

	store := NewSQLTaskStore(db)
	create := func(title, creator, assignee string) TaskRecord {
		t.Helper()
		rec, err := store.Create(ctx, TaskRecord{Title: title, Status: "open", Priority: "normal", Creator: creator, Assignee: assignee,
			Metadata: map[string]any{"created_by": creator, "assignees": []any{assignee}}})
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	real := create("tqa_真实任务", "tqa_emp", "tqa_emp")
	testTask := create("tqa_测试任务", "tqa_t1", "tqa_t2")
	mixed := create("tqa_混合任务", "tqa_emp", "tqa_t1")
	other := create("tqa_别组测试任务", "tqa_tother", "tqa_tother")

	roleOf := map[string]string{}
	for _, p := range personas {
		roleOf[p.name] = p.role
	}
	newService := func() *Service {
		return &Service{config: Config{SessionSecret: "test-secret"}, db: db, tasks: store}
	}
	svc := newService()
	get := func(user, target string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, target, nil)
		addWorkerWebSession(t, r, user, roleOf[user])
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		return res.Code, res.Body.String()
	}
	titles := []string{real.Title, testTask.Title, mixed.Title, other.Title}
	seen := func(body string) map[string]bool {
		out := map[string]bool{}
		for _, title := range titles {
			out[title] = strings.Contains(body, title)
		}
		return out
	}
	expectList := func(label, user string, want map[string]bool) {
		t.Helper()
		for _, target := range []string{"/api/tasks?limit=2000", "/api/tasks/page?limit=100"} {
			code, body := get(user, target)
			if code != http.StatusOK {
				t.Fatalf("%s %s %s: %d %s", label, user, target, code, body)
			}
			if got := seen(body); !mapsEqualBool(got, want) {
				t.Errorf("%s %s %s: 可见任务 = %v,期望 %v", label, user, target, got, want)
			}
		}
	}
	expectDetail := func(label, user string, task TaskRecord, wantOK bool) {
		t.Helper()
		for _, suffix := range []string{"", "/comments"} {
			code, body := get(user, "/api/tasks/"+task.ID+suffix)
			if wantOK && code == http.StatusNotFound {
				t.Errorf("%s %s 详情%s %s: 应可见,得到 %d %s", label, user, suffix, task.Title, code, body)
			}
			if !wantOK && (code != http.StatusNotFound || strings.Contains(body, task.Title)) {
				t.Errorf("%s %s 详情%s %s: 应 404 且不含标题,得到 %d %s", label, user, suffix, task.Title, code, body)
			}
		}
	}
	statsOf := func(user, query string) map[string]any {
		t.Helper()
		code, body := get(user, "/api/tasks/stats"+query)
		if code != http.StatusOK {
			t.Fatalf("%s stats%s: %d %s", user, query, code, body)
		}
		out := map[string]any{}
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	peopleOf := func(stats map[string]any) map[string]float64 {
		out := map[string]float64{}
		list, _ := stats["people"].([]any)
		for _, item := range list {
			row, _ := item.(map[string]any)
			out[stringFromAny(row["username"])] = row["total"].(float64)
		}
		return out
	}
	only := func(visible ...TaskRecord) map[string]bool {
		out := map[string]bool{}
		for _, title := range titles {
			out[title] = false
		}
		for _, task := range visible {
			out[task.Title] = true
		}
		return out
	}

	expectList("测试账号", "tqa_t1", only(testTask))
	expectList("测试账号(同组另一人)", "tqa_t2", only(testTask))
	expectList("测试账号(别组)", "tqa_tother", only(other))
	expectDetail("测试账号", "tqa_t1", real, false)
	expectDetail("测试账号", "tqa_t1", mixed, false)
	expectDetail("测试账号", "tqa_t1", other, false)
	expectDetail("测试账号", "tqa_t1", testTask, true)

	if stats := statsOf("tqa_t1", ""); stats["total"].(float64) != 1 {
		t.Errorf("测试账号统计应只算同组测试任务 1 条: %v", stats)
	}

	expectList("真实员工", "tqa_emp", only(real, mixed))
	expectDetail("真实员工", "tqa_emp", testTask, false)
	expectDetail("真实员工", "tqa_emp", other, false)
	expectDetail("真实员工", "tqa_emp", real, true)
	if stats := statsOf("tqa_emp", ""); stats["total"].(float64) != 2 {
		t.Errorf("真实员工统计应是真实 + 混合 2 条(与隔离前一致): %v", stats)
	}

	for _, viewer := range []string{"tqa_boss", "tqa_super"} {
		expectList("真实员工", viewer, only(real, mixed))
		expectDetail("真实员工", viewer, testTask, false)
		expectDetail("真实员工", viewer, mixed, true)
		people := peopleOf(statsOf(viewer, ""))
		for _, tester := range []string{"tqa_t1", "tqa_t2", "tqa_tother"} {
			if _, ok := people[tester]; ok {
				t.Errorf("%s 的统计人员榜不应出现测试账号 %s: %v", viewer, tester, people)
			}
		}
		if people["tqa_emp"] != 1 {
			t.Errorf("%s 的统计里 tqa_emp 应有 1 条(真实任务): %v", viewer, people)
		}
	}

	if code, body := get("tqa_t1", "/api/agent/tasks?limit=50"); code != http.StatusOK || strings.Contains(body, mixed.ID) || !strings.Contains(body, testTask.ID) {
		t.Errorf("agent 任务列表:测试账号应只见同组测试任务: %d %s", code, body)
	}
	if code, _ := get("tqa_t1", "/api/agent/tasks/"+mixed.ID); code != http.StatusNotFound {
		t.Errorf("agent 任务详情:测试账号读混合任务应 404: %d", code)
	}

	post := func(user, target string) (int, string) {
		r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{}`))
		r.Header.Set("Content-Type", "application/json")
		addWorkerWebSession(t, r, user, roleOf[user])
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		return res.Code, res.Body.String()
	}
	if code, body := post("tqa_t1", "/api/tasks/"+real.ID+"/done"); code != http.StatusNotFound {
		t.Errorf("测试账号对真实任务的写动作应 404: %d %s", code, body)
	}

	if code, _ := get("tqa_super", "/api/plan/week?user=tqa_t1"); code != http.StatusForbidden {
		t.Errorf("super_admin 读测试账号计划应 403: %d", code)
	}
	if code, _ := get("tqa_t1", "/api/plan/week?user=tqa_emp"); code != http.StatusForbidden {
		t.Errorf("测试账号读真实员工计划应 403: %d", code)
	}

	exec(`UPDATE users SET principal_type = 'employee' WHERE username IN ('tqa_t1', 'tqa_t2', 'tqa_tother')`)
	svc = newService()
	if got := seen(mustBody(t, get, "tqa_t1", "/api/tasks/page?limit=100")); !got[real.Title] || !got[mixed.Title] {
		t.Errorf("反证:去掉测试身份后 t1 应看到真实 / 混合任务(说明前面的「看不到」来自隔离): %v", got)
	}
	if got := seen(mustBody(t, get, "tqa_t1", "/api/tasks?limit=2000")); !got[real.Title] {
		t.Errorf("反证:老列表同上: %v", got)
	}
	if code, _ := get("tqa_t1", "/api/tasks/"+real.ID); code != http.StatusOK {
		t.Errorf("反证:详情应 200: %d", code)
	}
	if stats := statsOf("tqa_t1", ""); stats["total"].(float64) != 2 {
		t.Errorf("反证:统计应回到测试 + 混合 2 条: %v", stats)
	}
	if got := seen(mustBody(t, get, "tqa_boss", "/api/tasks/page?limit=100")); !got[testTask.Title] {
		t.Errorf("反证:社长应看到(已不再是测试的)测试任务: %v", got)
	}
}

func mustBody(t *testing.T, get func(string, string) (int, string), user, target string) string {
	t.Helper()
	code, body := get(user, target)
	if code != http.StatusOK {
		t.Fatalf("%s %s: %d %s", user, target, code, body)
	}
	return body
}

func mapsEqualBool(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
