package call

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestRecordingStateRowLevelPostgres(t *testing.T) {
	raw := os.Getenv("JCLAW_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL for isolated PostgreSQL test")
	}
	admin, err := sql.Open("pgx", raw)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := "rec_rowlevel_test_" + strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "_")
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`)
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if _, err := db.Exec(`CREATE TABLE call_recording_sessions (
		session_id text PRIMARY KEY,
		payload    jsonb NOT NULL,
		updated_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		t.Fatal(err)
	}

	const history = 3000
	if _, err := db.Exec(`INSERT INTO call_recording_sessions (session_id, payload)
		SELECT 'pwa-old-' || g, jsonb_build_object('sessionId','pwa-old-' || g,'mode','pwa-call','status','completed',
			'roomName','jclaw-old-' || g,'transcript', repeat('x', 2000))
		FROM generate_series(1, $1) g`, history); err != nil {
		t.Fatal(err)
	}
	svc := &Service{db: db}
	ctx := context.Background()

	room := "jclaw-chan-new-room"
	started := time.Now()
	registered, err := svc.ensurePwaRecordingRegistered(ctx, map[string]any{"roomName": room, "channelId": "chan", "callSessionId": "sess-new"}, callBridgeAuth{Username: "qacall3"})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	registerCost := time.Since(started)
	again, err := svc.ensurePwaRecordingRegistered(ctx, map[string]any{"roomName": room, "channelId": "chan"}, callBridgeAuth{Username: "qacall2"})
	if err != nil || again.SessionID != registered.SessionID || again.RequesterUsername != "qacall3" {
		t.Fatalf("second register must return the existing session: %+v %v", again, err)
	}
	patched, err := svc.patchRecordingSession(registered.SessionID, map[string]any{"status": "recording"})
	if err != nil || patched.Status != "recording" || patched.RoomName != room {
		t.Fatalf("patch: %+v %v", patched, err)
	}
	if _, err := svc.patchRecordingSession("missing", map[string]any{"status": "recording"}); err == nil {
		t.Fatal("patching a missing session must fail")
	}
	byID, found, err := svc.findRecordingByID(registered.SessionID)
	if err != nil || !found || byID.Status != "recording" {
		t.Fatalf("by id: %+v %v %v", byID, found, err)
	}
	byRoom, found, err := svc.findRecordingByRoomAndMode(room, "pwa-call")
	if err != nil || !found || byRoom.SessionID != registered.SessionID {
		t.Fatalf("by room: %+v %v %v", byRoom, found, err)
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM call_recording_sessions`).Scan(&count); err != nil || count != history+1 {
		t.Fatalf("rows=%d err=%v (other rows must be untouched)", count, err)
	}

	full, err := svc.loadRecordingStateDB()
	if err != nil {
		t.Fatal(err)
	}
	started = time.Now()
	if err := svc.saveRecordingStateDB(full); err != nil {
		t.Fatal(err)
	}
	fullCost := time.Since(started)
	t.Logf("history=%d register(row-level)=%s full-table save=%s", history, registerCost, fullCost)
	if registerCost > fullCost {
		t.Fatalf("row-level register (%s) should be cheaper than a full-table rewrite (%s)", registerCost, fullCost)
	}
}
