package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

var incrPGSubsidiary = "6a6a6a6a-0000-4000-8000-00000000c1a9"

func TestTasksIncrementalAndCommentsBatchPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed tasks incremental test")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.Config{Driver: "pgx", URL: dsn, MaxOpenConns: 4, MaxIdleConns: 2, PingTimeout: 5 * time.Second})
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
			`DELETE FROM task_comments WHERE task_id IN (SELECT id FROM tasks WHERE legacy_id LIKE 'tincr_%')`,
			`DELETE FROM tasks WHERE legacy_id LIKE 'tincr_%'`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'tincr_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'tincr_%')`,
			`DELETE FROM users WHERE username LIKE 'tincr_%'`,
			`DELETE FROM departments WHERE key LIKE 'tincr_%'`,
			`DELETE FROM companies WHERE code = 'tincr_x'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	defer cleanup()

	const xID = "6a6a6a6a-0000-4000-8000-00000000c1a9"
	exec(`INSERT INTO companies (id, code, name, kind) VALUES ($1, 'tincr_x', '子公司X', 'subsidiary')`, xID)
	exec(`INSERT INTO departments (key, name) VALUES ('tincr_hq', 'tincr_hq')`)
	exec(`INSERT INTO departments (key, name, company_id) VALUES ('tincr_xd', 'tincr_xd', $1)`, incrPGSubsidiary)
	type viewer struct{ name, dept, role string }
	viewers := []viewer{{"tincr_hboss", "tincr_hq", "boss"}, {"tincr_hmember", "tincr_hq", "member"}, {"tincr_hmember2", "tincr_hq", "member"}, {"tincr_xceo", "tincr_xd", "ceo"}, {"tincr_xmember", "tincr_xd", "member"}}
	for _, u := range viewers {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u.name, u.dept)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}

	base := time.Now().Add(30 * 24 * time.Hour).UTC().Truncate(time.Microsecond)
	type seed struct{ id, status, creator, assignee, extra string }
	seeds := []seed{
		{"tincr_h1", "open", "tincr_hboss", "tincr_hmember", ""},
		{"tincr_hx", "open", "tincr_hboss", "tincr_xmember", ""},
		{"tincr_x1", "open", "tincr_xceo", "tincr_xmember", ""},
		{"tincr_self", "in_progress", "tincr_hmember", "tincr_hmember", ""},
		{"tincr_done", "done", "tincr_hboss", "tincr_hmember", ""},
		{"tincr_cxl", "cancelled", "tincr_xceo", "tincr_xmember", ""},
		{"tincr_del", "cancelled", "tincr_hboss", "tincr_hmember", `, "deleted_at": "2026-10-26T00:00:00Z", "deleted_by": "tincr_hboss"`},
		{"tincr_h2", "open", "tincr_hboss", "tincr_hmember2", ""},
	}
	for i, sd := range seeds {
		updated := base.Add(time.Duration(i) * time.Minute)
		if sd.id == "tincr_h2" {
			updated = base.Add(time.Duration(i-1) * time.Minute)
		}
		exec(`INSERT INTO tasks (legacy_id, title, status, priority, creator_user_id, assignee_user_id, metadata, created_at, updated_at)
			VALUES ($1, $1, $2, 'normal', (SELECT id FROM users WHERE username=$3), (SELECT id FROM users WHERE username=$4),
			        ('{"assignees": ["' || $4 || '"]`+sd.extra+`}')::jsonb, $5, $5)`, sd.id, sd.status, sd.creator, sd.assignee, updated)
		for j := 0; j < 2; j++ {
			at := updated.Add(time.Duration(j+1) * time.Second)
			exec(`INSERT INTO task_comments (legacy_id, task_id, author_user_id, body, metadata, created_at, updated_at)
				VALUES ($1, (SELECT id FROM tasks WHERE legacy_id=$2), (SELECT id FROM users WHERE username=$3), $4, '{}'::jsonb, $5, $5)`,
				fmt.Sprintf("%s_c%d", sd.id, j), sd.id, sd.creator, "评论 "+sd.id, at)
		}
	}
	uuidOf := map[string]string{}
	for _, sd := range seeds {
		var id string
		if err := db.QueryRowContext(ctx, `SELECT id::text FROM tasks WHERE legacy_id=$1`, sd.id).Scan(&id); err != nil {
			t.Fatal(err)
		}
		uuidOf[sd.id] = id
	}
	ids := []string{}
	for _, sd := range seeds {
		ids = append(ids, sd.id)
	}

	newSvc := func() *Service {
		return &Service{config: Config{SessionSecret: "test-secret", HarnessDir: t.TempDir()}, db: db,
			tasks: newGenerationTaskStore(NewSQLTaskStore(db)), taskComments: NewSQLTaskCommentStore(db),
			notifications: NewSQLWorkerNotificationStore(db)}
	}
	svc := newSvc()
	withTaskSyncNow(t, base.Add(time.Hour))
	get := func(user, role, target string) map[string]any {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, target, nil)
		addWorkerWebSession(t, r, user, role)
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		out := map[string]any{}
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatalf("GET %s as %s: %d %s", target, user, res.Code, res.Body.String())
		}
		out["_code"] = res.Code
		return out
	}
	onlyOurs := func(list []string) []string {
		out := []string{}
		for _, id := range list {
			if strings.HasPrefix(id, "tincr_") {
				out = append(out, id)
			}
		}
		sort.Strings(out)
		return out
	}
	since := url.QueryEscape(base.Add(-time.Second).Format(time.RFC3339Nano))

	if full := onlyOurs(incrIDs(get("tincr_xmember", "member", "/api/tasks?limit=2000"), "tasks", "id")); strings.Contains(strings.Join(full, ","), "tincr_h1") {
		t.Fatalf("前提:X 员工不应看到本部内部任务, got %v", full)
	}

	for _, v := range viewers {
		for _, status := range []string{"", "open", "done", "cancelled"} {
			full := onlyOurs(incrIDs(get(v.name, v.role, "/api/tasks?limit=2000&status="+status), "tasks", "id"))

			var gotTasks, gotRemoved []string
			target := "/api/tasks?limit=3&status=" + status + "&updated_since=" + since
			for page := 0; ; page++ {
				if page > 5000 {
					t.Fatal("翻页不收敛")
				}
				p := get(v.name, v.role, target)
				if p["_code"] != http.StatusOK {
					t.Fatalf("%s incremental: %v", v.name, p)
				}
				gotTasks = append(gotTasks, incrIDs(p, "tasks", "id")...)
				gotRemoved = append(gotRemoved, incrIDs(p, "removed_ids", "")...)
				target = "/api/tasks?limit=3&status=" + status + "&sync_cursor=" + stringFromAny(p["next_cursor"])
				if p["has_more"] != true {
					break
				}
			}
			incr := onlyOurs(gotTasks)
			if strings.Join(incr, ",") != strings.Join(full, ",") {
				t.Errorf("%s status=%q:增量从零 != 全量\nfull %v\nincr %v", v.name, status, full, incr)
			}
			seen := map[string]int{}
			for _, id := range gotTasks {
				seen[id]++
				if seen[id] > 1 {
					t.Errorf("%s status=%q:%s 重复出现", v.name, status, id)
				}
			}

			visibleAny := map[string]bool{}
			for _, id := range onlyOurs(incrIDs(get(v.name, v.role, "/api/tasks?limit=2000"), "tasks", "id")) {
				visibleAny[id] = true
			}
			for _, id := range onlyOurs(gotRemoved) {
				if !visibleAny[id] && id != "tincr_del" {
					t.Errorf("%s status=%q:removed_ids 泄露了看不见的任务 %s", v.name, status, id)
				}
			}
		}

		want := map[string]string{}
		wantSkipped := map[string]string{}
		for _, id := range ids {
			single := get(v.name, v.role, "/api/tasks/"+id+"/comments")
			if single["_code"] != http.StatusOK || stringFromAny(single["error"]) != "" {
				wantSkipped[id] = firstString(stringFromAny(single["error"]), stringFromAny(single["message"]), fmt.Sprint(single["_code"]))
				continue
			}
			want[id] = strings.Join(incrIDs(single, "comments", "id"), ",")
		}
		for _, useUUID := range []bool{false, true} {
			refs := []string{}
			back := map[string]string{}
			for _, id := range ids {
				ref := id
				if useUUID {
					ref = uuidOf[id]
				}
				back[ref] = id
				refs = append(refs, ref)
			}
			batch := get(v.name, v.role, "/api/tasks/comments?task_ids="+strings.Join(refs, ","))
			grouped := map[string][]string{}
			for _, c := range anySlice(batch["comments"]) {
				m := c.(map[string]any)
				grouped[stringFromAny(m["task_id"])] = append(grouped[stringFromAny(m["task_id"])], stringFromAny(m["id"]))
			}
			got := map[string]string{}
			for id := range want {
				got[id] = strings.Join(grouped[id], ",")
			}
			skipped := map[string]bool{}
			for _, s := range anySlice(batch["skipped"]) {
				skipped[back[stringFromAny(s.(map[string]any)["task_id"])]] = true
			}
			for id := range grouped {
				if _, ok := want[id]; !ok {
					t.Errorf("%s uuid=%v:批量越权拿到了 %s 的评论", v.name, useUUID, id)
				}
			}
			if fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("%s uuid=%v:批量与单任务不一致\n got %v\nwant %v", v.name, useUUID, got, want)
			}
			for id := range wantSkipped {
				if !skipped[id] {
					t.Errorf("%s uuid=%v:%s 单任务接口拒绝(%s),批量应进 skipped", v.name, useUUID, id, wantSkipped[id])
				}
			}
		}

		var incrComments []string
		target := "/api/tasks/comments?limit=3&updated_since=" + since
		for page := 0; ; page++ {
			if page > 5000 {
				t.Fatal("评论翻页不收敛")
			}
			p := get(v.name, v.role, target)
			for _, c := range anySlice(p["comments"]) {
				m := c.(map[string]any)
				if tid := stringFromAny(m["task_id"]); strings.HasPrefix(tid, "tincr_") {
					if _, ok := want[tid]; !ok {
						t.Errorf("%s:增量评论越权 %s", v.name, tid)
					}
					incrComments = append(incrComments, stringFromAny(m["id"]))
				}
			}
			target = "/api/tasks/comments?limit=3&sync_cursor=" + stringFromAny(p["next_cursor"])
			if p["has_more"] != true {
				break
			}
		}
		wantCount := 0
		for _, list := range want {
			if list != "" {
				wantCount += len(strings.Split(list, ","))
			}
		}
		if len(incrComments) != wantCount {
			t.Errorf("%s:增量评论 %d 条, 应 %d 条(%v)", v.name, len(incrComments), wantCount, incrComments)
		}
	}

	withTaskSyncNow(t, time.Now().UTC().Add(time.Hour))
	mark := time.Now().UTC().Add(-time.Second)
	store := NewSQLTaskStore(db)
	if _, ok, err := store.Update(ctx, "tincr_h1", map[string]any{"status": "done"}); err != nil || !ok {
		t.Fatalf("complete: ok=%v err=%v", ok, err)
	}
	if _, ok, err := store.Update(ctx, "tincr_h2", map[string]any{"status": "cancelled"}); err != nil || !ok {
		t.Fatalf("cancel: ok=%v err=%v", ok, err)
	}

	if _, err := store.Create(ctx, TaskRecord{ID: "tincr_backdated", Title: "tincr_backdated", Status: "open", Creator: "tincr_hboss", Assignee: "tincr_hmember",
		CreatedAt: time.Now().UTC().Add(-time.Hour), Metadata: map[string]any{"assignees": []any{"tincr_hmember"}}}); err != nil {
		t.Fatal(err)
	}
	svc = newSvc()
	after := get("tincr_hboss", "boss", "/api/tasks?limit=2000&updated_since="+url.QueryEscape(mark.Format(time.RFC3339Nano)))
	if got := onlyOurs(incrIDs(after, "tasks", "id")); strings.Join(got, ",") != "tincr_backdated,tincr_h1,tincr_h2" {
		t.Fatalf("完成 / 取消 / 回溯新建都应出现在增量里, got %v", got)
	}
	doneOnly := get("tincr_hboss", "boss", "/api/tasks?status=done&updated_since="+url.QueryEscape(mark.Format(time.RFC3339Nano)))
	if got := onlyOurs(incrIDs(doneOnly, "tasks", "id")); strings.Join(got, ",") != "tincr_h1" {
		t.Fatalf("status=done 增量: %v", got)
	}
	if got := onlyOurs(incrIDs(doneOnly, "removed_ids", "")); strings.Join(got, ",") != "tincr_backdated,tincr_h2" {
		t.Fatalf("status=done 的 removed_ids: %v", got)
	}
}
