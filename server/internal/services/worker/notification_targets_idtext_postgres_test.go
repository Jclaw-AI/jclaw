package worker

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestWorkerNotificationTargetsUUIDLookupMatchesLegacyPostgres(t *testing.T) {
	db, ctx := openPushdownTempDB(t)
	if _, err := db.ExecContext(ctx, `
INSERT INTO worker_notifications (id, task_id, kind, source)
SELECT gen_random_uuid(), 'task-' || g, 'assigned', 'test' FROM generate_series(1, 1500) g`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO worker_notification_targets (notification_id, ordinal, target)
SELECT n.id, o, 'user' || o || '-' || n.task_id FROM worker_notifications n CROSS JOIN generate_series(0, 1) o`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO worker_notification_attributes (notification_id, attr_key, attr_value)
SELECT n.id, k, k || ':' || n.task_id FROM worker_notifications n CROSS JOIN (VALUES ('channel'), ('title')) AS a(k)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE worker_notifications; ANALYZE worker_notification_targets; ANALYZE worker_notification_attributes`); err != nil {
		t.Fatal(err)
	}
	var ids []string
	rows, err := db.QueryContext(ctx, `SELECT id::text FROM worker_notifications ORDER BY task_id LIMIT 40`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()

	inputs := [][]string{
		ids,
		ids[:1],
		append([]string{strings.ToUpper(ids[0]), "00000000-0000-0000-0000-000000000000", "garbage", " " + ids[1]}, ids[2:5]...),
		{ids[3], ids[3]},
		{"not-a-uuid"},
	}
	store := NewSQLWorkerNotificationStore(db)
	legacyTargets := func(in []string) map[string][]string {
		out := map[string][]string{}
		rows, err := db.QueryContext(ctx, `
SELECT notification_id::text, target
FROM worker_notification_targets
WHERE notification_id::text = ANY(string_to_array($1, ','))
ORDER BY notification_id, ordinal`, strings.Join(in, ","))
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var id, target string
			if err := rows.Scan(&id, &target); err != nil {
				t.Fatal(err)
			}
			out[id] = append(out[id], target)
		}
		return out
	}
	legacyAttrs := func(in []string) map[string]map[string]any {
		out := map[string]map[string]any{}
		rows, err := db.QueryContext(ctx, `
SELECT notification_id::text, attr_key, attr_value
FROM worker_notification_attributes
WHERE notification_id::text = ANY(string_to_array($1, ','))
ORDER BY notification_id, attr_key`, strings.Join(in, ","))
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var id, key, value string
			if err := rows.Scan(&id, &key, &value); err != nil {
				t.Fatal(err)
			}
			if out[id] == nil {
				out[id] = map[string]any{}
			}
			out[id][key] = value
		}
		return out
	}
	for i, in := range inputs {
		gotTargets, err := store.listTargets(ctx, in)
		if err != nil {
			t.Fatalf("listTargets #%d: %v", i, err)
		}
		if want := legacyTargets(in); !reflect.DeepEqual(gotTargets, want) {
			t.Fatalf("listTargets #%d differs from legacy SQL:\n got %v\nwant %v", i, gotTargets, want)
		}
		gotAttrs, err := store.listAttributes(ctx, in)
		if err != nil {
			t.Fatalf("listAttributes #%d: %v", i, err)
		}
		wantAttrs := legacyAttrs(in)
		if len(gotAttrs) != len(wantAttrs) {
			t.Fatalf("listAttributes #%d: %d ids vs legacy %d", i, len(gotAttrs), len(wantAttrs))
		}
		for id, attrs := range wantAttrs {
			if fmt.Sprint(gotAttrs[id]) != fmt.Sprint(attrs) {
				t.Fatalf("listAttributes #%d id %s: got %v want %v", i, id, gotAttrs[id], attrs)
			}
		}
	}
	if got := len(legacyTargets(ids)); got != len(ids) {
		t.Fatalf("corpus sanity: legacy found %d of %d ids", got, len(ids))
	}

	for _, s := range []string{`SET enable_seqscan = off`, `SET plan_cache_mode = force_generic_plan`} {
		if _, err := db.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	defer db.ExecContext(ctx, `RESET ALL`)
	csv := strings.Join(ids[:5], ",")
	newPlan := explainText(t, ctx, db, `SELECT target FROM worker_notification_targets WHERE `+workerNotificationIDsIn+` ORDER BY notification_id, ordinal`, csv)
	if strings.Contains(newPlan, "Seq Scan on worker_notification_targets") || !strings.Contains(newPlan, "Index Cond: (notification_id = ANY") {
		t.Fatalf("new lookup must probe the primary key by notification_id:\n%s", newPlan)
	}
	oldPlan := explainText(t, ctx, db, `SELECT target FROM worker_notification_targets WHERE notification_id::text = ANY(string_to_array($1, ',')) ORDER BY notification_id, ordinal`, csv)

	if strings.Contains(oldPlan, "Index Cond: (notification_id") || !strings.Contains(oldPlan, "(notification_id)::text = ANY") {
		t.Fatalf("反证失效:旧写法不应能按 notification_id 探索引:\n%s", oldPlan)
	}
}
