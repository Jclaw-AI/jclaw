package worker

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestWorkerNotifyCountsScopedPostgres(t *testing.T) {
	db, ctx := openPushdownTempDB(t)
	kinds := []string{"slot-start", " Slot-End ", "stale", "CHASE", "due-soon", "overdue ", "misc", ""}
	base := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `
INSERT INTO worker_notifications (task_id, kind, created_at)
SELECT 'wnc-' || (g % 400), ($1::text[])[1 + (g * 7) % 8], $2::timestamptz + g * interval '1 minute'
FROM generate_series(1, 20000) g`, kinds, base); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO worker_notifications (task_id, kind) VALUES ('', 'slot-start')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE worker_notifications`); err != nil {
		t.Fatal(err)
	}
	oldCounts := func() map[string]workerNotifyCount {
		rows, err := db.QueryContext(ctx, `
SELECT task_id,
       count(*) FILTER (WHERE lower(btrim(kind)) LIKE 'slot-%'),
       count(*) FILTER (WHERE lower(btrim(kind)) IN ('stale', 'chase')),
       count(*) FILTER (WHERE lower(btrim(kind)) IN ('due-soon', 'overdue')),
       count(*),
       max(created_at)::text
FROM worker_notifications
WHERE task_id <> ''
GROUP BY task_id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]workerNotifyCount{}
		for rows.Next() {
			var id string
			var c workerNotifyCount
			if err := rows.Scan(&id, &c.Slot, &c.Stale, &c.Due, &c.Total, &c.LastAt); err != nil {
				t.Fatal(err)
			}
			c.Other = c.Total - c.Slot - c.Stale - c.Due
			out[id] = c
		}
		return out
	}()
	if len(oldCounts) != 400 {
		t.Fatalf("fixture: %d tasks with notifications", len(oldCounts))
	}

	store := NewSQLWorkerNotificationStore(db)
	ids := []string{"wnc-0", "wnc-7", "wnc-7", "wnc-399", "wnc-none", ""}
	for i := 100; i < 150; i++ {
		ids = append(ids, fmt.Sprintf("wnc-%d", i))
	}
	got, err := store.CountsByTask(ctx, ids)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]workerNotifyCount{}
	for _, id := range ids {
		if c, ok := oldCounts[id]; ok {
			want[id] = c
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("scoped counts differ from the full GROUP BY restricted to the same ids:\ngot  %v\nwant %v", got, want)
	}
	if len(got) != 53 {
		t.Fatalf("got %d tasks, want 53 (wnc-none / empty id have no rows)", len(got))
	}

	if _, ok := oldCounts["wnc-200"]; !ok {
		t.Fatal("counter-proof: the old full GROUP BY should include tasks outside the request")
	}
	if _, ok := got["wnc-200"]; ok {
		t.Fatal("scoped counts must not include tasks outside the request")
	}
	if c := got["wnc-7"]; c.Slot+c.Stale+c.Due+c.Other != c.Total || c.Total != 50 {
		t.Fatalf("wnc-7 buckets = %+v", c)
	}
	if empty, err := store.CountsByTask(ctx, nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty id set: %v %v", empty, err)
	}

	rows, err := db.QueryContext(ctx, `EXPLAIN SELECT task_id,
       count(*) FILTER (WHERE lower(btrim(kind)) LIKE 'slot-%'),
       count(*) FILTER (WHERE lower(btrim(kind)) IN ('stale', 'chase')),
       count(*) FILTER (WHERE lower(btrim(kind)) IN ('due-soon', 'overdue')),
       count(*),
       max(created_at)::text
FROM worker_notifications
WHERE task_id = ANY($1::text[])
GROUP BY task_id`, ids)
	if err != nil {
		t.Fatal(err)
	}
	plan := []string{}
	for rows.Next() {
		var line string
		_ = rows.Scan(&line)
		plan = append(plan, line)
	}
	rows.Close()
	text := strings.Join(plan, "\n")
	t.Logf("plan:\n%s", text)
	if strings.Contains(text, "Seq Scan on worker_notifications") || !strings.Contains(text, "Index") {
		t.Fatalf("CountsByTask must use the (task_id, kind, created_at) index:\n%s", text)
	}
}
