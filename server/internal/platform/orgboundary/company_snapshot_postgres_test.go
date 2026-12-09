package orgboundary

import (
	"context"
	"database/sql"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestCompanySnapshotColumnsPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed company snapshot test")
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
	snapPGParticipantClause := true

	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	scalar := func(stmt string, args ...any) string {
		t.Helper()
		var out sql.NullString
		if err := db.QueryRowContext(ctx, stmt, args...).Scan(&out); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
		return out.String
	}
	cleanup := func() {
		for _, stmt := range []string{
			`DELETE FROM tasks WHERE title LIKE 'obtest_s_%'`,
			`DELETE FROM company_scope_grants WHERE note = 'obtest_s'`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'obtest_s_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'obtest_s_%')`,
			`DELETE FROM users WHERE username LIKE 'obtest_s_%'`,
			`DELETE FROM departments WHERE name LIKE 'obtest_s_%' AND parent_department_id IS NOT NULL`,
			`DELETE FROM departments WHERE name LIKE 'obtest_s_%'`,
			`DELETE FROM companies WHERE code LIKE 'obtest_s_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	const (
		compX  = "88888888-8888-4888-8888-00000000000a"
		compY  = "88888888-8888-4888-8888-00000000000b"
		deptHQ = "99999999-9999-4999-8999-0000000000a1"
		deptX  = "99999999-9999-4999-8999-0000000000b1"
		deptX2 = "99999999-9999-4999-8999-0000000000b2"
		deptY  = "99999999-9999-4999-8999-0000000000c1"
	)
	exec(`INSERT INTO companies (id, code, name, kind) VALUES ($1, 'obtest_s_x', '分公司X', 'branch')`, compX)
	exec(`INSERT INTO companies (id, code, name, kind) VALUES ($1, 'obtest_s_y', '子公司Y', 'subsidiary')`, compY)
	exec(`INSERT INTO departments (id, key, name, company_id) VALUES ($1, 'obtest_s_hq', 'obtest_s_hq', $2)`, deptHQ, HQCompanyID)
	exec(`INSERT INTO departments (id, key, name, company_id) VALUES ($1, 'obtest_s_x', 'obtest_s_x', $2)`, deptX, compX)

	exec(`INSERT INTO departments (id, key, name, company_id, parent_department_id) VALUES ($1, 'obtest_s_x2', 'obtest_s_x2', $2, $3)`, deptX2, HQCompanyID, deptX)
	exec(`INSERT INTO departments (id, key, name, company_id) VALUES ($1, 'obtest_s_y', 'obtest_s_y', $2)`, deptY, compY)
	person := func(username, dept string) {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, username)
		if dept == "" {
			exec(`INSERT INTO employee_profiles (user_id, active) SELECT id, true FROM users WHERE username = $1`, username)
		} else {
			exec(`INSERT INTO employee_profiles (user_id, department_id, active) SELECT id, $2::uuid, true FROM users WHERE username = $1`, username, dept)
		}
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = 'member'`, username)
	}
	person("obtest_s_hq", deptHQ)
	person("obtest_s_nodept", "")
	person("obtest_s_x", deptX2)
	person("obtest_s_x2", deptX)
	person("obtest_s_y", deptY)
	person("obtest_s_ymgr", deptY)
	exec(`INSERT INTO company_scope_grants (subject_type, user_id, company_id, level, note)
		SELECT 'user', id, $1, 'view', 'obtest_s' FROM users WHERE username = 'obtest_s_ymgr'`, compX)
	uid := func(username string) string {
		return scalar(`SELECT id::text FROM users WHERE username = $1`, username)
	}

	for username, want := range map[string]string{
		"obtest_s_hq": HQCompanyID, "obtest_s_nodept": HQCompanyID, "obtest_s_x": compX, "obtest_s_y": compY,
	} {
		if got := scalar(`SELECT company_of_username($1)::text`, "  "+strings.ToUpper(username)+" "); got != want {
			t.Fatalf("company_of_username(%s) = %s, want %s", username, got, want)
		}
	}
	if got := scalar(`SELECT company_of_username('obtest_s_ghost')::text`); got != "" {
		t.Fatalf("不存在的人应归属不明(NULL), got %s", got)
	}
	if got := scalar(`SELECT legal_entity_of($1)::text`, compX); got != HQCompanyID {
		t.Fatalf("分公司 X 的法人应是本部, got %s", got)
	}
	if got := scalar(`SELECT legal_entity_of($1)::text`, compY); got != compY {
		t.Fatalf("子公司 Y 的法人应是自己, got %s", got)
	}

	type taskFixture struct {
		title     string
		creator   string
		assignee  string
		assignees string
	}
	fixtures := []taskFixture{
		{"obtest_s_t_hq", "obtest_s_hq", "", ""},
		{"obtest_s_t_x", "obtest_s_x", "", ""},
		{"obtest_s_t_hq_to_x", "obtest_s_hq", "obtest_s_x", ""},
		{"obtest_s_t_meta_x2", "", "", `["obtest_s_x2"]`},
		{"obtest_s_t_meta_mixed", "obtest_s_y", "", `["OBTEST_S_X2", "", 7]`},
		{"obtest_s_t_nobody", "", "", ""},
		{"obtest_s_t_ghost", "", "", `["obtest_s_ghost"]`},
		{"obtest_s_t_nodept", "obtest_s_nodept", "", ""},
		{"obtest_s_t_y", "obtest_s_y", "obtest_s_y", ""},
	}
	for _, f := range fixtures {
		metadata := `{}`
		if f.assignees != "" {
			metadata = `{"assignees": ` + f.assignees + `}`
		}

		exec(`INSERT INTO tasks (legacy_id, title, creator_user_id, assignee_user_id, metadata)
			VALUES ($1, $1, (SELECT id FROM users WHERE username = NULLIF($2, '')), (SELECT id FROM users WHERE username = NULLIF($3, '')), $4::jsonb)`,
			f.title, f.creator, f.assignee, metadata)
	}
	if got := scalar(`SELECT company_ids::text FROM tasks WHERE title = 'obtest_s_t_nobody'`); got != "{"+HQCompanyID+"}" {
		t.Fatalf("没有参与人的任务应只归本部, got %s", got)
	}
	if got := scalar(`SELECT company_ids::text FROM tasks WHERE title = 'obtest_s_t_ghost'`); got != "{}" {
		t.Fatalf("参与人都对不上用户的任务应归属为空, got %s", got)
	}

	r := New(db)
	type taskRow struct {
		title  string
		people []string
		ids    []string
	}
	loadTasks := func() []taskRow {
		t.Helper()
		rows, err := db.QueryContext(ctx, `
SELECT t.title, COALESCE(cu.username, ''), COALESCE(au.username, ''),
       COALESCE((SELECT string_agg(e #>> '{}', ',') FROM jsonb_array_elements(
         CASE WHEN jsonb_typeof(t.metadata -> 'assignees') = 'array' THEN t.metadata -> 'assignees' ELSE '[]'::jsonb END) e
         WHERE jsonb_typeof(e) IN ('string', 'number')), ''),
       array_to_string(t.company_ids, ',')
FROM tasks t
LEFT JOIN users cu ON cu.id = t.creator_user_id
LEFT JOIN users au ON au.id = t.assignee_user_id
WHERE t.title LIKE 'obtest_s_t_%' ORDER BY t.title`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []taskRow
		for rows.Next() {
			var title, creator, assignee, assignees, ids string
			if err := rows.Scan(&title, &creator, &assignee, &assignees, &ids); err != nil {
				t.Fatal(err)
			}
			row := taskRow{title: title}
			for _, p := range append([]string{creator, assignee}, strings.Split(assignees, ",")...) {
				if p = norm(p); p != "" {
					row.people = append(row.people, p)
				}
			}
			if ids != "" {
				row.ids = strings.Split(ids, ",")
			}
			out = append(out, row)
		}
		return out
	}

	oldVisible := func(viewer string, task taskRow) bool {
		visible, err := r.VisibleCompanyUsernames(ctx, Viewer{Username: viewer})
		if err != nil {
			t.Fatal(err)
		}
		if visible == nil {
			return true
		}
		if len(task.people) == 0 {
			c, _ := r.CompanyOf(ctx, viewer)
			return c.ID == HQCompanyID
		}
		for _, p := range task.people {
			if _, ok := visible[p]; ok {
				return true
			}
		}
		return false
	}

	newVisible := func(viewer string, task taskRow) bool {
		nodes, err := r.VisibleCompanyIDs(ctx, Viewer{Username: viewer})
		if err != nil {
			t.Fatal(err)
		}
		if nodes == nil {
			return true
		}
		for _, id := range task.ids {
			if i := sort.SearchStrings(nodes, id); i < len(nodes) && nodes[i] == id {
				return true
			}
		}
		if snapPGParticipantClause {
			for _, p := range task.people {
				if p == norm(viewer) {
					return true
				}
			}
		}
		return false
	}
	viewers := []string{"obtest_s_hq", "obtest_s_nodept", "obtest_s_x", "obtest_s_x2", "obtest_s_y", "obtest_s_ymgr"}
	tasks := loadTasks()
	if len(tasks) != len(fixtures) {
		t.Fatalf("tasks fixture count %d", len(tasks))
	}
	seen := 0
	for _, v := range viewers {
		for _, task := range tasks {
			o, n := oldVisible(v, task), newVisible(v, task)
			if o != n {
				t.Errorf("零变化被破坏:viewer=%s task=%s 旧=%v 新=%v ids=%v", v, task.title, o, n, task.ids)
			}
			if o {
				seen++
			}
		}
	}
	if seen == 0 || seen == len(viewers)*len(tasks) {
		t.Fatalf("夹具没有区分度(可见 %d / %d)", seen, len(viewers)*len(tasks))
	}
	if ok := newVisible("obtest_s_ymgr", taskRow{ids: []string{compX}}); !ok {
		t.Fatal("ymgr 的 X 节点授权应覆盖 X 的任务")
	}

	exec(`UPDATE employee_profiles SET department_id = $1 WHERE user_id = (SELECT id FROM users WHERE username = 'obtest_s_x')`, deptHQ)
	r.Invalidate()
	exec(`UPDATE tasks SET description = 'touched', status = 'in_progress' WHERE title = 'obtest_s_t_x'`)
	if got := scalar(`SELECT company_ids::text FROM tasks WHERE title = 'obtest_s_t_x'`); got != "{"+compX+"}" {
		t.Fatalf("改无关列不应重算,历史任务留在原公司, got %s", got)
	}
	exec(`INSERT INTO tasks (legacy_id, title, creator_user_id) VALUES ('obtest_s_t_x_after', 'obtest_s_t_x_after', $1)`, uid("obtest_s_x"))
	if got := scalar(`SELECT company_ids::text FROM tasks WHERE title = 'obtest_s_t_x_after'`); got != "{"+HQCompanyID+"}" {
		t.Fatalf("调动后的新任务应跟新公司, got %s", got)
	}
	var oldTask taskRow
	for _, task := range loadTasks() {
		if task.title == "obtest_s_t_x" {
			oldTask = task
		}
	}
	if !newVisible("obtest_s_x", oldTask) {
		t.Fatal("调走的人仍要看得到自己的旧任务(查询下推须带「本人是参与人」)")
	}

	exec(`UPDATE tasks SET assignee_user_id = $1 WHERE title = 'obtest_s_t_hq'`, uid("obtest_s_y"))
	if got := scalar(`SELECT array_to_string(company_ids, ',') FROM tasks WHERE title = 'obtest_s_t_hq'`); got != strings.Join(sortedIDs(HQCompanyID, compY), ",") {
		t.Fatalf("改执行人应重算参与人公司, got %s", got)
	}
	exec(`UPDATE tasks SET metadata = jsonb_set(metadata, '{assignees}', '["obtest_s_x2"]') WHERE title = 'obtest_s_t_nobody'`)
	if got := scalar(`SELECT company_ids::text FROM tasks WHERE title = 'obtest_s_t_nobody'`); got != "{"+compX+"}" {
		t.Fatalf("改 metadata.assignees 应重算, got %s", got)
	}

}

func sortedIDs(ids ...string) []string {
	out := append([]string(nil), ids...)
	sort.Strings(out)
	return out
}
