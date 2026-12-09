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

func TestShortAnsweredCallUsesCallStatePostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the short-call integration test")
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
	now := time.Now().UTC()
	ids := map[string]string{}
	for key, talk := range map[string]time.Duration{"short": 1500 * time.Millisecond, "long": 22 * time.Second} {
		id := uuid.NewString()
		ids[key] = id
		if _, err := db.ExecContext(ctx, `INSERT INTO call_sessions (id, legacy_call_id, room_name, channel_id, status, started_at, answered_at, ended_at) VALUES ($1::uuid, $1, $2, '', 'ended', $3, $3, $4)`,
			id, "itest-short-"+id, now.Add(-time.Minute), now.Add(-time.Minute).Add(talk)); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		for _, id := range ids {
			_, _ = db.ExecContext(context.Background(), `DELETE FROM call_sessions WHERE id = $1::uuid`, id)
		}
	}()
	svc := &Service{db: db, config: Config{CallsRecordingStateFile: t.TempDir() + "/r.json"}}
	tooLong := 30
	if !svc.isShortAnsweredCall(ctx, RecordingSession{CallSessionID: ids["short"]}, &tooLong) {
		t.Fatal("call state (1.5s) must win over a long recording window")
	}
	if svc.isShortAnsweredCall(ctx, RecordingSession{CallSessionID: ids["long"]}, nil) {
		t.Fatal("22s call is not short")
	}
	out := svc.runCallTranscriptPipeline(ctx, RecordingSession{CallSessionID: ids["short"], RoomName: "itest-short", RecordingPath: "/nonexistent/short.mp4"})
	if out.TranscriptStatus != pipelineStatusSkipped || out.TranscriptError != "call_too_short" || pipelineFinalStatus(out) == pipelineStatusFailed {
		t.Fatalf("short call pipeline = %+v (final %s)", out, pipelineFinalStatus(out))
	}
}
