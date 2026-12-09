package call

import (
	"net/http"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func (s *Service) sessionIdentity(r *http.Request) (requestauth.Identity, bool) {
	return requestauth.SignedIdentityFromRequest(r, s.config.SessionSecret)
}

func (s *Service) requirePwaSession(w http.ResponseWriter, r *http.Request) (requestauth.Identity, bool) {
	identity, ok := s.sessionIdentity(r)
	if !ok || normalizeUsername(identity.Username) == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "no session"})
		return requestauth.Identity{}, false
	}
	identity.Username = normalizeUsername(identity.Username)
	return identity, true
}
