package worker

import (
	"context"
	"database/sql"
	"github.com/getkin/kin-openapi/openapi3"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestAgentNotificationReadContract(t *testing.T) {
	raw, err := workerAgentCatalog.OpenAPI()
	if err != nil {
		t.Fatal(err)
	}
	doc, err := openapi3.NewLoader().LoadFromData(raw)
	if err != nil {
		t.Fatal(err)
	}
	path := doc.Paths.Value("/api/notifications/agent-read")
	if path == nil || path.Post == nil {
		t.Fatal("controlled notification read action missing")
	}
	op := path.Post
	if op.OperationID != "mark_my_notifications_read" || op.Extensions["x-jclaw-required-permission"] != "worker.tasks" {
		t.Fatalf("operation=%+v", op)
	}
	schema := op.RequestBody.Value.Content["application/json"].Schema.Value
	if len(schema.Properties) != 1 || schema.Properties["ids"] == nil || !containsString(schema.Required, "ids") {
		t.Fatalf("unexpected body %+v", schema)
	}
	if op.Extensions["x-jclaw-action"].(map[string]any)["confirmation_policy"] != "always" {
		t.Fatal("confirmation required")
	}
}

func TestAgentNotificationReadRejectsUnavailableAndInvalidInputs(t *testing.T) {
	s := newTaskStatsACLTestService(t)
	for _, tc := range []struct {
		body, user string
		status     int
	}{
		{`{"ids":["11111111-1111-1111-1111-111111111111"]}`, "", 401},
		{`{"ids":["11111111-1111-1111-1111-111111111111"]}`, "alice", 503},
		{`{"ids":[]}`, "alice", 400},
		{`{"ids":["not-a-uuid"]}`, "alice", 400},
		{`{"ids":["11111111-1111-1111-1111-111111111111"],"username":"bob"}`, "alice", 400},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/notifications/agent-read", strings.NewReader(tc.body))
		if tc.user != "" {
			addWorkerWebSession(t, req, tc.user, "")
		}
		res := httptest.NewRecorder()
		s.Routes().ServeHTTP(res, req)
		if res.Code != tc.status {
			t.Errorf("body=%s user=%s status=%d want=%d response=%s", tc.body, tc.user, res.Code, tc.status, res.Body.String())
		}
	}
}

func TestNotificationReadSQLPreservesOwnershipAndReplay(t *testing.T) {
	dsn := os.Getenv("JCLAW_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	_, err = db.ExecContext(ctx, `CREATE TEMP TABLE notifications (id uuid PRIMARY KEY,recipient text NOT NULL,read_at timestamptz)`)
	if err != nil {
		t.Fatal(err)
	}
	a := "11111111-1111-1111-1111-111111111111"
	b := "22222222-2222-2222-2222-222222222222"
	c := "33333333-3333-3333-3333-333333333333"
	if _, err = db.ExecContext(ctx, `INSERT INTO notifications VALUES ($1,'alice',NULL),($2,'bob',NULL)`, a, b); err != nil {
		t.Fatal(err)
	}
	store := NewSQLNotificationFeedStore(db)
	n, err := store.MarkRead(ctx, "alice", []string{a, b})
	if err != nil || n != 1 {
		t.Fatalf("first=%d %v", n, err)
	}
	var before, after string
	if err = db.QueryRowContext(ctx, `SELECT read_at::text FROM notifications WHERE id=$1`, a).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO notifications VALUES ($1,'alice',NULL)`, c); err != nil {
		t.Fatal(err)
	}
	n, err = store.MarkRead(ctx, "alice", []string{a, b})
	if err != nil || n != 0 {
		t.Fatalf("replay=%d %v", n, err)
	}
	if err = db.QueryRowContext(ctx, `SELECT read_at::text FROM notifications WHERE id=$1`, a).Scan(&after); err != nil {
		t.Fatal(err)
	}
	var unread int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM notifications WHERE read_at IS NULL`).Scan(&unread); err != nil {
		t.Fatal(err)
	}
	if before != after || unread != 2 {
		t.Fatalf("replay timestamp=%s/%s unread=%d", before, after, unread)
	}
}
