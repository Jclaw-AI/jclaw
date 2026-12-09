package call

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

const (
	pipelineStatusProcessing = "processing"
	pipelineStatusReady      = "ready"
	pipelineStatusDegraded   = "degraded"
	pipelineStatusFailed     = "failed"
	pipelineStatusSkipped    = "skipped"

	summaryPostStatusReady  = "ready"
	summaryPostStatusFailed = "failed"
)

type callSummaryPipelineResult struct {
	Transcript string

	TranscriptStatus string
	TranscriptError  string
	TranscriptSource string
}

func (s *Service) finalizeCallRecording(session RecordingSession) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	leaseToken, claimed, claimErr := s.claimCallSummaryPipeline(ctx, session.CallSessionID)
	if claimErr != nil {
		log.Printf("call finalize: claim failed room=%s: %v", session.RoomName, claimErr)
		return
	}
	if !claimed {
		log.Printf("call finalize: duplicate ignored room=%s session=%s", session.RoomName, session.CallSessionID)
		return
	}
	history, result, err := s.persistCallRecordingArtifacts(ctx, session)
	if err != nil {
		log.Printf("call finalize: persist artifacts failed room=%s: %v", session.RoomName, err)
		_ = s.updateCallSummaryPipeline(ctx, session.CallSessionID, leaseToken, pipelineStatusFailed, pipelineStatusFailed, pipelineStatusSkipped, result.TranscriptSource, err.Error())
		return
	}

	updatedCallRecord := s.updateCallRecordFromHistory(ctx, history)
	postID := s.callRecordPostIDForHistory(ctx, history.ID, history.RoomName, history.RootPostID)
	switch {
	case !updatedCallRecord:
		history.SummaryPostStatus = summaryPostStatusFailed
		history.SummaryPostError = fmt.Sprintf("call record post not found for session=%s room=%s", history.ID, history.RoomName)
		log.Printf("call finalize: %s", history.SummaryPostError)
	case strings.TrimSpace(postID) == "":
		history.SummaryPostStatus = summaryPostStatusFailed
		history.SummaryPostError = "call_record_post_id_empty"
	default:
		history.SummaryPostStatus = summaryPostStatusReady
		history.SummaryPostID = postID
	}
	if _, err := s.store.UpsertHistory(ctx, history); err != nil {
		log.Printf("call finalize: persist call record post id failed room=%s: %v", session.RoomName, err)
		_ = s.updateCallSummaryPipeline(ctx, session.CallSessionID, leaseToken, pipelineStatusFailed, result.TranscriptStatus, pipelineStatusSkipped, result.TranscriptSource, err.Error())
		return
	}
	_ = s.updateCallSummaryPipeline(ctx, session.CallSessionID, leaseToken, pipelineFinalStatus(result), result.TranscriptStatus, pipelineStatusSkipped, result.TranscriptSource, result.TranscriptError)
}

func (s *Service) persistCallRecordingArtifacts(ctx context.Context, session RecordingSession) (CallHistorySession, callSummaryPipelineResult, error) {
	recording := s.transferRecordingToFileService(ctx, session.RecordingPath, session)
	result := s.runCallTranscriptPipeline(ctx, session)
	history, err := s.recordCallHistoryFromRecording(ctx, session, recording, result.Transcript)
	if err != nil {
		return CallHistorySession{}, result, err
	}
	history.TranscriptStatus = result.TranscriptStatus
	history.TranscriptSource = result.TranscriptSource
	history.TranscriptError = result.TranscriptError
	if _, err := s.store.UpsertHistory(ctx, history); err != nil {
		return history, result, err
	}
	return history, result, nil
}

func (s *Service) runCallTranscriptPipeline(ctx context.Context, session RecordingSession) callSummaryPipelineResult {
	out := callSummaryPipelineResult{TranscriptStatus: pipelineStatusProcessing}
	s.waitForRealtimeTranscriptDrain(ctx, session.CallSessionID, realtimeDrainTimeout())
	partialRealtime, realtimeUsed, realtimeComplete := s.assembleRealtimeTranscript(ctx, session.CallSessionID)
	transcript := ""
	switch {
	case realtimeUsed && realtimeComplete:
		transcript = partialRealtime
		out.TranscriptSource = "realtime"
		log.Printf("call transcript: using realtime transcript room=%s len=%d", session.RoomName, len([]rune(transcript)))
	case !realtimeUsed && strings.TrimSpace(session.RecordingPath) != "" && s.isShortAnsweredCall(ctx, session, nil):

		out.TranscriptStatus = pipelineStatusSkipped
		out.TranscriptSource = "none"
		out.TranscriptError = recordingDetailCallTooShort
		return out
	case strings.TrimSpace(session.RecordingPath) == "" || !s.asrEnabled():
		reason := "recording_path_empty"
		if strings.TrimSpace(session.RecordingPath) != "" {
			reason = "speech_to_text_not_configured"
		}
		if !realtimeUsed {
			out.TranscriptStatus = pipelineStatusSkipped
			out.TranscriptSource = "none"
			out.TranscriptError = reason
			return out
		}
		transcript = partialRealtime
		out.TranscriptStatus = pipelineStatusDegraded
		out.TranscriptSource = "realtime_partial"
		out.TranscriptError = "realtime_incomplete_" + reason
	default:
		tr, err := s.transcribeRecording(ctx, strings.TrimSpace(session.RecordingPath))
		switch {
		case err != nil && realtimeUsed:
			log.Printf("call transcript: offline transcription failed room=%s: %v", session.RoomName, err)
			transcript = partialRealtime
			out.TranscriptStatus = pipelineStatusDegraded
			out.TranscriptSource = "realtime_partial"
			out.TranscriptError = "offline_fallback_failed: " + err.Error()
		case err != nil:
			log.Printf("call transcript: offline transcription failed room=%s: %v", session.RoomName, err)
			out.TranscriptStatus, out.TranscriptError = classifyTranscriptError(err)
			return out
		default:
			transcript = sanitizeTranscript(stringFromAny(tr["text"]))
			out.TranscriptSource = "offline_fallback"
			if realtimeUsed {
				out.TranscriptStatus = pipelineStatusDegraded
				out.TranscriptError = "realtime_incomplete_offline_fallback_used"
			}
		}
	}
	out.Transcript = transcript
	if strings.TrimSpace(transcript) == "" {
		out.TranscriptStatus = pipelineStatusSkipped
		out.TranscriptError = "empty_transcript"
		return out
	}
	if out.TranscriptStatus != pipelineStatusDegraded {
		out.TranscriptStatus = pipelineStatusReady
	}
	return out
}

func classifyTranscriptError(err error) (string, string) {
	message := strings.TrimSpace(err.Error())
	if strings.Contains(message, "SUCCESS_WITH_NO_VALID_FRAGMENT") {
		return pipelineStatusSkipped, message
	}
	return pipelineStatusFailed, message
}

func (s *Service) resolveCallParticipantNames(ctx context.Context, usernames []string) []string {
	out := make([]string, 0, len(usernames))
	seen := map[string]struct{}{}
	for _, u := range usernames {
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		if _, ok := seen[strings.ToLower(u)]; ok {
			continue
		}
		seen[strings.ToLower(u)] = struct{}{}
		name := u
		if s.db != nil {
			var dn string
			if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(display_name, ''), username) FROM users WHERE lower(username) = lower($1)`, u).Scan(&dn); err == nil && strings.TrimSpace(dn) != "" {
				name = strings.TrimSpace(dn)
			}
		}
		out = append(out, name)
	}
	return out
}

func (s *Service) postMattermostMessage(ctx context.Context, channelID, rootPostID, message string, props map[string]any, pendingPostID string) (string, error) {
	apiBase := normalizeMattermostAPIURL(s.config.MattermostAPIURL)
	token := strings.TrimSpace(s.config.MattermostBotToken)
	channelID = strings.TrimSpace(channelID)
	if apiBase == "" || token == "" || channelID == "" || strings.TrimSpace(message) == "" {
		return "", fmt.Errorf("mattermost post not configured")
	}
	payload := map[string]any{"channel_id": channelID, "message": message}
	if pendingPostID = strings.TrimSpace(pendingPostID); pendingPostID != "" {
		payload["pending_post_id"] = pendingPostID
	}
	if rootPostID = strings.TrimSpace(rootPostID); rootPostID != "" {
		payload["root_id"] = rootPostID
	}
	if len(props) > 0 {
		payload["props"] = props
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := mattermostCallJSON(ctx, apiBase, token, http.MethodPost, "/posts", payload, &out); err != nil {
		if !mattermostCallForbidden(err) || s.ensureMattermostBotChannelMember(ctx, apiBase, token, channelID) != nil {
			return "", err
		}
		if retryErr := mattermostCallJSON(ctx, apiBase, token, http.MethodPost, "/posts", payload, &out); retryErr != nil {
			return "", retryErr
		}
	}
	return out.ID, nil
}

func sanitizeTranscript(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, strings.TrimRight(line, " \t"))
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
