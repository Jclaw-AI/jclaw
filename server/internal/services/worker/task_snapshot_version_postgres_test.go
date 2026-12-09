package worker

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTaskSnapshotVersionDeltaPostgres(t *testing.T) {
	db, ctx := openPushdownTempDB(t)
	seedPushdownTasks(t, ctx, db, 1500)
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	svc := &Service{db: db, tasks: newGenerationTaskStore(NewSQLTaskStore(db))}

	type counters struct{ full, delta, reuse uint64 }
	read := func() counters {
		svc.snapMu.Lock()
		defer svc.snapMu.Unlock()
		return counters{svc.snap.fullBuilds, svc.snap.deltaMerges, svc.snap.reuses}
	}

	expire := func() {
		svc.snapMu.Lock()
		svc.snap.checked = time.Time{}
		svc.snapMu.Unlock()
	}
	ids := func(rows []map[string]any) string {
		out := make([]string, len(rows))
		for i, row := range rows {
			out[i] = stringFromAny(row["id"])
		}
		return strings.Join(out, ",")
	}
	equalFull := func(label string, got []map[string]any) bool {
		t.Helper()
		want, err := svc.legacyTaskSnapshotUncached()
		if err != nil {
			t.Fatal(err)
		}
		if ids(got) != ids(want) {
			return false
		}
		return reflect.DeepEqual(jsonRoundTrip(t, got), jsonRoundTrip(t, want))
	}
	step := func(label string, want string) []map[string]any {
		t.Helper()
		expire()
		before := read()
		got, seq, err := svc.legacyTaskSnapshotWithSeq()
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		after := read()
		path := "?"
		switch {
		case after.full > before.full:
			path = "full"
		case after.delta > before.delta:
			path = "delta"
		case after.reuse > before.reuse:
			path = "reuse"
		}
		if path != want {
			t.Fatalf("%s: path = %s, want %s", label, path, want)
		}
		if !equalFull(label, got) {
			t.Fatalf("%s: snapshot differs from a full re-read", label)
		}
		t.Logf("%-38s path=%-5s seq=%d rows=%d", label, path, seq, len(got))
		return got
	}

	first := step("initial", "full")
	if len(first) != 1500 {
		t.Fatalf("rows = %d", len(first))
	}

	step("no change", "reuse")
	_, seqA, _ := svc.legacyTaskSnapshotWithSeq()

	var target string
	if err := db.QueryRowContext(ctx, `SELECT t.legacy_id FROM tasks t JOIN users u ON u.id = t.assignee_user_id WHERE u.username = 'bob' ORDER BY t.legacy_id LIMIT 1`).Scan(&target); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.tasks.Update(ctx, target, map[string]any{"title": "renamed in process"}); err != nil {
		t.Fatal(err)
	}
	got := step("in-process update", "delta")
	if _, seqB, _ := svc.legacyTaskSnapshotWithSeq(); seqB == seqA {
		t.Fatal("content changed but seq did not")
	}
	found := false
	for _, row := range got {
		if stringFromAny(row["id"]) == target {
			found = stringFromAny(row["message"]) == "renamed in process"
		}
	}
	if !found {
		t.Fatal("in-process write not visible")
	}

	exec(`UPDATE tasks SET status = 'done', completed_at = now(), metadata = metadata || '{"x":1}'::jsonb, updated_at = now() WHERE legacy_id IN ('task-pd-00001', 'task-pd-01499')`)
	step("external update", "delta")

	exec(`INSERT INTO tasks (legacy_id, title, status, metadata, created_at, updated_at) VALUES ('tsv-new-1', 'new', 'open', '{}', now(), now())`)
	step("external insert", "delta")
	exec(`INSERT INTO tasks (legacy_id, title, status, metadata, created_at, updated_at)
		SELECT 'tsv-batch-' || g, 'batch', 'open', '{"plan_kind":"goal"}', now(), now() FROM generate_series(1, 3) g`)
	step("external batch insert (tied created_at)", "delta")

	exec(`DELETE FROM tasks WHERE legacy_id = 'task-pd-00100'`)
	got = step("external delete", "full")
	if strings.Contains(","+ids(got)+",", ",task-pd-00100,") {
		t.Fatal("deleted task still in snapshot")
	}

	exec(`UPDATE tasks SET title = 'backdated', updated_at = '2026-01-02T00:00:00Z' WHERE legacy_id = 'task-pd-00200'`)
	step("backdated updated_at", "full")

	exec(`INSERT INTO tasks (legacy_id, title, status, metadata, created_at, updated_at)
		SELECT 'tsv-tie', 'tie', 'open', '{}', created_at, now() FROM tasks WHERE legacy_id = 'task-pd-00300'`)
	step("insert tied with existing created_at", "full")

	exec(`UPDATE users SET username = 'alice2' WHERE username = 'alice'`)
	got = step("user rename", "full")
	if !strings.Contains(fmt.Sprint(jsonRoundTrip(t, got)), "alice2") {
		t.Fatal("renamed user not in snapshot")
	}

	svc.snapMu.Lock()
	svc.snap.day = "2000-01-01"
	svc.snapMu.Unlock()
	step("JST day rollover", "full")

	_, s1, _ := svc.legacyTaskSnapshotWithSeq()
	exec(`UPDATE tasks SET title = 'within ttl', updated_at = now() WHERE legacy_id = 'task-pd-00400'`)
	_, s2, _ := svc.legacyTaskSnapshotWithSeq()
	if s1 != s2 {
		t.Fatal("within the 3s TTL the snapshot must not be re-checked")
	}
	step("after ttl", "delta")

	exec(`UPDATE tasks SET title = 'silent write' WHERE legacy_id = 'task-pd-00500'`)
	expire()
	stale, _, err := svc.legacyTaskSnapshotWithSeq()
	if err != nil {
		t.Fatal(err)
	}
	if equalFull("silent", stale) {
		t.Fatal("counter-proof failed: a write that bypasses updated_at should not be visible before the max-age rebuild")
	}

	svc.snapMu.Lock()
	svc.snap.built = time.Now().Add(-taskSnapshotFullRebuildMaxAge - time.Second)
	svc.snapMu.Unlock()
	step("max-age rebuild", "full")

	fp, _, err := svc.taskSnapshotVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	svc.snapMu.Lock()
	cached := svc.snap.fp
	svc.snapMu.Unlock()
	if fp != cached {
		t.Fatalf("SQL fingerprint %+v != Go fingerprint %+v", fp, cached)
	}
}

func TestTaskSnapshotRowHashMatchesSQL(t *testing.T) {
	db, ctx := openPushdownTempDB(t)
	for _, c := range []struct {
		id string
		at time.Time
	}{
		{"task-1", time.Date(2026, 10, 22, 1, 2, 3, 456789000, time.UTC)},
		{"含中文-id", time.Date(2020, 1, 1, 0, 0, 0, 0, time.FixedZone("JST", 9*3600))},
		{"x", time.Date(1999, 12, 31, 23, 59, 59, 1000, time.UTC)},
	} {
		var sqlHash int64
		if err := db.QueryRowContext(ctx, `SELECT ('x' || substr(md5(btrim($1::text) || '@' || (extract(epoch FROM $2::timestamptz) * 1000000)::bigint::text), 1, 12))::bit(48)::bigint`, c.id, c.at).Scan(&sqlHash); err != nil {
			t.Fatal(err)
		}
		if got := taskSnapshotRowHash(c.id, c.at); got != uint64(sqlHash) {
			t.Fatalf("%s: go %d sql %d", c.id, got, sqlHash)
		}
	}
}
