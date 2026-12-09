package call

import (
	"context"
	"log"
	"time"
)

func (s *Service) startRingTimeoutSweeper() {
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-s.sweepStop:
				return
			case <-ticker.C:
				s.sweepExpiredCalls()

				go s.maybeSweepIdleAnsweredCalls(time.Now().UTC())
			}
		}
	}()
}

func (s *Service) sweepExpiredCalls() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	expired, err := s.store.SweepExpired(ctx, time.Now().UTC())
	if err != nil {
		log.Printf("[jclaw-call] ring timeout sweep failed: %v", err)
		return
	}
	for _, invite := range expired {
		s.updateCallRecord(ctx, invite, "no-answer")
		caller := normalizeUsername(invite.Caller)

		recipients := uniqueUsernames(append([]string{caller}, invite.Participants...))
		if len(recipients) == 0 {
			continue
		}
		s.dispatchPwaCallEvent(ctx, recipients, map[string]any{
			"kind":            "call-ended",
			"room":            invite.Room,
			"channel_id":      invite.ChannelID,
			"call_session_id": invite.CallSessionID,
			"actor":           "system",
			"actor_display":   "系统",
			"reason":          "no-answer",
			"at":              time.Now().UTC().Format(time.RFC3339),
		})

		s.recordCallMissedFeed(ctx, invite)
		go s.reportVoiceReminderInviteResult(context.Background(), invite, "no_response")
		log.Printf("[jclaw-call] ring timeout swept call_session_id=%s caller=%s room=%s", invite.CallSessionID, caller, invite.Room)
	}
}
