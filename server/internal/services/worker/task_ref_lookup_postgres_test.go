package worker

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestTaskRefLookupIndexedAndEquivalentPostgres(t *testing.T) {
	db, ctx := openPushdownTempDB(t)
	seedPushdownTasks(t, ctx, db, 600)
	store := NewSQLTaskStore(db)
	var uuid string
	if err := db.QueryRowContext(ctx, `SELECT id::text FROM tasks WHERE legacy_id = 'task-pd-00042'`).Scan(&uuid); err != nil {
		t.Fatal(err)
	}

	for _, ref := range []string{"task-pd-00042", uuid} {
		rec, found, err := store.Get(ctx, ref)
		if err != nil || !found || rec.ID != "task-pd-00042" {
			t.Fatalf("Get(%q) = %v %v %v", ref, rec.ID, found, err)
		}
	}
	for _, ref := range []string{strings.ToUpper(uuid), "", "00000000-0000-0000-0000-000000000000", "not-a-task"} {
		if _, found, err := store.Get(ctx, ref); err != nil || found {
			t.Fatalf("Get(%q) should miss without error: found=%v err=%v", ref, found, err)
		}
	}

	const uuidShapedLegacy = "11111111-2222-4333-8444-555555555555"
	if _, err := db.ExecContext(ctx, `INSERT INTO tasks (legacy_id, title, status, created_at, updated_at) VALUES ($1, 'uuid-shaped legacy', 'open', now(), now())`, uuidShapedLegacy); err != nil {
		t.Fatal(err)
	}
	if rec, found, err := store.Get(ctx, uuidShapedLegacy); err != nil || !found || rec.ID != uuidShapedLegacy {
		t.Fatalf("uuid-shaped legacy id lookup: %v %v %v", rec.ID, found, err)
	}

	comments := NewSQLTaskCommentStore(db)
	for i, ref := range []string{"task-pd-00042", uuid, "task-pd-00043"} {
		if err := comments.Append(ctx, map[string]any{"id": fmt.Sprintf("c-%d", i), "task_id": ref, "body": fmt.Sprintf("body %d", i), "author_username": "alice"}); err != nil {
			t.Fatalf("append comment via %q: %v", ref, err)
		}
	}
	byLegacy, err := comments.List(ctx, "task-pd-00042")
	if err != nil || len(byLegacy) != 2 {
		t.Fatalf("comments by legacy id: %d %v", len(byLegacy), err)
	}
	byUUID, err := comments.List(ctx, uuid)
	if err != nil || len(byUUID) != 2 {
		t.Fatalf("comments by uuid: %d %v", len(byUUID), err)
	}
	all, err := comments.List(ctx, "")
	if err != nil || len(all) != 3 {
		t.Fatalf("all comments: %d %v", len(all), err)
	}

	if _, err := db.ExecContext(ctx, `SET enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	defer db.ExecContext(ctx, `RESET enable_seqscan`)
	if _, err := db.ExecContext(ctx, `SET plan_cache_mode = force_generic_plan`); err != nil {
		t.Fatal(err)
	}
	defer db.ExecContext(ctx, `RESET plan_cache_mode`)
	for name, query := range map[string]string{
		"task get":     `SELECT t.legacy_id FROM tasks t WHERE ` + taskRefWhereT + ` LIMIT 1`,
		"task update":  `UPDATE tasks SET updated_at = now() WHERE ` + taskRefWhere,
		"comment list": `SELECT tc.body FROM task_comments tc JOIN tasks t ON t.id = tc.task_id WHERE ` + taskRefWhereT,
		"legacy (反证)":  `SELECT t.legacy_id FROM tasks t WHERE t.legacy_id = $1 OR t.id::text = $1 LIMIT 1`,
	} {
		for _, ref := range []string{"task-pd-00042", uuid} {
			plan := explainText(t, ctx, db, query, ref)
			seq := strings.Contains(plan, "Seq Scan on tasks")
			if name == "legacy (反证)" {
				if !seq {
					t.Fatalf("反证失效:旧写法应当顺序扫描 tasks,EXPLAIN 却是:\n%s", plan)
				}
				continue
			}
			if seq {
				t.Fatalf("%s(%q) still seq-scans tasks:\n%s", name, ref, plan)
			}
		}
	}
}

func TestSlotNotifyStatsBeyondTenThousandRowsPostgres(t *testing.T) {
	db, ctx := openPushdownTempDB(t)
	if _, err := db.ExecContext(ctx, `
INSERT INTO worker_notifications (task_id, kind, source, created_at)
SELECT 'other-' || g, 'slot-start', 'seed', timestamptz '2026-01-01' + g * interval '1 minute'
FROM generate_series(1, 10050) g`); err != nil {
		t.Fatal(err)
	}
	store := NewSQLWorkerNotificationStore(db)
	recent := time.Date(2026, 10, 21, 1, 0, 0, 0, time.UTC)
	for i, kind := range []string{"slot-start", "slot-nag-2", "lead-start"} {
		if err := store.Append(ctx, map[string]any{"task_id": "target-task", "kind": kind, "target": "alice", "source": "test", "at": recent.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Append(ctx, map[string]any{"id": "daily-planner-team-summary-2026-10-21", "legacy_key": "daily-planner-team-summary-2026-10-21", "kind": "daily-planner-team-summary", "target": "system", "date": "2026-10-21", "at": recent.Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}

	legacy, err := store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range legacy {
		if stringFromAny(row["task_id"]) == "target-task" {
			t.Fatal("fixture 应当让旧 List 读不到新记录;否则证明不了修复")
		}
	}

	svc := &Service{notifications: store}
	stats, ok := svc.slotNotifyStatsFor("target-task", "lead-start")
	if !ok || stats.SlotCount != 2 || !stats.HasKind || !stats.LastSlotAt.Equal(recent.Add(time.Minute)) {
		t.Fatalf("stats = %+v ok=%v", stats, ok)
	}
	if !svc.hasSlotNotifyKind("target-task", "slot-start") || svc.hasSlotNotifyKind("target-task", "slot-end") {
		t.Fatal("hasSlotNotifyKind must see the recent rows")
	}
	if none, ok := svc.slotNotifyStatsFor("never-notified", "slot-start"); !ok || none.SlotCount != 0 || none.HasKind || !none.LastSlotAt.IsZero() {
		t.Fatalf("empty stats = %+v", none)
	}
	if !svc.dailyPlannerSummaryAlreadyPosted("2026-10-21") || svc.dailyPlannerSummaryAlreadyPosted("2026-10-22") {
		t.Fatal("daily planner summary dedupe must find today's row beyond the first 10k")
	}

	svc.config.SlotNagInterval = 30 * time.Minute
	task := map[string]any{"id": "target-task", "slot_start": recent.Add(-time.Hour).Format(time.RFC3339), "slot_end": recent.Add(2 * time.Hour).Format(time.RFC3339), "created_at": recent.Add(-3 * time.Hour).Format(time.RFC3339)}
	if action, fire := svc.slotReminderAction(task, recent.Add(5*time.Minute)); fire {
		t.Fatalf("must not re-send right after a nag: %+v", action)
	}
	if action, fire := svc.slotReminderAction(task, recent.Add(40*time.Minute)); !fire || action.Kind != "slot-nag-3" {
		t.Fatalf("nag count must continue from the recorded 2: %+v %v", action, fire)
	}
}
