package call

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"
)

func (s *Service) recordCallMissedFeed(ctx context.Context, invite CallInvite) {
	if s.db == nil {
		return
	}
	caller := normalizeUsername(invite.Caller)
	callees := callNonActorParticipants(invite, invite.Caller, false)
	if len(callees) == 0 {
		return
	}
	callerName := strings.TrimSpace(invite.CallerDisplay)
	if callerName == "" {
		callerName = caller
	}
	payload, _ := json.Marshal(map[string]any{
		"caller":          caller,
		"caller_name":     callerName,
		"room":            invite.Room,
		"call_session_id": invite.CallSessionID,
		"at":              time.Now().UTC().Format(time.RFC3339),
		"url":             "/workbench-next/?tab=chat",
	})
	pushTargets := []string{}
	for _, callee := range callees {
		if callee == "" || callee == caller {
			continue
		}
		res, err := s.db.ExecContext(ctx, `
INSERT INTO notifications (recipient, kind, title, body, ref_type, ref_id, actor, payload, dedupe_key)
VALUES ($1, 'call_missed', 'notif.kind.call_missed.title', '', 'call', $2, $3, $4::jsonb, $5)
ON CONFLICT (dedupe_key) WHERE dedupe_key <> '' DO NOTHING`,
			callee, invite.CallSessionID, caller, string(payload),
			"call_missed:"+invite.CallSessionID+":"+callee)
		if err != nil {
			log.Printf("[jclaw-call] record call_missed feed failed callee=%s call=%s: %v", callee, invite.CallSessionID, err)
			continue
		}
		if n, _ := res.RowsAffected(); n > 0 {
			pushTargets = append(pushTargets, callee)
		}
	}

	if len(pushTargets) > 0 {
		go s.dispatchCallMissedPush(invite, pushTargets)
	}
}
