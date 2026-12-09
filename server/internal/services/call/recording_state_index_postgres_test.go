package call

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"

	_ "github.com/jackc/pgx/v5/stdlib"
)

var recordingScanIndexNames = []string{
	"idx_call_recording_sessions_status_recording",
	"idx_call_recording_sessions_call_session_ref",
	"idx_call_recording_sessions_room_name",
	"idx_call_recording_sessions_assistant_action",
	"call_recording_sessions_assistant_action_stats",
}

func recordingScanIndexMigrationSQL(t *testing.T) string {
	t.Helper()
	items, err := migrations.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Version != 1 {
			continue
		}
		stmts := []string{}
		for _, line := range strings.Split(item.SQL, "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "CREATE INDEX ") && !strings.HasPrefix(line, "CREATE STATISTICS ") {
				continue
			}
			if !strings.Contains(line, " public.call_recording_sessions ") && !strings.HasSuffix(line, " public.call_recording_sessions;") {
				continue
			}
			stmts = append(stmts, strings.ReplaceAll(line, "public.", ""))
		}
		joined := strings.Join(stmts, "\n")
		for _, name := range recordingScanIndexNames {
			if !strings.Contains(joined, name) {
				t.Fatalf("0001_init is missing %s", name)
			}
		}
		return joined
	}
	t.Fatal("migration 0001 init not embedded")
	return ""
}

func TestRecordingScanIndexMigrationMatchesQueryFragments(t *testing.T) {
	recordingScanIndexMigrationSQL(t)

	if recordingWhereRoomName != `payload->>'roomName' = $1` {
		t.Fatalf("room filter changed: %s", recordingWhereRoomName)
	}
	if !strings.HasPrefix(recordingWhereCallSessionRefs, "lower("+recordingSQLField("callSessionId")+") = ANY(") {
		t.Fatalf("call ref filter no longer matches the call_session_ref expression index: %s", recordingWhereCallSessionRefs)
	}
	if recordingWhereRecordingStatus != "lower("+recordingSQLField("status")+") = 'recording'" {
		t.Fatalf("recording status filter changed: %s", recordingWhereRecordingStatus)
	}
}

func TestRecordingScanIndexesUsedPostgres(t *testing.T) {
	raw := os.Getenv("JCLAW_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL for isolated PostgreSQL test")
	}
	admin, err := sql.Open("pgx", raw)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := "rec_idx_test_" + strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "_")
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
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE call_recording_sessions (
		session_id text PRIMARY KEY,
		payload    jsonb NOT NULL,
		updated_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		t.Fatal(err)
	}

	filler := strings.Repeat("转写片段 transcript filler ", 40)
	const total = 1386
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= total; i++ {
		s := RecordingSession{
			SessionID:     fmt.Sprintf("pwa-room-%d", i),
			Mode:          "pwa-call",
			Status:        "completed",
			RoomName:      fmt.Sprintf("room-%d", i%1328),
			CallSessionID: fmt.Sprintf("Sess-%04d", i),
			CallID:        fmt.Sprintf("call-%d", i),
			Title:         fmt.Sprintf("%d %s", i, filler),
		}
		if i%173 == 0 {
			s.Status = " Recording\t"
		}
		payload, _ := json.Marshal(s)
		if _, err := tx.Exec(`INSERT INTO call_recording_sessions (session_id, payload) VALUES ($1, $2)`, s.SessionID, payload); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ALTER TABLE call_recording_sessions SET (autovacuum_enabled = false)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ANALYZE call_recording_sessions`); err != nil {
		t.Fatal(err)
	}

	type probe struct {
		name  string
		where string
		args  []any
		index string
		rows  int
	}
	probes := []probe{
		{"watchdog", recordingWhereRecordingStatus, nil, "idx_call_recording_sessions_status_recording", total / 173},
		{"call refs", recordingWhereCallSessionRefs, []any{"sess-0005\x1fsess-0077\x1fsess-0900\x1fmissing"}, "idx_call_recording_sessions_call_session_ref", 3},
		{"room", recordingWhereRoomName, []any{"room-42"}, "idx_call_recording_sessions_room_name", 2},
	}
	plan := func(p probe) string {
		t.Helper()
		rows, err := db.Query(`EXPLAIN SELECT session_id, payload FROM call_recording_sessions WHERE `+p.where, p.args...)
		if err != nil {
			t.Fatalf("%s explain: %v", p.name, err)
		}
		defer rows.Close()
		lines := []string{}
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			lines = append(lines, line)
		}
		return strings.Join(lines, "\n")
	}
	svc := &Service{db: db}
	count := func(p probe) int {
		t.Helper()
		state, err := svc.loadRecordingSessionsWhereDB(p.where, p.args...)
		if err != nil {
			t.Fatalf("%s load: %v", p.name, err)
		}
		return len(state.Sessions)
	}

	for _, p := range probes {
		if got := plan(p); !strings.Contains(got, "Seq Scan") {
			t.Fatalf("%s: expected Seq Scan before indexes, got:\n%s", p.name, got)
		}
		if got := count(p); got != p.rows {
			t.Fatalf("%s before indexes: rows=%d want %d", p.name, got, p.rows)
		}
	}

	if _, err := db.Exec(recordingScanIndexMigrationSQL(t)); err != nil {
		t.Fatalf("apply indexes: %v", err)
	}
	for _, p := range probes {
		got := plan(p)
		if strings.Contains(got, "Seq Scan") || !strings.Contains(got, p.index) {
			t.Fatalf("%s: expected %s after indexes, got:\n%s", p.name, p.index, got)
		}
		if n := count(p); n != p.rows {
			t.Fatalf("%s after indexes: rows=%d want %d", p.name, n, p.rows)
		}
	}
}
