package call

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (s *Service) handleRecordingStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	body, valid := readBodyMap(w, r)
	if !valid {
		return
	}
	room := strings.TrimSpace(firstString(stringFrom(body, "room"), stringFrom(body, "roomName")))
	channelID := strings.TrimSpace(firstString(stringFrom(body, "channel_id"), stringFrom(body, "channelId")))
	if room == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "room required"})
		return
	}
	if channelID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "channel_id required"})
		return
	}
	payload := map[string]any{
		"roomName":             room,
		"channelId":            channelID,
		"channelType":          stringFrom(body, "channel_type"),
		"rootPostId":           firstString(stringFrom(body, "root_post_id"), stringFrom(body, "rootPostId")),
		"callSessionId":        firstString(stringFrom(body, "call_session_id"), stringFrom(body, "callSessionId")),
		"requesterUserId":      identity.UID,
		"requesterUsername":    identity.Username,
		"title":                firstString(stringFrom(body, "title"), "PWA call "+channelID),
		"participantUsernames": stringSliceFromAny(body["participant_usernames"], body["participantUsernames"]),
		"invitedUsernames":     stringSliceFromAny(body["invited_usernames"], body["invitedUsernames"]),
	}
	session, err := s.startPwaCallRecording(r.Context(), payload, callBridgeAuth{Mode: "session", UserID: identity.UID, Username: identity.Username})
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "recording": nil, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "recording": session.client(s.config)})
}

func (s *Service) handleRecordingStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	body, valid := readBodyMap(w, r)
	if !valid {
		return
	}
	room := strings.TrimSpace(firstString(stringFrom(body, "room"), stringFrom(body, "roomName")))
	if room == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "room required"})
		return
	}
	session, err := s.stopPwaCallRecording(r.Context(), room)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "recording": nil, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "recording": session.client(s.config)})
}

func (s *Service) handleRecordingStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	room := strings.TrimSpace(firstString(r.URL.Query().Get("room"), r.URL.Query().Get("roomName")))
	callSessionID := strings.TrimSpace(firstString(r.URL.Query().Get("call_session_id"), r.URL.Query().Get("callSessionId")))
	if room == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "room required"})
		return
	}
	session, found, err := s.findRecordingByRoom(room)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"room":            room,
			"call_session_id": callSessionID,
			"state":           "failed",
			"recording":       map[string]any{"lastWebhookError": err.Error()},
			"status_error":    err.Error(),
		})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "room": room, "call_session_id": callSessionID, "state": "idle", "recording": nil})
		return
	}
	if reconciled, changed := s.reconcileRecordingSessionFromLiveKit(r.Context(), session); changed {
		session = reconciled
	}
	client := session.client(s.config)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"room":            room,
		"call_session_id": firstString(session.CallSessionID, callSessionID),
		"state":           firstString(session.Status, "active"),
		"recording":       client,
	})
}

func (s *Service) handleRealtimeTranscriptionToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	body, valid := readBodyMap(w, r)
	if !valid {
		return
	}
	room := strings.TrimSpace(firstString(stringFrom(body, "room"), stringFrom(body, "roomName")))
	channelID := strings.TrimSpace(firstString(stringFrom(body, "channel_id"), stringFrom(body, "channelId")))
	if room == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "room required"})
		return
	}
	if channelID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "channel_id required"})
		return
	}
	ttlSec := int64(1800)
	if value := int64FromAny(body["ttlSec"]); value >= 60 && value <= 3600 {
		ttlSec = value
	}
	callSessionID := firstString(stringFrom(body, "call_session_id"), stringFrom(body, "callSessionId"))
	if err := s.queueCallSummaryPipeline(r.Context(), callSessionID); err != nil {
		log.Printf("[jclaw-call] queue realtime transcript session=%s: %v", callSessionID, err)
	}
	startedAt, startedAtFound := s.callStartedAt(r.Context(), callSessionID)
	var startedAtMs int64
	if startedAtFound {
		startedAtMs = startedAt.UnixMilli()
	}
	token, err := s.signPwaRealtimeToken(pwaRealtimeTokenPayload{
		RoomName:      room,
		ChannelID:     channelID,
		CallSessionID: callSessionID,
		CallStartedAt: startedAtMs,
		UserID:        firstString(identity.UID, stringFrom(body, "requesterUserId")),
		Username:      normalizeUsername(identity.Username),
		ExpiresAt:     time.Now().Unix() + ttlSec,
	})
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	wsBaseURL := publicRealtimeWSBaseURL(r.Host)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"token":           token,
		"ws_url":          wsBaseURL + pwaRealtimeWSPath + "?token=" + url.QueryEscape(token),
		"call_session_id": callSessionID,
		"ttl_sec":         ttlSec,
		"status":          s.pwaRealtimeStatusPayload(),
	})
}

func publicRealtimeWSBaseURL(requestHost string) string {
	if base := strings.TrimSpace(firstEnv("JCLAW_PUBLIC_BASE_URL", "JCLAW_PUBLIC_URL")); base != "" {
		if parsed, err := url.Parse(base); err == nil && parsed.Host != "" {
			if strings.EqualFold(parsed.Scheme, "http") {
				parsed.Scheme = "ws"
			} else {
				parsed.Scheme = "wss"
			}
			parsed.Path = ""
			parsed.RawQuery = ""
			parsed.Fragment = ""
			return strings.TrimRight(parsed.String(), "/")
		}
		return strings.TrimRight(strings.NewReplacer("https://", "wss://", "http://", "ws://").Replace(base), "/")
	}
	proto := "wss"
	if strings.EqualFold(env("JCLAW_PUBLIC_PROTO", "https"), "http") {
		proto = "ws"
	}
	host := firstNonEmpty(env("JCLAW_PUBLIC_HOST", ""), requestHost)
	return proto + "://" + strings.TrimRight(host, "/")
}

func (s *Service) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if _, ok := s.sessionIdentity(r); !ok {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	body, valid := readBodyMap(w, r)
	if !valid {
		return
	}
	logCallDiagnostic(body)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"event":    truncateString(stringFrom(body, "event"), 80),
		"received": time.Now().UTC().Format(time.RFC3339),
	})
}

func logCallDiagnostic(body map[string]any) {
	event := truncateString(stringFrom(body, "event"), 80)
	payload, err := json.Marshal(sanitizeDiagnosticValue(body, 0))
	if err != nil {
		return
	}
	log.Printf("pwa call diagnostic event=%s payload=%s", event, truncateString(string(payload), 2000))
}

func sanitizeDiagnosticValue(value any, depth int) any {
	if depth > 4 {
		return "[truncated]"
	}
	switch typed := value.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, item := range typed {
			if diagnosticKeyIsSensitive(key) {
				out[key] = "***REDACTED***"
				continue
			}
			out[key] = sanitizeDiagnosticValue(item, depth+1)
		}
		return out
	case []any:
		limit := len(typed)
		if limit > 12 {
			limit = 12
		}
		out := make([]any, 0, limit)
		for i := 0; i < limit; i++ {
			out = append(out, sanitizeDiagnosticValue(typed[i], depth+1))
		}
		if len(typed) > limit {
			out = append(out, "[truncated]")
		}
		return out
	case string:
		return truncateString(typed, 500)
	default:
		return typed
	}
}

func diagnosticKeyIsSensitive(key string) bool {
	key = strings.ToLower(key)
	sensitiveParts := []string{"token", "secret", "password", "cookie", "authorization", "apikey", "api_key"}
	for _, part := range sensitiveParts {
		if strings.Contains(key, part) {
			return true
		}
	}
	return false
}

func truncateString(value string, max int) string {
	value = strings.TrimSpace(value)
	if len(value) <= max {
		return value
	}
	return value[:max]
}

func stringSliceFromAny(values ...any) []string {
	out := []string{}
	for _, value := range values {
		switch typed := value.(type) {
		case []string:
			for _, item := range typed {
				if trimmed := strings.TrimSpace(item); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		case []any:
			for _, item := range typed {
				if trimmed := strings.TrimSpace(fmt.Sprint(item)); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		}
		if len(out) > 0 {
			break
		}
	}
	return out
}

func stringFromAny(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return strings.TrimSpace(text)
	}
	return strings.TrimSpace(fmt.Sprint(value))
}
