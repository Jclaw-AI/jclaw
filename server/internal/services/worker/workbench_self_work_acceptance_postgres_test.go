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

const cswaToken = "wbjc_test-token-for-self-accept-pg-0001"

func TestWorkbenchSelfWorkAcceptancePostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed self work acceptance test")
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
			`DELETE FROM workbench_daily_export_revisions WHERE task_id LIKE 'cswa-%'`,
			`DELETE FROM notifications WHERE recipient LIKE 'cswa_%'`,
			`DELETE FROM tasks WHERE legacy_id LIKE 'cswa-%'`,
			`DELETE FROM service_tokens WHERE token_hash = '` + cowdHash(cswaToken) + `'`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cswa_%')`,
			`DELETE FROM users WHERE username LIKE 'cswa_%'`,
			`DELETE FROM departments WHERE key LIKE 'cswa_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	exec(`INSERT INTO departments (key, name) VALUES ('cswa_ai', 'cswa_AI部')`)
	ids := map[string]string{}
	for _, name := range []string{"cswa_zck", "cswa_peer"} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, upper($1), 'active', 'employee')`, name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible, timezone)
			SELECT u.id, d.id, d.name, true, true, 'Asia/Tokyo' FROM users u, departments d WHERE u.username = $1 AND d.key = 'cswa_ai'`, name)
		var id string
		if err := db.QueryRowContext(ctx, `SELECT CAST(id AS text) FROM users WHERE username = $1`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	exec(`INSERT INTO service_tokens (service_id, token_hash, scopes) VALUES ('workbench', $1, ARRAY['plan.daily_work.read'])`, cowdHash(cswaToken))
	goal := map[string]any{"project_id": "jclaw", "cycle_id": "c1", "title": "本期"}
	add := func(id, owner, date string, meta map[string]any) {
		t.Helper()
		meta["plan_kind"], meta["plan_date"], meta["plan_status"], meta["assignees"] = "routine", date, "approved", []any{owner}
		raw, _ := json.Marshal(meta)
		exec(`INSERT INTO tasks (legacy_id, title, status, assignee_user_id, metadata) SELECT $1, $1, 'open', u.id, $3::jsonb FROM users u WHERE u.username = $2`, id, owner, string(raw))
	}

	add("cswa-g1", "cswa_zck", "2026-10-13", map[string]any{"workbench_goal": goal})
	add("cswa-g2", "cswa_zck", "2026-10-14", map[string]any{"workbench_goal": goal, "series_id": "cswa-g1", "continues_from": "cswa-g1"})
	add("cswa-h1", "cswa_zck", "2026-10-14", map[string]any{"workbench_goal": goal})
	add("cswa-p1", "cswa_peer", "2026-10-14", map[string]any{"workbench_goal": goal})

	var feedBody []byte
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/integrations/jclaw/acceptances" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(feedBody)
	}))
	defer server.Close()
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("synthetic-test-only-credential-1234567890"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := &Service{config: Config{WorkbenchDepartment: "cswa_AI部", WorkbenchGoalsURL: server.URL + "/api/integrations/jclaw/goals", WorkbenchTokenFile: tokenFile},
		db: db, tasks: NewSQLTaskStore(db), workbenchHTTPClient: server.Client(), feed: NewSQLNotificationFeedStore(db)}

	r := httptest.NewRequest(http.MethodGet, "/api/plan/integrations/workbench/daily-work?from=2026-10-13&to=2026-10-14", nil)
	r.Header.Set("Authorization", "Bearer "+cswaToken)
	w := httptest.NewRecorder()
	svc.handleWorkbenchDailyWork(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("export: %d %s", w.Code, w.Body)
	}
	exportOf := map[string]string{}
	rows, err := db.QueryContext(ctx, `SELECT task_id, export_id FROM workbench_daily_export_revisions WHERE task_id LIKE 'cswa-%'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var task, id string
		_ = rows.Scan(&task, &id)
		exportOf[task] = id
	}
	rows.Close()
	if len(exportOf) != 4 {
		t.Fatalf("应导出 4 条: %v", exportOf)
	}

	self := func(id, employee, cycle, root string, daily []string, decision, at string, current bool) map[string]any {
		row := map[string]any{"task_id": "self:" + id, "id": id, "source": "employee", "employee_id": employee, "project_id": "jclaw", "cycle_id": cycle,
			"daily_item_ids": daily, "decision": decision, "note": "整项 " + id, "reviewed_at": at, "current": current}
		if root != "" {
			row["root_work_id"] = root
		}
		return row
	}
	g := []string{exportOf["cswa-g1"], exportOf["cswa-g2"]}
	feedBody, _ = json.Marshal(map[string]any{"schema_version": 1, "version": 3, "fetched_at": "2026-10-14T18:00:00+09:00",
		"acceptances": []any{},
		"task_acceptances": []any{
			self("sa-old", ids["cswa_zck"], "c1", "cswa-g1", g, "accepted", "2026-10-14T07:00:00Z", true),
			self("sa-own", ids["cswa_zck"], "c1", "cswa-g1", g, "needs_more", "2026-10-14T07:09:46Z", true),
			self("sa-forged", ids["cswa_peer"], "c1", "cswa-g1", g, "rejected", "2026-10-14T08:00:00Z", true),
			self("sa-wrong-goal", ids["cswa_zck"], "c9", "", []string{exportOf["cswa-h1"]}, "rejected", "2026-10-14T08:00:00Z", true),
			self("sa-wrong-root", ids["cswa_zck"], "c1", "cswa-zz", []string{exportOf["cswa-h1"]}, "rejected", "2026-10-14T08:00:00Z", true),
			self("sa-no-daily", ids["cswa_zck"], "c1", "cswa-h1", nil, "rejected", "2026-10-14T08:00:00Z", true),
			self("sa-peer", ids["cswa_peer"], "c1", "cswa-p1", []string{exportOf["cswa-p1"]}, "accepted", "2026-10-14T07:30:00Z", true),
		}})

	get := func(user string) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/plan/workbench-feedback", nil)
		req.Header.Set("X-JClaw-Username", user)
		req.Header.Set("X-JClaw-Roles", "member")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		out := map[string]any{}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		return out
	}

	body := get("cswa_zck")
	tasks, _ := body["tasks"].([]any)
	if body["available"] != true || len(tasks) != 1 {
		t.Fatalf("本人应看到整项结论且只有一条(伪造 / 目标不符 / 根不符 / 缺日 id 的不算): %v", body)
	}
	tk := mapFromAny(tasks[0])
	planItems, _ := tk["plan_item_ids"].([]any)
	if tk["id"] != "sa-own" || tk["decision"] != "needs_more" || tk["source"] != "employee" || tk["root_work_id"] != "cswa-g1" ||
		len(planItems) != 2 || planItems[0] != "cswa-g1" || planItems[1] != "cswa-g2" || tk["task_id"] != "" {
		t.Errorf("整项结论应按根 + 两天计划项对回、task_id 不外露: %v", tk)
	}
	if strings.Contains(mustJSON(body), "self:") {
		t.Errorf("反馈回包不应带 self: 内部 id: %v", body)
	}

	peerTasks, _ := get("cswa_peer")["tasks"].([]any)
	if len(peerTasks) != 1 || mapFromAny(peerTasks[0])["id"] != "sa-peer" {
		t.Errorf("同事只应看到自己的整项结论: %v", peerTasks)
	}

	when := time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)
	for i := 0; i < 2; i++ {
		if err := svc.notifyWorkbenchReviews(ctx, when); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]string{}
	nrows, err := db.QueryContext(ctx, `SELECT recipient || '|' || ref_id || '|' || COALESCE(payload->>'scope',''), title, payload::text FROM notifications WHERE recipient LIKE 'cswa_%' AND kind = 'plan_workbench_review'`)
	if err != nil {
		t.Fatal(err)
	}
	for nrows.Next() {
		var k, title, payload string
		_ = nrows.Scan(&k, &title, &payload)
		got[k] = title
		if strings.Contains(payload, "self:") {
			t.Errorf("通知不应存 self: 内部 id: %s", payload)
		}
	}
	nrows.Close()
	want := map[string]string{
		"cswa_zck|cswa-g2|task":  "notif.kind.plan_workbench_review.task_needs_more.title",
		"cswa_peer|cswa-p1|task": "notif.kind.plan_workbench_review.task_accepted.title",
	}
	if len(got) != len(want) {
		t.Fatalf("整项通知不对:\n got=%v\nwant=%v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %q want %q", k, got[k], v)
		}
	}
}
