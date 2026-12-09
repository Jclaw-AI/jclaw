package call

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestCallHistoryAnsweredEvidenceFromCallStatePostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the call-card answered integration test")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.Config{Driver: "pgx", URL: url, MaxOpenConns: 4, MaxIdleConns: 2, PingTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	items, err := migrations.List()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Apply(ctx, db, items); err != nil {
		t.Fatal(err)
	}
	store := NewSQLCallStore(db)
	suffix := strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	caller, callee := "itest-caller-"+suffix, "itest-callee-"+suffix
	callerID, err := store.ensureUser(ctx, caller)
	if err != nil {
		t.Fatal(err)
	}
	calleeID, err := store.ensureUser(ctx, callee)
	if err != nil {
		t.Fatal(err)
	}
	answeredID, missedID := uuid.NewString(), uuid.NewString()
	defer func() {
		bg := context.Background()
		_, _ = db.ExecContext(bg, `DELETE FROM call_sessions WHERE id = ANY($1::uuid[])`, "{"+answeredID+","+missedID+"}")
		_, _ = db.ExecContext(bg, `DELETE FROM users WHERE id = ANY($1::uuid[])`, "{"+callerID+","+calleeID+"}")
	}()
	start := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	answeredAt := start.Add(900 * time.Millisecond)
	endedAt := answeredAt.Add(800 * time.Millisecond)
	staleMetadata := `{"joined_usernames":[],"duration_seconds":3,"recording_status":"skipped","recording_status_detail":"call_too_short"}`
	mustExec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(`INSERT INTO call_sessions (id, legacy_call_id, room_name, channel_id, caller_user_id, status, started_at, answered_at, ended_at, metadata)
VALUES ($1::uuid, $1, 'itest-card-a', '', $2::uuid, 'ended', $3, $4, $5, $6::jsonb)`, answeredID, callerID, start, answeredAt, endedAt, staleMetadata)
	mustExec(`INSERT INTO call_sessions (id, legacy_call_id, room_name, channel_id, caller_user_id, status, started_at, ended_at, metadata)
VALUES ($1::uuid, $1, 'itest-card-m', '', $2::uuid, 'ended', $3, $4, '{"joined_usernames":[],"duration_seconds":30}'::jsonb)`, missedID, callerID, start, start.Add(30*time.Second))
	for _, row := range []struct {
		call, user, status string
		joined             any
	}{
		{answeredID, callerID, "joined", start},
		{answeredID, calleeID, "left", answeredAt},
		{missedID, callerID, "joined", start},
		{missedID, calleeID, "missed", nil},
	} {
		mustExec(`INSERT INTO call_participants (call_session_id, user_id, status, joined_at) VALUES ($1::uuid, $2::uuid, $3, $4)`, row.call, row.user, row.status, row.joined)
	}

	got, found, err := store.GetHistory(ctx, answeredID)
	if err != nil || !found {
		t.Fatalf("GetHistory answered: found=%v err=%v", found, err)
	}
	if len(got.JoinedUsernames) != 1 || got.JoinedUsernames[0] != callee {
		t.Fatalf("joined = %v, want only the callee (caller excluded, left counts as joined)", got.JoinedUsernames)
	}
	if got.AnsweredAt == "" {
		t.Fatal("answeredAt must come from call_sessions.answered_at")
	}
	if got.DurationSeconds == nil || *got.DurationSeconds != 0 || got.DurationMS == nil || *got.DurationMS != 800 {
		t.Fatalf("duration = %v / %v ms, want 0s / 800ms from answered→ended", got.DurationSeconds, got.DurationMS)
	}

	missed, found, err := store.GetHistory(ctx, missedID)
	if err != nil || !found {
		t.Fatalf("GetHistory missed: found=%v err=%v", found, err)
	}
	if len(missed.JoinedUsernames) != 0 || missed.AnsweredAt != "" {
		t.Fatalf("never-answered call must stay unanswered: %+v", missed)
	}

	if missed.DurationSeconds == nil || *missed.DurationSeconds != 0 || missed.DurationMS == nil || *missed.DurationMS != 0 {
		t.Fatalf("never-answered call duration = %v / %v ms, want 0 / 0", missed.DurationSeconds, missed.DurationMS)
	}
	if missed.RecordingStatus != recordingStatusSkipped || missed.RecordingStatusDetail != recordingDetailCallNotAnswered {
		t.Fatalf("never-answered call recording = %q/%q", missed.RecordingStatus, missed.RecordingStatusDetail)
	}

	upserted, err := store.UpsertHistory(ctx, CallHistorySession{ID: answeredID, Status: "completed", RecordingStatus: "skipped", RecordingStatusDetail: "call_too_short"})
	if err != nil {
		t.Fatal(err)
	}
	if upserted.AnsweredAt == "" || len(upserted.JoinedUsernames) != 1 || upserted.DurationMS == nil || *upserted.DurationMS != 800 {
		t.Fatalf("after upsert = %+v", upserted)
	}
	list, _, err := store.ListUserHistory(ctx, callee, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("user history = %d rows, want 2", len(list))
	}

	payload := callRecordPayload{Status: "cancelled", InitiatorUsername: caller}
	mergeCallRecordHistory(&payload, upserted)
	if payload.Status != "completed" || payload.DurationSeconds != 0 || payload.DurationMS != 800 || payload.AnsweredAt == "" ||
		len(payload.AnsweredUsernames) != 1 || payload.RecordingStatus != "skipped" || payload.RecordingDetail != "call_too_short" {
		t.Fatalf("card payload = %+v", payload)
	}
}
