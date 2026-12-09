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

const (
	cwfbToken = "wbjc_test-token-for-feedback-postgres-0001"
	cwfbDay   = "2026-10-09"
)

func TestWorkbenchAcceptanceFeedbackPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed workbench feedback test")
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
			`DELETE FROM workbench_daily_export_revisions WHERE task_id LIKE 'cwfb-%'`,
			`DELETE FROM notifications WHERE recipient LIKE 'cwfb_%'`,
			`DELETE FROM tasks WHERE legacy_id LIKE 'cwfb-%'`,
			`DELETE FROM service_tokens WHERE token_hash = '` + cowdHash(cwfbToken) + `'`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cwfb_%')`,
			`DELETE FROM users WHERE username LIKE 'cwfb_%'`,
			`DELETE FROM departments WHERE key LIKE 'cwfb_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	exec(`INSERT INTO departments (key, name) VALUES ('cwfb_ai', 'cwfb_AI部'), ('cwfb_misc', 'cwfb_其它部')`)
	for _, u := range []struct{ name, dept string }{{"cwfb_zck", "cwfb_ai"}, {"cwfb_peer", "cwfb_ai"}, {"cwfb_misc", "cwfb_misc"}} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, upper($1), 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible, timezone)
			SELECT u.id, d.id, d.name, true, true, 'Asia/Tokyo' FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u.name, u.dept)
	}
	ids := map[string]string{}
	for _, name := range []string{"cwfb_zck", "cwfb_peer"} {
		var id string
		if err := db.QueryRowContext(ctx, `SELECT CAST(id AS text) FROM users WHERE username = $1`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	exec(`INSERT INTO service_tokens (service_id, token_hash, scopes) VALUES ('workbench', $1, ARRAY['plan.daily_work.read'])`, cowdHash(cwfbToken))
	addTask := func(id, owner string, metadata map[string]any) {
		t.Helper()
		metadata["plan_kind"], metadata["plan_date"] = "work", cwfbDay
		raw, _ := json.Marshal(metadata)
		exec(`INSERT INTO tasks (legacy_id, title, status, assignee_user_id, metadata) SELECT $1, $1, 'open', u.id, $3::jsonb FROM users u WHERE u.username = $2`, id, owner, string(raw))
	}
	addTask("cwfb-t1", "cwfb_zck", map[string]any{"workbench_task": map[string]any{"id": "ws-1"}})
	addTask("cwfb-t2", "cwfb_zck", map[string]any{})
	addTask("cwfb-t3", "cwfb_zck", map[string]any{})
	addTask("cwfb-p1", "cwfb_peer", map[string]any{"workbench_task": map[string]any{"id": "ws-peer"}})

	var feedBody []byte
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic-test-only-credential-1234567890" || r.URL.Path != "/api/integrations/jclaw/acceptances" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write(feedBody)
	}))
	defer server.Close()
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("synthetic-test-only-credential-1234567890"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := &Service{config: Config{WorkbenchDepartment: "cwfb_AI部", WorkbenchGoalsURL: server.URL + "/api/integrations/jclaw/goals", WorkbenchTokenFile: tokenFile},
		db: db, tasks: NewSQLTaskStore(db), workbenchHTTPClient: server.Client()}

	r := httptest.NewRequest(http.MethodGet, "/api/plan/integrations/workbench/daily-work?from="+cwfbDay+"&to="+cwfbDay, nil)
	r.Header.Set("Authorization", "Bearer "+cwfbToken)
	w := httptest.NewRecorder()
	svc.handleWorkbenchDailyWork(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("export: %d %s", w.Code, w.Body)
	}
	exportOf := map[string]string{}
	rows, err := db.QueryContext(ctx, `SELECT task_id, export_id FROM workbench_daily_export_revisions WHERE task_id LIKE 'cwfb-%'`)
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

	exec(`UPDATE tasks SET updated_at = '2026-10-01T00:00:00Z' WHERE legacy_id LIKE 'cwfb-%'`)

	host := strings.TrimPrefix(server.URL, "https://")
	review := func(id, item, employee, decision string, rev int64, at string, current bool, link string) map[string]any {
		return map[string]any{"id": id, "item_id": item, "item_revision": rev, "employee_id": employee, "project_id": "jclaw", "cycle_id": "c1",
			"decision": decision, "alignment": "partial", "note": "说明 " + id, "reviewed_at": at, "current": current, "url": link}
	}
	feed := map[string]any{"schema_version": 1, "version": 9, "fetched_at": "2026-10-09T19:00:00+09:00",
		"acceptances": []any{
			review("r-old", exportOf["cwfb-t1"], ids["cwfb_zck"], "accepted", 1, "2026-10-02T09:00:00Z", true, "https://"+host+"/?dailyItem=a"),
			review("r-new", exportOf["cwfb-t1"], ids["cwfb_zck"], "needs_more", 1, "2026-10-02T10:00:00Z", true, "https://evil.example/?dailyItem=a"),
			review("r-t2", exportOf["cwfb-t2"], ids["cwfb_zck"], "accepted", 1, "2026-10-02T10:00:00Z", false, "https://"+host+"/?dailyItem=b"),
			review("r-peer", exportOf["cwfb-p1"], ids["cwfb_peer"], "rejected", 1, "2026-10-02T10:00:00Z", true, ""),
			review("r-forged", exportOf["cwfb-t1"], ids["cwfb_peer"], "accepted", 1, "2026-10-02T11:00:00Z", true, ""),
			review("r-bad", exportOf["cwfb-t1"], ids["cwfb_zck"], "great", 1, "2026-10-02T12:00:00Z", true, ""),
		},
		"task_acceptances": []any{
			map[string]any{"task_id": "ws-1", "id": "tr-1", "decision": "needs_more", "note": "整体未完成", "reviewed_at": "2026-10-02T10:00:00Z", "current": true},
			map[string]any{"task_id": "ws-peer", "id": "tr-2", "decision": "accepted", "note": "别人的", "reviewed_at": "2026-10-02T10:00:00Z", "current": true},
		}}
	feedBody, _ = json.Marshal(feed)

	get := func(user, query string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/plan/workbench-feedback"+query, nil)
		req.Header.Set("X-JClaw-Username", user)
		req.Header.Set("X-JClaw-Roles", "member")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		out := map[string]any{}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		return res.Code, out
	}
	byPlan := func(body map[string]any) map[string]map[string]any {
		out := map[string]map[string]any{}
		list, _ := body["items"].([]any)
		for _, raw := range list {
			m := mapFromAny(raw)
			out[stringFromAny(m["plan_item_id"])] = m
		}
		return out
	}

	code, body := get("cwfb_zck", "")
	got := byPlan(body)
	if code != 200 || body["available"] != true || len(got) != 2 || got["cwfb-p1"] != nil || got["cwfb-t3"] != nil {
		t.Fatalf("本人应只看到 t1/t2: %d %v", code, body)
	}
	t1 := got["cwfb-t1"]
	latest := mapFromAny(t1["latest"])
	reviews, _ := t1["reviews"].([]any)
	if t1["status"] != "needs_more" || t1["updated_after_review"] != false || latest["id"] != "r-new" || latest["url"] != nil || latest["reviewed_at"] != "2026-10-02T19:00:00+09:00" || len(reviews) != 2 || t1["export_id"] != exportOf["cwfb-t1"] {
		t.Fatalf("t1 反馈不对: %v", t1)
	}
	if old := mapFromAny(reviews[1]); old["id"] != "r-old" || old["url"] != "https://"+host+"/?dailyItem=a" {
		t.Errorf("历史评价应保留且同主机链接保留: %v", old)
	}
	if got["cwfb-t2"]["status"] != "pending_recheck" {
		t.Errorf("current=false 应为待重新核对: %v", got["cwfb-t2"])
	}
	tasks, _ := body["tasks"].([]any)
	if len(tasks) != 1 || mapFromAny(tasks[0])["task_id"] != "ws-1" {
		t.Errorf("整项结论只回本人导出过的任务: %v", tasks)
	}

	exec(`UPDATE tasks SET metadata = metadata || '{"completion_note":"已补真机验收截图"}'::jsonb, updated_at = now() WHERE legacy_id = 'cwfb-t1'`)
	if _, body := get("cwfb_zck", "?item_id=cwfb-t1"); byPlan(body)["cwfb-t1"]["updated_after_review"] != true {
		t.Errorf("验收后修改过计划,应提示待工作台同步: %v", body)
	}
	w = httptest.NewRecorder()
	svc.handleWorkbenchDailyWork(w, r)
	_, body = get("cwfb_zck", "?item_id=cwfb-t1")
	if one := byPlan(body); len(one) != 1 || one["cwfb-t1"]["status"] != "pending_recheck" || one["cwfb-t1"]["exported_revision"] != float64(2) {
		t.Fatalf("修订再导出后旧验收应待重新核对: %v", body)
	}

	if code, _ := get("cwfb_peer", "?target_user=cwfb_zck"); code != http.StatusForbidden {
		t.Errorf("同事不能看别人的反馈: %d", code)
	}
	if _, body := get("cwfb_misc", ""); body["enabled"] != false {
		t.Errorf("部门外不启用: %v", body)
	}
	if code, _ := get("cwfb_zck", "?item_id=bad%20id"); code != http.StatusBadRequest {
		t.Errorf("item_id 格式错应 400: %d", code)
	}

	svc.feed = NewSQLNotificationFeedStore(db)
	notifs := func() map[string]string {
		t.Helper()
		out := map[string]string{}
		rows, err := db.QueryContext(ctx, `SELECT recipient || '|' || ref_id || '|' || COALESCE(payload->>'scope',''), title FROM notifications WHERE recipient LIKE 'cwfb_%' AND kind = 'plan_workbench_review'`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var k, title string
			_ = rows.Scan(&k, &title)
			out[k] = title
		}
		return out
	}
	if err := svc.notifyWorkbenchReviews(ctx, time.Date(2026, 10, 9, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if got := notifs(); len(got) != 0 {
		t.Fatalf("超过 3 天的结论不该通知(首次上线不把历史全推一遍): %v", got)
	}
	when := time.Date(2026, 10, 3, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 2; i++ {
		if err := svc.notifyWorkbenchReviews(ctx, when); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]string{
		"cwfb_zck|cwfb-t1|":      "notif.kind.plan_workbench_review.needs_more.title",
		"cwfb_zck|cwfb-t1|task":  "notif.kind.plan_workbench_review.task_needs_more.title",
		"cwfb_peer|cwfb-p1|":     "notif.kind.plan_workbench_review.rejected.title",
		"cwfb_peer|cwfb-p1|task": "notif.kind.plan_workbench_review.task_accepted.title",
	}
	if got := notifs(); len(got) != len(want) {
		t.Fatalf("通知不对(t2 current=false 不发、重跑不重发):\n got=%v\nwant=%v", got, want)
	} else {
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s: got %q want %q", k, got[k], v)
			}
		}
	}

	svc.workbenchAcceptances.at = time.Time{}
	feedBody = []byte(`{"schema_version":2}`)
	if _, body := get("cwfb_zck", ""); body["available"] != false {
		t.Errorf("schema 不对应标不可用: %v", body)
	}
}

func TestWorkbenchReviewNotifTextRendered(t *testing.T) {
	dc := &feedDecorationContext{}
	for _, locale := range []string{"zh-CN", "zh-TW", "ja-JP", "en-US"} {
		for _, key := range []string{"needs_more", "accepted", "rejected", "task_needs_more", "task_accepted", "task_rejected"} {
			item := NotificationFeedItem{Kind: feedPlanWorkbenchReview, Title: "notif.kind.plan_workbench_review." + key + ".title",
				Payload: map[string]any{"task_title": "接口实现", "note": "补充真机截图"}}
			title, body, _, _ := dc.renderNotifText(locale, item)
			if strings.Contains(title, "notif.") || !strings.Contains(title, "接口实现") || body != "补充真机截图" {
				t.Errorf("%s %s: title=%q body=%q", locale, key, title, body)
			}
		}
	}
}
