package call

import (
	"context"
	"log"
	"strings"
	"time"
)

const (
	idleSweepInterval  = 30 * time.Second
	idleAnsweredMinAge = 60 * time.Second
	idleEmptyGrace     = 45 * time.Second
	idlePeerLeftGrace  = 90 * time.Second
	idleSweepBatch     = 100
)

type roomOccupancy struct {
	Humans  int
	Agents  int
	Missing bool
}

type roomOccupancyFunc func(ctx context.Context, room string) (roomOccupancy, error)

func (s *Service) maybeSweepIdleAnsweredCalls(now time.Time) {
	s.idleSweepMu.Lock()
	if !s.idleLastSweepAt.IsZero() && now.Sub(s.idleLastSweepAt) < idleSweepInterval {
		s.idleSweepMu.Unlock()
		return
	}
	s.idleLastSweepAt = now
	s.idleSweepMu.Unlock()
	if s.requireLiveKitConfigured() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s.sweepIdleAnsweredCalls(ctx, now, s.liveKitRoomOccupancy)
}

func (s *Service) sweepIdleAnsweredCalls(ctx context.Context, now time.Time, occupancy roomOccupancyFunc) []CallInvite {
	candidates, err := s.store.ListAnsweredBefore(ctx, now.Add(-idleAnsweredMinAge), idleSweepBatch)
	if err != nil {
		log.Printf("[jclaw-call] idle answered sweep list failed: %v", err)
		return nil
	}
	seen := map[string]bool{}
	var ended []CallInvite
	for _, candidate := range candidates {
		seen[candidate.CallSessionID] = true
		roomCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		occ, err := occupancy(roomCtx, candidate.Room)
		cancel()
		if err != nil {
			continue
		}
		present := occ.Humans + occ.Agents
		grace := time.Duration(0)
		reason := ""
		switch {
		case occ.Missing || occ.Humans == 0:
			grace, reason = idleEmptyGrace, "room-empty"
		case present <= 1 && len(candidate.Participants) == 2:
			grace, reason = idlePeerLeftGrace, "peer-left"
		}
		if reason == "" {
			s.clearIdleSince(candidate.CallSessionID)
			continue
		}
		since := s.markIdleSince(candidate.CallSessionID, now)
		if now.Sub(since) < grace {
			continue
		}
		invite, finalized, err := s.store.FinalizeRoomEnded(ctx, candidate.CallSessionID, now)
		s.clearIdleSince(candidate.CallSessionID)
		if err != nil {
			log.Printf("[jclaw-call] idle answered finalize failed call_session_id=%s: %v", candidate.CallSessionID, err)
			continue
		}
		if !finalized {
			continue
		}
		s.invalidateIncoming(invite.Participants...)
		s.updateCallRecord(ctx, invite, reason)
		s.dispatchPwaCallEvent(ctx, invite.Participants, map[string]any{
			"kind": "call-ended", "room": invite.Room, "channel_id": invite.ChannelID,
			"call_session_id": invite.CallSessionID, "actor": "system", "actor_display": "系统",
			"reason": reason, "at": now.Format(time.RFC3339),
		})
		log.Printf("[jclaw-call] idle answered swept call_session_id=%s room=%s reason=%s humans=%d agents=%d", invite.CallSessionID, invite.Room, reason, occ.Humans, occ.Agents)
		ended = append(ended, invite)
	}
	s.idleSweepMu.Lock()
	for id := range s.idleEmptySince {
		if !seen[id] {
			delete(s.idleEmptySince, id)
		}
	}
	s.idleSweepMu.Unlock()
	return ended
}

func (s *Service) markIdleSince(callSessionID string, now time.Time) time.Time {
	s.idleSweepMu.Lock()
	defer s.idleSweepMu.Unlock()
	if s.idleEmptySince == nil {
		s.idleEmptySince = map[string]time.Time{}
	}
	if since, ok := s.idleEmptySince[callSessionID]; ok {
		return since
	}
	s.idleEmptySince[callSessionID] = now
	return now
}

func (s *Service) clearIdleSince(callSessionID string) {
	s.idleSweepMu.Lock()
	defer s.idleSweepMu.Unlock()
	delete(s.idleEmptySince, callSessionID)
}

func (s *Service) liveKitRoomOccupancy(ctx context.Context, room string) (roomOccupancy, error) {
	data, err := s.liveKitPost(ctx, "/twirp/livekit.RoomService/ListParticipants", map[string]any{"room": room}, room, false)
	if err != nil {
		if liveKitRoomMissing(err) {
			return roomOccupancy{Missing: true}, nil
		}
		return roomOccupancy{}, err
	}
	list, _ := data["participants"].([]any)
	occ := roomOccupancy{}
	for _, item := range list {
		p := mapFromAny(item)
		identity := strings.ToLower(stringFromAny(firstNonNil(p["identity"])))
		kind := strings.ToLower(stringFromAny(firstNonNil(p["kind"], p["participantKind"], p["participant_kind"])))
		switch {
		case isEgressWebhookParticipant(p) || strings.HasPrefix(identity, "eg_") || kind == "egress" || kind == "2":
			continue
		case strings.HasPrefix(identity, "jclaw-voice-agent-") || kind == "agent" || kind == "4" || kind == "ingress" || kind == "1":
			occ.Agents++
		default:
			occ.Humans++
		}
	}
	return occ, nil
}

func liveKitRoomMissing(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "does not exist") || strings.Contains(msg, "not_found") || strings.Contains(msg, "not found")
}
