package worker

import (
	"net/http"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func (s *Service) webSessionOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		nextRequest, ok := s.webSessionRequest(w, r)
		if !ok {
			return
		}
		next(w, nextRequest)
	}
}

func (s *Service) sessionIdentity(r *http.Request) (requestauth.Identity, bool) {
	return requestauth.SignedIdentityFromRequest(r, s.config.SessionSecret)
}

func (s *Service) webSessionRequest(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	identity, ok := s.signedWebIdentity(w, r)
	if !ok {
		return nil, false
	}
	return requestWithVerifiedIdentity(r, identity), true
}

func (s *Service) signedWebIdentity(w http.ResponseWriter, r *http.Request) (requestauth.Identity, bool) {
	identity, ok := s.sessionIdentity(r)
	if !ok || strings.TrimSpace(identity.Username) == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return requestauth.Identity{}, false
	}
	return identity, true
}

func requestWithVerifiedIdentity(r *http.Request, identity requestauth.Identity) *http.Request {
	next := r.Clone(r.Context())
	next.Header = r.Header.Clone()
	requestauth.RemoveSpoofableIdentityHeaders(next.Header)
	if identity.UID != "" {
		next.Header.Set("X-JClaw-User-ID", identity.UID)
	}
	next.Header.Set("X-JClaw-Username", identity.Username)
	if identity.Email != "" {
		next.Header.Set("X-JClaw-Email", identity.Email)
	}
	if identity.Roles != "" {
		next.Header.Set("X-JClaw-Roles", identity.Roles)
	}
	return next
}
