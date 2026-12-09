package call

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const (
	callSummaryLeaseDuration = 35 * time.Minute
	callSummaryMaxAttempts   = 3
)

func (s *Service) queueCallSummaryPipeline(ctx context.Context, callSessionID string) error {
	if s.db == nil || strings.TrimSpace(callSessionID) == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
WITH target AS (
  SELECT id, metadata FROM call_sessions WHERE `+callRefWhere+`
  ORDER BY created_at DESC LIMIT 1
), run AS (
  INSERT INTO call_summary_runs (call_session_id, finalize_status, transcript_status, summary_status)
  SELECT id,
    CASE
      WHEN metadata->>'summary_status' = 'ready' THEN 'ready'
      WHEN metadata->>'summary_status' = 'degraded' THEN 'degraded'
      WHEN metadata->>'summary_status' = 'failed' THEN 'failed'
      WHEN metadata->>'summary_status' LIKE 'skipped%' THEN 'skipped'
      ELSE 'queued'
    END,
    CASE
      WHEN metadata->>'transcript_status' IN ('ready', 'degraded', 'failed') THEN metadata->>'transcript_status'
      WHEN metadata->>'transcript_status' LIKE 'skipped%' OR metadata->>'transcript_status' = 'no_valid_speech' THEN 'skipped'
      WHEN metadata->>'transcript_status' IN ('processing', 'transcribing') THEN 'processing'
      ELSE 'queued'
    END,
    CASE
      WHEN metadata->>'summary_status' IN ('ready', 'degraded', 'failed') THEN metadata->>'summary_status'
      WHEN metadata->>'summary_status' LIKE 'skipped%' THEN 'skipped'
      WHEN metadata->>'summary_status' IN ('processing', 'summarizing') THEN 'processing'
      ELSE 'queued'
    END
  FROM target
  ON CONFLICT (call_session_id) DO NOTHING
)
UPDATE call_sessions
SET metadata = metadata || jsonb_build_object(
      'finalize_status', COALESCE(NULLIF(metadata->>'finalize_status', ''), (SELECT finalize_status FROM call_summary_runs WHERE call_session_id = call_sessions.id), 'queued'),
      'transcript_status', COALESCE(NULLIF(metadata->>'transcript_status', ''), 'queued'),
      'summary_status', COALESCE(NULLIF(metadata->>'summary_status', ''), 'queued')
    ),
    updated_at = now()
WHERE id = (SELECT id FROM target)`, callSessionID)
	return err
}

func (s *Service) claimCallSummaryPipeline(ctx context.Context, callSessionID string) (string, bool, error) {
	if s.db == nil || strings.TrimSpace(callSessionID) == "" {
		return newUUID(), true, nil
	}
	if err := s.queueCallSummaryPipeline(ctx, callSessionID); err != nil {
		return "", false, err
	}
	leaseToken := newUUID()
	var claimed string
	err := s.db.QueryRowContext(ctx, `
WITH target AS (
  SELECT id FROM call_sessions WHERE `+callRefWhere+`
  ORDER BY created_at DESC LIMIT 1
), claimed AS (
  UPDATE call_summary_runs
  SET finalize_status = 'processing',
      transcript_status = CASE WHEN transcript_status = 'queued' THEN 'processing' ELSE transcript_status END,
      summary_status = CASE WHEN summary_status IN ('queued', 'failed') THEN 'queued' ELSE summary_status END,
      lease_token = $2,
      lease_until = $3,
      attempt_count = attempt_count + 1,
      last_error = '',
      started_at = COALESCE(started_at, now()),
      updated_at = now()
  WHERE call_session_id = (SELECT id FROM target)
    AND (
	      finalize_status = 'queued'
	      OR (finalize_status = 'processing' AND (lease_until IS NULL OR lease_until <= now()) AND attempt_count < $4)
	      OR (finalize_status = 'failed' AND attempt_count < $4 AND updated_at <= now() - interval '30 seconds')
	    )
  RETURNING call_session_id, lease_token
), metadata_update AS (
  UPDATE call_sessions
  SET metadata = metadata || jsonb_build_object(
        'finalize_status', 'processing',
        'transcript_status', COALESCE(NULLIF(metadata->>'transcript_status', ''), 'processing'),
        'summary_status', COALESCE(NULLIF(metadata->>'summary_status', ''), 'queued')
      ),
      updated_at = now()
  WHERE id = (SELECT call_session_id FROM claimed)
)
SELECT lease_token FROM claimed`, callSessionID, leaseToken, time.Now().UTC().Add(callSummaryLeaseDuration), callSummaryMaxAttempts).Scan(&claimed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return claimed, err == nil, err
}

func (s *Service) updateCallSummaryPipeline(ctx context.Context, callSessionID, leaseToken, finalizeStatus, transcriptStatus, summaryStatus, source, detail string) error {
	if s.db == nil || strings.TrimSpace(callSessionID) == "" {
		return nil
	}
	finalizeStatus = normalizePipelineStatus(finalizeStatus)
	transcriptStatus = normalizePipelineStatus(transcriptStatus)
	summaryStatus = normalizePipelineStatus(summaryStatus)
	result, err := s.db.ExecContext(ctx, `
WITH target AS (
  SELECT id FROM call_sessions WHERE `+callRefWhere+`
  ORDER BY created_at DESC LIMIT 1
), updated AS (
  UPDATE call_summary_runs
  SET finalize_status = $3,
      transcript_status = $4,
      summary_status = $5,
      transcript_source = $6,
      last_error = $7,
      lease_token = CASE WHEN $3 = 'processing' THEN lease_token ELSE '' END,
      lease_until = CASE WHEN $3 = 'processing' THEN lease_until ELSE NULL END,
      completed_at = CASE WHEN $3 IN ('ready', 'degraded', 'failed', 'skipped') THEN now() ELSE completed_at END,
      updated_at = now()
  WHERE call_session_id = (SELECT id FROM target)
    AND lease_token = $2
  RETURNING call_session_id
)
UPDATE call_sessions
SET metadata = metadata || jsonb_build_object(
      'finalize_status', $3,
      'transcript_status', $4,
      'summary_status', $5,
      'transcript_source', $6,
      'pipeline_error', $7
    ),
    updated_at = now()
WHERE id = (SELECT call_session_id FROM updated)`, callSessionID, leaseToken, finalizeStatus, transcriptStatus, summaryStatus, strings.TrimSpace(source), strings.TrimSpace(detail))
	if err != nil {
		return err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return errors.New("call summary pipeline lease lost")
	}
	return nil
}

func pipelineFinalStatus(result callSummaryPipelineResult) string {
	switch result.TranscriptStatus {
	case pipelineStatusFailed:
		return pipelineStatusFailed
	case pipelineStatusDegraded:
		return pipelineStatusDegraded
	case pipelineStatusSkipped:
		return pipelineStatusSkipped
	}
	return pipelineStatusReady
}
