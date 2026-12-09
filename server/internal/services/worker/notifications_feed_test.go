package worker

import (
	"context"
	"database/sql"
	"os"
	"testing"
)

func TestFeedCursorRoundTrip(t *testing.T) {
	createdAt := "2026-06-22T12:34:56Z"
	id := "11111111-2222-3333-4444-555555555555"
	cursor := encodeFeedCursor(createdAt, id)
	if cursor == "" {
		t.Fatalf("expected non-empty cursor")
	}
	gotTime, gotID, ok := decodeFeedCursor(cursor)
	if !ok {
		t.Fatalf("decode failed for cursor %q", cursor)
	}
	if gotID != id {
		t.Fatalf("id mismatch: want %q got %q", id, gotID)
	}
	if gotTime.UTC().Format("2006-01-02T15:04:05Z07:00") != createdAt {
		t.Fatalf("time mismatch: want %q got %q", createdAt, gotTime.UTC().Format("2006-01-02T15:04:05Z07:00"))
	}
}

func TestFeedCursorEmptyAndGarbage(t *testing.T) {
	if encodeFeedCursor("", "x") != "" || encodeFeedCursor("x", "") != "" {
		t.Fatalf("empty inputs must yield empty cursor")
	}
	if _, _, ok := decodeFeedCursor(""); ok {
		t.Fatalf("empty cursor must not decode")
	}
	if _, _, ok := decodeFeedCursor("!!!not-base64!!!"); ok {
		t.Fatalf("garbage cursor must not decode")
	}
	if _, _, ok := decodeFeedCursor(encodeFeedCursor("not-a-time", "id")); ok {
		t.Fatalf("bad time component must not decode")
	}
}

func TestFeedTitleKey(t *testing.T) {
	if got := feedTitleKey(feedTaskOverdue); got != "notif.kind.task_overdue.title" {
		t.Fatalf("unexpected title key: %q", got)
	}
}

func TestFeedInsertDedupeReturnsInsertedOnce(t *testing.T) {
	databaseURL := os.Getenv("JCLAW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the notifications feed dedupe test")
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `CREATE TEMP TABLE notifications (
		id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
		recipient text NOT NULL, kind text NOT NULL, title text NOT NULL DEFAULT '',
		body text NOT NULL DEFAULT '', ref_type text NOT NULL DEFAULT '', ref_id text NOT NULL DEFAULT '',
		actor text NOT NULL DEFAULT '', payload jsonb NOT NULL DEFAULT '{}'::jsonb,
		dedupe_key text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), read_at timestamptz)`); err != nil {
		t.Fatalf("create temp table: %v", err)
	}
	if _, err := db.ExecContext(ctx, `CREATE UNIQUE INDEX ON notifications (dedupe_key) WHERE dedupe_key <> ''`); err != nil {
		t.Fatalf("create unique index: %v", err)
	}
	store := NewSQLNotificationFeedStore(db)
	n := FeedNotification{Recipients: []string{"tanaka"}, Kind: feedPlanOverload, Title: feedTitleKey(feedPlanOverload),
		DedupeKey: "plan_overload:tanaka:2026-07-16"}

	first, err := store.Insert(ctx, n)
	if err != nil || len(first) != 1 || first[0] != "tanaka" {
		t.Fatalf("first insert = %v, err=%v; want [tanaka]", first, err)
	}
	second, err := store.Insert(ctx, n)
	if err != nil || len(second) != 0 {
		t.Fatalf("second insert (dedupe hit) = %v, err=%v; want [] (no push)", second, err)
	}

	third, err := store.Insert(ctx, FeedNotification{Recipients: []string{"tanaka"}, Kind: feedTaskComment})
	if err != nil || len(third) != 1 {
		t.Fatalf("no-dedupe insert = %v, err=%v; want [tanaka]", third, err)
	}
}
