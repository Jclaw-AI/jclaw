package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

var cowdDepartment = "cowd_AI部"

const (
	cowdToken       = "wbjc_test-token-for-postgres-export-0001"
	cowdWrongScope  = "wbjc_test-token-wrong-scope-000000000002"
	cowdRevoked     = "wbjc_test-token-revoked-00000000000000003"
	cowdOtherSvc    = "wbjc_test-token-other-service-000000004"
	cowdSubsidiary  = "c0d00000-0000-4000-8000-0000000000d5"
	cowdDay         = "2026-10-09"
	cowdNextDay     = "2026-10-10"
	cowdPagingCount = 205
)

func cowdHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func TestWorkbenchDailyWorkExportPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed workbench daily export test")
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
			`DELETE FROM workbench_daily_export_revisions WHERE task_id LIKE 'cowd-%'`,
			`DELETE FROM tasks WHERE legacy_id LIKE 'cowd-%'`,
			`DELETE FROM service_tokens WHERE service_id IN ('workbench', 'cowd-other') AND token_hash IN ('` + cowdHash(cowdToken) + `','` + cowdHash(cowdWrongScope) + `','` + cowdHash(cowdRevoked) + `','` + cowdHash(cowdOtherSvc) + `')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cowd_%')`,
			`DELETE FROM users WHERE username LIKE 'cowd_%'`,
			`DELETE FROM departments WHERE key LIKE 'cowd_%'`,
			`DELETE FROM companies WHERE code = 'cowd_x'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	exec(`INSERT INTO companies (id, code, name, kind) VALUES ($1, 'cowd_x', '子公司X', 'subsidiary')`, cowdSubsidiary)
	exec(`INSERT INTO departments (key, name) VALUES ('cowd_ai', 'cowd_AI部'), ('cowd_misc', 'cowd_其它部')`)
	exec(`INSERT INTO departments (key, name, company_id) VALUES ('cowd_sub_ai', 'cowd_AI部', $1)`, cowdSubsidiary)
	for _, u := range []struct{ name, dept, tz string }{
		{"cowd_zck", "cowd_ai", "Asia/Shanghai"}, {"cowd_other", "cowd_misc", "Asia/Tokyo"}, {"cowd_sub", "cowd_sub_ai", "Asia/Tokyo"},
	} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, upper($1), 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible, timezone)
			SELECT u.id, d.id, d.name, true, true, $3 FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u.name, u.dept, u.tz)
	}
	var zckID string
	if err := db.QueryRowContext(ctx, `SELECT CAST(id AS text) FROM users WHERE username = 'cowd_zck'`).Scan(&zckID); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO service_tokens (service_id, token_hash, scopes) VALUES ('workbench', $1, ARRAY['plan.daily_work.read'])`, cowdHash(cowdToken))
	exec(`INSERT INTO service_tokens (service_id, token_hash, scopes) VALUES ('workbench', $1, ARRAY['something.else'])`, cowdHash(cowdWrongScope))
	exec(`INSERT INTO service_tokens (service_id, token_hash, scopes, revoked_at) VALUES ('workbench', $1, ARRAY['plan.daily_work.read'], now())`, cowdHash(cowdRevoked))
	exec(`INSERT INTO service_tokens (service_id, token_hash, scopes) VALUES ('cowd-other', $1, ARRAY['plan.daily_work.read'])`, cowdHash(cowdOtherSvc))

	addTask := func(id, owner, title, status string, metadata map[string]any) {
		t.Helper()
		metadata["plan_kind"] = "work"
		raw, _ := json.Marshal(metadata)
		exec(`INSERT INTO tasks (legacy_id, title, status, assignee_user_id, metadata) SELECT $1, $2, $3, u.id, $5::jsonb FROM users u WHERE u.username = $4`, id, title, status, owner, string(raw))
	}
	addTask("cowd-t1", "cowd_zck", "接口实现", "open", map[string]any{
		"plan_date":      cowdDay,
		"started_at":     cowdDay + "T10:00:00+08:00",
		"workbench_goal": map[string]any{"project_id": "jclaw", "cycle_id": "cycle-1"},
		"workbench_task": map[string]any{"id": "workspace-task-1"},
		"workbench_refs": map[string]any{
			"issue_refs": []any{map[string]any{"repository": "api-server", "number": 1771}},
			"evidence":   []any{map[string]any{"kind": "pr", "repository": "api-server", "number": 1772}, map[string]any{"kind": "commit", "repository": "api-server", "sha": "abc"}},
		},
	})
	addTask("cowd-t2", "cowd_zck", "写测试", "done", map[string]any{"plan_date": cowdDay, "completion_note": "测试已通过", "settled_at": cowdDay + "T18:00:00+08:00"})
	addTask("cowd-t3", "cowd_zck", "深夜任务", "open", map[string]any{"plan_date": cowdDay, "slot_start": cowdDay + "T23:30:00+08:00"})
	addTask("cowd-t5", "cowd_zck", "取消的计划", "cancelled", map[string]any{"plan_date": cowdDay})
	addTask("cowd-t6", "cowd_zck", "续做", "open", map[string]any{"plan_date": cowdNextDay, "continues_from": "cowd-t2", "series_id": "cowd-t2"})
	addTask("cowd-t7", "cowd_other", "别的部门", "open", map[string]any{"plan_date": cowdDay})
	addTask("cowd-t8", "cowd_sub", "子公司同名部门", "open", map[string]any{"plan_date": cowdDay})
	addTask("cowd-t9", "cowd_zck", "本周待排", "open", map[string]any{"week_of": "2026-10-05"})

	svc := &Service{config: Config{SessionSecret: "test-secret", WorkbenchDepartment: cowdDepartment}, db: db, tasks: NewSQLTaskStore(db)}
	call := func(token, query string) (int, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/plan/integrations/workbench/daily-work?"+query, nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		svc.handleWorkbenchDailyWork(w, r)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		if w.Code == http.StatusOK && !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Errorf("200 应是 application/json: %q", w.Header().Get("Content-Type"))
		}
		return w.Code, out
	}
	byID := func(body map[string]any) map[string]map[string]any {
		out := map[string]map[string]any{}
		list, _ := body["items"].([]any)
		for _, entry := range list {
			item, _ := entry.(map[string]any)
			if id := stringFromAny(item["id"]); strings.HasPrefix(id, "cowd-") {
				out[id] = item
			}
		}
		return out
	}
	rangeQuery := "from=" + cowdDay + "&to=" + cowdNextDay

	for _, c := range []struct {
		name, token, query string
		want               int
	}{
		{"没有凭据", "", rangeQuery, http.StatusUnauthorized},
		{"错凭据", "wbjc_no-such-token-000000000000000000000", rangeQuery, http.StatusUnauthorized},
		{"已吊销", cowdRevoked, rangeQuery, http.StatusUnauthorized},
		{"scope 不对", cowdWrongScope, rangeQuery, http.StatusForbidden},
		{"别的服务的凭据", cowdOtherSvc, rangeQuery, http.StatusForbidden},
		{"to 早于 from", cowdToken, "from=" + cowdNextDay + "&to=" + cowdDay, http.StatusBadRequest},
		{"超过 31 天", cowdToken, "from=2026-09-01&to=2026-10-09", http.StatusBadRequest},
		{"日期格式错", cowdToken, "from=2026/10/09&to=2026/10/10", http.StatusBadRequest},
	} {
		if code, body := call(c.token, c.query); code != c.want || body["items"] != nil {
			t.Errorf("%s: 应 %d 且不带 items(失败不能包装成空列表): %d %v", c.name, c.want, code, body)
		}
	}

	code, body := call(cowdToken, rangeQuery)
	if code != http.StatusOK || body["next_cursor"] != nil || body["snapshot_id"] == "" {
		t.Fatalf("导出应 200 且一页取完: %d %v", code, body)
	}
	got := byID(body)
	for _, id := range []string{"cowd-t1." + cowdDay, "cowd-t2." + cowdDay, "cowd-t5." + cowdDay, "cowd-t3." + cowdNextDay, "cowd-t6." + cowdNextDay} {
		if got[id] == nil {
			t.Errorf("应导出 %s;实际 %v", id, keysOf(got))
		}
	}
	if len(got) != 5 {
		t.Errorf("只导出本部 AI部 的 5 条(别的部门 / 子公司同名部门 / 本周待排都不导): %v", keysOf(got))
	}
	t1 := got["cowd-t1."+cowdDay]
	if t1 != nil {
		if t1["employee_id"] != zckID || t1["status"] != "in_progress" || t1["project_id"] != "jclaw" || t1["cycle_id"] != "cycle-1" || t1["workspace_task_id"] != "workspace-task-1" || t1["revision"] != float64(1) {
			t.Errorf("t1 字段不对: %v", t1)
		}
		if refs, _ := t1["evidence"].([]any); len(refs) != 1 {
			t.Errorf("不完整的 commit SHA 不应导出: %v", t1["evidence"])
		}
	}
	if t2 := got["cowd-t2."+cowdDay]; t2 == nil || t2["status"] != "completed" || t2["actual_result"] != "测试已通过" || t2["completed_at"] != cowdDay+"T19:00:00+09:00" {
		t.Errorf("t2 完成状态 / 实际结果 / 东京完成时间不对: %v", t2)
	}
	if t5 := got["cowd-t5."+cowdDay]; t5 == nil || t5["status"] != "cancelled" {
		t.Errorf("取消的计划要保留为 cancelled: %v", t5)
	}
	if t6 := got["cowd-t6."+cowdNextDay]; t6 == nil || t6["continuation_of"] != "cowd-t2."+cowdDay {
		t.Errorf("续做应指向上一块的导出 ID: %v", t6)
	}
	people, _ := body["people"].([]any)
	foundZck := false
	for _, entry := range people {
		person, _ := entry.(map[string]any)
		if person["employee_id"] == zckID && person["username"] == "cowd_zck" {
			foundZck = true
		}
		if person["username"] == "cowd_other" || person["username"] == "cowd_sub" {
			t.Errorf("范围外的人不应出现在目录里: %v", person)
		}
	}
	if !foundZck {
		t.Errorf("目录里应有 cowd_zck(employee_id = users.id): %v", people)
	}

	_, body = call(cowdToken, rangeQuery)
	if again := byID(body); again["cowd-t1."+cowdDay]["revision"] != float64(1) || again["cowd-t2."+cowdDay]["revision"] != float64(1) {
		t.Errorf("没变化时 revision 不变: %v", again)
	}
	exec(`UPDATE tasks SET title = '接口实现(改)', updated_at = now() WHERE legacy_id = 'cowd-t1'`)
	_, body = call(cowdToken, rangeQuery)
	if again := byID(body); again["cowd-t1."+cowdDay]["revision"] != float64(2) || again["cowd-t2."+cowdDay]["revision"] != float64(1) {
		t.Errorf("改标题后只有 t1 revision=2: t1=%v t2=%v", again["cowd-t1."+cowdDay]["revision"], again["cowd-t2."+cowdDay]["revision"])
	}

	exec(`UPDATE tasks SET metadata = jsonb_set(metadata, '{plan_date}', to_jsonb($1::text)), updated_at = now() WHERE legacy_id = 'cowd-t1'`, cowdNextDay)
	exec(`DELETE FROM tasks WHERE legacy_id = 'cowd-t3'`)
	_, body = call(cowdToken, rangeQuery)
	again := byID(body)
	if old := again["cowd-t1."+cowdDay]; old == nil || old["status"] != "cancelled" || old["revision"] != float64(3) {
		t.Errorf("改期后旧 ID 应补发 cancelled、revision=3: %v", old)
	}
	if moved := again["cowd-t1."+cowdNextDay]; moved == nil || moved["revision"] != float64(1) {
		t.Errorf("改期后新日子是新 ID、revision=1: %v", moved)
	}
	if gone := again["cowd-t3."+cowdNextDay]; gone == nil || gone["status"] != "cancelled" || gone["revision"] != float64(2) {
		t.Errorf("硬删的任务应补发 cancelled、revision=2: %v", gone)
	}
	_, body = call(cowdToken, rangeQuery)
	if stable := byID(body)["cowd-t1."+cowdDay]; stable == nil || stable["revision"] != float64(3) {
		t.Errorf("补发 cancelled 之后再导出,revision 不再变: %v", stable)
	}

	for i := 0; i < cowdPagingCount; i++ {
		addTask(fmt.Sprintf("cowd-p%03d", i), "cowd_zck", fmt.Sprintf("分页 %d", i), "open", map[string]any{"plan_date": cowdDay})
	}
	code, first := call(cowdToken, rangeQuery)
	if code != http.StatusOK || first["next_cursor"] == nil {
		t.Fatalf("超过 200 条应分页: %d next=%v", code, first["next_cursor"])
	}
	seen := map[string]bool{}
	page := first
	for pages := 1; ; pages++ {
		for id := range byID(page) {
			if seen[id] {
				t.Fatalf("分页重复了 %s", id)
			}
			seen[id] = true
		}
		if page["snapshot_id"] != first["snapshot_id"] || page["as_of"] != first["as_of"] || page["from"] != first["from"] || page["to"] != first["to"] {
			t.Errorf("所有页的 snapshot_id / as_of / 范围要相同")
		}
		next, _ := page["next_cursor"].(string)
		if next == "" {
			break
		}
		if pages > workbenchDailyMaxPages {
			t.Fatal("游标循环了")
		}
		code, page = call(cowdToken, rangeQuery+"&cursor="+next)
		if code != http.StatusOK {
			t.Fatalf("取下一页失败: %d %v", code, page)
		}
	}

	if len(seen) != cowdPagingCount+6 {
		t.Errorf("分页取完后条目应齐全且不重复: %d,应为 %d", len(seen), cowdPagingCount+6)
	}
	if code, body := call(cowdToken, rangeQuery+"&cursor=snapshot-unknown:1"); code != http.StatusGone || body["items"] != nil {
		t.Errorf("不认识的游标应 410: %d %v", code, body)
	}
}

func keysOf(m map[string]map[string]any) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	return out
}
