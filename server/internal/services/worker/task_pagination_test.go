package worker

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"
)

func TestTaskPageCursorRoundTrip(t *testing.T) {
	want := taskPageCursor{UpdatedAt: time.Date(2026, 7, 13, 8, 30, 0, 123, time.UTC), ID: "task-42"}
	encoded := encodeTaskPageCursor(want)
	got, ok := decodeTaskPageCursor(encoded)
	if !ok || got.ID != want.ID || !got.UpdatedAt.Equal(want.UpdatedAt) {
		t.Fatalf("decodeTaskPageCursor(%q) = %#v, %v; want %#v, true", encoded, got, ok, want)
	}
	if _, ok := decodeTaskPageCursor("not-a-cursor"); ok {
		t.Fatal("decodeTaskPageCursor accepted invalid input")
	}
}

func TestTaskPageUsesIDAsEqualTimestampTieBreaker(t *testing.T) {
	stamp := time.Date(2026, 7, 13, 8, 0, 0, 0, time.UTC)
	records := []TaskRecord{
		{ID: "task-c", UpdatedAt: stamp},
		{ID: "task-b", UpdatedAt: stamp},
		{ID: "task-a", UpdatedAt: stamp},
	}
	first := finishTaskPage(records, 2)
	if !first.HasMore || first.NextCursor == "" || len(first.Records) != 2 {
		t.Fatalf("first page = %#v", first)
	}
	cursor, ok := decodeTaskPageCursor(first.NextCursor)
	if !ok {
		t.Fatalf("invalid next cursor %q", first.NextCursor)
	}
	filter := taskPageFilter{Cursor: cursor, IncludeParents: true}
	if taskRecordMatchesPageFilter(records[0], filter) || taskRecordMatchesPageFilter(records[1], filter) {
		t.Fatal("cursor included a record from the previous page")
	}
	if !taskRecordMatchesPageFilter(records[2], filter) {
		t.Fatal("cursor omitted the next equal-timestamp record")
	}
}

func TestTaskPageFiltersScopeStatusAndDeletedRows(t *testing.T) {
	stamp := time.Date(2026, 7, 13, 8, 0, 0, 0, time.UTC)
	filter := taskPageFilter{Assignee: "alice", Status: "active", IncludeParents: true}
	accepted := TaskRecord{ID: "accepted", Status: "accepted", UpdatedAt: stamp, Metadata: map[string]any{"assignees": []any{"alice"}}}
	if !taskRecordMatchesPageFilter(accepted, filter) {
		t.Fatal("active filter omitted accepted task")
	}
	done := accepted
	done.ID = "done"
	done.Status = "done"
	if taskRecordMatchesPageFilter(done, filter) {
		t.Fatal("active filter included completed task")
	}
	doneAlias := accepted
	doneAlias.ID = "completed"
	doneAlias.Status = "completed"
	if !taskRecordMatchesPageFilter(doneAlias, taskPageFilter{Assignee: "alice", Status: "done", IncludeParents: true}) {
		t.Fatal("done filter omitted completed status alias")
	}
	if !taskRecordMatchesPageFilter(doneAlias, taskPageFilter{Assignee: "alice", Status: "closed", IncludeParents: true}) {
		t.Fatal("closed filter omitted completed task")
	}
	cancelled := accepted
	cancelled.ID = "cancelled"
	cancelled.Status = "cancelled"
	if taskRecordMatchesPageFilter(cancelled, filter) {
		t.Fatal("active filter included cancelled task")
	}
	deleted := accepted
	deleted.ID = "deleted"
	deleted.Metadata = map[string]any{"assignees": []any{"alice"}, "deleted_at": stamp.Format(time.RFC3339)}
	if taskRecordMatchesPageFilter(deleted, filter) {
		t.Fatal("page included soft-deleted task")
	}
}

func TestTaskPageFiltersExplicitTimeRanges(t *testing.T) {
	completedAt := time.Date(2026, 7, 30, 3, 0, 0, 0, time.UTC)
	record := TaskRecord{
		ID: "done-in-range", Status: "done", CreatedAt: completedAt.Add(-48 * time.Hour),
		UpdatedAt: completedAt.Add(time.Hour), CompletedAt: completedAt.Format(time.RFC3339),
		DueAt: completedAt.Add(24 * time.Hour).Format(time.RFC3339), Metadata: map[string]any{"assignees": []any{"alice"}},
	}
	filter := taskPageFilter{
		Status: "done", Assignee: "alice", IncludeParents: true,
		CompletedFrom: completedAt.Add(-time.Hour), CompletedTo: completedAt.Add(time.Hour),
	}
	if !taskRecordMatchesPageFilter(record, filter) {
		t.Fatal("completion range omitted matching completed task")
	}
	filter.CompletedFrom = completedAt.Add(time.Second)
	if taskRecordMatchesPageFilter(record, filter) {
		t.Fatal("completion range included task completed before lower bound")
	}
	filter.CompletedFrom = time.Time{}
	filter.CompletedTo = completedAt
	if taskRecordMatchesPageFilter(record, filter) {
		t.Fatal("completion range included exclusive upper bound")
	}
}

func TestTaskPageScopeKeepsNarrowerAssigneeFilter(t *testing.T) {
	filter := applyTaskPageScope(taskPageFilter{Assignee: "alice"}, "sent", "manager")
	if filter.Creator != "manager" || filter.Assignee != "alice" {
		t.Fatalf("sent scope = %#v, want creator manager and assignee alice", filter)
	}
	filter = applyTaskPageScope(taskPageFilter{Assignee: "alice"}, "involved", "manager")
	if filter.Assignee != "alice" || len(filter.Participants) != 1 || filter.Participants[0] != "manager" {
		t.Fatalf("involved scope = %#v", filter)
	}
}

func TestAggregateTaskMapsKeepsStatsSeparateFromPages(t *testing.T) {
	now := time.Date(2026, 7, 13, 12, 0, 0, 0, time.UTC)
	from := now.Add(-24 * time.Hour)
	tasks := []map[string]any{
		{
			"id": "open", "status": "open", "created_at": from.Add(-24 * time.Hour).Format(time.RFC3339),
			"last_update_at": from.Add(-24 * time.Hour).Format(time.RFC3339), "due_at": now.Add(-time.Hour).Format(time.RFC3339),
			"assignees": []any{"alice"}, "supervision_started_at": now.Add(-2 * time.Hour).Format(time.RFC3339),
		},
		{
			"id": "done", "status": "done", "created_at": from.Add(-time.Hour).Format(time.RFC3339),
			"completed_at": now.Add(-time.Hour).Format(time.RFC3339), "assignees": []any{"alice", "bob"},
		},
		{
			"id": "old-done", "status": "done", "created_at": from.Add(-48 * time.Hour).Format(time.RFC3339),
			"completed_at": from.Add(-24 * time.Hour).Format(time.RFC3339), "assignees": []any{"alice"},
		},
	}
	got := aggregateTaskMaps(tasks, taskStatsFilter{
		Page: taskPageFilter{IncludeParents: true}, From: from, To: now, IncludeOpen: true, Username: "alice", Now: now,
	})
	if got.Total != 2 || got.Open != 1 || got.Done != 1 || got.Overdue != 1 || got.PendingAccept != 1 || got.Supervised != 1 {
		t.Fatalf("aggregate totals = %#v", got)
	}
	if got.AttentionTaskCount != 1 {
		t.Fatalf("attention task count = %d, want 1", got.AttentionTaskCount)
	}
	if len(got.People) != 2 || got.People[0].Username != "alice" || got.People[0].Total != 2 {
		t.Fatalf("people = %#v", got.People)
	}
}

func TestSQLTaskPaginationIntegration(t *testing.T) {
	databaseURL := os.Getenv("JCLAW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the PostgreSQL task pagination integration test")
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	for _, statement := range []string{
		`CREATE TEMP TABLE users (id uuid PRIMARY KEY, username text NOT NULL)`,
		`CREATE TEMP TABLE tasks (
			id uuid PRIMARY KEY,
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
		`INSERT INTO users (id, username) VALUES
			('00000000-0000-0000-0000-000000000001', 'boss'),
			('00000000-0000-0000-0000-000000000002', 'alice'),
			('00000000-0000-0000-0000-000000000003', 'bob')`,
		`INSERT INTO tasks (id, legacy_id, title, status, creator_user_id, assignee_user_id, due_at, completed_at, metadata, created_at, updated_at) VALUES
			('10000000-0000-0000-0000-000000000001', 'task-open', 'Open', 'open', '00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000002', '2026-07-13T08:00:00Z', NULL, '{"assignees":["alice"],"started_at":"2026-07-12T10:00:00Z","supervision_started_at":"2026-07-13T07:00:00Z"}', '2026-07-12T10:00:00Z', '2026-07-13T10:00:00Z'),
			('10000000-0000-0000-0000-000000000002', 'task-done', 'Done', 'done', '00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000003', NULL, '2026-07-13T09:00:00Z', '{"assignees":["bob"]}', '2026-07-13T07:00:00Z', '2026-07-13T09:00:00Z'),
			('10000000-0000-0000-0000-000000000003', 'task-deleted', 'Deleted', 'open', '00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000002', NULL, NULL, '{"assignees":["alice"],"deleted_at":"2026-07-13T09:00:00Z"}', '2026-07-13T06:00:00Z', '2026-07-13T08:00:00Z')`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("postgres setup failed: %v\n%s", err, statement)
		}
	}
	store := NewSQLTaskStore(db)
	page, err := store.ListPage(ctx, taskPageFilter{Limit: 1, IncludeParents: true})
	if err != nil {
		t.Fatalf("ListPage: %v", err)
	}
	if len(page.Records) != 1 || page.Records[0].ID != "task-open" || !page.HasMore || page.NextCursor == "" {
		t.Fatalf("first SQL page = %#v", page)
	}

	for _, tc := range []struct {
		scope []string
		id    string
	}{
		{[]string{"alice"}, "task-open"}, {[]string{"bob"}, "task-done"}, {[]string{}, ""},
	} {
		scoped, err := store.ListPage(ctx, taskPageFilter{Limit: 1, IncludeParents: true, VisibleUsernames: tc.scope})
		if err != nil {
			t.Fatal(err)
		}
		if tc.id == "" {
			if len(scoped.Records) != 0 || scoped.HasMore {
				t.Fatalf("empty scope: %#v", scoped)
			}
		} else if len(scoped.Records) != 1 || scoped.Records[0].ID != tc.id || scoped.HasMore {
			t.Fatalf("scope %v: %#v", tc.scope, scoped)
		}
	}
	stats, err := store.AggregateStats(ctx, taskStatsFilter{
		Page:        taskPageFilter{IncludeParents: true},
		From:        time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC),
		To:          time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC),
		IncludeOpen: true,
		Username:    "alice",
		Now:         time.Date(2026, 7, 13, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("AggregateStats: %v", err)
	}
	if stats.Total != 2 || stats.Open != 1 || stats.Done != 1 || stats.Overdue != 1 || stats.InProgress != 1 || stats.Supervised != 1 || stats.AttentionTaskCount != 1 {
		t.Fatalf("SQL stats = %#v", stats)
	}

	if _, err := db.ExecContext(ctx, `INSERT INTO tasks(id,legacy_id,title,status,creator_user_id,assignee_user_id,created_at,updated_at)
      SELECT gen_random_uuid(),'bulk-'||n,'分页任务 '||n,'open',
        '00000000-0000-0000-0000-000000000001'::uuid,
        '00000000-0000-0000-0000-000000000002'::uuid,
        '2026-07-14T00:00:00Z'::timestamptz,'2026-07-14T00:00:00Z'::timestamptz
      FROM generate_series(1,503) n`); err != nil {
		t.Fatal(err)
	}
	filter := taskPageFilter{Limit: 100, IncludeParents: true, VisibleUsernames: []string{"alice"}}
	seen := map[string]bool{}
	for i := 0; ; i++ {
		if i > 10 {
			t.Fatal("SQL cursor failed to terminate")
		}
		page, err := store.ListPage(ctx, filter)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range page.Records {
			if seen[row.ID] {
				t.Fatalf("duplicate SQL row %s", row.ID)
			}
			seen[row.ID] = true
		}
		if !page.HasMore {
			break
		}
		var valid bool
		filter.Cursor, valid = decodeTaskPageCursor(page.NextCursor)
		if !valid {
			t.Fatal("invalid SQL next cursor")
		}
	}
	if len(seen) != 504 || seen["task-done"] || seen["task-deleted"] {
		t.Fatalf("SQL visible pagination count=%d", len(seen))
	}
}
