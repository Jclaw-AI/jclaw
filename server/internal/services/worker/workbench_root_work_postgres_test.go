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

func TestWorkbenchRootWorkExportPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed root work test")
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
	const token = "wbjc_test-token-for-root-work-postgres-01"
	cleanup := func() {
		for _, stmt := range []string{
			`DELETE FROM workbench_daily_export_revisions WHERE task_id LIKE 'rw-%' OR task_id IN (SELECT legacy_id FROM tasks WHERE title LIKE 'rwnew-%')`,
			`DELETE FROM tasks WHERE legacy_id LIKE 'rw-%' OR title LIKE 'rwnew-%'`,
			`DELETE FROM service_tokens WHERE token_hash = '` + cowdHash(token) + `'`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'rw_%')`,
			`DELETE FROM users WHERE username LIKE 'rw_%'`,
			`DELETE FROM departments WHERE key LIKE 'rw_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	exec(`INSERT INTO departments (key, name) VALUES ('rw_ai', 'rw_AI部')`)
	for _, name := range []string{"rw_zck", "rw_peer"} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, upper($1), 'active', 'employee')`, name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible, timezone)
			SELECT u.id, d.id, d.name, true, true, 'Asia/Tokyo' FROM users u, departments d WHERE u.username = $1 AND d.key = 'rw_ai'`, name)
	}
	exec(`INSERT INTO service_tokens (service_id, token_hash, scopes) VALUES ('workbench', $1, ARRAY['plan.daily_work.read'])`, cowdHash(token))
	goalA := map[string]any{"project_id": "jclaw", "cycle_id": "c1", "title": "本期目标A"}
	goalB := map[string]any{"project_id": "jclaw", "cycle_id": "c2", "title": "本期目标B"}
	add := func(id, owner, title, date string, meta map[string]any) {
		t.Helper()
		meta["plan_kind"], meta["plan_date"], meta["plan_status"], meta["assignees"] = "routine", date, "approved", []any{owner}
		raw, _ := json.Marshal(meta)
		exec(`INSERT INTO tasks (legacy_id, title, status, assignee_user_id, metadata) SELECT $1, $2, 'open', u.id, $4::jsonb FROM users u WHERE u.username = $3`, id, title, owner, string(raw))
	}
	d1, d2, d3 := "2026-10-13", "2026-10-14", "2026-10-15"

	add("rw-g1", "rw_zck", "整理部署手册", d1, map[string]any{"workbench_goal": goalA})
	add("rw-g2", "rw_zck", "整理部署手册(续)", d2, map[string]any{"workbench_goal": goalA, "series_id": "rw-g1", "continues_from": "rw-g1"})
	add("rw-g3", "rw_zck", "整理部署手册(续2)", d3, map[string]any{"workbench_goal": goalA, "series_id": "rw-g1", "continues_from": "rw-g2"})
	add("rw-g4", "rw_zck", "部署手册补图", d3, map[string]any{"workbench_goal": goalA, "series_id": "rw-g1"})

	add("rw-h1", "rw_zck", "调研日志方案", d1, map[string]any{"workbench_goal": goalA})

	add("rw-t1", "rw_zck", "接口开发", d1, map[string]any{"workbench_goal": goalA, "workbench_task": map[string]any{"id": "ws-1"}})
	add("rw-t2", "rw_zck", "接口开发(续)", d2, map[string]any{"workbench_goal": goalA, "workbench_task": map[string]any{"id": "ws-1"}, "series_id": "rw-t1", "continues_from": "rw-t1"})

	add("rw-u1", "rw_zck", "大扫除", d1, map[string]any{})

	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("synthetic-test-only-credential-1234567890"), 0o600); err != nil {
		t.Fatal(err)
	}
	goalsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(workbenchGoalFeed{SchemaVersion: 1, Version: 1, FetchedAt: "2026-10-14T09:00:00+09:00", Goals: []WorkbenchGoal{
			{ProjectID: "jclaw", ProjectName: "JClaw", CycleID: "c1", Title: "本期目标A"},
			{ProjectID: "jclaw", ProjectName: "JClaw", CycleID: "c2", Title: "本期目标B"},
		}})
	}))
	defer goalsServer.Close()
	transport := http.DefaultTransport
	http.DefaultTransport = goalsServer.Client().Transport
	defer func() { http.DefaultTransport = transport }()
	svc := &Service{config: Config{WorkbenchDepartment: "rw_AI部", WorkbenchTokenFile: tokenFile, WorkbenchGoalsURL: goalsServer.URL + "/api/integrations/jclaw/goals"},
		db: db, tasks: NewSQLTaskStore(db), workbenchHTTPClient: goalsServer.Client()}

	export := func() map[string]map[string]any {
		t.Helper()
		svc.workbenchSnapshots = workbenchDailySnapshots{}
		r := httptest.NewRequest(http.MethodGet, "/api/plan/integrations/workbench/daily-work?from="+d1+"&to="+d3, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		svc.handleWorkbenchDailyWork(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("export: %d %s", w.Code, w.Body)
		}
		var body struct {
			Items []map[string]any `json:"items"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		out := map[string]map[string]any{}
		for _, item := range body.Items {
			id := stringFromAny(item["id"])
			if strings.HasPrefix(id, "rw-") {
				out[strings.SplitN(id, ".", 2)[0]] = item
			}
		}
		return out
	}
	got := export()

	ids := map[string]bool{}
	for _, k := range []string{"rw-g1", "rw-g2", "rw-g3"} {
		item := got[k]
		if item == nil {
			t.Fatalf("缺导出条目 %s: %v", k, got)
		}
		ids[stringFromAny(item["id"])] = true
		if item["root_work_id"] != "rw-g1" || item["root_work_title"] != "整理部署手册" {
			t.Errorf("%s 应 root_work_id=rw-g1、标题取首段: %v / %v", k, item["root_work_id"], item["root_work_title"])
		}
	}
	if len(ids) != 3 {
		t.Errorf("三天应是三个不同的 daily id: %v", ids)
	}
	if got["rw-g2"]["continuation_of"] != "rw-g1."+d1 || got["rw-g3"]["continuation_of"] != "rw-g2."+d2 {
		t.Errorf("continuation_of 应依次指向前一天: %v / %v", got["rw-g2"]["continuation_of"], got["rw-g3"]["continuation_of"])
	}

	if got["rw-g4"]["root_work_id"] != "rw-g1" {
		t.Errorf("同日同一工作应同 root: %v", got["rw-g4"]["root_work_id"])
	}
	if got["rw-h1"]["root_work_id"] != "rw-h1" || got["rw-h1"]["root_work_title"] != "调研日志方案" {
		t.Errorf("另一项工作应有自己的 root: %v", got["rw-h1"])
	}

	for _, k := range []string{"rw-t1", "rw-t2", "rw-u1"} {
		if _, has := got[k]["root_work_id"]; has {
			t.Errorf("%s 不应带 root_work_id: %v", k, got[k])
		}
		if _, has := got[k]["root_work_title"]; has {
			t.Errorf("%s 不应带 root_work_title: %v", k, got[k])
		}
	}
	if got["rw-t1"]["workspace_task_id"] != "ws-1" || got["rw-t2"]["workspace_task_id"] != "ws-1" {
		t.Errorf("派发任务多天应同 workspace_task_id: %v / %v", got["rw-t1"]["workspace_task_id"], got["rw-t2"]["workspace_task_id"])
	}

	evidenceOf := func(item map[string]any) []any { ev, _ := item["evidence"].([]any); return ev }
	revBefore := numFromAny(got["rw-g2"]["revision"])
	if _, _, err := svc.tasks.Update(ctx, "rw-g2", map[string]any{"metadata": map[string]any{"workbench_refs": map[string]any{
		"evidence": []any{map[string]any{"kind": "pr", "repository": "api-server", "number": 1809}}}}}); err != nil {
		t.Fatal(err)
	}
	withRefs := export()
	if ev := evidenceOf(withRefs["rw-g2"]); len(ev) != 1 || mapFromAny(ev[0])["number"] != float64(1809) {
		t.Errorf("第二天勾选的成果应随导出带回: %v", withRefs["rw-g2"]["evidence"])
	}
	if withRefs["rw-g2"]["root_work_id"] != "rw-g1" || withRefs["rw-g2"]["project_id"] != "jclaw" || withRefs["rw-g2"]["cycle_id"] != "c1" {
		t.Errorf("带成果的自建日条目仍应带 root / project / cycle: %v", withRefs["rw-g2"])
	}
	for _, k := range []string{"rw-g1", "rw-g3", "rw-g4"} {
		if len(evidenceOf(withRefs[k])) != 0 {
			t.Errorf("%s 不应沾上别一天的成果: %v", k, withRefs[k]["evidence"])
		}
	}
	revWith := numFromAny(withRefs["rw-g2"]["revision"])
	if _, _, err := svc.tasks.Update(ctx, "rw-g2", map[string]any{"metadata": map[string]any{"workbench_refs": map[string]any{"evidence": []any{}}}}); err != nil {
		t.Fatal(err)
	}
	cleared := export()
	if len(evidenceOf(cleared["rw-g2"])) != 0 || numFromAny(cleared["rw-g2"]["revision"]) <= revWith || revWith <= revBefore {
		t.Errorf("清空后导出 evidence 应为空且 revision 递增: before=%v with=%v cleared=%v %v", revBefore, revWith, cleared["rw-g2"]["revision"], cleared["rw-g2"]["evidence"])
	}

	svc.workbenchSnapshots = workbenchDailySnapshots{}
	r := httptest.NewRequest(http.MethodGet, "/api/plan/integrations/workbench/daily-work?from="+d3+"&to="+d3, nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	svc.handleWorkbenchDailyWork(w, r)
	if !strings.Contains(w.Body.String(), `"root_work_title":"整理部署手册"`) {
		t.Errorf("窗口外的首段标题应从库里取: %s", w.Body)
	}

	post := func(user, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/plan/items", strings.NewReader(body))
		req.Header.Set("X-JClaw-Username", user)
		req.Header.Set("X-JClaw-Roles", "member")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		out := map[string]any{}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		return res.Code, out
	}
	base := `"week_of":"2026-W42","plan_date":"2026-10-16","deliverable_expected":"x"`
	code, body := post("rw_zck", `{"title":"rwnew-续做",`+base+`,"workbench_goal":{"project_id":"jclaw","cycle_id":"c1"},"continues_work_of":"rw-g3"}`)
	item := mapFromAny(body["item"])
	if code != 200 || body["error"] != nil {
		t.Fatalf("续做应成功: %d %v", code, body)
	}
	if rec, _, _ := svc.tasks.Get(ctx, stringFromAny(item["id"])); rec.Metadata["series_id"] != "rw-g1" || rec.Metadata["continues_from"] != "rw-g3" {
		t.Errorf("续做应 series_id=rw-g1、continues_from=rw-g3: %v / %v", rec.Metadata["series_id"], rec.Metadata["continues_from"])
	}

	_, body = post("rw_zck", `{"title":"rwnew-新的",`+base+`,"workbench_goal":{"project_id":"jclaw","cycle_id":"c1"}}`)
	if rec, _, _ := svc.tasks.Get(ctx, stringFromAny(mapFromAny(body["item"])["id"])); rec.Metadata["series_id"] != nil && rec.Metadata["series_id"] != rec.ID {
		t.Errorf("不传 continues_work_of 应是新的一项: %v", rec.Metadata["series_id"])
	}
	for name, c := range map[string][2]string{
		"跨员工":    {"rw_peer", `{"title":"rwnew-x",` + base + `,"workbench_goal":{"project_id":"jclaw","cycle_id":"c1"},"continues_work_of":"rw-g3"}`},
		"跨目标":    {"rw_zck", `{"title":"rwnew-x",` + base + `,"workbench_goal":{"project_id":"jclaw","cycle_id":"c2"},"continues_work_of":"rw-g3"}`},
		"续带任务的":  {"rw_zck", `{"title":"rwnew-x",` + base + `,"workbench_goal":{"project_id":"jclaw","cycle_id":"c1"},"continues_work_of":"rw-t1"}`},
		"新条目没目标": {"rw_zck", `{"title":"rwnew-x",` + base + `,"continues_work_of":"rw-g3"}`},
		"格式错":    {"rw_zck", `{"title":"rwnew-x",` + base + `,"workbench_goal":{"project_id":"jclaw","cycle_id":"c1"},"continues_work_of":"bad id!"}`},
	} {
		if code, body := post(c[0], c[1]); code != http.StatusBadRequest || body["error"] != continuesWorkRejected {
			t.Errorf("%s 应 400 + 文案: %d %v", name, code, body)
		}
	}
	_ = goalB
}
