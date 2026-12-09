package call

import (
	"context"
	"net/http"
	"strings"
	"time"
)

type screenShareParticipant struct {
	Identity  string `json:"identity"`
	Username  string `json:"username"`
	Name      string `json:"name,omitempty"`
	WithAudio bool   `json:"with_audio"`
}

func (s *Service) handlePwaCallScreenShareStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, _ := s.sessionIdentity(r)
	username := normalizeUsername(identity.Username)
	callSessionID := strings.TrimSpace(firstString(r.URL.Query().Get("call_session_id"), r.URL.Query().Get("callSessionId")))
	if username == "" || callSessionID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "call_session_id required"})
		return
	}
	history, found, err := s.store.GetHistory(r.Context(), callSessionID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found || !callHistoryIncludesUser(history, username) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "call not found"})
		return
	}

	sharers, err := s.liveScreenShareParticipants(r.Context(), history.RoomName)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"call_session_id": history.ID,
			"room":            history.RoomName,
			"sharing":         false,
			"sharers":         []screenShareParticipant{},
			"degraded":        true,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"call_session_id": history.ID,
		"room":            history.RoomName,
		"sharing":         len(sharers) > 0,
		"sharers":         sharers,
		"degraded":        false,
	})
}

func (s *Service) liveScreenShareParticipants(ctx context.Context, roomName string) ([]screenShareParticipant, error) {
	data, err := s.liveKitPost(ctx, "/twirp/livekit.RoomService/ListParticipants", map[string]any{"room": roomName}, roomName, false)
	if err != nil {
		return nil, err
	}
	items, _ := data["participants"].([]any)
	sharers := make([]screenShareParticipant, 0)
	for _, item := range items {
		participant := mapFromAny(item)
		hasVideo := false
		hasAudio := false
		tracks, _ := participant["tracks"].([]any)
		for _, trackItem := range tracks {
			source := liveKitTrackSource(mapFromAny(trackItem))
			switch source {
			case "screen_share":
				hasVideo = true
			case "screen_share_audio":
				hasAudio = true
			}
		}
		if !hasVideo {
			continue
		}
		identity := strings.TrimSpace(stringFromAny(participant["identity"]))
		name := strings.TrimSpace(stringFromAny(participant["name"]))
		sharers = append(sharers, screenShareParticipant{
			Identity:  identity,
			Username:  liveKitParticipantUsername(name, identity),
			Name:      name,
			WithAudio: hasAudio,
		})
	}
	return sharers, nil
}

func (s *Service) handleScreenShareWebhook(ctx context.Context, session RecordingSession, eventName string, event map[string]any) (bool, map[string]any) {
	if eventName != "track_published" && eventName != "track_unpublished" {
		return false, nil
	}
	track := mapFromAny(firstNonNil(event["track"], event["trackInfo"], event["track_info"]))
	if liveKitTrackSource(track) != "screen_share" {
		return true, map[string]any{
			"ok":        true,
			"ignored":   "non-screen-share-video",
			"roomName":  session.RoomName,
			"sessionId": session.SessionID,
		}
	}
	participant := mapFromAny(event["participant"])
	participantIdentity := strings.TrimSpace(firstString(
		stringFromAny(participant["identity"]),
		stringFromAny(track["participantIdentity"]),
		stringFromAny(track["participant_identity"]),
	))
	participantName := strings.TrimSpace(stringFromAny(participant["name"]))
	actor := liveKitParticipantUsername(participantName, participantIdentity)
	action := "started"
	if eventName == "track_unpublished" {
		action = "stopped"
	}
	recipients, channelID := s.screenShareEventRecipients(ctx, session, actor)
	s.dispatchPwaCallEvent(ctx, recipients, map[string]any{
		"kind":                 "call-screen-share",
		"action":               action,
		"call_session_id":      session.CallSessionID,
		"room":                 session.RoomName,
		"channel_id":           channelID,
		"actor":                actor,
		"actor_display":        firstString(participantName, actor),
		"participant_identity": participantIdentity,
		"at":                   time.Now().UTC().Format(time.RFC3339),
	})
	return true, map[string]any{
		"ok":          true,
		"screenShare": action,
		"roomName":    session.RoomName,
		"sessionId":   session.SessionID,
	}
}

func (s *Service) screenShareEventRecipients(ctx context.Context, session RecordingSession, actor string) ([]string, string) {
	channelID := strings.TrimSpace(session.ChannelID)
	recipients := []string{}
	if callSessionID := strings.TrimSpace(session.CallSessionID); callSessionID != "" {
		if history, found, err := s.store.GetHistory(ctx, callSessionID); err == nil && found {
			channelID = firstString(history.ChannelID, channelID)
			recipients = uniqueUsernames(append(
				append([]string{history.InitiatorUsername}, history.InvitedUsernames...),
				history.JoinedUsernames...,
			))
		}
	}
	if len(recipients) == 0 {
		recipients = uniqueUsernames(append([]string{session.RequesterUsername}, session.InvitedUsernames...))
	}
	actor = normalizeUsername(actor)
	out := make([]string, 0, len(recipients))
	for _, recipient := range recipients {
		if actor != "" && normalizeUsername(recipient) == actor {
			continue
		}
		out = append(out, recipient)
	}
	return out, channelID
}

func liveKitTrackSource(track map[string]any) string {
	source := strings.ToLower(strings.TrimSpace(stringFromAny(firstNonNil(track["source"], track["trackSource"], track["track_source"]))))
	switch source {
	case "3", "screen_share", "screenshare":
		return "screen_share"
	case "4", "screen_share_audio", "screenshareaudio":
		return "screen_share_audio"
	default:
		return source
	}
}

func liveKitParticipantUsername(name string, identity string) string {
	if username := normalizeUsername(name); username != "" {
		return username
	}
	identity = strings.TrimSpace(identity)
	if index := strings.LastIndex(identity, "-"); index > 0 && len(identity[index+1:]) == 6 && isLowerHex(identity[index+1:]) {
		identity = identity[:index]
	}
	return normalizeUsername(identity)
}

func isLowerHex(value string) bool {
	for _, char := range value {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') && (char < 'A' || char > 'F') {
			return false
		}
	}
	return value != ""
}
