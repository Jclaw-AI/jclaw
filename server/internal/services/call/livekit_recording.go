package call

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/serviceauth"
)

type recordingStateFile struct {
	Sessions map[string]RecordingSession `json:"sessions"`
}

type RecordingSession struct {
	SessionID         string `json:"sessionId"`
	Mode              string `json:"mode"`
	Status            string `json:"status"`
	CallID            string `json:"callId,omitempty"`
	ChannelID         string `json:"channelId,omitempty"`
	RoomName          string `json:"roomName"`
	RootPostID        string `json:"rootPostId,omitempty"`
	CallSessionID     string `json:"callSessionId,omitempty"`
	Title             string `json:"title,omitempty"`
	RequesterUserID   string `json:"requesterUserId,omitempty"`
	RequesterUsername string `json:"requesterUsername,omitempty"`

	InitiatedByUserID          string   `json:"initiatedByUserId,omitempty"`
	InitiatedByUsername        string   `json:"initiatedByUsername,omitempty"`
	InvitedUsernames           []string `json:"invitedUsernames,omitempty"`
	RecordingEgressID          string   `json:"recordingEgressId,omitempty"`
	RecordingRequestedAt       string   `json:"recordingRequestedAt,omitempty"`
	RecordingStopRequestedAt   string   `json:"recordingStopRequestedAt,omitempty"`
	RecordingPath              string   `json:"recordingPath,omitempty"`
	IngressID                  string   `json:"ingressId,omitempty"`
	IngressURL                 string   `json:"ingressUrl,omitempty"`
	IngressStreamKey           string   `json:"ingressStreamKey,omitempty"`
	IngressInputType           string   `json:"ingressInputType,omitempty"`
	IngressParticipantIdentity string   `json:"ingressParticipantIdentity,omitempty"`
	CreatedAt                  string   `json:"createdAt"`
	UpdatedAt                  string   `json:"updatedAt"`
	LastWebhookError           string   `json:"lastWebhookError,omitempty"`
	VoiceReminderAudioURL      string   `json:"voiceReminderAudioUrl,omitempty"`
	VoiceReminderChars         int      `json:"voiceReminderChars,omitempty"`
	VoiceReminderReason        string   `json:"voiceReminderReason,omitempty"`
	TaskID                     string   `json:"taskId,omitempty"`
	ReminderID                 string   `json:"reminderId,omitempty"`
	TriggerType                string   `json:"triggerType,omitempty"`
	ReminderAttempt            int      `json:"reminderAttempt,omitempty"`

	RecordingMode         string                 `json:"recordingMode,omitempty"`
	TrackEgresses         []RecordingTrackEgress `json:"trackEgresses,omitempty"`
	RecordingMixClaimedAt string                 `json:"recordingMixClaimedAt,omitempty"`
}

var recordingStateMu sync.Mutex

const (
	pwaRecordingStatusWaitingForParticipants = "waiting_for_participants"
	pwaRecordingStatusWaitingTimeout         = "waiting_for_participants_timeout"
	pwaRecordingStatusStoppingNotEnough      = "stopping_not_enough_participants"
)

const pwaRecordingAnswerQuorumTimeout = 30 * time.Second

func (s *Service) handlePwaCallRecordingRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	auth, ok := s.resolveCallBridgeAuth(w, r)
	if !ok {
		return
	}
	body, valid := readBodyMap(w, r)
	if !valid {
		return
	}
	session, err := s.registerPwaCallRecording(r.Context(), body, auth)
	if err != nil {
		writeJSON(w, errorStatus(err), map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "authMode": auth.Mode, "session": session.client(s.config)})
}

func (s *Service) handlePwaCallRecordingStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	auth, ok := s.resolveCallBridgeAuth(w, r)
	if !ok {
		return
	}
	body, valid := readBodyMap(w, r)
	if !valid {
		return
	}
	session, err := s.startPwaCallRecording(r.Context(), body, auth)
	if err != nil {
		writeJSON(w, errorStatus(err), map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "authMode": auth.Mode, "session": session.client(s.config)})
}

func (s *Service) handlePwaCallRecordingStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	auth, ok := s.resolveCallBridgeAuth(w, r)
	if !ok {
		return
	}
	body, valid := readBodyMap(w, r)
	if !valid {
		return
	}
	room := firstString(stringFrom(body, "roomName"), stringFrom(body, "room"))
	session, err := s.stopPwaCallRecording(r.Context(), room)
	if err != nil {
		writeJSON(w, errorStatus(err), map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "authMode": auth.Mode, "session": session.client(s.config)})
}

func (s *Service) handlePwaCallRecordingStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if _, ok := s.resolveCallBridgeAuth(w, r); !ok {
		return
	}
	body, valid := readBodyMap(w, r)
	if !valid {
		return
	}
	room := firstString(stringFrom(body, "roomName"), stringFrom(body, "room"))
	session, found, err := s.findRecordingByRoom(room)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": "recording session not found", "session": nil})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "session": session.client(s.config), "recording": session.client(s.config)})
}

func (s *Service) handleCallsBridgeStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	auth, ok := s.resolveCallBridgeAuth(w, r)
	if !ok {
		return
	}
	body, valid := readBodyMap(w, r)
	if !valid {
		return
	}
	session, err := s.startCallsBridgeRecording(r.Context(), body, auth, "")
	if err != nil {
		writeJSON(w, errorStatus(err), map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "authMode": auth.Mode, "initiatedByUserId": auth.UserID, "initiatedByUsername": auth.Username, "session": session.client(s.config), "jobState": session.jobState()})
}

func (s *Service) handleCallsBridgeStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	auth, ok := s.resolveCallBridgeAuth(w, r)
	if !ok {
		return
	}
	body, valid := readBodyMap(w, r)
	if !valid {
		return
	}
	session, err := s.stopCallsBridgeRecording(r.Context(), stringFrom(body, "sessionId"), stringFrom(body, "callId"))
	if err != nil {
		writeJSON(w, errorStatus(err), map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "authMode": auth.Mode, "initiatedByUserId": auth.UserID, "initiatedByUsername": auth.Username, "session": session.client(s.config), "jobState": session.jobState()})
}

func (s *Service) handleMattermostCallsPlugin(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/plugins/com.mattermost.calls/calls/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] != "recording" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	auth, ok := s.resolveCallBridgeAuth(w, r)
	if !ok {
		return
	}
	body, valid := readBodyMap(w, r)
	if !valid {
		return
	}
	body["callId"] = parts[0]
	switch parts[2] {
	case "start":
		session, err := s.startCallsBridgeRecording(r.Context(), body, auth, parts[0])
		if err != nil {
			writeJSON(w, errorStatus(err), map[string]any{"ok": false, "compat": true, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "compat": true, "authMode": auth.Mode, "initiatedByUserId": auth.UserID, "initiatedByUsername": auth.Username, "session": session.client(s.config), "jobState": session.jobState()})
	case "stop":
		session, err := s.stopCallsBridgeRecording(r.Context(), "", parts[0])
		if err != nil {
			writeJSON(w, errorStatus(err), map[string]any{"ok": false, "compat": true, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "compat": true, "authMode": auth.Mode, "initiatedByUserId": auth.UserID, "initiatedByUsername": auth.Username, "session": session.client(s.config), "jobState": session.jobState()})
	default:
		http.NotFound(w, r)
	}
}

func (s *Service) handleLiveKitTranscribe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if _, ok := s.resolveCallBridgeAuth(w, r); !ok {
		return
	}
	if !s.asrEnabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": errSpeechNotConfigured.Error()})
		return
	}
	contentType := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if !strings.HasPrefix(contentType, "audio/") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "只支持音频转写"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 24*1024*1024+1))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if len(body) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "empty audio body"})
		return
	}
	if len(body) > 24*1024*1024 {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"ok": false, "error": "audio too large"})
		return
	}
	ext := audioExtFromContentType(contentType)
	root := filepath.Join(s.config.LiveKitRecordingsDir, "chat-voice")
	if err := os.MkdirAll(root, 0o700); err != nil {
		fallbackRoot := filepath.Join(os.TempDir(), "jclaw-chat-voice")
		if fallbackErr := os.MkdirAll(fallbackRoot, 0o700); fallbackErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		log.Printf("livekit transcribe: recordings dir %q unavailable (%v), using temp dir %q", root, err, fallbackRoot)
		root = fallbackRoot
	}
	tmpDir, err := os.MkdirTemp(root, "upload-")
	if err != nil {
		fallbackRoot := filepath.Join(os.TempDir(), "jclaw-chat-voice")
		if fallbackErr := os.MkdirAll(fallbackRoot, 0o700); fallbackErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		log.Printf("livekit transcribe: temp dir under %q failed (%v), using %q", root, err, fallbackRoot)
		tmpDir, err = os.MkdirTemp(fallbackRoot, "upload-")
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	}
	defer os.RemoveAll(tmpDir)
	tmpFile := filepath.Join(tmpDir, "voice-input."+ext)
	if err := os.WriteFile(tmpFile, body, 0o600); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	transcript, err := s.transcribeRecording(r.Context(), tmpFile)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	text := firstString(stringFromAny(transcript["cleaned_text"]), stringFromAny(transcript["full_text"]), stringFromAny(transcript["text"]))
	if text == "" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"ok": false, "error": "没有识别出有效文字"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"text":     text,
		"language": stringFromAny(transcript["language"]),
		"duration": transcript["duration"],
		"provider": stringFromAny(transcript["provider"]),
	})
}

func (s *Service) handleLiveKitWebhook(w http.ResponseWriter, r *http.Request) {
	s.handleRecordingWebhook(w, r, "pwa-call")
}

func (s *Service) handleCallsBridgeWebhook(w http.ResponseWriter, r *http.Request) {
	s.handleRecordingWebhook(w, r, "calls-recording-bridge")
}

func (s *Service) handleRecordingWebhook(w http.ResponseWriter, r *http.Request, mode string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}

	if strings.TrimSpace(s.config.LiveKitAPIKey) == "" || strings.TrimSpace(s.config.LiveKitAPISecret) == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "webhook unavailable"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if err := verifyLiveKitWebhook(body, r.Header.Get("Authorization"), s.config.LiveKitAPIKey, s.config.LiveKitAPISecret, time.Now()); err != nil {
		log.Printf("[jclaw-call] livekit webhook rejected mode=%s remote=%s: %v", mode, r.RemoteAddr, err)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid webhook signature"})
		return
	}
	var event map[string]any
	if err := json.Unmarshal(body, &event); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid webhook body"})
		return
	}
	roomName := firstString(
		stringFromAny(mapFromAny(event["room"])["name"]),
		stringFromAny(mapFromAny(event["egressInfo"])["roomName"]),
		stringFromAny(mapFromAny(event["egress_info"])["room_name"]),
	)
	if roomName == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ignored": "missing-room"})
		return
	}
	eventName := strings.ToLower(stringFromAny(event["event"]))
	session, found, err := s.findRecordingForWebhook(roomName, mode, eventName, event)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ignored": "unknown-room", "roomName": roomName})
		return
	}
	if eventName == "track_published" && session.isTrackRecording() {
		if handled, payload := s.handleTrackRecordingPublished(r.Context(), session, event); handled {
			writeJSON(w, http.StatusOK, payload)
			return
		}
	}
	if handled, payload := s.handleScreenShareWebhook(r.Context(), session, eventName, event); handled {
		writeJSON(w, http.StatusOK, payload)
		return
	}
	patch := map[string]any{"updatedAt": nowISO(), "lastWebhookError": ""}
	switch eventName {
	case "participant_joined":
		if session.Mode == "voice-reminder" {

			if started, ok := s.handleVoiceReminderAnswered(r.Context(), session, event); ok {
				session = started
			}
			patch["status"] = firstString(session.Status, "playing")
			break
		}

		if invite, reconciled, reconcileErr := s.reconcileCallAnsweredFromLiveKit(r.Context(), session, event); reconcileErr != nil {
			log.Printf("[jclaw-call] reconcile participant join failed room=%s session=%s: %v", session.RoomName, session.CallSessionID, reconcileErr)
		} else if reconciled {
			s.publishCallAnswered(r.Context(), invite, liveKitParticipantUsername(
				stringFromAny(mapFromAny(event["participant"])["name"]),
				stringFromAny(mapFromAny(event["participant"])["identity"]),
			))
		}

		if started, ok := s.maybeAutoStartPwaRecording(r.Context(), session, event); ok {
			session = started
		}
		if session.isTrackRecording() && (session.RecordingMixClaimedAt != "" || session.RecordingStopRequestedAt != "") {

		} else if session.RecordingEgressID != "" {
			patch["status"] = "recording"
		} else if isActiveRecordingStatus(session.Status) {
			patch["status"] = session.Status
		}
	case "participant_left":

		if session.RecordingEgressID != "" && session.RecordingStopRequestedAt == "" {
			if humans, herr := s.roomHumanParticipantCount(r.Context(), session.RoomName); herr == nil && humans == 0 {
				_ = s.stopRecordingEgresses(r.Context(), session)
				patch["recordingStopRequestedAt"] = nowISO()
				patch["status"] = pwaRecordingStatusStoppingNotEnough
			}

		}
	case "room_finished":

		if session.Mode == "pwa-call" && strings.TrimSpace(session.CallSessionID) != "" {
			endedAt := time.Now().UTC()
			invite, finalized, finalizeErr := s.store.FinalizeRoomEnded(r.Context(), session.CallSessionID, endedAt)
			if finalizeErr != nil {
				log.Printf("[jclaw-call] finalize room-ended session=%s room=%s: %v", session.CallSessionID, session.RoomName, finalizeErr)
			} else if finalized {
				s.invalidateIncoming(invite.Participants...)
				s.updateCallRecord(r.Context(), invite, "room-finished")
				s.dispatchPwaCallEvent(r.Context(), invite.Participants, map[string]any{
					"kind": "call-ended", "room": invite.Room, "channel_id": invite.ChannelID,
					"call_session_id": invite.CallSessionID, "actor": "system", "actor_display": "系统",
					"reason": "room-finished", "at": endedAt.Format(time.RFC3339),
				})
			}
		}
		if session.RecordingEgressID != "" && session.RecordingStopRequestedAt == "" {
			patch["recordingStopRequestedAt"] = nowISO()
			patch["status"] = "stopping"
		}
		if session.RecordingEgressID == "" {

			archived := session
			s.goBackground(func() { s.archiveUnrecordedCallAfterRoomFinished(archived) })
		}
	case "egress_ended":
		if session.isTrackRecording() {

			if entry, ok := trackEgressFromInfo(mapFromAny(firstNonNil(event["egressInfo"], event["egress_info"])), s.config); ok {
				patch["trackEgress"] = entry
			}
			break
		}
		patch["status"] = "completed"
		patch["recordingStopRequestedAt"] = firstString(session.RecordingStopRequestedAt, nowISO())
		if filePath := recordingPathFromWebhook(event, s.config); filePath != "" {
			patch["recordingPath"] = filePath
		} else {

			if summary := egressEndedSummary(event); summary != "" {
				patch["lastWebhookError"] = summary
			}
		}
	default:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ignored": firstString(eventName, "unknown"), "roomName": roomName, "sessionId": session.SessionID})
		return
	}
	updated, err := s.patchRecordingSession(session.SessionID, patch)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if session.isTrackRecording() && (eventName == "egress_ended" || eventName == "room_finished" || eventName == "participant_left") {
		s.maybeFinalizeTrackRecording(r.Context(), updated)
	} else if eventName == "egress_ended" {

		if err := s.queueCallSummaryPipeline(r.Context(), updated.CallSessionID); err != nil {
			log.Printf("[jclaw-call] queue summary pipeline session=%s room=%s: %v", updated.CallSessionID, updated.RoomName, err)
		}
		archived := updated
		s.goBackground(func() { s.finalizeCallRecording(archived) })
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "roomName": roomName, "sessionId": updated.SessionID, "session": updated.client(s.config)})
}

func (s *Service) reconcileCallAnsweredFromLiveKit(ctx context.Context, session RecordingSession, event map[string]any) (CallInvite, bool, error) {
	if session.Mode != "pwa-call" || strings.TrimSpace(session.CallSessionID) == "" {
		return CallInvite{}, false, nil
	}
	participant := mapFromAny(event["participant"])
	if len(participant) == 0 || isEgressWebhookParticipant(participant) {
		return CallInvite{}, false, nil
	}
	username := liveKitParticipantUsername(
		stringFromAny(participant["name"]),
		stringFromAny(participant["identity"]),
	)
	if username == "" {
		return CallInvite{}, false, nil
	}
	status, found, err := s.store.ParticipantStatus(ctx, session.CallSessionID, username)
	if err != nil || !found {
		return CallInvite{}, false, err
	}
	if status != "ringing" && status != "invited" {
		return CallInvite{}, false, nil
	}
	invite, marked, err := s.store.Mark(ctx, session.CallSessionID, username, "joined")
	if err != nil || !marked {
		return CallInvite{}, false, err
	}
	s.invalidateIncoming(username)
	return invite, true, nil
}

func (s *Service) handleRecordingFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/livekit/recording-file/"), "/")
	filePath, err := s.resolveSignedRecordingFile(rest, r.URL.Query().Get("expires"), r.URL.Query().Get("sig"))
	if err != nil {
		writeJSON(w, errorStatus(err), map[string]any{"ok": false, "error": err.Error()})
		return
	}
	http.ServeFile(w, r, filePath)
}

func (s *Service) registerPwaCallRecording(_ context.Context, body map[string]any, auth callBridgeAuth) (RecordingSession, error) {
	roomName := firstString(stringFrom(body, "roomName"), stringFrom(body, "room"))
	channelID := firstString(stringFrom(body, "channelId"), stringFrom(body, "channel_id"))
	if roomName == "" {
		return RecordingSession{}, badRequest("roomName required")
	}
	if channelID == "" {
		return RecordingSession{}, badRequest("channelId required")
	}
	session := RecordingSession{
		SessionID:         "pwa-" + slugToken(roomName),
		Mode:              "pwa-call",
		Status:            "registered",
		RoomName:          roomName,
		ChannelID:         channelID,
		RootPostID:        firstString(stringFrom(body, "rootPostId"), stringFrom(body, "root_post_id")),
		CallSessionID:     firstString(stringFrom(body, "callSessionId"), stringFrom(body, "call_session_id"), stringFrom(body, "rootPostId"), stringFrom(body, "root_post_id")),
		Title:             firstString(stringFrom(body, "title"), "PWA call "+channelID),
		RequesterUserID:   firstString(auth.UserID, stringFrom(body, "requesterUserId")),
		RequesterUsername: firstString(auth.Username, stringFrom(body, "requesterUsername")),
		InvitedUsernames:  uniqueUsernames(stringSliceFromAny(body["invitedUsernames"], body["invited_usernames"], body["participantUsernames"], body["participant_usernames"])),
		CreatedAt:         nowISO(),
		UpdatedAt:         nowISO(),
	}
	return s.upsertRecordingSession(session)
}

func (s *Service) ensurePwaRecordingRegistered(ctx context.Context, body map[string]any, auth callBridgeAuth) (RecordingSession, error) {
	roomName := firstString(stringFrom(body, "roomName"), stringFrom(body, "room"))
	if roomName == "" {
		return RecordingSession{}, badRequest("roomName required")
	}
	if existing, found, err := s.findRecordingByRoom(roomName); err != nil {
		return RecordingSession{}, err
	} else if found {
		return existing, nil
	}
	return s.registerPwaCallRecording(ctx, body, auth)
}

func (s *Service) maybeAutoStartPwaRecording(ctx context.Context, session RecordingSession, event map[string]any) (RecordingSession, bool) {
	if session.Mode != "pwa-call" {
		return session, false
	}
	if session.RecordingEgressID != "" || isActiveRecordingStatus(session.Status) {
		return session, false
	}
	min := s.pwaRecordingMinParticipants()
	humanCount := humanParticipantCountFromWebhook(event)
	if humanCount < min {
		if liveCount, err := s.roomHumanParticipantCount(ctx, session.RoomName); err == nil {
			humanCount = liveCount
		}
	}
	if humanCount < min {
		log.Printf("[jclaw-call] pwa-call auto-start skipped room=%s humans=%d/%d", session.RoomName, humanCount, min)
		if updated, err := s.markPwaRecordingWaitingForParticipants(session, humanCount, min, "webhook"); err == nil {
			return updated, false
		}
		return session, false
	}
	started, err := s.startPwaCallRecording(ctx, map[string]any{
		"roomName":         session.RoomName,
		"channelId":        session.ChannelID,
		"rootPostId":       session.RootPostID,
		"callSessionId":    session.CallSessionID,
		"title":            session.Title,
		"invitedUsernames": session.InvitedUsernames,
	}, callBridgeAuth{Mode: "auto", UserID: session.RequesterUserID, Username: session.RequesterUsername})
	if err != nil {
		log.Printf("[jclaw-call] pwa-call auto-start failed room=%s: %v", session.RoomName, err)
		return session, false
	}
	log.Printf("[jclaw-call] pwa-call auto-start ok room=%s egress=%s humans=%d/%d", session.RoomName, started.RecordingEgressID, humanCount, min)
	return started, true
}

func (s *Service) pwaRecordingMinParticipants() int {
	if s.config.RecordingMinParticipants < 2 {
		return 2
	}
	return s.config.RecordingMinParticipants
}

func (s *Service) markPwaRecordingWaitingForParticipants(session RecordingSession, humans, min int, source string) (RecordingSession, error) {
	return s.patchRecordingSession(session.SessionID, map[string]any{
		"status":           pwaRecordingStatusWaitingForParticipants,
		"lastWebhookError": fmt.Sprintf("%s: waiting for participants %d/%d", firstString(source, "recording"), humans, min),
	})
}

func (s *Service) startPwaRecordingAfterAnswer(parent context.Context, invite CallInvite) {
	if strings.TrimSpace(invite.Room) == "" || strings.TrimSpace(invite.ChannelID) == "" || strings.TrimSpace(invite.CallSessionID) == "" {
		return
	}
	if err := s.requireLiveKitConfigured(); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, pwaRecordingAnswerQuorumTimeout)
	defer cancel()
	body := map[string]any{
		"roomName":         invite.Room,
		"channelId":        invite.ChannelID,
		"rootPostId":       s.callRecordPostID(ctx, invite.CallSessionID),
		"callSessionId":    invite.CallSessionID,
		"title":            "PWA call " + invite.ChannelID,
		"invitedUsernames": withoutUsername(invite.Participants, invite.Caller),
	}
	auth := callBridgeAuth{Mode: "auto", Username: invite.Caller}
	session, err := s.ensurePwaRecordingRegistered(ctx, body, auth)
	if err != nil {
		log.Printf("[jclaw-call] pwa-call recording answer guard register failed room=%s: %v", invite.Room, err)
		return
	}
	min := s.pwaRecordingMinParticipants()
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		humans, herr := s.roomHumanParticipantCount(ctx, invite.Room)
		if herr == nil && humans >= min {
			started, serr := s.startPwaCallRecording(ctx, body, auth)
			if serr != nil {
				log.Printf("[jclaw-call] pwa-call recording answer guard start failed room=%s humans=%d/%d: %v", invite.Room, humans, min, serr)
				return
			}
			if strings.TrimSpace(started.RecordingEgressID) != "" || (started.isTrackRecording() && strings.EqualFold(started.Status, "recording")) {
				log.Printf("[jclaw-call] pwa-call recording answer guard start ok room=%s egress=%s humans=%d/%d", invite.Room, started.RecordingEgressID, humans, min)
				return
			}
			session = started
		}
		if herr == nil {
			if updated, uerr := s.markPwaRecordingWaitingForParticipants(session, humans, min, "answer"); uerr == nil {
				session = updated
			}
		}
		select {
		case <-ctx.Done():
			_, _ = s.patchRecordingSession(session.SessionID, map[string]any{
				"status":           pwaRecordingStatusWaitingTimeout,
				"lastWebhookError": fmt.Sprintf("answer: waiting for participants timed out after %s", pwaRecordingAnswerQuorumTimeout),
			})
			return
		case <-ticker.C:
		}
	}
}

func isActiveRecordingStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "recording", "stopping", "completed", "archived":
		return true
	default:
		return false
	}
}

func humanParticipantCountFromWebhook(event map[string]any) int {
	room := mapFromAny(event["room"])
	count := firstIntFromAny(room["numParticipants"], room["num_participants"])
	participant := mapFromAny(event["participant"])
	if len(participant) > 0 && isEgressWebhookParticipant(participant) && count > 0 {
		count--
	}
	if count < 0 {
		return 0
	}
	return count
}

func isEgressWebhookParticipant(participant map[string]any) bool {
	identity := stringFromAny(firstNonNil(participant["identity"]))
	kind := strings.ToLower(stringFromAny(firstNonNil(participant["kind"], participant["participantKind"], participant["participant_kind"])))
	return strings.HasPrefix(identity, "EG_") || kind == "egress" || kind == "3"
}

func firstIntFromAny(values ...any) int {
	for _, value := range values {
		switch typed := value.(type) {
		case nil:
			continue
		case float64:
			return int(typed)
		case int:
			return typed
		case int64:
			return int(typed)
		case json.Number:
			if n, err := typed.Int64(); err == nil {
				return int(n)
			}
		case string:
			if n, err := parseInt64(strings.TrimSpace(typed)); err == nil {
				return int(n)
			}
		}
	}
	return 0
}

func (s *Service) startPwaCallRecording(ctx context.Context, body map[string]any, auth callBridgeAuth) (RecordingSession, error) {
	roomName := firstString(stringFrom(body, "roomName"), stringFrom(body, "room"))

	lock := s.recordingStartLock(roomName)
	lock.Lock()
	defer lock.Unlock()

	if roomName != "" {
		if existing, found, ferr := s.findRecordingByRoom(roomName); ferr == nil && found && existing.isTrackRecording() &&
			!strings.EqualFold(existing.Status, "error") {

			return s.resumePwaTrackRecording(ctx, existing)
		}
		if existing, found, ferr := s.findRecordingByRoom(roomName); ferr == nil && found &&
			existing.RecordingEgressID != "" && existing.RecordingStopRequestedAt == "" &&
			strings.EqualFold(existing.Status, "recording") && s.recordingEgressActive(ctx, existing) {
			return existing, nil
		}
	}
	session, err := s.registerPwaCallRecording(ctx, body, auth)
	if err != nil {
		return RecordingSession{}, err
	}
	if err := s.requireLiveKitConfigured(); err != nil {
		return RecordingSession{}, err
	}
	metadataBody, _ := json.Marshal(map[string]any{
		"mode":          "pwa-call",
		"sessionId":     session.SessionID,
		"channelId":     session.ChannelID,
		"rootPostId":    session.RootPostID,
		"callSessionId": session.CallSessionID,
		"createdAt":     session.CreatedAt,
	})
	_, _ = s.liveKitPost(ctx, "/twirp/livekit.RoomService/CreateRoom", map[string]any{
		"name":             session.RoomName,
		"emptyTimeout":     900,
		"departureTimeout": 60,
		"metadata":         string(metadataBody),
	}, session.RoomName, false)
	min := s.pwaRecordingMinParticipants()
	humans, herr := s.roomHumanParticipantCount(ctx, session.RoomName)
	if herr != nil {
		updated, _ := s.patchRecordingSession(session.SessionID, map[string]any{
			"status":           pwaRecordingStatusWaitingForParticipants,
			"lastWebhookError": "participant_count_unavailable: " + herr.Error(),
		})
		log.Printf("[jclaw-call] pwa-call recording delayed room=%s humans=unknown/%d err=%v", session.RoomName, min, herr)
		return updated, nil
	}
	if humans < min {
		updated, _ := s.markPwaRecordingWaitingForParticipants(session, humans, min, "start")
		log.Printf("[jclaw-call] pwa-call recording delayed room=%s humans=%d/%d", session.RoomName, humans, min)
		return updated, nil
	}
	if s.trackRecordingEnabled() {
		return s.beginPwaTrackRecording(ctx, session)
	}
	egress, err := s.liveKitPost(ctx, "/twirp/livekit.Egress/StartRoomCompositeEgress", s.roomCompositeEgressPayload(session.RoomName), session.RoomName, false)
	if err != nil {
		updated, _ := s.patchRecordingSession(session.SessionID, map[string]any{"status": "error", "lastWebhookError": err.Error()})
		return updated, err
	}
	return s.patchRecordingSession(session.SessionID, map[string]any{
		"status":               "recording",
		"recordingEgressId":    firstString(stringFromAny(egress["egressId"]), stringFromAny(egress["egress_id"])),
		"recordingRequestedAt": nowISO(),
		"lastWebhookError":     "",
	})
}

func (s *Service) recordingStartLock(roomName string) *sync.Mutex {

	var hash uint32 = 2166136261
	for i := 0; i < len(roomName); i++ {
		hash ^= uint32(roomName[i])
		hash *= 16777619
	}
	return &s.recordingStartMu[hash%uint32(len(s.recordingStartMu))]
}

func (s *Service) stopPwaCallRecording(ctx context.Context, roomName string) (RecordingSession, error) {
	session, found, err := s.findRecordingByRoom(roomName)
	if err != nil {
		return RecordingSession{}, err
	}
	if !found {
		return RecordingSession{}, badRequest("未找到可停止的 PWA 录音会话")
	}
	if session.RecordingEgressID != "" && session.RecordingStopRequestedAt == "" {

		humans, herr := s.roomHumanParticipantCount(ctx, session.RoomName)
		if herr != nil || humans > 0 {
			log.Printf("[jclaw-call] recording stop ignored room=%s humansRemaining=%d err=%v (keep recording while a participant may reconnect)", session.RoomName, humans, herr)
			return session, nil
		}
		if err := s.stopRecordingEgresses(ctx, session); err != nil {
			return session, err
		}
		updated, err := s.patchRecordingSession(session.SessionID, map[string]any{"status": pwaRecordingStatusStoppingNotEnough, "recordingStopRequestedAt": nowISO(), "lastWebhookError": ""})
		if err == nil && updated.isTrackRecording() {
			s.maybeFinalizeTrackRecording(ctx, updated)
		}
		return updated, err
	}

	return session, nil
}

func (s *Service) roomHumanParticipantCount(ctx context.Context, roomName string) (int, error) {
	data, err := s.liveKitPost(ctx, "/twirp/livekit.RoomService/ListParticipants", map[string]any{"room": roomName}, roomName, false)
	if err != nil {
		return -1, err
	}
	list, _ := data["participants"].([]any)
	humans := 0
	for _, item := range list {
		if isHumanLiveKitParticipant(mapFromAny(item)) {
			humans++
		}
	}
	return humans, nil
}

func isHumanLiveKitParticipant(p map[string]any) bool {
	identity := stringFromAny(firstNonNil(p["identity"]))
	kind := strings.ToLower(stringFromAny(firstNonNil(p["kind"], p["participantKind"], p["participant_kind"])))
	if isEgressWebhookParticipant(p) || strings.HasPrefix(identity, "EG_") || strings.HasPrefix(strings.ToLower(identity), "jclaw-voice-agent-") ||
		kind == "egress" || kind == "2" || kind == "agent" || kind == "4" ||
		kind == "ingress" || kind == "1" {
		return false
	}
	return true
}

func (s *Service) recordingEgressActive(ctx context.Context, session RecordingSession) bool {
	if strings.TrimSpace(session.RecordingEgressID) == "" {
		return false
	}
	egress, err := s.liveKitPost(ctx, "/twirp/livekit.Egress/ListEgress", map[string]any{"egressId": session.RecordingEgressID}, session.RoomName, false)
	if err != nil {
		return false
	}
	info := egressInfoFromListResponse(egress, session.RecordingEgressID)
	if len(info) == 0 {
		return false
	}
	switch normalizedEgressStatus(firstNonNil(info["status"], info["Status"])) {
	case "starting", "active", "ending":
		return true
	default:
		return false
	}
}

func (s *Service) reconcileRecordingSessionFromLiveKit(ctx context.Context, session RecordingSession) (RecordingSession, bool) {
	if session.isTrackRecording() {
		return s.reconcileTrackRecordingFromLiveKit(ctx, session)
	}
	if strings.TrimSpace(session.RecordingEgressID) == "" {
		return session, false
	}
	if strings.EqualFold(session.Status, "completed") && strings.TrimSpace(session.RecordingPath) != "" {
		return session, false
	}
	egress, err := s.liveKitPost(ctx, "/twirp/livekit.Egress/ListEgress", map[string]any{
		"egressId": session.RecordingEgressID,
	}, session.RoomName, false)
	if err != nil {
		return session, false
	}
	info := egressInfoFromListResponse(egress, session.RecordingEgressID)
	if len(info) == 0 {
		return session, false
	}
	status := normalizedEgressStatus(firstNonNil(info["status"], info["Status"]))
	if status == "" || status == "starting" || status == "active" || status == "ending" {
		return session, false
	}
	patch := map[string]any{"updatedAt": nowISO()}
	if session.RecordingStopRequestedAt == "" {
		patch["recordingStopRequestedAt"] = nowISO()
	}
	if status == "complete" || status == "completed" {
		patch["status"] = "completed"
		patch["lastWebhookError"] = ""
		if filePath := recordingPathFromWebhook(map[string]any{"egressInfo": info}, s.config); filePath != "" {
			patch["recordingPath"] = filePath
		}
	} else {
		patch["status"] = "error"
		patch["lastWebhookError"] = firstString(
			stringFromAny(info["error"]),
			stringFromAny(info["Error"]),
			stringFromAny(info["details"]),
			"LiveKit egress "+status,
		)
	}
	updated, err := s.patchRecordingSession(session.SessionID, patch)
	if err != nil {
		return session, false
	}
	if !strings.EqualFold(session.Status, "completed") && strings.EqualFold(updated.Status, "completed") {
		if err := s.queueCallSummaryPipeline(ctx, updated.CallSessionID); err != nil {
			log.Printf("[jclaw-call] queue reconciled summary pipeline session=%s room=%s: %v", updated.CallSessionID, updated.RoomName, err)
		}
		archived := updated
		s.goBackground(func() { s.finalizeCallRecording(archived) })
	}
	return updated, true
}

func (s *Service) startCallsBridgeRecording(ctx context.Context, body map[string]any, auth callBridgeAuth, callIDFromPath string) (RecordingSession, error) {
	callID := firstString(callIDFromPath, stringFrom(body, "callId"))
	channelID := firstString(stringFrom(body, "channelId"), stringFrom(body, "channel_id"), callID)
	if callID == "" {
		return RecordingSession{}, badRequest("callId is required")
	}
	if channelID == "" {
		return RecordingSession{}, badRequest("channelId is required")
	}
	if existing, found, _ := s.findActiveBridgeByCall(callID); found {
		existing.Status = firstString(existing.Status, "awaiting-bridge")
		return existing, nil
	}
	if err := s.requireLiveKitConfigured(); err != nil {
		return RecordingSession{}, err
	}
	sessionID := "cb-" + slugToken(callID) + "-" + time.Now().UTC().Format("20060102150405")
	roomName := "calls-bridge-" + slugToken(callID) + "-" + time.Now().UTC().Format("150405")
	participantIdentity := sanitizeLiveKitIdentity("calls-bridge-" + sessionID + "-ingress")
	metadataBody, _ := json.Marshal(map[string]any{
		"mode":        "calls-recording-bridge",
		"sessionId":   sessionID,
		"callId":      callID,
		"channelId":   channelID,
		"rootPostId":  stringFrom(body, "postId"),
		"title":       stringFrom(body, "title"),
		"createdAt":   nowISO(),
		"initiatedBy": firstString(auth.Username, stringFrom(body, "initiatedByUsername")),
	})
	if _, err := s.liveKitPost(ctx, "/twirp/livekit.RoomService/CreateRoom", map[string]any{
		"name":             roomName,
		"emptyTimeout":     900,
		"departureTimeout": 60,
		"metadata":         string(metadataBody),
	}, roomName, false); err != nil {
		return RecordingSession{}, err
	}
	ingressSpec := bridgeIngressSpec(env("CALLS_BRIDGE_INGRESS_TYPE", "rtmp"))
	ingress, err := s.liveKitPost(ctx, "/twirp/livekit.Ingress/CreateIngress", map[string]any{
		"inputType":           ingressSpec.InputType,
		"roomName":            roomName,
		"name":                truncateForCall("Calls Bridge "+roomName, 128),
		"participantIdentity": participantIdentity,
		"participantName":     truncateForCall("Calls Bridge "+callID, 128),
		"enableTranscoding":   ingressSpec.EnableTranscoding,
	}, roomName, true)
	if err != nil {
		return RecordingSession{}, err
	}
	egress, err := s.liveKitPost(ctx, "/twirp/livekit.Egress/StartRoomCompositeEgress", s.roomCompositeEgressPayload(roomName), roomName, false)
	if err != nil {
		return RecordingSession{}, err
	}
	now := nowISO()
	session := RecordingSession{
		SessionID:                  sessionID,
		Mode:                       "calls-recording-bridge",
		Status:                     "awaiting-bridge",
		CallID:                     callID,
		ChannelID:                  channelID,
		RoomName:                   roomName,
		RootPostID:                 stringFrom(body, "postId"),
		Title:                      stringFrom(body, "title"),
		InitiatedByUserID:          firstString(auth.UserID, stringFrom(body, "initiatedByUserId")),
		InitiatedByUsername:        firstString(auth.Username, stringFrom(body, "initiatedByUsername")),
		IngressID:                  firstString(stringFromAny(ingress["ingressId"]), stringFromAny(ingress["ingress_id"])),
		IngressURL:                 stringFromAny(ingress["url"]),
		IngressStreamKey:           firstString(stringFromAny(ingress["streamKey"]), stringFromAny(ingress["stream_key"])),
		IngressInputType:           ingressSpec.Name,
		IngressParticipantIdentity: participantIdentity,
		RecordingEgressID:          firstString(stringFromAny(egress["egressId"]), stringFromAny(egress["egress_id"])),
		RecordingRequestedAt:       now,
		CreatedAt:                  now,
		UpdatedAt:                  now,
	}
	return s.upsertRecordingSession(session)
}

func (s *Service) stopCallsBridgeRecording(ctx context.Context, sessionID string, callID string) (RecordingSession, error) {
	var session RecordingSession
	var found bool
	var err error
	if strings.TrimSpace(sessionID) != "" {
		session, found, err = s.findRecordingByID(sessionID)
	} else {
		session, found, err = s.findActiveBridgeByCall(callID)
	}
	if err != nil {
		return RecordingSession{}, err
	}
	if !found {
		return RecordingSession{}, badRequest("未找到可停止的桥接录音会话")
	}
	if session.RecordingEgressID != "" && session.RecordingStopRequestedAt == "" {
		if _, err := s.liveKitPost(ctx, "/twirp/livekit.Egress/StopEgress", map[string]any{"egressId": session.RecordingEgressID}, session.RoomName, false); err != nil {
			return session, err
		}
	}
	if session.IngressID != "" {
		_, _ = s.liveKitPost(ctx, "/twirp/livekit.Ingress/DeleteIngress", map[string]any{"ingressId": session.IngressID}, session.RoomName, true)
	}
	return s.patchRecordingSession(session.SessionID, map[string]any{"status": "stopping", "recordingStopRequestedAt": nowISO(), "lastWebhookError": ""})
}

type callBridgeAuth struct {
	Mode     string
	UserID   string
	Username string
}

func (s *Service) resolveCallBridgeAuth(w http.ResponseWriter, r *http.Request) (callBridgeAuth, bool) {
	if serviceauth.ValidateSharedToken(r, s.config.CallsBridgeToken, "X-Calls-Bridge-Token") {

		return callBridgeAuth{Mode: "bridge_token", UserID: r.Header.Get("X-JClaw-User-ID"), Username: normalizeUsername(r.Header.Get("X-JClaw-Username"))}, true
	}
	if identity, ok := s.sessionIdentity(r); ok && identity.Username != "" {
		return callBridgeAuth{Mode: "session", UserID: identity.UID, Username: normalizeUsername(identity.Username)}, true
	}
	writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
	return callBridgeAuth{}, false
}

func (s *Service) requireLiveKitConfigured() error {
	if strings.TrimSpace(s.config.LiveKitAPIKey) == "" || strings.TrimSpace(s.config.LiveKitAPISecret) == "" {
		return badRequest("LiveKit API 凭证未配置")
	}
	return nil
}

func (s *Service) liveKitPost(ctx context.Context, endpoint string, payload map[string]any, roomName string, ingressAdmin bool) (map[string]any, error) {
	if err := s.requireLiveKitConfigured(); err != nil {
		return nil, err
	}
	token, err := signLiveKitAdminToken(s.config.LiveKitAPIKey, s.config.LiveKitAPISecret, roomName, ingressAdmin, 15*time.Minute)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(s.config.LiveKitAPIURL, "/")+endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := (&http.Client{Timeout: 45 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	resBody, _ := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	out := map[string]any{}
	if len(resBody) > 0 {
		if err := json.Unmarshal(resBody, &out); err != nil {
			out["raw"] = strings.TrimSpace(string(resBody))
		}
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return out, fmt.Errorf("%s", firstString(stringFromAny(out["msg"]), stringFromAny(out["message"]), stringFromAny(out["error"]), stringFromAny(out["raw"]), fmt.Sprintf("LiveKit HTTP %d", res.StatusCode)))
	}
	return out, nil
}

func (s *Service) roomCompositeEgressPayload(roomName string) map[string]any {
	fileOutput := map[string]any{
		"filepath": strings.TrimRight(s.config.LiveKitContainerRecDir, "/") + "/" + roomName + "-{time}.mp4",
	}
	payload := map[string]any{
		"roomName":    roomName,
		"audioOnly":   true,
		"fileOutputs": []map[string]any{fileOutput},
	}
	if baseURL := normalizeLiveKitEgressTemplateBaseURL(s.config.LiveKitEgressTemplateBaseURL); baseURL != "" {
		payload["customBaseUrl"] = baseURL
	}
	return payload
}

func normalizeLiveKitEgressTemplateBaseURL(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ""
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return strings.TrimRight(parsed.String(), "/")
}

func (s *Service) loadRecordingState() (recordingStateFile, error) {
	recordingStateMu.Lock()
	defer recordingStateMu.Unlock()
	return s.loadRecordingStateLocked()
}

func (s *Service) loadRecordingStateLocked() (recordingStateFile, error) {
	if s.recordingStateUseDB() {
		return s.loadRecordingStateDB()
	}
	return s.loadRecordingStateFromFile()
}

func (s *Service) loadRecordingStateFromFile() (recordingStateFile, error) {
	state := recordingStateFile{Sessions: map[string]RecordingSession{}}
	body, err := os.ReadFile(s.config.CallsRecordingStateFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return state, nil
		}
		return state, err
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return state, nil
	}
	if err := json.Unmarshal(body, &state); err != nil {
		return state, err
	}
	if state.Sessions == nil {
		state.Sessions = map[string]RecordingSession{}
	}
	return state, nil
}

func (s *Service) saveRecordingStateLocked(state recordingStateFile) error {
	if s.recordingStateUseDB() {
		return s.saveRecordingStateDB(state)
	}
	if err := os.MkdirAll(filepath.Dir(s.config.CallsRecordingStateFile), 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return os.WriteFile(s.config.CallsRecordingStateFile, body, 0o600)
}

func (s *Service) upsertRecordingSession(session RecordingSession) (RecordingSession, error) {
	recordingStateMu.Lock()
	defer recordingStateMu.Unlock()
	if s.recordingStateUseDB() {
		if session.CreatedAt == "" {
			session.CreatedAt = nowISO()
		}
		session.UpdatedAt = nowISO()
		return session, s.upsertRecordingSessionRowDB(session)
	}
	state, err := s.loadRecordingStateLocked()
	if err != nil {
		return RecordingSession{}, err
	}
	if session.CreatedAt == "" {
		session.CreatedAt = nowISO()
	}
	session.UpdatedAt = nowISO()
	state.Sessions[session.SessionID] = session
	return session, s.saveRecordingStateLocked(state)
}

func (s *Service) patchRecordingSession(sessionID string, patch map[string]any) (RecordingSession, error) {
	recordingStateMu.Lock()
	defer recordingStateMu.Unlock()
	if s.recordingStateUseDB() {
		session, found, err := s.patchRecordingSessionRowDB(sessionID, func(session *RecordingSession) {
			applyRecordingPatch(session, patch)
			session.UpdatedAt = nowISO()
		})
		if err != nil {
			return RecordingSession{}, err
		}
		if !found {
			return RecordingSession{}, badRequest("recording session not found")
		}
		return session, nil
	}
	state, err := s.loadRecordingStateLocked()
	if err != nil {
		return RecordingSession{}, err
	}
	session, ok := state.Sessions[sessionID]
	if !ok {
		return RecordingSession{}, badRequest("recording session not found")
	}
	applyRecordingPatch(&session, patch)
	session.UpdatedAt = nowISO()
	state.Sessions[sessionID] = session
	return session, s.saveRecordingStateLocked(state)
}

func (s *Service) findRecordingByID(sessionID string) (RecordingSession, bool, error) {
	state, err := s.loadRecordingStateForID(sessionID)
	if err != nil {
		return RecordingSession{}, false, err
	}
	session, ok := state.Sessions[sessionID]
	return session, ok, nil
}

func (s *Service) findRecordingByRoom(roomName string) (RecordingSession, bool, error) {
	state, err := s.loadRecordingStateForRoom(roomName)
	if err != nil {
		return RecordingSession{}, false, err
	}
	for _, session := range state.Sessions {
		if session.RoomName == roomName {
			return session, true, nil
		}
	}
	return RecordingSession{}, false, nil
}

func (s *Service) findRecordingByRoomAndMode(roomName, mode string) (RecordingSession, bool, error) {
	state, err := s.loadRecordingStateForRoom(roomName)
	if err != nil {
		return RecordingSession{}, false, err
	}
	for _, session := range state.Sessions {
		if session.RoomName == roomName && session.Mode == mode {
			return session, true, nil
		}
	}
	return RecordingSession{}, false, nil
}

func (s *Service) findRecordingForWebhook(roomName, webhookMode, eventName string, event map[string]any) (RecordingSession, bool, error) {
	state, err := s.loadRecordingStateForRoom(roomName)
	if err != nil {
		return RecordingSession{}, false, err
	}
	candidates := make([]RecordingSession, 0, 2)
	for _, session := range state.Sessions {
		if session.RoomName != roomName {
			continue
		}
		if webhookMode == "calls-recording-bridge" && session.Mode != webhookMode {
			continue
		}
		candidates = append(candidates, session)
	}
	if len(candidates) == 0 {
		return RecordingSession{}, false, nil
	}

	if egressID := recordingEgressIDFromWebhook(event); egressID != "" {
		for _, session := range candidates {
			if session.RecordingEgressID == egressID || session.ownsTrackEgress(egressID) {
				return session, true, nil
			}
		}

		if len(candidates) == 1 {
			return candidates[0], true, nil
		}
		return RecordingSession{}, false, nil
	}

	if eventName == "egress_ended" {
		withEgress := make([]RecordingSession, 0, len(candidates))
		for _, session := range candidates {
			if strings.TrimSpace(session.RecordingEgressID) != "" {
				withEgress = append(withEgress, session)
			}
		}
		if len(withEgress) == 1 {
			return withEgress[0], true, nil
		}
	}

	if eventName == "participant_joined" || eventName == "participant_left" {
		voiceReminders := make([]RecordingSession, 0, len(candidates))
		for _, session := range candidates {
			if session.Mode == "voice-reminder" {
				voiceReminders = append(voiceReminders, session)
			}
		}
		if len(voiceReminders) == 1 {
			return voiceReminders[0], true, nil
		}
	}

	exactMode := make([]RecordingSession, 0, len(candidates))
	for _, session := range candidates {
		if session.Mode == webhookMode {
			exactMode = append(exactMode, session)
		}
	}
	if len(exactMode) == 1 {
		return exactMode[0], true, nil
	}
	if len(candidates) == 1 {
		return candidates[0], true, nil
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].CreatedAt != candidates[j].CreatedAt {
			return candidates[i].CreatedAt > candidates[j].CreatedAt
		}
		return candidates[i].SessionID < candidates[j].SessionID
	})
	return candidates[0], true, nil
}

func recordingEgressIDFromWebhook(event map[string]any) string {
	egress := mapFromAny(firstNonNil(event["egressInfo"], event["egress_info"]))
	return firstString(
		stringFromAny(egress["egressId"]),
		stringFromAny(egress["egress_id"]),
		stringFromAny(egress["id"]),
		stringFromAny(event["egressId"]),
		stringFromAny(event["egress_id"]),
	)
}

func (s *Service) findActiveBridgeByCall(callID string) (RecordingSession, bool, error) {
	state, err := s.loadRecordingStateWhere(recordingWhereActiveBridge, callID)
	if err != nil {
		return RecordingSession{}, false, err
	}
	candidates := []RecordingSession{}
	for _, session := range state.Sessions {
		if session.Mode == "calls-recording-bridge" && session.CallID == callID && session.Status != "completed" && session.Status != "archived" {
			candidates = append(candidates, session)
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].CreatedAt > candidates[j].CreatedAt })
	if len(candidates) == 0 {
		return RecordingSession{}, false, nil
	}
	return candidates[0], true, nil
}

func applyRecordingPatch(session *RecordingSession, patch map[string]any) {
	for key, value := range patch {
		text := stringFromAny(value)
		switch key {
		case "status":
			session.Status = text
		case "callSessionId":
			session.CallSessionID = text
		case "recordingEgressId":
			session.RecordingEgressID = text
		case "recordingRequestedAt":
			session.RecordingRequestedAt = text
		case "recordingStopRequestedAt":
			session.RecordingStopRequestedAt = text
		case "recordingPath":
			session.RecordingPath = text
		case "lastWebhookError":
			session.LastWebhookError = text
		case "updatedAt":
			session.UpdatedAt = text
		case "recordingMode":
			session.RecordingMode = text
		case "trackEgress":
			if entry, ok := value.(RecordingTrackEgress); ok {
				session.upsertTrackEgress(entry)
			}
		case "recordingMixClaim":

			if session.RecordingMixClaimedAt == "" {
				session.RecordingMixClaimedAt = text
			}
		}
	}
}

func (s RecordingSession) client(config Config) map[string]any {
	out := map[string]any{
		"sessionId":                  s.SessionID,
		"mode":                       s.Mode,
		"status":                     s.Status,
		"callId":                     s.CallID,
		"channelId":                  s.ChannelID,
		"roomName":                   s.RoomName,
		"livekitSignalUrl":           config.LiveKitSignalURL,
		"rootPostId":                 s.RootPostID,
		"callSessionId":              s.CallSessionID,
		"title":                      s.Title,
		"recordingEgressId":          s.RecordingEgressID,
		"recordingRequestedAt":       s.RecordingRequestedAt,
		"recordingStopRequestedAt":   s.RecordingStopRequestedAt,
		"recordingPath":              s.RecordingPath,
		"ingressId":                  s.IngressID,
		"ingressUrl":                 s.IngressURL,
		"ingressStreamKey":           s.IngressStreamKey,
		"ingressInputType":           s.IngressInputType,
		"publishUrl":                 publishURL(s.IngressURL, s.IngressStreamKey),
		"ingressParticipantIdentity": s.IngressParticipantIdentity,
		"createdAt":                  s.CreatedAt,
		"updatedAt":                  s.UpdatedAt,
		"lastWebhookError":           s.LastWebhookError,
		"jobState":                   s.jobState(),
	}
	if s.isTrackRecording() {
		out["recordingMode"] = s.RecordingMode
		out["trackEgressCount"] = len(s.TrackEgresses)
		out["trackEgressActive"] = len(s.activeTrackEgresses())
	}
	if s.RecordingPath != "" {
		if recordingURL, err := signedRecordingURL(s.RecordingPath, config, 24*time.Hour); err == nil {
			out["recordingUrl"] = recordingURL
			out["recordingURL"] = recordingURL
		}
	}
	return out
}

func (s RecordingSession) jobState() map[string]any {
	return map[string]any{
		"init_at":           epochMs(s.CreatedAt),
		"start_at":          epochMs(firstString(s.RecordingRequestedAt, s.CreatedAt)),
		"end_at":            epochMs(s.RecordingStopRequestedAt),
		"err":               s.LastWebhookError,
		"error_at":          epochMs(s.UpdatedAt),
		"bridge_session_id": s.SessionID,
		"bridge_status":     firstString(s.Status, "unknown"),
	}
}

func errorStatus(err error) int {
	var e statusError
	if errors.As(err, &e) {
		return e.Status
	}
	return http.StatusBadRequest
}

type statusError struct {
	Status  int
	Message string
}

func (e statusError) Error() string {
	return e.Message
}

func badRequest(message string) error {
	return statusError{Status: http.StatusBadRequest, Message: message}
}

func nowISO() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func slugToken(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var out []rune
	lastDash := false
	for _, r := range value {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if ok {
			out = append(out, r)
			lastDash = false
			continue
		}
		if !lastDash {
			out = append(out, '-')
			lastDash = true
		}
	}
	text := strings.Trim(string(out), "-")
	if len(text) > 48 {
		text = text[:48]
	}
	if text == "" {
		return "call"
	}
	return text
}

func sanitizeLiveKitIdentity(value string) string {
	var out []rune
	for _, r := range strings.TrimSpace(value) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' || r == ':' || r == '@' {
			out = append(out, r)
		} else {
			out = append(out, '-')
		}
	}
	text := strings.Trim(string(out), "-")
	if len(text) > 120 {
		text = text[:120]
	}
	return firstString(text, "jclaw-call")
}

type ingressSpec struct {
	Name              string
	InputType         int
	EnableTranscoding bool
}

func bridgeIngressSpec(value string) ingressSpec {
	if strings.EqualFold(strings.TrimSpace(value), "whip") {
		return ingressSpec{Name: "whip", InputType: 1, EnableTranscoding: false}
	}
	return ingressSpec{Name: "rtmp", InputType: 0, EnableTranscoding: true}
}

func publishURL(base string, key string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	key = strings.TrimLeft(strings.TrimSpace(key), "/")
	if base == "" {
		return ""
	}
	if key == "" {
		return base
	}
	return base + "/" + key
}

func truncateForCall(value string, max int) string {
	value = strings.TrimSpace(value)
	if len(value) <= max {
		return value
	}
	return value[:max]
}

func epochMs(value string) int64 {
	if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(value)); err == nil {
		return parsed.UnixMilli()
	}
	return 0
}

func audioExtFromContentType(contentType string) string {
	switch {
	case strings.Contains(contentType, "mp4"):
		return "m4a"
	case strings.Contains(contentType, "ogg"):
		return "ogg"
	case strings.Contains(contentType, "mpeg"):
		return "mp3"
	default:
		return "webm"
	}
}

func mapFromAny(value any) map[string]any {
	if typed, ok := value.(map[string]any); ok {
		return typed
	}
	return map[string]any{}
}

func recordingPathFromWebhook(event map[string]any, config Config) string {
	egress := mapFromAny(firstNonNil(event["egressInfo"], event["egress_info"]))
	candidates := []string{
		stringFromAny(mapFromAny(egress["file"])["filepath"]),
		stringFromAny(mapFromAny(egress["file"])["filename"]),
		firstStringFromList(mapFromAny(firstListItem(egress["file_results"]))["filename"], mapFromAny(firstListItem(egress["file_results"]))["filepath"]),
		firstStringFromList(mapFromAny(firstListItem(egress["fileResults"]))["filename"], mapFromAny(firstListItem(egress["fileResults"]))["filepath"]),
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if strings.HasPrefix(candidate, strings.TrimRight(config.LiveKitContainerRecDir, "/")+"/") {
			return strings.Replace(candidate, strings.TrimRight(config.LiveKitContainerRecDir, "/"), strings.TrimRight(config.LiveKitRecordingsDir, "/"), 1)
		}
		if base := filepath.Base(candidate); base != "" && base != "." && base != string(filepath.Separator) {

			fallback := filepath.Join(config.LiveKitRecordingsDir, base)
			if info, err := os.Stat(fallback); err == nil && !info.IsDir() {
				return fallback
			}
		}
		return candidate
	}
	return ""
}

func egressInfoFromListResponse(response map[string]any, egressID string) map[string]any {
	candidates := []any{
		response["egressInfo"],
		response["egress_info"],
		response["egress"],
	}
	for _, candidate := range candidates {
		if info := mapFromAny(candidate); len(info) > 0 {
			return info
		}
	}
	for _, key := range []string{"items", "egressItems", "egress_items"} {
		items, _ := response[key].([]any)
		for _, item := range items {
			info := mapFromAny(item)
			if len(info) == 0 {
				continue
			}
			id := firstString(stringFromAny(info["egressId"]), stringFromAny(info["egress_id"]), stringFromAny(info["id"]))
			if egressID == "" || id == "" || id == egressID {
				return info
			}
		}
	}
	return nil
}

func normalizedEgressStatus(value any) string {
	status := strings.ToLower(strings.TrimSpace(stringFromAny(value)))
	status = strings.TrimPrefix(status, "egress_")
	switch status {
	case "3":
		return "complete"
	case "4":
		return "failed"
	case "5":
		return "aborted"
	case "6":
		return "limit_reached"
	default:
		return status
	}
}

func firstNonNil(values ...any) any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func firstListItem(value any) any {
	if items, ok := value.([]any); ok && len(items) > 0 {
		return items[0]
	}
	return nil
}

func firstStringFromList(values ...any) string {
	for _, value := range values {
		if text := stringFromAny(value); text != "" {
			return text
		}
	}
	return ""
}

func (s *Service) signRecordingPath(filePath string, ttl time.Duration) (string, string, string, error) {
	return signRecordingPath(filePath, s.config, ttl)
}

func chatVoiceTempRoot() string {
	return filepath.Join(os.TempDir(), "jclaw-chat-voice")
}

func signRecordingPath(filePath string, config Config, ttl time.Duration) (string, string, string, error) {
	absRoot, err := filepath.Abs(config.LiveKitRecordingsDir)
	if err != nil {
		return "", "", "", err
	}
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return "", "", "", err
	}
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		tmpRoot, tmpErr := filepath.Abs(chatVoiceTempRoot())
		if tmpErr != nil {
			return "", "", "", tmpErr
		}
		tmpRel, tmpRelErr := filepath.Rel(tmpRoot, absPath)
		if tmpRelErr != nil || tmpRel == "." || strings.HasPrefix(tmpRel, "..") {
			return "", "", "", badRequest("recording file is outside LIVEKIT_RECORDINGS_DIR")
		}
		rel = "tmp:" + tmpRel
	}
	token := base64.RawURLEncoding.EncodeToString([]byte(rel))
	expires := fmt.Sprint(time.Now().Add(ttl).Unix())
	sig := recordingSignature(config, token, expires)
	return token, expires, sig, nil
}

func (s *Service) publicSignedRecordingURL(filePath string) (string, error) {
	token, expires, sig, err := signRecordingPath(filePath, s.config, 30*time.Minute)
	if err != nil {
		return "", err
	}
	base := strings.TrimRight(strings.TrimSpace(s.config.PublicBaseURL), "/")
	if base == "" {
		return "", badRequest("JCLAW_CALL_PUBLIC_BASE_URL is required to serve voice reminder audio")
	}
	return base + "/api/livekit/recording-file/" + url.PathEscape(token) + "?expires=" + url.QueryEscape(expires) + "&sig=" + url.QueryEscape(sig), nil
}

func signedRecordingURL(filePath string, config Config, ttl time.Duration) (string, error) {
	token, expires, sig, err := signRecordingPath(filePath, config, ttl)
	if err != nil {
		return "", err
	}
	path := "/api/livekit/recording-file/" + url.PathEscape(token) + "?expires=" + url.QueryEscape(expires) + "&sig=" + url.QueryEscape(sig)
	base := strings.TrimRight(strings.TrimSpace(config.PublicBaseURL), "/")
	if base == "" {
		return path, nil
	}
	return base + path, nil
}

func (s *Service) resolveSignedRecordingFile(token string, expires string, sig string) (string, error) {
	if token == "" || expires == "" || sig == "" {
		return "", statusError{Status: http.StatusBadRequest, Message: "missing recording file signature parameters"}
	}
	if epoch, err := parseInt64(expires); err != nil || epoch < time.Now().Unix() {
		return "", statusError{Status: http.StatusForbidden, Message: "recording file URL expired"}
	}
	expected := recordingSignature(s.config, token, expires)
	if !constantEqual(expected, sig) {
		return "", statusError{Status: http.StatusForbidden, Message: "invalid recording file signature"}
	}
	relBytes, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return "", statusError{Status: http.StatusBadRequest, Message: "invalid recording file token"}
	}
	relPath := string(relBytes)
	rootPath := s.config.LiveKitRecordingsDir
	if strings.HasPrefix(relPath, "tmp:") {
		rootPath = chatVoiceTempRoot()
		relPath = strings.TrimPrefix(relPath, "tmp:")
	}
	root, _ := filepath.Abs(rootPath)
	abs, _ := filepath.Abs(filepath.Join(root, relPath))
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", statusError{Status: http.StatusForbidden, Message: "recording file is outside LIVEKIT_RECORDINGS_DIR"}
	}
	return abs, nil
}

func recordingSignature(config Config, token string, expires string) string {
	secret := firstString(env("ASR_RECORDING_URL_SECRET", ""), config.LiveKitAPISecret, config.CallsBridgeToken, "jclaw-recording-dev")
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(token + "." + expires))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func parseInt64(value string) (int64, error) {
	var out int64
	_, err := fmt.Sscanf(value, "%d", &out)
	return out, err
}

func constantEqual(a string, b string) bool {
	left := []byte(a)
	right := []byte(b)
	if len(left) != len(right) {
		return false
	}
	return hmac.Equal(left, right)
}
