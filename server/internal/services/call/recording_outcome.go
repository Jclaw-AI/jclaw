package call

import (
	"context"
	"database/sql"
	"log"
	"strings"
	"time"
)

const (
	recordingStatusSkipped = "skipped"
	recordingStatusFailed  = "failed"

	recordingDetailAgentCall    = "agent_call_not_recorded"
	recordingDetailCallTooShort = "call_too_short"
	recordingDetailNotStarted   = "recording_not_started"
	recordingDetailStartFailed  = "recording_start_failed"

	recordingDetailCallNotAnswered = "call_not_answered"

	egressEndedErrorPrefix = "egress_"
)

const shortCallRecordingThreshold = 3 * time.Second

func isAgentCallSession(session RecordingSession) bool {
	return session.Mode == "voice-reminder"
}

func missingRecordingOutcome(session RecordingSession, talkSeconds *int) (status, detail, errText string) {
	if isAgentCallSession(session) && strings.TrimSpace(session.RecordingEgressID) == "" {
		return recordingStatusSkipped, recordingDetailAgentCall, ""
	}
	short := talkSeconds != nil && time.Duration(*talkSeconds)*time.Second < shortCallRecordingThreshold
	lastErr := strings.TrimSpace(session.LastWebhookError)
	if strings.TrimSpace(session.RecordingEgressID) == "" {
		if strings.EqualFold(session.Status, "error") {
			return recordingStatusFailed, recordingDetailStartFailed, firstString(lastErr, recordingDetailStartFailed)
		}
		if short {
			return recordingStatusSkipped, recordingDetailCallTooShort, ""
		}
		return recordingStatusFailed, recordingDetailNotStarted, firstString(lastErr, recordingDetailNotStarted)
	}
	if strings.TrimSpace(session.RecordingPath) == "" {
		egressStatus, egressErr := egressEndedStatus(lastErr)
		if short && (egressStatus == "" || egressStatus == "aborted" || egressStatus == "complete") {
			return recordingStatusSkipped, recordingDetailCallTooShort, ""
		}
		if egressStatus != "" && egressStatus != "complete" {
			detail := "recording_egress_" + egressStatus
			return recordingStatusFailed, detail, firstString(egressErr, detail)
		}
		return recordingStatusFailed, "recording_path_empty", firstString(egressErr, "recording_path_empty")
	}
	return "", "", ""
}

func (s *Service) recordingOutcomeSession(session RecordingSession) RecordingSession {
	if isAgentCallSession(session) || strings.TrimSpace(session.RecordingEgressID) != "" || strings.TrimSpace(session.RoomName) == "" {
		return session
	}
	if agent, found, err := s.findRecordingByRoomAndMode(session.RoomName, "voice-reminder"); err == nil && found && isAgentCallSession(agent) {
		return agent
	}
	return session
}

func egressEndedStatus(lastWebhookError string) (string, string) {
	text := strings.TrimSpace(lastWebhookError)
	if !strings.HasPrefix(text, egressEndedErrorPrefix) {
		return "", ""
	}
	head, tail, _ := strings.Cut(strings.TrimPrefix(text, egressEndedErrorPrefix), ":")
	return strings.TrimSpace(head), strings.TrimSpace(tail)
}

func egressEndedSummary(event map[string]any) string {
	info := mapFromAny(firstNonNil(event["egressInfo"], event["egress_info"]))
	status := normalizedEgressStatus(firstNonNil(info["status"], info["Status"]))
	if status == "" {
		return ""
	}
	errText := firstString(stringFromAny(info["error"]), stringFromAny(info["Error"]), stringFromAny(info["details"]))
	if errText == "" {
		return egressEndedErrorPrefix + status
	}
	return egressEndedErrorPrefix + status + ": " + truncateString(errText, 300)
}

func (s *Service) isShortAnsweredCall(ctx context.Context, session RecordingSession, fallbackSeconds *int) bool {
	if answered, ended, ok := s.callAnsweredWindow(ctx, firstString(session.CallSessionID, session.CallID)); ok && !ended.IsZero() {
		return ended.Sub(answered) < shortCallRecordingThreshold
	}
	return fallbackSeconds != nil && time.Duration(*fallbackSeconds)*time.Second < shortCallRecordingThreshold
}

func (s *Service) callAnsweredWindow(ctx context.Context, callSessionID string) (answeredAt, endedAt time.Time, ok bool) {
	if s.db == nil || strings.TrimSpace(callSessionID) == "" {
		return time.Time{}, time.Time{}, false
	}
	var answered, ended sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT answered_at, ended_at FROM call_sessions WHERE `+callRefWhere+` ORDER BY created_at DESC LIMIT 1`, callSessionID).Scan(&answered, &ended)
	if err != nil || !answered.Valid {
		return time.Time{}, time.Time{}, false
	}
	if ended.Valid {
		endedAt = ended.Time
	}
	return answered.Time, endedAt, true
}

func (s *Service) archiveUnrecordedCallAfterRoomFinished(session RecordingSession) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	callSessionID := strings.TrimSpace(session.CallSessionID)
	if callSessionID == "" || strings.TrimSpace(session.RoomName) == "" {
		return
	}
	state, err := s.loadRecordingStateForRoom(session.RoomName)
	if err != nil {
		return
	}
	var reminder *RecordingSession
	for _, candidate := range state.Sessions {
		if candidate.RoomName != session.RoomName {
			continue
		}
		if strings.TrimSpace(candidate.RecordingEgressID) != "" {

			return
		}
		if candidate.Mode == "voice-reminder" {
			c := candidate
			reminder = &c
		}
	}

	if history, found, herr := s.store.GetHistory(ctx, callSessionID); herr == nil && found && strings.TrimSpace(history.RecordingStatus) != "" && history.RecordingStatusDetail != recordingDetailCallNotAnswered {
		return
	}
	if reminder != nil {
		if strings.TrimSpace(reminder.IngressID) == "" && strings.TrimSpace(reminder.IngressParticipantIdentity) == "" {
			return
		}
		s.archiveVoiceReminderCall(ctx, *reminder)
		return
	}
	if session.Mode != "pwa-call" {
		return
	}
	answeredAt, endedAt, answered := s.callAnsweredWindow(ctx, callSessionID)
	if !answered {
		return
	}
	if endedAt.IsZero() {
		endedAt = time.Now().UTC()
	}
	session.RecordingRequestedAt = answeredAt.UTC().Format(time.RFC3339Nano)
	session.RecordingStopRequestedAt = endedAt.UTC().Format(time.RFC3339Nano)
	log.Printf("[jclaw-call] archive unrecorded call session=%s room=%s talk=%s", callSessionID, session.RoomName, endedAt.Sub(answeredAt).Round(time.Millisecond))
	s.finalizeCallRecording(session)
}

func (s *Service) archiveVoiceReminderCall(ctx context.Context, session RecordingSession) {
	callSessionID := firstString(session.CallSessionID, session.CallID, session.SessionID)
	leaseToken, claimed, err := s.claimCallSummaryPipeline(ctx, callSessionID)
	if err != nil || !claimed {
		return
	}
	if _, err := s.recordCallHistoryFromRecording(ctx, session, nil, ""); err != nil {
		log.Printf("[jclaw-call] voice reminder archive failed room=%s: %v", session.RoomName, err)
		_ = s.updateCallSummaryPipeline(ctx, callSessionID, leaseToken, pipelineStatusFailed, pipelineStatusSkipped, pipelineStatusSkipped, "none", err.Error())
		return
	}
	_ = s.updateCallSummaryPipeline(ctx, callSessionID, leaseToken, pipelineStatusSkipped, pipelineStatusSkipped, pipelineStatusSkipped, "none", "voice_reminder")
}
