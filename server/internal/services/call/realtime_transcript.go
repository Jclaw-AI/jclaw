package call

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	realtimeTranscriptMaxSegmentsPerSession = 20000
	realtimeTranscriptMaxSessions           = 512
)

type realtimeTranscriptSegment struct {
	Username     string
	StreamID     string
	Sequence     int64
	StartMs      int64
	EndMs        int64
	CapturedAt   time.Time
	CallOffsetMs int64
	Text         string
}

type realtimeTranscriptBuffer struct {
	mu       sync.Mutex
	sessions map[string][]realtimeTranscriptSegment
}

func newRealtimeTranscriptBuffer() *realtimeTranscriptBuffer {
	return &realtimeTranscriptBuffer{sessions: map[string][]realtimeTranscriptSegment{}}
}

func (b *realtimeTranscriptBuffer) append(callSessionID string, seg realtimeTranscriptSegment) {
	callSessionID = strings.TrimSpace(callSessionID)
	if callSessionID == "" || strings.TrimSpace(seg.Text) == "" {
		return
	}
	if seg.CallOffsetMs == 0 && seg.StartMs > 0 {
		seg.CallOffsetMs = seg.StartMs
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	segs, ok := b.sessions[callSessionID]
	if !ok && len(b.sessions) >= realtimeTranscriptMaxSessions {
		for key := range b.sessions {
			delete(b.sessions, key)
			break
		}
	}
	if len(segs) >= realtimeTranscriptMaxSegmentsPerSession {
		return
	}
	for _, existing := range segs {
		if seg.StreamID != "" && existing.StreamID == seg.StreamID && existing.Sequence == seg.Sequence {
			return
		}
	}
	b.sessions[callSessionID] = append(segs, seg)
}

func (b *realtimeTranscriptBuffer) snapshot(callSessionID string) []realtimeTranscriptSegment {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]realtimeTranscriptSegment(nil), b.sessions[strings.TrimSpace(callSessionID)]...)
}

func (s *Service) callStartedAt(ctx context.Context, callSessionID string) (time.Time, bool) {
	if s.db == nil || strings.TrimSpace(callSessionID) == "" {
		return time.Time{}, false
	}
	var started sql.NullTime
	err := s.db.QueryRowContext(ctx, `
SELECT COALESCE(started_at, created_at)
FROM call_sessions
WHERE `+callRefWhere+`
ORDER BY created_at DESC LIMIT 1`, callSessionID).Scan(&started)
	return started.Time.UTC(), err == nil && started.Valid
}

func normalizePipelineStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "queued", "processing", "ready", "degraded", "failed", "skipped":
		return strings.ToLower(strings.TrimSpace(status))
	default:
		return "queued"
	}
}

func (s *Service) registerRealtimeTranscriptStream(ctx context.Context, callSessionID, streamID, username string, anchor time.Time, status, detail string) error {
	if s.db == nil || strings.TrimSpace(callSessionID) == "" || strings.TrimSpace(streamID) == "" {
		return nil
	}
	if anchor.IsZero() {
		anchor = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
WITH target AS (
  SELECT id FROM call_sessions WHERE `+callRefWhere+`
  ORDER BY created_at DESC LIMIT 1
)
INSERT INTO call_transcript_streams (
  call_session_id, stream_id, participant_username, anchor_at, status, error, started_at, updated_at
)
SELECT id, $2, $3, $4, $5, $6, now(), now() FROM target
ON CONFLICT (call_session_id, stream_id) DO UPDATE SET
  participant_username = EXCLUDED.participant_username,
  status = CASE
    WHEN call_transcript_streams.status = 'ready' AND EXCLUDED.status <> 'ready' THEN call_transcript_streams.status
    WHEN call_transcript_streams.status IN ('failed', 'skipped') THEN call_transcript_streams.status
    WHEN call_transcript_streams.status = 'degraded' AND EXCLUDED.status <> 'ready' THEN call_transcript_streams.status
    ELSE EXCLUDED.status
  END,
  error = CASE WHEN EXCLUDED.error = '' THEN call_transcript_streams.error ELSE EXCLUDED.error END,
  finished_at = CASE WHEN EXCLUDED.status IN ('ready', 'degraded', 'failed', 'skipped') THEN now() ELSE call_transcript_streams.finished_at END,
  updated_at = now()`, callSessionID, streamID, normalizeUsername(username), anchor.UTC(), normalizePipelineStatus(status), strings.TrimSpace(detail))
	if err != nil {
		return err
	}
	return s.refreshRealtimeTranscriptPipelineStatus(ctx, callSessionID)
}

func (s *Service) refreshRealtimeTranscriptPipelineStatus(ctx context.Context, callSessionID string) error {
	if s.db == nil || strings.TrimSpace(callSessionID) == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
WITH target AS (
  SELECT id FROM call_sessions WHERE `+callRefWhere+`
  ORDER BY created_at DESC LIMIT 1
), aggregate AS (
  SELECT CASE
    WHEN count(*) FILTER (WHERE status IN ('failed', 'degraded')) > 0 THEN 'degraded'
    WHEN count(*) FILTER (WHERE status IN ('queued', 'processing')) > 0 THEN 'processing'
    WHEN count(*) > 0 AND count(*) FILTER (WHERE status = 'ready') = count(*) THEN 'ready'
    ELSE 'queued'
  END AS status
  FROM call_transcript_streams
  WHERE call_session_id = (SELECT id FROM target)
), run_update AS (
  UPDATE call_summary_runs
  SET transcript_status = (SELECT status FROM aggregate), updated_at = now()
  WHERE call_session_id = (SELECT id FROM target) AND finalize_status = 'queued'
  RETURNING call_session_id, transcript_status
)
UPDATE call_sessions
SET metadata = metadata || jsonb_build_object('transcript_status', (SELECT transcript_status FROM run_update)),
    updated_at = now()
WHERE id = (SELECT call_session_id FROM run_update)`, callSessionID)
	return err
}

func realtimeSegmentDedupeKey(callSessionID string, seg realtimeTranscriptSegment) string {
	canonical := strings.Join([]string{
		strings.TrimSpace(callSessionID), strings.TrimSpace(seg.StreamID),
		fmt.Sprint(seg.StartMs), fmt.Sprint(seg.EndMs), strings.TrimSpace(seg.Text),
	}, "\x00")
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:])
}

func (s *Service) persistRealtimeTranscriptSegment(ctx context.Context, callSessionID string, seg realtimeTranscriptSegment) error {
	if s.db == nil || strings.TrimSpace(callSessionID) == "" || strings.TrimSpace(seg.Text) == "" {
		return nil
	}
	if seg.CapturedAt.IsZero() {
		seg.CapturedAt = time.Now().UTC()
	}
	if seg.CallOffsetMs < 0 {
		seg.CallOffsetMs = 0
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `
WITH target AS (
  SELECT id FROM call_sessions WHERE `+callRefWhere+`
  ORDER BY created_at DESC LIMIT 1
)
INSERT INTO call_transcript_segments (
  call_session_id, stream_id, participant_username, sequence,
  provider_start_ms, provider_end_ms, captured_at, call_offset_ms, text, dedupe_key
)
SELECT id, $2, $3, $4, $5, $6, $7, $8, $9, $10 FROM target
ON CONFLICT DO NOTHING`, callSessionID, seg.StreamID, normalizeUsername(seg.Username), seg.Sequence,
		seg.StartMs, seg.EndMs, seg.CapturedAt.UTC(), seg.CallOffsetMs, strings.TrimSpace(seg.Text), realtimeSegmentDedupeKey(callSessionID, seg))
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected > 0 {
		if _, err := tx.ExecContext(ctx, `
UPDATE call_transcript_streams
SET last_sequence = GREATEST(last_sequence, $3), updated_at = now()
WHERE call_session_id IN (
  SELECT id FROM call_sessions WHERE `+callRefWhere+`
)
AND stream_id = $2`, callSessionID, seg.StreamID, seg.Sequence); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Service) loadDurableRealtimeTranscript(ctx context.Context, callSessionID string) ([]realtimeTranscriptSegment, bool, error) {
	if s.db == nil || strings.TrimSpace(callSessionID) == "" {
		return nil, false, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT participant_username, stream_id, sequence, provider_start_ms, provider_end_ms,
       captured_at, call_offset_ms, text
FROM call_transcript_segments
WHERE call_session_id IN (
  SELECT id FROM call_sessions WHERE `+callRefWhere+`
)
ORDER BY call_offset_ms, captured_at, stream_id, sequence`, callSessionID)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	segments := make([]realtimeTranscriptSegment, 0)
	for rows.Next() {
		var seg realtimeTranscriptSegment
		if err := rows.Scan(&seg.Username, &seg.StreamID, &seg.Sequence, &seg.StartMs, &seg.EndMs, &seg.CapturedAt, &seg.CallOffsetMs, &seg.Text); err != nil {
			return nil, false, err
		}
		segments = append(segments, seg)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(segments) == 0 {
		return nil, false, nil
	}
	var joinedCount, coveredCount, unhealthyCount int
	err = s.db.QueryRowContext(ctx, `
WITH target AS (
  SELECT id FROM call_sessions WHERE `+callRefWhere+` ORDER BY created_at DESC LIMIT 1
), joined AS (
  SELECT lower(u.username) AS username FROM call_participants cp
  JOIN users u ON u.id = cp.user_id
  WHERE cp.call_session_id = (SELECT id FROM target) AND cp.joined_at IS NOT NULL
), covered AS (
  SELECT DISTINCT lower(participant_username) AS username FROM call_transcript_streams
  WHERE call_session_id = (SELECT id FROM target)
), unhealthy AS (
  SELECT count(*) AS total FROM call_transcript_streams
  WHERE call_session_id = (SELECT id FROM target)
    AND status IN ('queued', 'processing', 'degraded', 'failed')
)
SELECT (SELECT count(*) FROM joined),
       (SELECT count(*) FROM joined JOIN covered USING (username)),
       (SELECT total FROM unhealthy)`, callSessionID).Scan(&joinedCount, &coveredCount, &unhealthyCount)
	if err != nil {
		return nil, false, err
	}
	complete := joinedCount > 0 && coveredCount == joinedCount && unhealthyCount == 0
	return segments, complete, nil
}

func (s *Service) waitForRealtimeTranscriptDrain(ctx context.Context, callSessionID string, timeout time.Duration) {
	if s.db == nil || strings.TrimSpace(callSessionID) == "" || timeout <= 0 {
		return
	}
	deadline := time.Now().Add(timeout)
	for {
		var pending int
		err := s.db.QueryRowContext(ctx, `
SELECT count(*) FROM call_transcript_streams
WHERE call_session_id IN (
  SELECT id FROM call_sessions WHERE `+callRefWhere+`
)
AND status IN ('queued', 'processing')`, callSessionID).Scan(&pending)
		if err != nil || pending == 0 || time.Now().After(deadline) {
			return
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (s *Service) assembleRealtimeTranscript(ctx context.Context, callSessionID string) (string, bool, bool) {
	segments, complete, err := s.loadDurableRealtimeTranscript(ctx, callSessionID)
	if err != nil {
		log.Printf("[jclaw-call] load durable realtime transcript session=%s: %v", callSessionID, err)
	}
	if len(segments) == 0 && s.realtime != nil && s.realtime.transcript != nil {
		segments = s.realtime.transcript.snapshot(callSessionID)
		complete = s.db == nil
	}
	if len(segments) == 0 {
		return "", false, false
	}
	sort.SliceStable(segments, func(i, j int) bool {
		if segments[i].CallOffsetMs != segments[j].CallOffsetMs {
			return segments[i].CallOffsetMs < segments[j].CallOffsetMs
		}
		if !segments[i].CapturedAt.Equal(segments[j].CapturedAt) {
			return segments[i].CapturedAt.Before(segments[j].CapturedAt)
		}
		if segments[i].StreamID != segments[j].StreamID {
			return segments[i].StreamID < segments[j].StreamID
		}
		return segments[i].Sequence < segments[j].Sequence
	})

	distinct := make([]string, 0)
	seen := map[string]struct{}{}
	for _, segment := range segments {
		username := strings.ToLower(strings.TrimSpace(segment.Username))
		if username == "" {
			continue
		}
		if _, found := seen[username]; found {
			continue
		}
		seen[username] = struct{}{}
		distinct = append(distinct, strings.TrimSpace(segment.Username))
	}
	resolved := s.resolveCallParticipantNames(ctx, distinct)
	nameByUser := map[string]string{}
	for index, username := range distinct {
		if index < len(resolved) {
			nameByUser[strings.ToLower(username)] = resolved[index]
		}
	}

	var out strings.Builder
	for _, turn := range mergeTranscriptTurns(segments) {
		name := nameByUser[strings.ToLower(strings.TrimSpace(turn.Username))]
		if name == "" {
			name = "某位参与者"
		}
		if out.Len() > 0 {
			out.WriteString("\n")
		}
		out.WriteString(formatRealtimeTranscriptOffset(turn.CallOffsetMs))
		out.WriteString(" ")
		out.WriteString(name)
		out.WriteString("：")
		out.WriteString(turn.Text)
	}
	transcript := sanitizeTranscript(out.String())
	return transcript, strings.TrimSpace(transcript) != "", complete
}

const (
	transcriptTurnMaxGapMs = 2000

	transcriptTurnMaxSpanMs = 60000
)

type transcriptTurn struct {
	Username     string
	CallOffsetMs int64
	endOffsetMs  int64
	Text         string
}

func mergeTranscriptTurns(segments []realtimeTranscriptSegment) []transcriptTurn {
	turns := make([]transcriptTurn, 0, len(segments))
	for _, segment := range segments {
		text := strings.TrimSpace(segment.Text)
		if text == "" {
			continue
		}
		user := strings.ToLower(strings.TrimSpace(segment.Username))
		end := segment.CallOffsetMs + max(int64(0), segment.EndMs-segment.StartMs)
		if n := len(turns); n > 0 {
			last := &turns[n-1]
			if strings.ToLower(strings.TrimSpace(last.Username)) == user &&
				segment.CallOffsetMs-last.endOffsetMs <= transcriptTurnMaxGapMs &&
				segment.CallOffsetMs-last.CallOffsetMs <= transcriptTurnMaxSpanMs {
				last.Text = joinTranscriptText(last.Text, text)
				last.endOffsetMs = max(last.endOffsetMs, end)
				continue
			}
		}
		turns = append(turns, transcriptTurn{Username: segment.Username, CallOffsetMs: segment.CallOffsetMs, endOffsetMs: end, Text: text})
	}
	return turns
}

func joinTranscriptText(a, b string) string {
	last, _ := utf8.DecodeLastRuneInString(a)
	first, _ := utf8.DecodeRuneInString(b)
	if last < utf8.RuneSelf && first < utf8.RuneSelf && last != ' ' && first != ' ' {
		return a + " " + b
	}
	return a + b
}

func formatRealtimeTranscriptOffset(offsetMs int64) string {
	if offsetMs < 0 {
		offsetMs = 0
	}
	totalSeconds := offsetMs / 1000
	hours := totalSeconds / 3600
	minutes := (totalSeconds % 3600) / 60
	seconds := totalSeconds % 60
	if hours > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", hours, minutes, seconds)
	}
	return fmt.Sprintf("%02d:%02d", minutes, seconds)
}
