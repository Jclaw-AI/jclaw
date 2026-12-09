package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestWorkbenchDirectoryNotifyPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed directory notify test")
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
			`DELETE FROM workbench_directory_snapshots`,
			`DELETE FROM notifications WHERE recipient LIKE 'wd_%'`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'wd_%')`,
			`DELETE FROM users WHERE username LIKE 'wd_%'`,
			`DELETE FROM departments WHERE key LIKE 'wd_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	exec(`INSERT INTO departments (key, name) VALUES ('wd_ai', 'wd_AI部'), ('wd_misc', 'wd_其它部')`)
	for _, u := range [][2]string{{"wd_a", "wd_ai"}, {"wd_b", "wd_ai"}, {"wd_c", "wd_ai"}, {"wd_out", "wd_misc"}} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, upper($1), 'active', 'employee')`, u[0])
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible, timezone)
			SELECT u.id, d.id, d.name, true, true, 'Asia/Tokyo' FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u[0], u[1])
	}

	type goalRow struct {
		cycle  string
		people []string
	}
	goals := []goalRow{{"G1", []string{"wd_a"}}}
	tasks := map[string]string{"T1": "wd_a"}
	supported, down := true, false
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("synthetic-test-only-credential-1234567890"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/api/integrations/jclaw/goals":
			rows := []any{}
			for _, g := range goals {
				ps := []any{}
				for _, p := range g.people {
					ps = append(ps, map[string]any{"person_id": "p-" + p, "jclaw_username": p})
				}
				row := map[string]any{"project_id": "jclaw", "project_name": "JClaw", "cycle_id": g.cycle, "title": "目标" + g.cycle, "due_at": "2026-10-31"}
				if supported {
					row["participants"] = ps
				}
				rows = append(rows, row)
			}
			feed := map[string]any{"schema_version": 1, "version": 1, "fetched_at": "2026-10-14T09:00:00+09:00", "goals": rows}
			if supported {
				feed["participants_supported"] = true
			}
			_ = json.NewEncoder(w).Encode(feed)
		case "/api/integrations/jclaw/work-items":
			rows := []any{}
			for id, who := range tasks {
				rows = append(rows, map[string]any{"id": id, "revision": 1, "project_id": "jclaw", "cycle_id": "G1", "title": "任务" + id, "kind": "non_code", "issue": nil,
					"assignee": map[string]any{"person_id": "p-" + who, "jclaw_username": who}})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "version": 1, "fetched_at": "2026-10-14T09:00:00+09:00", "tasks": rows})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	transport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = transport }()
	svc := &Service{config: Config{WorkbenchDepartment: "wd_AI部", WorkbenchTokenFile: tokenFile, WorkbenchGoalsURL: server.URL + "/api/integrations/jclaw/goals"},
		db: db, tasks: NewSQLTaskStore(db), feed: NewSQLNotificationFeedStore(db), workbenchHTTPClient: server.Client()}

	notifs := func() map[string]map[string]any {
		t.Helper()
		out := map[string]map[string]any{}
		rows, err := db.QueryContext(ctx, `SELECT recipient, kind, ref_type, ref_id, payload::text FROM notifications WHERE recipient LIKE 'wd_%'`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var recipient, kind, refType, refID, payload string
			_ = rows.Scan(&recipient, &kind, &refType, &refID, &payload)
			p := map[string]any{}
			_ = json.Unmarshal([]byte(payload), &p)
			p["_ref_type"], p["_ref_id"] = refType, refID
			out[recipient+"|"+kind+"|"+refID] = p
		}
		return out
	}
	run := func() {
		t.Helper()
		if err := svc.notifyWorkbenchDirectoryChanges(ctx); err != nil {
			t.Fatal(err)
		}
	}

	run()
	if got := notifs(); len(got) != 0 {
		t.Fatalf("首次运行不该发通知: %v", got)
	}

	goals = []goalRow{{"G1", []string{"wd_a", "wd_c"}}, {"G2", []string{"wd_b", "wd_out"}}}
	tasks = map[string]string{"T1": "wd_c", "T2": "wd_b"}
	run()
	got := notifs()
	want := []string{
		"wd_b|plan_workbench_goal_open|jclaw:G2",
		"wd_c|plan_workbench_goal_open|jclaw:G1",
		"wd_b|plan_workbench_task_assigned|T2",
		"wd_c|plan_workbench_task_assigned|T1",
	}
	if len(got) != len(want) {
		t.Fatalf("应只发 4 条(新增参与人 / 新执行人;wd_a 已在、wd_out 部门外都不发): %v", got)
	}
	for _, k := range want {
		if got[k] == nil {
			t.Errorf("缺通知 %s: %v", k, got)
		}
	}
	if g := got["wd_b|plan_workbench_goal_open|jclaw:G2"]; g["_ref_type"] != "workbench_goal" || g["url"] != "/workbench-next/?open_work_goal=jclaw%3AG2" || g["goal_title"] != "目标G2" || g["due_at"] != "2026-10-31" {
		t.Errorf("目标通知落点 / 内容不对: %v", g)
	}
	if tk := got["wd_c|plan_workbench_task_assigned|T1"]; tk["_ref_type"] != "workbench_task" || tk["url"] != "/workbench-next/?open_work_task=T1" || tk["task_title"] != "任务T1" {
		t.Errorf("任务通知落点 / 内容不对: %v", tk)
	}

	run()
	if again := notifs(); len(again) != len(want) {
		t.Errorf("重复轮询不应重复发: %v", again)
	}

	var before time.Time
	_ = db.QueryRowContext(ctx, `SELECT max(updated_at) FROM workbench_directory_snapshots`).Scan(&before)
	down = true
	run()
	var after time.Time
	_ = db.QueryRowContext(ctx, `SELECT max(updated_at) FROM workbench_directory_snapshots`).Scan(&after)
	if !after.Equal(before) {
		t.Errorf("工作台不可用时快照不应变: %v → %v", before, after)
	}
	down = false

	exec(`DELETE FROM workbench_directory_snapshots WHERE name = 'goals'`)
	supported = false
	goals = []goalRow{{"G3", []string{"wd_a"}}}
	run()
	var hasGoals bool
	_ = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workbench_directory_snapshots WHERE name = 'goals')`).Scan(&hasGoals)
	if hasGoals {
		t.Errorf("旧工作台不应建目标快照")
	}
	if final := notifs(); len(final) != len(want) {
		t.Errorf("旧工作台不应发目标通知: %v", final)
	}

	dc := &feedDecorationContext{}
	for _, locale := range []string{"zh-CN", "zh-TW", "ja-JP", "en-US"} {
		title, _, _, _ := dc.renderNotifText(locale, NotificationFeedItem{Kind: feedPlanWorkbenchGoalOpen, Title: feedTitleKey(feedPlanWorkbenchGoalOpen), Payload: map[string]any{"goal_title": "目标G2"}})
		if strings.Contains(title, "notif.") || !strings.Contains(title, "目标G2") {
			t.Errorf("%s 目标通知标题: %q", locale, title)
		}
		title, _, _, _ = dc.renderNotifText(locale, NotificationFeedItem{Kind: feedPlanWorkbenchTaskAssigned, Title: feedTitleKey(feedPlanWorkbenchTaskAssigned), Payload: map[string]any{"task_title": "任务T1"}})
		if strings.Contains(title, "notif.") || !strings.Contains(title, "任务T1") {
			t.Errorf("%s 任务通知标题: %q", locale, title)
		}
	}
	if tg := feedTarget(NotificationFeedItem{Kind: feedPlanWorkbenchGoalOpen, RefType: "workbench_goal", RefID: "jclaw:G2"}); tg.Type != "workbench_goal" || tg.ID != "jclaw:G2" {
		t.Errorf("目标通知的点击目标不对: %+v", tg)
	}
	if tg := feedTarget(NotificationFeedItem{Kind: feedPlanWorkbenchTaskAssigned, RefType: "workbench_task", RefID: "T1"}); tg.Type != "workbench_task" || tg.ID != "T1" {
		t.Errorf("任务通知的点击目标不对: %+v", tg)
	}
}
