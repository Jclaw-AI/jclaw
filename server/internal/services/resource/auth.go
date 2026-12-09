package resource

import (
	"context"
	"net/http"
	"strings"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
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
	if len(identity.Groups) > 0 {
		next.Header.Set("X-JClaw-Groups", strings.Join(identity.Groups, ","))
	}
	if identity.Department != "" {
		next.Header.Set("X-JClaw-Department", identity.Department)
	}
	if len(identity.Projects) > 0 {
		next.Header.Set("X-JClaw-Projects", strings.Join(identity.Projects, ","))
	}
	return next
}

const systemDocPermissionWrite = "resource.system_docs.write"

func (s *Service) canWriteSystemDocs(ctx context.Context, identity requestauth.Identity) bool {
	if s.db != nil {
		allowed, _, err := platformauthz.HasPermission(ctx, s.db, identity.Username, identity.UID, identity.Roles, systemDocPermissionWrite)
		if err == nil {
			return allowed
		}

	}
	if platformauthz.HasSessionRole(identity.Roles, "system_admin") {
		return true
	}
	for _, granted := range platformauthz.DefaultPermissionsForRoles(splitSystemDocRoles(identity.Roles)) {
		if granted == systemDocPermissionWrite {
			return true
		}
	}
	return false
}

func splitSystemDocRoles(roles string) []string {
	return strings.FieldsFunc(strings.ToLower(roles), func(r rune) bool {
		return r == ' ' || r == ',' || r == ';' || r == '|' || r == '\t' || r == '\n'
	})
}

func (s *Service) requireSystemDocWrite(w http.ResponseWriter, r *http.Request) (requestauth.Identity, bool) {
	identity, ok := s.sessionIdentity(r)
	if !ok || strings.TrimSpace(identity.Username) == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return requestauth.Identity{}, false
	}
	if !s.canWriteSystemDocs(r.Context(), identity) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "没有编辑系统文档的权限"})
		return requestauth.Identity{}, false
	}
	return identity, true
}
