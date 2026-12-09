package call

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	incomingCallPushDispatchTimeout = 20 * time.Second

	incomingCallPrepTimeout = 10 * time.Second
)

func (s *Service) dispatchIncomingCallNotification(invite CallInvite) {
	lock := s.callNotificationLock(invite.CallSessionID)
	lock.Lock()
	defer lock.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), incomingCallPrepTimeout)
	defer cancel()
	recipients := []string{}
	caller := normalizeUsername(invite.Caller)
	for _, participant := range invite.Participants {
		participant = normalizeUsername(participant)
		if participant == "" || participant == caller {
			continue
		}
		status, found, err := s.store.ParticipantStatus(ctx, invite.CallSessionID, participant)
		if err != nil {
			log.Printf("[jclaw-call] incoming-call push status check failed call_session=%s recipient=%s: %v", invite.CallSessionID, participant, err)
			return
		}
		if found && callParticipantAwaitingAnswer(status) {
			recipients = append(recipients, participant)
		}
	}
	if len(recipients) == 0 {
		log.Printf("[jclaw-call] incoming-call push skipped call_session=%s: no recipients participants=%v caller=%s", invite.CallSessionID, invite.Participants, invite.Caller)
		return
	}

	s.dispatchPwaCallEvent(ctx, recipients, map[string]any{
		"kind":            "incoming-call",
		"room":            invite.Room,
		"channel_id":      invite.ChannelID,
		"call_session_id": invite.CallSessionID,
		"caller":          invite.Caller,
		"caller_display":  invite.CallerDisplay,
		"at":              time.Now().UTC().Format(time.RFC3339),
	})

	workerURL := strings.TrimRight(strings.TrimSpace(s.config.WorkerURL), "/")
	token := strings.TrimSpace(s.config.PushDispatchToken)
	if workerURL == "" || token == "" {
		log.Printf("[jclaw-call] incoming-call push skipped call_session=%s worker_url_configured=%t token_configured=%t", invite.CallSessionID, workerURL != "", token != "")
		return
	}
	title := firstString(invite.CallerDisplay, invite.Caller, "JClaw")
	body := title + " 邀请你语音通话"
	payload := map[string]any{
		"recipients":        recipients,
		"title":             title,
		"body":              body,
		"kind":              "incoming-call",
		"tag":               "incoming-call-" + invite.CallSessionID,
		"threadId":          "call-" + invite.CallSessionID,
		"collapseId":        "incoming-call-" + invite.CallSessionID,
		"sound":             "default",
		"interruptionLevel": "time-sensitive",
		"highPriority":      true,
		"fullScreen":        true,
		"url":               "/m/?tab=chat&channel=" + url.QueryEscape(invite.ChannelID) + "&call=" + url.QueryEscape(invite.CallSessionID),
		"data": map[string]any{
			"kind":            "incoming-call",
			"call_session_id": invite.CallSessionID,
			"room":            invite.Room,
			"channel_id":      invite.ChannelID,
			"caller":          invite.Caller,
			"caller_display":  invite.CallerDisplay,
			"status":          invite.Status,
			"full_screen":     "1",
		},
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return
	}

	pushCtx, cancelPush := context.WithTimeout(context.Background(), incomingCallPushDispatchTimeout)
	defer cancelPush()
	req, err := http.NewRequestWithContext(pushCtx, http.MethodPost, workerURL+"/api/push/dispatch", bytes.NewReader(bodyBytes))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-JClaw-Service-Token", token)
	res, err := (&http.Client{Timeout: incomingCallPushDispatchTimeout}).Do(req)
	if err != nil {
		log.Printf("[jclaw-call] incoming-call push dispatch failed call_session=%s recipients=%v: %v", invite.CallSessionID, recipients, err)
		return
	}
	defer res.Body.Close()
	resBody, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		log.Printf("[jclaw-call] incoming-call push dispatch http=%d call_session=%s recipients=%v body=%s", res.StatusCode, invite.CallSessionID, recipients, strings.TrimSpace(string(resBody)))
		return
	}
	log.Printf("[jclaw-call] incoming-call push dispatched call_session=%s recipients=%v body=%s", invite.CallSessionID, recipients, strings.TrimSpace(string(resBody)))
}

func (s *Service) dispatchCallCancelPush(invite CallInvite, reason string) {
	caller := normalizeUsername(invite.Caller)
	recipients := []string{}
	for _, participant := range invite.Participants {
		participant = normalizeUsername(participant)
		if participant != "" && participant != caller {
			recipients = append(recipients, participant)
		}
	}
	s.dispatchCallCancelPushToRecipients(invite, reason, recipients)
}

func (s *Service) dispatchCallCancelPushToRecipients(invite CallInvite, reason string, recipients []string) {
	recipients = uniqueUsernames(recipients)
	if len(recipients) == 0 {
		log.Printf("[jclaw-call] call-cancel push skipped call_session=%s: no recipients participants=%v caller=%s", invite.CallSessionID, invite.Participants, invite.Caller)
		return
	}
	lock := s.callNotificationLock(invite.CallSessionID)
	lock.Lock()
	defer lock.Unlock()

	controlData := map[string]any{
		"kind":            "call-cancel",
		"call_session_id": invite.CallSessionID,
		"room":            invite.Room,
		"channel_id":      invite.ChannelID,
		"reason":          reason,
	}
	s.dispatchPwaCallEvent(context.Background(), recipients, controlData)

	workerURL := strings.TrimRight(strings.TrimSpace(s.config.WorkerURL), "/")
	token := strings.TrimSpace(s.config.PushDispatchToken)
	if workerURL == "" || token == "" {
		log.Printf("[jclaw-call] call-cancel push skipped call_session=%s worker_url_configured=%t token_configured=%t", invite.CallSessionID, workerURL != "", token != "")
		return
	}
	payload := map[string]any{
		"recipients": recipients,
		"kind":       "call-cancel",
		"tag":        "incoming-call-" + invite.CallSessionID,
		"collapseId": "incoming-call-" + invite.CallSessionID,
		"threadId":   "call-" + invite.CallSessionID,
		"silent":     true,
		"data":       controlData,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), incomingCallPushDispatchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, workerURL+"/api/push/dispatch", bytes.NewReader(bodyBytes))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-JClaw-Service-Token", token)
	res, err := (&http.Client{Timeout: incomingCallPushDispatchTimeout}).Do(req)
	if err != nil {
		log.Printf("[jclaw-call] call-cancel push dispatch failed call_session=%s recipients=%v reason=%s: %v", invite.CallSessionID, recipients, reason, err)
		return
	}
	defer res.Body.Close()
	resBody, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		log.Printf("[jclaw-call] call-cancel push dispatch http=%d call_session=%s recipients=%v reason=%s body=%s", res.StatusCode, invite.CallSessionID, recipients, reason, strings.TrimSpace(string(resBody)))
		return
	}
	log.Printf("[jclaw-call] call-cancel push dispatched call_session=%s recipients=%v reason=%s body=%s", invite.CallSessionID, recipients, reason, strings.TrimSpace(string(resBody)))
}

func (s *Service) callNotificationLock(callSessionID string) *sync.Mutex {

	var hash uint32 = 2166136261
	for i := 0; i < len(callSessionID); i++ {
		hash ^= uint32(callSessionID[i])
		hash *= 16777619
	}
	return &s.callNotificationMu[hash%uint32(len(s.callNotificationMu))]
}

func callParticipantAwaitingAnswer(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ringing", "invited":
		return true
	default:
		return false
	}
}
