package call

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

type callEventDispatchResult struct {
	Users     []string       `json:"users"`
	Delivered int            `json:"delivered"`
	PerUser   map[string]int `json:"per_user"`
}

func (s *Service) dispatchPwaCallEvent(ctx context.Context, recipients []string, payload map[string]any) callEventDispatchResult {
	users := uniqueUsernames(recipients)

	s.invalidateIncoming(users...)
	result := callEventDispatchResult{Users: users, PerUser: map[string]int{}}
	for _, user := range users {
		result.PerUser[user] = 0
	}
	if len(users) == 0 {
		return result
	}
	kind := strings.TrimSpace(stringFromAny(payload["kind"]))
	eventsURL := strings.TrimRight(strings.TrimSpace(s.config.EventsURL), "/")
	token := strings.TrimSpace(s.config.InternalEventToken)
	if kind == "" || eventsURL == "" || token == "" {
		return result
	}
	body, err := json.Marshal(map[string]any{
		"kind":       kind,
		"recipients": users,
		"payload":    payload,
	})
	if err != nil {
		return result
	}
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, eventsURL+"/api/internal/desktop-events", bytes.NewReader(body))
	if err != nil {
		return result
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-JClaw-Internal-Token", token)
	res, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return result
	}
	defer res.Body.Close()
	resBody, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return result
	}
	var parsed struct {
		Recipients []string       `json:"recipients"`
		Delivered  int            `json:"delivered"`
		PerUser    map[string]int `json:"per_user"`
	}
	if err := json.Unmarshal(resBody, &parsed); err != nil {
		return result
	}
	if len(parsed.Recipients) > 0 {
		result.Users = uniqueUsernames(parsed.Recipients)
	}
	result.Delivered = parsed.Delivered
	if parsed.PerUser != nil {
		result.PerUser = parsed.PerUser
	}
	return result
}

func callAnsweredRecipients(invite CallInvite, actor string) []string {
	recipients := []string{normalizeUsername(actor)}
	if caller := normalizeUsername(invite.Caller); caller != "" {
		recipients = append(recipients, caller)
	}
	recipients = append(recipients, invite.Participants...)
	return uniqueUsernames(recipients)
}

func callEndedRecipients(invite CallInvite) []string {
	return callNonActorParticipants(invite, "", true)
}

func (s *Service) callChannelRecipients(ctx context.Context, invite CallInvite) []string {
	recipients := callEndedRecipients(invite)
	apiBase := normalizeMattermostAPIURL(s.config.MattermostAPIURL)
	token := strings.TrimSpace(s.config.MattermostBotToken)
	if apiBase == "" || token == "" || strings.TrimSpace(invite.ChannelID) == "" {
		return recipients
	}
	members, err := s.mattermostChannelParticipantsWithToken(ctx, apiBase, token, invite.ChannelID, "")
	if err != nil {
		return recipients
	}
	return uniqueUsernames(append(recipients, members...))
}

func callNonActorParticipants(invite CallInvite, actor string, includeActor bool) []string {
	actor = normalizeUsername(actor)
	out := []string{}
	for _, participant := range invite.Participants {
		participant = normalizeUsername(participant)
		if participant == "" {
			continue
		}
		if !includeActor && participant == actor {
			continue
		}
		out = append(out, participant)
	}
	return out
}
