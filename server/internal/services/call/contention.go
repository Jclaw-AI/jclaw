package call

import (
	"context"
	"strings"
	"time"
)

func (s *Service) resolveSimultaneousDirectCall(
	ctx context.Context,
	username string,
	channelID string,
	requestedParticipants []string,
) (CallInvite, bool, error) {
	wanted := uniqueUsernames(append([]string{username}, requestedParticipants...))
	if len(wanted) != 2 {
		return CallInvite{}, false, nil
	}
	pending, err := s.store.PendingFor(ctx, username)
	if err != nil {
		return CallInvite{}, false, err
	}
	for _, invite := range pending {
		if invite.Status != "ringing" ||
			!strings.EqualFold(strings.TrimSpace(invite.ChannelID), strings.TrimSpace(channelID)) ||
			normalizeUsername(invite.Caller) == normalizeUsername(username) ||
			!sameUsernameSet(invite.Participants, wanted) {
			continue
		}
		joined, found, markErr := s.store.Mark(ctx, invite.CallSessionID, username, "joined")
		if markErr != nil {
			return CallInvite{}, false, markErr
		}
		if found {
			s.invalidateIncoming(username)
			return joined, true, nil
		}
	}
	return CallInvite{}, false, nil
}

func sameUsernameSet(left []string, right []string) bool {
	left = uniqueUsernames(left)
	right = uniqueUsernames(right)
	if len(left) != len(right) {
		return false
	}
	wanted := make(map[string]struct{}, len(right))
	for _, username := range right {
		wanted[username] = struct{}{}
	}
	for _, username := range left {
		if _, ok := wanted[username]; !ok {
			return false
		}
	}
	return true
}

func (s *Service) publishCallAnswered(ctx context.Context, invite CallInvite, username string) callEventDispatchResult {
	fanout := s.dispatchPwaCallEvent(ctx, callAnsweredRecipients(invite, username), map[string]any{
		"kind":            "call-answered",
		"room":            invite.Room,
		"channel_id":      invite.ChannelID,
		"call_session_id": invite.CallSessionID,
		"actor":           username,
		"actor_display":   username,
		"at":              time.Now().UTC().Format(time.RFC3339),
	})
	s.updateCallRecordAsync(ctx, invite, "")
	if s.shouldStartPwaRecordingAfterAnswer(invite.Room) {
		go s.startPwaRecordingAfterAnswer(context.Background(), invite)
	}
	go s.dispatchCallCancelPushToRecipients(invite, "answered-elsewhere", []string{username})
	return fanout
}
