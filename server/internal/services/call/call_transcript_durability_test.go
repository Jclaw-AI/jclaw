package call

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestRealtimeStreamsShareCallTimeline(t *testing.T) {
	callStartedAt := time.Date(2026, 8, 22, 1, 0, 0, 0, time.UTC)
	first := &chunkedRealtimeStream{streamID: "stream-a", anchor: callStartedAt.Add(10 * time.Second), callStartedAt: callStartedAt}
	second := &chunkedRealtimeStream{streamID: "stream-b", anchor: callStartedAt.Add(3 * time.Second), callStartedAt: callStartedAt}

	a := first.enrichSegment(realtimeCaptionSegment{StartMs: 500, EndMs: 900, Final: true, Text: "later"})
	b := second.enrichSegment(realtimeCaptionSegment{StartMs: 1000, EndMs: 1400, Final: true, Text: "earlier"})
	if a.CallOffsetMs != 10_500 || b.CallOffsetMs != 4_000 {
		t.Fatalf("shared offsets = (%d, %d), want (10500, 4000)", a.CallOffsetMs, b.CallOffsetMs)
	}
	if a.Sequence != 1 || b.Sequence != 1 || a.StreamID == b.StreamID {
		t.Fatalf("stream identity/sequence not preserved: a=%#v b=%#v", a, b)
	}
}

func TestRealtimeTranscriptBufferDeduplicatesStreamSequence(t *testing.T) {
	buffer := newRealtimeTranscriptBuffer()
	segment := realtimeTranscriptSegment{StreamID: "stream-a", Sequence: 1, StartMs: 1200, Text: "hello"}
	buffer.append("call-a", segment)
	buffer.append("call-a", segment)
	got := buffer.snapshot("call-a")
	if len(got) != 1 || got[0].CallOffsetMs != 1200 {
		t.Fatalf("segments = %#v", got)
	}
}

func TestPipelineFinalStatus(t *testing.T) {
	tests := []struct {
		result callSummaryPipelineResult
		want   string
	}{
		{callSummaryPipelineResult{TranscriptStatus: pipelineStatusReady}, pipelineStatusReady},
		{callSummaryPipelineResult{TranscriptStatus: pipelineStatusDegraded}, pipelineStatusDegraded},
		{callSummaryPipelineResult{TranscriptStatus: pipelineStatusSkipped}, pipelineStatusSkipped},
		{callSummaryPipelineResult{TranscriptStatus: pipelineStatusFailed}, pipelineStatusFailed},
	}
	for _, test := range tests {
		if got := pipelineFinalStatus(test.result); got != test.want {
			t.Fatalf("pipelineFinalStatus(%#v) = %q, want %q", test.result, got, test.want)
		}
	}
}

func TestCallTranscriptDurabilityPostgresIntegration(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the durable call-transcript integration test")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.Config{Driver: "pgx", URL: url, MaxOpenConns: 8, MaxIdleConns: 4, PingTimeout: 5 * time.Second})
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

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	users := []string{"itest_call_a_" + suffix, "itest_call_b_" + suffix}
	userIDs := make([]string, len(users))
	for index, username := range users {
		if err := db.QueryRowContext(ctx, `INSERT INTO users (username, display_name, status, source) VALUES ($1, $1, 'active', 'integration-test') RETURNING id::text`, username).Scan(&userIDs[index]); err != nil {
			t.Fatal(err)
		}
	}
	callID := uuid.NewString()
	startedAt := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	if _, err := db.ExecContext(ctx, `INSERT INTO call_sessions (id, legacy_call_id, room_name, channel_id, caller_user_id, status, started_at) VALUES ($1::uuid, $1, $2, $3, $4::uuid, 'ended', $5)`, callID, "itest-room-"+suffix, "itest-channel-"+suffix, userIDs[0], startedAt); err != nil {
		t.Fatal(err)
	}
	for index, userID := range userIDs {
		if _, err := db.ExecContext(ctx, `INSERT INTO call_participants (call_session_id, user_id, role, status, joined_at) VALUES ($1::uuid, $2::uuid, $3, 'left', $4)`, callID, userID, []string{"caller", "callee"}[index], startedAt.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM call_sessions WHERE id = $1::uuid`, callID)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM users WHERE id = ANY($1::uuid[])`, userIDs)
	})

	svc := &Service{db: db, realtime: newPwaRealtimeHub()}
	anchors := []time.Time{startedAt.Add(8 * time.Second), startedAt.Add(2 * time.Second)}
	for index := range users {
		streamID := "stream-" + string(rune('a'+index))
		if err := svc.registerRealtimeTranscriptStream(ctx, callID, streamID, users[index], anchors[index], pipelineStatusReady, ""); err != nil {
			t.Fatal(err)
		}
		segment := realtimeTranscriptSegment{Username: users[index], StreamID: streamID, Sequence: 1, StartMs: 500, EndMs: 900, CapturedAt: anchors[index].Add(500 * time.Millisecond), CallOffsetMs: anchors[index].Add(500 * time.Millisecond).Sub(startedAt).Milliseconds(), Text: []string{"later", "earlier"}[index]}
		if err := svc.persistRealtimeTranscriptSegment(ctx, callID, segment); err != nil {
			t.Fatal(err)
		}
		if err := svc.persistRealtimeTranscriptSegment(ctx, callID, segment); err != nil {
			t.Fatal(err)
		}
	}
	segments, complete, err := svc.loadDurableRealtimeTranscript(ctx, callID)
	if err != nil || !complete || len(segments) != 2 || segments[0].Text != "earlier" || segments[1].Text != "later" {
		t.Fatalf("segments=%#v complete=%v err=%v", segments, complete, err)
	}

	if err := svc.queueCallSummaryPipeline(ctx, callID); err != nil {
		t.Fatal(err)
	}
	const contenders = 8
	start := make(chan struct{})
	claims := make([]bool, contenders)
	tokens := make([]string, contenders)
	var wg sync.WaitGroup
	for index := range contenders {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			tokens[i], claims[i], _ = svc.claimCallSummaryPipeline(context.Background(), callID)
		}(index)
	}
	close(start)
	wg.Wait()
	winner := -1
	for index, claimed := range claims {
		if claimed {
			if winner >= 0 {
				t.Fatalf("multiple finalize claims: %v", claims)
			}
			winner = index
		}
	}
	if winner < 0 {
		t.Fatalf("no finalize claim: %v", claims)
	}
	if err := svc.updateCallSummaryPipeline(ctx, callID, tokens[winner], pipelineStatusReady, pipelineStatusReady, pipelineStatusReady, "realtime", ""); err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := svc.claimCallSummaryPipeline(ctx, callID); err != nil || claimed {
		t.Fatalf("terminal pipeline claimed again: claimed=%v err=%v", claimed, err)
	}
}
