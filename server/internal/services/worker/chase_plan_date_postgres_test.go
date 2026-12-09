package worker

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestChaseRespectsRescheduledPlanDatePostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed chase plan-date test")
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
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	cleanup := func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM tasks WHERE legacy_id LIKE 'cpd_%'`)
		_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE username LIKE 'cpd_%'`)
	}
	cleanup()
	t.Cleanup(cleanup)
	exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ('cpd_aki', 'cpd_aki', 'active', 'employee')`)

	jst := planTimelineLocation("JP")
	now := time.Now().In(jst)
	day := func(offset int) string { return now.AddDate(0, 0, offset).Format("2006-01-02") }
	add := func(id string, meta string, due string) {
		t.Helper()
		exec(`INSERT INTO tasks (legacy_id, title, status, assignee_user_id, due_at, metadata, created_at, updated_at)
			SELECT $1, $1, 'open', id, NULLIF($3, '')::timestamptz, $2::jsonb, now() - interval '5 days', now() - interval '3 days'
			FROM users WHERE username = 'cpd_aki'`, id, meta, due)
	}
	planMeta := func(extra string) string {
		return `{"plan_kind":"routine","plan_status":"approved","assignees":["cpd_aki"],"source":"self"` + extra + `}`
	}

	yesterdayDue := time.Date(now.Year(), now.Month(), now.Day()-1, 19, 0, 0, 0, jst).Format(time.RFC3339)
	add("cpd_moved", planMeta(`,"plan_date":"`+day(-1)+`","week_of":"`+planWeekOfFromPlanDate(day(-1))+`"`), yesterdayDue)
	add("cpd_overdue", planMeta(`,"plan_date":"`+day(-1)+`"`), "")
	add("cpd_week_future", planMeta(`,"week_of":"`+planWeekOfFromPlanDate(day(14))+`"`), "")
	add("cpd_week_now", planMeta(`,"week_of":"`+planWeekOfFromPlanDate(day(0))+`"`), "")
	add("cpd_plain", `{"plan_kind":"routine","plan_status":"approved","assignees":["cpd_aki"]}`, "")

	svc := &Service{config: Config{ChaserDueSoon: 10 * time.Minute, ChaserStaleAfter: 24 * time.Hour, ChaserCooldown: 24 * time.Hour},
		db: db, tasks: newGenerationTaskStore(NewSQLTaskStore(db))}
	snapshotKinds := func(at time.Time) map[string]string {
		t.Helper()
		svc.snap.data = nil
		tasks, err := svc.legacyTaskSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, task := range tasks {
			id := stringFromAny(task["id"])
			if !strings.HasPrefix(id, "cpd_") {
				continue
			}
			kind, _, _, ok := svc.chaseCandidate(task, func(string) *time.Location { return jst }, at)
			if ok {
				out[id] = kind
			}
		}
		return out
	}
	if got := snapshotKinds(now)["cpd_moved"]; got != "overdue" {
		t.Fatalf("改期前应按昨天逾期: %q", got)
	}

	target := day(5)
	code, out := rescheduleDo(t, svc, rescheduleBody("cpd_moved", target, "顺延到下周"), "cpd_aki", "member")
	if code != http.StatusOK || out["to"] != target {
		t.Fatalf("reschedule: %d %v", code, out)
	}

	exec(`UPDATE tasks SET updated_at = now() - interval '2 days' WHERE legacy_id LIKE 'cpd_%'`)

	kinds := snapshotKinds(now)
	if k, ok := kinds["cpd_moved"]; ok {
		t.Errorf("改期到 %s 后,计划日前不应进入催办候选: got %q", target, k)
	}
	if kinds["cpd_overdue"] != "overdue" {
		t.Errorf("没改期的昨天计划仍应逾期: %v", kinds)
	}
	if _, ok := kinds["cpd_week_future"]; ok {
		t.Errorf("只有 week_of 且那周没到,不应催: %v", kinds)
	}
	if kinds["cpd_week_now"] != "stale" || kinds["cpd_plain"] != "stale" {
		t.Errorf("本周 week_of / 无日期计划:长期不动照旧: %v", kinds)
	}

	targetDay, _ := time.ParseInLocation("2006-01-02", target, jst)
	if got := snapshotKinds(targetDay.Add(19*time.Hour + time.Minute))["cpd_moved"]; got != "overdue" {
		t.Errorf("新计划日下班后应逾期: %q", got)
	}
}
