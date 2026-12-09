package worker

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"
)

func openFeedTestDB(t *testing.T) (*sql.DB, *SQLNotificationFeedStore) {
	t.Helper()
	databaseURL := os.Getenv("JCLAW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run notifications feed postgres tests")
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TEMP TABLE notifications (
		id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
		recipient text NOT NULL, kind text NOT NULL, title text NOT NULL DEFAULT '',
		body text NOT NULL DEFAULT '', ref_type text NOT NULL DEFAULT '', ref_id text NOT NULL DEFAULT '',
		actor text NOT NULL DEFAULT '', payload jsonb NOT NULL DEFAULT '{}'::jsonb,
		dedupe_key text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), read_at timestamptz)`); err != nil {
		t.Fatalf("create temp table: %v", err)
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX ON notifications (dedupe_key) WHERE dedupe_key <> ''`); err != nil {
		t.Fatalf("create unique index: %v", err)
	}
	return db, NewSQLNotificationFeedStore(db)
}

func TestSettleRefKeepsCurrentApproverOnly(t *testing.T) {
	_, store := openFeedTestDB(t)
	ctx := context.Background()
	mustInsert := func(n FeedNotification) {
		if _, err := store.Insert(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	mustInsert(FeedNotification{Recipients: []string{"aki", "Kimura"}, Kind: feedPlanSubmitted, RefType: "task", RefID: "req_1"})
	mustInsert(FeedNotification{Recipients: []string{"aki"}, Kind: feedPlanApproved, RefType: "task", RefID: "req_1"})
	mustInsert(FeedNotification{Recipients: []string{"aki"}, Kind: feedPlanSubmitted, RefType: "task", RefID: "req_2"})

	settled, err := store.SettleRef(ctx, "task", "req_1", []string{feedPlanSubmitted}, []string{"kimura"})
	if err != nil {
		t.Fatal(err)
	}
	if len(settled) != 1 || settled[0] != "aki" {
		t.Fatalf("settled = %v, want [aki]", settled)
	}
	if n, _ := store.UnreadCount(ctx, "aki"); n != 2 {
		t.Fatalf("aki 应剩 decided + req_2 两条未读，实际 %d", n)
	}
	if n, _ := store.UnreadCount(ctx, "kimura"); n != 1 {
		t.Fatalf("kimura 是当前审批人，那条要保留，实际 %d", n)
	}

	if again, _ := store.SettleRef(ctx, "task", "req_1", []string{feedPlanSubmitted}, []string{"kimura"}); len(again) != 0 {
		t.Fatalf("重复 settle 应为空，实际 %v", again)
	}
}

func TestUnreadAndMarkAllReadByKinds(t *testing.T) {
	_, store := openFeedTestDB(t)
	ctx := context.Background()
	for _, kind := range []string{feedPlanSubmitted, feedPlanApproved, feedTaskComment} {
		if _, err := store.Insert(ctx, FeedNotification{Recipients: []string{"aki"}, Kind: kind}); err != nil {
			t.Fatal(err)
		}
	}
	plans := []string{feedPlanSubmitted, feedPlanApproved}
	if n, _ := store.UnreadCountKinds(ctx, "aki", plans); n != 2 {
		t.Fatalf("计划类未读 = %d, want 2", n)
	}
	if n, _ := store.MarkAllReadKinds(ctx, "aki", plans); n != 2 {
		t.Fatalf("分类全部已读应标 2 条，实际 %d", n)
	}
	if n, _ := store.UnreadCount(ctx, "aki"); n != 1 {
		t.Fatalf("评论那条不该被标掉，全局未读 = %d", n)
	}
}

func TestListFilteredCursorSubSecond(t *testing.T) {
	db, store := openFeedTestDB(t)
	ctx := context.Background()
	base := time.Date(2026, 10, 13, 1, 2, 3, 0, time.UTC)
	for i := 0; i < 5; i++ {
		if _, err := db.Exec(`INSERT INTO notifications(recipient,kind,created_at) VALUES('aki',$1,$2)`,
			feedTaskComment, base.Add(time.Duration(i*100)*time.Microsecond)); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < 10; page++ {
		got, err := store.ListFiltered(ctx, "aki", cursor, 2, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range got.Items {
			if seen[it.ID] {
				t.Fatalf("第 %d 页重复出现 %s", page, it.ID)
			}
			seen[it.ID] = true
		}
		if cursor = got.NextCursor; cursor == "" {
			break
		}
	}
	if len(seen) != 5 {
		t.Fatalf("翻完应有 5 条，实际 %d", len(seen))
	}
}

func TestPlanWeekItemTitleAndTarget(t *testing.T) {
	item := NotificationFeedItem{Kind: feedPlanSubmitted, Title: feedTitleKey(feedPlanSubmitted), RefType: "digest",
		RefID: planWeekRefID("Kita", "2026-10-12"), Payload: map[string]any{"actor": "morita", "week_of": "2026-10-12", "count": 4}}
	if !isPlanWeekItem(item) {
		t.Fatal("digest + plan:user:week 应识别为整周通知")
	}
	dc := &feedDecorationContext{viewer: "aki"}
	dc.applyTitleVariant(&item)
	if item.Title != "notif.kind.plan_submitted.week.title" {
		t.Fatalf("老数据也要换成整周文案，got %q", item.Title)
	}
	title, _, _, _ := dc.renderNotifText("zh-CN", item)
	if strings.Contains(title, "未命名") || !strings.Contains(title, "2026-10-12") {
		t.Fatalf("整周标题 = %q", title)
	}
	if tgt := feedTarget(item); tgt.Type != "plan_week" || tgt.ID != "kita|2026-10-12" {
		t.Fatalf("target = %+v", tgt)
	}
	single := NotificationFeedItem{Kind: feedPlanSubmitted, RefType: "task", RefID: "t1", Payload: map[string]any{"task_id": "t1"}}
	if isPlanWeekItem(single) {
		t.Fatal("单项计划不是整周通知")
	}
}

func TestSummarizeTodoIntoCountsList(t *testing.T) {
	var out notifSummary
	summarizeTodoInto(&out, []NotificationFeedItem{
		{Kind: feedPlanSubmitted},
		{Kind: feedPlanSubmitted},
		{Kind: feedTaskComment},
	})
	if out.Todo.Total != 2 || out.Todo.Plans != 2 {
		t.Fatalf("todo = %+v", out.Todo)
	}
}

func TestPlanImportTitleSummary(t *testing.T) {
	if got := planImportTitleSummary([]string{"A"}); got != "A" {
		t.Fatalf("got %q", got)
	}
	if got := planImportTitleSummary([]string{"A", " ", "B", "C", "D"}); got != "A、B、C…" {
		t.Fatalf("got %q", got)
	}
	if got := planImportTitleSummary(nil); got != "" {
		t.Fatalf("got %q", got)
	}
}
