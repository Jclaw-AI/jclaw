package call

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/serviceauth"
)

func (s *Service) handleVoiceReminderDial(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if !s.authorizeVoiceReminder(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return
	}
	body, ok := readBodyMap(w, r)
	if !ok {
		return
	}
	target := normalizeUsername(firstString(stringFrom(body, "target_username"), stringFrom(body, "target")))
	if target == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "target_username required"})
		return
	}
	if err := s.requireLiveKitConfigured(); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": err.Error()})
		return
	}
	taskID := strings.TrimSpace(stringFrom(body, "task_id"))
	reminderID := strings.TrimSpace(stringFrom(body, "reminder_id"))
	triggerType := strings.TrimSpace(stringFrom(body, "trigger_type"))
	attempt := intFromQuery(stringFrom(body, "attempt"), 0)
	title := strings.TrimSpace(firstString(stringFrom(body, "task_title"), stringFrom(body, "title")))
	reason := strings.TrimSpace(stringFrom(body, "reason"))

	channelID := voiceReminderChannelID(taskID, target, reminderID, attempt)
	room := "jclaw-" + channelID
	if !validRoomName(room) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid room derived"})
		return
	}

	if !s.ttsEnabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "text-to-speech is not configured"})
		return
	}

	if reason := s.busyPresence(target, time.Now().UTC()); reason != "" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "接收人当前正忙", "busy": true, "busy_reason": reason})
		return
	}
	audioURL := ""
	scriptChars := 0
	script := voiceReminderScript(title)
	audioPath, err := s.synthesizeVoiceReminder(r.Context(), room, script)
	if err != nil {
		log.Printf("[jclaw-call] voice reminder tts failed target=%s task=%s: %v", target, taskID, err)
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "tts failed: " + err.Error()})
		return
	}
	if audioURL, err = s.publicSignedRecordingURL(audioPath); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	scriptChars = len([]rune(script))

	caller := firstString(strings.TrimSpace(s.config.VoiceReminderCaller), "jclaw")
	callerDisplay := firstString(strings.TrimSpace(s.config.VoiceReminderCallerDisplay), "JClaw 任务提醒")
	invite, err := s.store.Create(r.Context(), CallInvite{
		Room:              room,
		ChannelID:         channelID,
		Caller:            caller,
		CallerDisplay:     callerDisplay,
		Participants:      []string{target},
		NonBlockingCaller: true,
	})
	if err != nil {
		if errors.Is(err, ErrCallBusy) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "接收人当前已有响铃或进行中的通话", "busy": true})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	if _, err := s.upsertRecordingSession(RecordingSession{
		SessionID:             "vr-" + slugToken(room),
		Mode:                  "voice-reminder",
		Status:                "ringing",
		RoomName:              room,
		ChannelID:             channelID,
		CallSessionID:         invite.CallSessionID,
		Title:                 firstString(title, "任务提醒"),
		InvitedUsernames:      []string{target},
		TaskID:                taskID,
		ReminderID:            reminderID,
		TriggerType:           triggerType,
		ReminderAttempt:       attempt,
		VoiceReminderAudioURL: audioURL,
		VoiceReminderChars:    scriptChars,
		VoiceReminderReason:   reason,
		CreatedAt:             nowISO(),
		UpdatedAt:             nowISO(),
	}); err != nil {
		log.Printf("[jclaw-call] voice reminder session register failed room=%s: %v", room, err)
	}

	go s.dispatchIncomingCallNotification(invite)

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"call_session_id": invite.CallSessionID,
		"room":            room,
		"target":          target,
	})
}

const syntheticCallChannelPrefix = "vr-"

func syntheticCallChannel(channelID string) bool {
	return strings.HasPrefix(strings.TrimSpace(channelID), syntheticCallChannelPrefix)
}

func voiceReminderChannelID(taskID, target, reminderID string, attempt int) string {
	channelID := syntheticCallChannelPrefix + slugToken(firstString(taskID, target))
	if reminderID == "" {
		return channelID
	}
	channelID += "-" + slugToken(reminderID)
	if attempt > 0 {
		channelID += "-" + strconv.Itoa(attempt)
	}
	return channelID
}

func (s *Service) reportVoiceReminderInviteResult(ctx context.Context, invite CallInvite, outcome string) {
	session, found, err := s.findRecordingByRoomAndMode(invite.Room, "voice-reminder")
	if err != nil || !found {
		return
	}
	base := strings.TrimRight(strings.TrimSpace(s.config.WorkerURL), "/")
	if base == "" {
		return
	}
	if session.TaskID == "" {
		return
	}
	target := ""
	if len(session.InvitedUsernames) > 0 {
		target = session.InvitedUsernames[0]
	}
	payload, _ := json.Marshal(map[string]any{
		"task_id": session.TaskID, "reminder_id": session.ReminderID,
		"trigger_type": session.TriggerType, "attempt": session.ReminderAttempt,
		"call_session_id": invite.CallSessionID, "target_username": target,
		"outcome": outcome, "user_spoke": false,
	})
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, base+"/api/internal/voice-call-result", bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if token := strings.TrimSpace(s.config.InternalEventToken); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Calls-Bridge-Token", token)
	}
	res, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		log.Printf("[jclaw-call] voice reminder result callback failed call=%s: %v", invite.CallSessionID, err)
		return
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		log.Printf("[jclaw-call] voice reminder result callback HTTP %d call=%s body=%s", res.StatusCode, invite.CallSessionID, strings.TrimSpace(string(raw)))
	}
}

func (s *Service) authorizeVoiceReminder(r *http.Request) bool {
	for _, secret := range []string{s.config.InternalEventToken, s.config.CallsBridgeToken, s.config.PushDispatchToken} {
		if serviceauth.ValidateSharedToken(r, secret, "X-Calls-Bridge-Token") {
			return true
		}
	}
	return false
}

func voiceReminderScript(title string) string {
	t := strings.TrimSpace(title)
	if t == "" {
		t = "一个待办任务"
	}
	return "这是 JClaw 自动任务提醒。你有一个已经逾期的任务:" + t + "。请尽快处理,或者在 JClaw 里回复一下当前进度。谢谢。"
}

func (s *Service) handleVoiceReminderAnswered(ctx context.Context, session RecordingSession, event map[string]any) (RecordingSession, bool) {
	return s.maybeStartVoiceReminderPlayback(ctx, session, event)
}

func (s *Service) maybeStartVoiceReminderPlayback(ctx context.Context, session RecordingSession, event map[string]any) (RecordingSession, bool) {
	if session.Mode != "voice-reminder" || session.IngressID != "" {
		return session, false
	}
	if strings.TrimSpace(session.VoiceReminderAudioURL) == "" {
		return session, false
	}
	if humanParticipantCountFromWebhook(event) < 1 {
		return session, false
	}
	return s.startVoiceReminderPlayback(ctx, session)
}

func (s *Service) startVoiceReminderPlayback(ctx context.Context, session RecordingSession) (RecordingSession, bool) {
	if session.Mode != "voice-reminder" || session.IngressID != "" || strings.TrimSpace(session.VoiceReminderAudioURL) == "" {
		return session, false
	}
	identity := sanitizeLiveKitIdentity("jclaw-voice-" + firstString(session.CallSessionID, session.SessionID))
	participantName := "JClaw 任务提醒"
	ingress, err := s.liveKitPost(ctx, "/twirp/livekit.Ingress/CreateIngress", map[string]any{
		"inputType":           2,
		"url":                 session.VoiceReminderAudioURL,
		"roomName":            session.RoomName,
		"name":                truncateForCall("JClaw voice reminder "+session.RoomName, 128),
		"participantIdentity": identity,
		"participantName":     participantName,
		"enableTranscoding":   true,
	}, session.RoomName, true)
	if err != nil {
		log.Printf("[jclaw-call] voice reminder ingress failed room=%s: %v", session.RoomName, err)
		return session, false
	}
	session.IngressID = firstString(stringFromAny(ingress["ingressId"]), stringFromAny(ingress["ingress_id"]))
	if session.IngressID == "" {
		log.Printf("[jclaw-call] voice reminder ingress id missing room=%s", session.RoomName)
		return session, false
	}
	session.IngressParticipantIdentity = identity
	session.IngressInputType = "url"
	session.Status = "playing"
	updated, err := s.upsertRecordingSession(session)
	if err != nil {
		log.Printf("[jclaw-call] voice reminder session persist failed room=%s: %v", session.RoomName, err)
		_, _ = s.liveKitPost(ctx, "/twirp/livekit.Ingress/DeleteIngress", map[string]any{"ingressId": session.IngressID}, session.RoomName, true)
		return session, false
	}
	go s.finishVoiceReminderAfterPlayback(updated)
	log.Printf("[jclaw-call] voice reminder playing room=%s ingress=%s chars=%d", updated.RoomName, updated.IngressID, updated.VoiceReminderChars)
	return updated, true
}

func (s *Service) finishVoiceReminderAfterPlayback(session RecordingSession) {
	time.Sleep(estimateSpeechDuration(session.VoiceReminderChars))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if session.IngressID != "" {
		_, _ = s.liveKitPost(ctx, "/twirp/livekit.Ingress/DeleteIngress", map[string]any{"ingressId": session.IngressID}, session.RoomName, true)
	}
	if session.CallSessionID != "" {
		if invite, ok, _ := s.endVoiceReminderCall(ctx, session, session.CallSessionID); ok {
			s.dispatchPwaCallEvent(ctx, uniqueUsernames(invite.Participants), map[string]any{
				"kind":            "call-ended",
				"room":            session.RoomName,
				"channel_id":      session.ChannelID,
				"call_session_id": session.CallSessionID,
				"actor":           normalizeUsername(invite.Caller),
				"reason":          "voice-reminder-complete",
				"at":              nowISO(),
			})
		}
	}
	_, _ = s.patchRecordingSession(session.SessionID, map[string]any{"status": "completed"})
}

func (s *Service) endVoiceReminderCall(ctx context.Context, session RecordingSession, callSessionID string) (CallInvite, bool, error) {
	callSessionID = strings.TrimSpace(firstString(callSessionID, session.CallSessionID))
	if callSessionID == "" {
		return CallInvite{}, false, nil
	}
	for _, username := range uniqueUsernames(session.InvitedUsernames) {
		status, found, err := s.store.ParticipantStatus(ctx, callSessionID, username)
		if err != nil {
			return CallInvite{}, false, err
		}
		if found && status == "joined" {
			return s.store.End(ctx, callSessionID, username)
		}
	}
	return CallInvite{}, false, nil
}

func estimateSpeechDuration(chars int) time.Duration {
	if chars <= 0 {
		chars = 80
	}
	seconds := chars/4 + 4
	if seconds < 8 {
		seconds = 8
	}
	if seconds > 70 {
		seconds = 70
	}
	return time.Duration(seconds) * time.Second
}
