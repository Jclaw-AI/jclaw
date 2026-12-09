package chat

import (
	"context"
	"net/http"
	"strings"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func (s *Service) chatAdminOnly(next http.HandlerFunc) http.HandlerFunc {
	return platformauthz.Checker{DB: s.db, SessionSecret: s.config.SessionSecret}.RequirePermissionWithError("chat.channel.manage", "chat.channel.manage required", next, writeJSON)
}

func (s *Service) sessionIdentity(r *http.Request) (requestauth.Identity, bool) {
	return requestauth.SignedIdentityFromRequest(r, s.config.SessionSecret)
}

func (s *Service) signedSessionIdentity(w http.ResponseWriter, r *http.Request) (requestauth.Identity, bool) {
	identity, ok := s.sessionIdentity(r)
	if !ok || strings.TrimSpace(identity.Username) == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return requestauth.Identity{}, false
	}
	return identity, true
}

func (s *Service) chatAdminSessionAllowed(ctx context.Context, identity requestauth.Identity) bool {
	allowed, _, err := platformauthz.HasPermission(ctx, s.db, identity.Username, identity.UID, identity.Roles, "admin.system.write")
	return err == nil && allowed
}

func chatHasRole(roles string, want string) bool {
	want = strings.ToLower(strings.TrimSpace(want))
	for _, role := range strings.FieldsFunc(strings.ToLower(roles), func(r rune) bool {
		return r == ' ' || r == ',' || r == ';' || r == '\t' || r == '\n'
	}) {
		if role == want {
			return true
		}
	}
	return false
}
