package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func openPushdownTempDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	databaseURL := os.Getenv("JCLAW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the PostgreSQL task query pushdown tests")
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	for _, statement := range []string{
		`CREATE TEMP TABLE users (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), username text NOT NULL UNIQUE, display_name text NOT NULL DEFAULT '', status text NOT NULL DEFAULT 'active', source text NOT NULL DEFAULT '', updated_at timestamptz NOT NULL DEFAULT now())`,
		`CREATE TEMP TABLE tasks (
			id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
			legacy_id text UNIQUE,
			title text NOT NULL,
			description text NOT NULL DEFAULT '',
			status text NOT NULL,
			priority text NOT NULL DEFAULT 'normal',
			creator_user_id uuid,
			assignee_user_id uuid,
			due_at timestamptz,
			completed_at timestamptz,
			metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL
		)`,

		`CREATE INDEX ON tasks ((btrim(metadata->>'plan_date'))) WHERE COALESCE(metadata->>'plan_kind', '') <> ''`,
		`CREATE INDEX ON tasks ((btrim(metadata->>'week_of'))) WHERE COALESCE(metadata->>'plan_kind', '') <> ''`,
		`CREATE TEMP TABLE task_comments (
			id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
			legacy_id text,
			task_id uuid NOT NULL,
			author_user_id uuid,
			body text NOT NULL,
			source_post_id text NOT NULL DEFAULT '',
			metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
			created_at timestamptz NOT NULL DEFAULT now(),
			updated_at timestamptz NOT NULL DEFAULT now()
		)`,
		`CREATE INDEX ON task_comments (task_id, created_at)`,
		`CREATE UNIQUE INDEX ON task_comments (legacy_id) WHERE legacy_id IS NOT NULL AND legacy_id <> ''`,
		`CREATE TEMP TABLE call_sessions (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), legacy_call_id text UNIQUE, room_name text NOT NULL, created_at timestamptz NOT NULL DEFAULT now())`,
		`CREATE TEMP TABLE worker_notifications (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), task_id text NOT NULL DEFAULT '', kind text NOT NULL DEFAULT '', source text NOT NULL DEFAULT '', legacy_key text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now())`,
		`CREATE INDEX ON worker_notifications (task_id, kind, created_at DESC)`,
		`CREATE UNIQUE INDEX ON worker_notifications (legacy_key) WHERE legacy_key <> ''`,
		`CREATE TEMP TABLE worker_notification_targets (notification_id uuid NOT NULL, ordinal int NOT NULL, target text NOT NULL, PRIMARY KEY (notification_id, ordinal))`,
		`CREATE TEMP TABLE worker_notification_attributes (notification_id uuid NOT NULL, attr_key text NOT NULL, attr_value text NOT NULL, PRIMARY KEY (notification_id, attr_key))`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("postgres setup failed: %v\n%s", err, statement)
		}
	}
	return db, ctx
}

func seedPushdownTasks(t *testing.T, ctx context.Context, db *sql.DB, n int) {
	t.Helper()
	rng := rand.New(rand.NewSource(20261021))
	users := []string{"alice", "bob", "carol", "Mixed"}
	for _, u := range users {
		if _, err := db.ExecContext(ctx, `INSERT INTO users (username, display_name) VALUES ($1, $1)`, u); err != nil {
			t.Fatal(err)
		}
	}
	statuses := []string{"open", "open", "in_progress", "accepted", "done", "done", "cancelled", "declined"}
	planStatuses := []string{"approved", "approved", "plan_pending", "draft", "returned", ""}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		meta := map[string]any{}

		planShare := 60
		if i < n/3 {
			planShare = 90
		}
		day := base.AddDate(0, 0, 250+rng.Intn(70))
		if rng.Intn(100) < planShare {
			meta["plan_kind"] = []string{"goal", "routine", "  "}[rng.Intn(3)]
			meta["plan_status"] = planStatuses[rng.Intn(len(planStatuses))]
			switch rng.Intn(10) {
			case 0:
				meta["plan_date"] = " " + day.Format("2006-01-02") + " "
			case 1:
				meta["plan_date"] = "TBD"
			case 2:
				meta["plan_date"] = "2026-02-30"
			case 3:

			default:
				meta["plan_date"] = day.Format("2006-01-02")
			}
			switch rng.Intn(8) {
			case 0:
				meta["week_of"] = day.Format("2006-01-02")
			case 1:
				meta["week_of"] = " " + isoWeekOf(day) + " "
			case 2:
				meta["week_of"] = isoWeekOf(day.AddDate(0, 0, 7))
			case 3:
			default:
				meta["week_of"] = isoWeekOf(day)
			}
			if rng.Intn(5) == 0 {
				meta["pool_origin"] = fmt.Sprintf("pool-%d", i)
			}
			if rng.Intn(9) == 0 {
				meta["recur_template_id"] = fmt.Sprintf("tpl-%d", rng.Intn(4))
			}
		}
		owner := users[rng.Intn(len(users))]
		var assignee any
		switch rng.Intn(4) {
		case 0:
			meta["assignees"] = []string{" " + strings.ToUpper(owner) + " ", "carol"}
		case 1:
			meta["assignees"] = []string{owner}
			assignee = owner
		default:
			assignee = owner
		}
		desc := ""
		if rng.Intn(10) == 0 {
			desc = "来源：会议纪要"
		}
		status := statuses[rng.Intn(len(statuses))]
		created := base.Add(time.Duration(i) * 7 * time.Minute)
		var completed any
		if status == "done" {
			completed = created.Add(time.Duration(rng.Intn(400)) * time.Hour)
		}
		var due any
		if rng.Intn(3) == 0 {
			due = created.Add(time.Duration(rng.Intn(900)) * time.Hour)
		}
		if rng.Intn(15) == 0 {
			meta["parent_id"] = fmt.Sprintf("task-pd-%05d", rng.Intn(n))
		}
		if rng.Intn(40) == 0 {
			meta["is_project"] = true
		}
		creator := "alice"
		switch rng.Intn(12) {
		case 0:
			creator = ""
		case 1:
			meta["created_by"] = []string{"Bob", " carol", "mixed"}[rng.Intn(3)]
		}
		if rng.Intn(25) == 0 {
			meta["pending_request"] = map[string]any{"status": "pending"}
		}
		body, _ := json.Marshal(meta)
		if _, err := tx.ExecContext(ctx, `
INSERT INTO tasks (legacy_id, title, description, status, assignee_user_id, creator_user_id, due_at, completed_at, metadata, created_at, updated_at)
VALUES ($1, $2, $3, $4, (SELECT id FROM users WHERE username = $5), (SELECT id FROM users WHERE username = $11), $6, $7, $8::jsonb, $9, $10)`,
			fmt.Sprintf("task-pd-%05d", i), fmt.Sprintf("t%d", i), desc, status, assignee, due, completed, string(body), created, created.Add(time.Duration(rng.Intn(5000))*time.Minute), creator); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE tasks`); err != nil {
		t.Fatal(err)
	}
}

func recordIDs(recs []TaskRecord) []string {
	out := make([]string, 0, len(recs))
	for _, r := range recs {
		out = append(out, r.ID)
	}
	return out
}

func sortedIDs(recs []TaskRecord) []string {
	ids := recordIDs(recs)
	sort.Strings(ids)
	return ids
}

func TestPlanItemsPushdownMatchesFullScanPostgres(t *testing.T) {
	db, ctx := openPushdownTempDB(t)
	seedPushdownTasks(t, ctx, db, 3600)
	store := NewSQLTaskStore(db)
	svc := &Service{tasks: store}

	full, err := store.List(ctx, TaskFilter{Limit: 5000})
	if err != nil || len(full) != 3600 {
		t.Fatalf("full list: %v %d", err, len(full))
	}
	truncated, err := store.List(ctx, TaskFilter{Limit: 3000})
	if err != nil {
		t.Fatal(err)
	}

	weeks := []string{"", "2026-W38", "2026-W40", "2026-W41", "2026-W44", "2026-10-05", "garbage-week"}
	users := []string{"", "alice", "bob", "mixed", "carol", "nobody"}
	recoveredAny := false
	for _, week := range weeks {
		for _, user := range users {
			for _, includeCancelled := range []bool{false, true} {
				want := filterPlanItemsForWeek(full, user, week, includeCancelled)
				got, err := svc.planItemsForUserWeekEx(ctx, user, week, includeCancelled)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(recordIDs(got), recordIDs(want)) {
					t.Fatalf("week=%q user=%q cancelled=%v: pushdown %d items != full scan %d items", week, user, includeCancelled, len(got), len(want))
				}
				if old := filterPlanItemsForWeek(truncated, user, week, includeCancelled); len(old) < len(want) {
					recoveredAny = true
				}

				viaWeek, err := svc.planWeekReadItems(ctx, user, week, includeCancelled)
				if err != nil || !reflect.DeepEqual(recordIDs(viaWeek), recordIDs(want)) {
					t.Fatalf("planWeekReadItems week=%q user=%q: %v %d != %d", week, user, err, len(viaWeek), len(want))
				}
			}
		}
	}
	if !recoveredAny {
		t.Fatal("fixture 应当复现 List(3000) 截断漏掉老计划项;否则这条对拍证明不了修复")
	}

	allPlans := filterPlanItemsForWeek(full, "", "", false)

	pending, err := svc.planItemsNarrowed(ctx, "t", "", "", false, planPendingOnly)
	if err != nil {
		t.Fatal(err)
	}
	wantPending := []TaskRecord{}
	for _, r := range allPlans {
		if stringFromAny(r.Metadata["plan_status"]) == "plan_pending" {
			wantPending = append(wantPending, r)
		}
	}
	if !reflect.DeepEqual(sortedIDs(pending), sortedIDs(wantPending)) || len(wantPending) == 0 {
		t.Fatalf("pending plans: pushdown %d != full %d", len(pending), len(wantPending))
	}

	pool, err := svc.planItemsNarrowed(ctx, "t", "", "", false, func(q *TaskQuery) { q.PoolCandidates = true })
	if err != nil {
		t.Fatal(err)
	}
	gotPool, wantPool := []TaskRecord{}, []TaskRecord{}
	for _, r := range pool {
		if poolRelevantItem(r) {
			gotPool = append(gotPool, r)
		}
	}
	for _, r := range allPlans {
		if poolRelevantItem(r) {
			wantPool = append(wantPool, r)
		}
	}
	if !reflect.DeepEqual(sortedIDs(gotPool), sortedIDs(wantPool)) || len(wantPool) == 0 {
		t.Fatalf("pool: pushdown %d != full %d", len(gotPool), len(wantPool))
	}

	for _, user := range []string{"alice", "mixed", ""} {
		for _, date := range []string{"2026-10-05", "2026-10-21", "2026-09-30"} {
			got, err := svc.planItemsNarrowed(ctx, "t", user, "", false, func(q *TaskQuery) { q.PlanDateFrom, q.PlanDateTo = date, date })
			if err != nil {
				t.Fatal(err)
			}
			gotDay, wantDay := []TaskRecord{}, []TaskRecord{}
			for _, r := range got {
				if stringFromAny(r.Metadata["plan_date"]) == date {
					gotDay = append(gotDay, r)
				}
			}
			for _, r := range filterPlanItemsForWeek(full, user, "", false) {
				if stringFromAny(r.Metadata["plan_date"]) == date {
					wantDay = append(wantDay, r)
				}
			}
			if !reflect.DeepEqual(recordIDs(gotDay), recordIDs(wantDay)) {
				t.Fatalf("day user=%q date=%s: %d != %d", user, date, len(gotDay), len(wantDay))
			}
		}
		now := time.Date(2026, 10, 21, 3, 0, 0, 0, time.UTC)
		around, err := svc.planItemsNarrowed(ctx, "t", user, "", false, planDateAround(now))
		if err != nil {
			t.Fatal(err)
		}
		for _, loc := range []string{"Asia/Tokyo", "Asia/Shanghai", "America/Los_Angeles"} {
			zone, _ := time.LoadLocation(loc)
			today := now.In(zone).Format("2006-01-02")
			if a, b := planTimelineItemsForDay(around, user, today), planTimelineItemsForDay(allPlans, user, today); len(a) != len(b) || len(planTimelineAnchorsForDay(around, user, today, zone)) != len(planTimelineAnchorsForDay(allPlans, user, today, zone)) {
				t.Fatalf("timeline %s user=%q: %d != %d", loc, user, len(a), len(b))
			}
		}
	}
}

func TestTaskQuerySQLMatchesGoFallbackPostgres(t *testing.T) {
	db, ctx := openPushdownTempDB(t)
	seedPushdownTasks(t, ctx, db, 1500)
	store := NewSQLTaskStore(db)
	full, err := store.List(ctx, TaskFilter{Limit: 5000})
	if err != nil {
		t.Fatal(err)
	}
	queries := []TaskQuery{
		{},
		{PlanOnly: true},
		{Statuses: []string{"open", "in_progress", "accepted"}, Owners: []string{"alice"}},
		{ExcludeStatuses: []string{"cancelled"}, PlanWeek: "2026-W41", Owners: []string{"MIXED"}},
		{PlanWeek: "garbage-week"},
		{PlanDateFrom: "2026-10-01", PlanDateTo: "2026-10-07"},
		{MetadataEquals: map[string]string{"recur_template_id": "tpl-1"}},
		{MetadataEquals: map[string]string{"recur_template_id": "tpl-2"}, Statuses: []string{"open"}},
		{PoolCandidates: true, PlanOnly: true},
		{CreatedFrom: time.Date(2026, 1, 6, 0, 0, 0, 0, time.UTC)},
		{Limit: 7},
	}
	for i, q := range queries {
		got, err := store.Query(ctx, q)
		if err != nil {
			t.Fatalf("query %d: %v", i, err)
		}
		want := filterTaskRecordsByQuery(full, q)
		if !reflect.DeepEqual(recordIDs(got.Records), recordIDs(want.Records)) || got.Truncated != want.Truncated {
			t.Fatalf("query %d %+v: sql %d (trunc=%v) != go %d (trunc=%v)", i, q, len(got.Records), got.Truncated, len(want.Records), want.Truncated)
		}
	}
	if res, _ := store.Query(ctx, TaskQuery{Limit: 7}); !res.Truncated || len(res.Records) != 7 {
		t.Fatalf("over-cap query must report truncation explicitly: %+v", res.Truncated)
	}
}

func TestPlanWeekPushdownUsesPlanIndexesPostgres(t *testing.T) {
	db, ctx := openPushdownTempDB(t)
	seedPushdownTasks(t, ctx, db, 1200)
	if _, err := db.ExecContext(ctx, `SET enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	defer db.ExecContext(ctx, `RESET enable_seqscan`)
	for _, q := range []TaskQuery{
		{PlanOnly: true, PlanWeek: "2026-W41"},
		{PlanOnly: true, PlanWeek: "2026-W41", Owners: []string{"alice"}, ExcludeStatuses: []string{"cancelled"}},
		{PlanOnly: true, PlanDateFrom: "2026-10-20", PlanDateTo: "2026-10-22"},
	} {
		where, args := taskQuerySQL(q)
		plan := explainText(t, ctx, db, `SELECT t.legacy_id FROM tasks t LEFT JOIN users assignee ON assignee.id = t.assignee_user_id `+where, args...)
		if strings.Contains(plan, "Seq Scan on tasks") || !strings.Contains(plan, "tasks_btrim") {
			t.Fatalf("query %+v should use the plan expression indexes:\n%s", q, plan)
		}
	}
}

func explainText(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN "+query, args...)
	if err != nil {
		t.Fatalf("explain: %v\n%s", err, query)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}
