package call

import (
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestRecordingStateScanFiltersMatchGoPredicatesPostgres(t *testing.T) {
	raw := os.Getenv("JCLAW_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL for isolated PostgreSQL test")
	}
	admin, err := sql.Open("pgx", raw)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := "rec_scan_test_" + strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "_")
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

	sessions := []RecordingSession{
		{SessionID: "plain", Mode: "pwa-call", Status: "completed", RoomName: "room-a", CallSessionID: "sess-a"},
		{SessionID: "rec", Mode: "pwa-call", Status: "recording", RecordingEgressID: "EG1", RoomName: "Room-B", CallSessionID: "SESS-B"},
		{SessionID: "rec-case", Mode: "pwa-call", Status: " Recording\t", RecordingEgressID: "EG2", CallSessionID: "\tsess-c \n"},
		{SessionID: "rec-like", Mode: "pwa-call", Status: "recording_failed"},
		{SessionID: "assist", Mode: "pwa-call", Status: "completed", CallID: "call-9"},
		{SessionID: "bridge-live", Mode: "calls-recording-bridge", Status: "recording", CallID: "call-1"},
		{SessionID: "bridge-done", Mode: "calls-recording-bridge", Status: "completed", CallID: "call-1"},
		{SessionID: "bridge-archived", Mode: "calls-recording-bridge", Status: "archived", CallID: "call-1"},
		{SessionID: "bridge-nostatus", Mode: "calls-recording-bridge", CallID: "call-1"},
		{SessionID: "bridge-other", Mode: "calls-recording-bridge", Status: "recording", CallID: "call-2"},
		{SessionID: "bridge-nocall", Mode: "calls-recording-bridge", Status: "recording"},
		{SessionID: "sess-a", Mode: "voice-reminder", Status: "completed"},
	}
	for _, session := range sessions {
		payload, _ := json.Marshal(session)
		if _, err := db.Exec(`INSERT INTO call_recording_sessions (session_id, payload) VALUES ($1, $2)`, session.SessionID, payload); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := db.Exec(`INSERT INTO call_recording_sessions (session_id, payload) VALUES
		('legacy', '{"sessionId":"legacy"}'::jsonb),
		('nulls', '{"sessionId":"nulls","status":null,"mode":null,"callSessionId":null,"assistantActionId":null}'::jsonb)`); err != nil {
		t.Fatal(err)
	}
	svc := &Service{db: db}
	full, err := svc.loadRecordingStateDB()
	if err != nil {
		t.Fatal(err)
	}

	goFilter := func(keep func(RecordingSession) bool) []string {
		out := []string{}
		for id, session := range full.Sessions {
			if keep(session) {
				out = append(out, id)
			}
		}
		sort.Strings(out)
		return out
	}
	sqlFilter := func(where string, args ...any) []string {
		state, err := svc.loadRecordingStateWhere(where, args...)
		if err != nil {
			t.Fatalf("where %s: %v", where, err)
		}
		out := []string{}
		for id := range state.Sessions {
			out = append(out, id)
		}
		sort.Strings(out)
		return out
	}
	assertSame := func(name string, got, want []string) {
		t.Helper()
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("%s: sql=%v go=%v", name, got, want)
		}
	}

	assertSame("watchdog status",
		sqlFilter(recordingWhereRecordingStatus),
		goFilter(func(s RecordingSession) bool { return strings.EqualFold(strings.TrimSpace(s.Status), "recording") }))
	for _, callID := range []string{"call-1", "call-2", ""} {
		assertSame("active bridge "+callID,
			sqlFilter(recordingWhereActiveBridge, callID),
			goFilter(func(s RecordingSession) bool {
				return s.Mode == "calls-recording-bridge" && s.CallID == callID && s.Status != "completed" && s.Status != "archived"
			}))
	}
	for _, mode := range []string{"calls-recording-bridge", "pwa-call"} {
		assertSame("mode "+mode, sqlFilter(recordingWhereMode, mode),
			goFilter(func(s RecordingSession) bool { return s.Mode == mode }))
	}
	refs := []string{"SESS-A", " sess-b", "sess-c", "missing"}
	byRefs, err := svc.loadRecordingStateForCallRefs(refs...)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for id := range byRefs.Sessions {
		got = append(got, id)
	}
	sort.Strings(got)
	assertSame("call refs", got, goFilter(func(s RecordingSession) bool {
		for _, ref := range refs {
			if strings.EqualFold(strings.TrimSpace(s.CallSessionID), strings.TrimSpace(ref)) {
				return true
			}
		}
		return false
	}))

}
