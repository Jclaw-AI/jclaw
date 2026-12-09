package call

import (
	"context"
	"net/http"
	"strings"
	"time"
)

const presenceTTL = 20 * time.Second

var presenceStates = map[string]bool{
	"in_call":    true,
	"in_meeting": true,
	"on_phone":   true,
}

type callPresence struct {
	State     string
	ExpiresAt time.Time
}

func (s *Service) setPresence(username string, state string, now time.Time) {
	username = normalizeUsername(username)
	if username == "" {
		return
	}
	s.presenceMu.Lock()
	defer s.presenceMu.Unlock()
	if s.presence == nil {
		s.presence = map[string]callPresence{}
	}
	if state == "" {
		delete(s.presence, username)
		return
	}
	s.presence[username] = callPresence{State: state, ExpiresAt: now.Add(presenceTTL)}

	for user, entry := range s.presence {
		if !entry.ExpiresAt.After(now) {
			delete(s.presence, user)
		}
	}
}

func (s *Service) busyPresence(username string, now time.Time) string {
	username = normalizeUsername(username)
	s.presenceMu.Lock()
	defer s.presenceMu.Unlock()
	entry, ok := s.presence[username]
	if !ok || !entry.ExpiresAt.After(now) {
		return ""
	}
	return entry.State
}

func (s *Service) handlePwaCallPresence(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readBodyMap(w, r)
	if !ok {
		return
	}
	identity, ok := s.requirePwaSession(w, r)
	if !ok {
		return
	}
	state := strings.ToLower(strings.TrimSpace(stringFrom(body, "state")))
	if state == "idle" || state == "none" {
		state = ""
	}
	if state != "" && !presenceStates[state] {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid state"})
		return
	}
	s.setPresence(identity.Username, state, time.Now().UTC())
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": firstString(state, "idle"), "ttl_seconds": int(presenceTTL / time.Second)})
}

func (s *Service) presenceBusyCallees(callees []string, now time.Time) map[string]string {
	busy := map[string]string{}
	for _, callee := range callees {
		if reason := s.busyPresence(callee, now); reason != "" {
			busy[callee] = reason
		}
	}
	return busy
}

func (s *Service) recordBusyMissed(ctx context.Context, base CallInvite, busy []string) {
	for _, callee := range busy {
		invite := base
		invite.Participants = []string{base.Caller, callee}
		s.recordCallMissedFeed(ctx, invite)
	}
}
