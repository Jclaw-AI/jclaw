package admin

import (
	"net/http"
	"strings"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
)

func (s *Service) adminOnly(next http.HandlerFunc) http.HandlerFunc {
	return s.authzChecker().RequirePermissionWithError("admin.system.write", "admin.system.write required", next, writeJSON)
}

func (s *Service) holidayCalendarOnly(next http.HandlerFunc) http.HandlerFunc {
	return s.authzChecker().RequirePermissionWithError("admin.holidays.read", "admin.holidays.read required", next, writeJSON)
}

func (s *Service) requireAnyPermission(permissions []string, forbiddenError string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		identity, ok := s.authzChecker().SignedIdentity(w, r, writeJSON)
		if !ok {
			return
		}
		for _, permission := range permissions {
			allowed, _, err := platformauthz.HasPermission(r.Context(), s.db, identity.Username, identity.UID, identity.Roles, permission)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			if allowed {
				next(w, r)
				return
			}
		}
		if strings.TrimSpace(forbiddenError) == "" {
			forbiddenError = "permission required"
		}
		writeJSON(w, http.StatusForbidden, map[string]any{"error": forbiddenError})
	}
}

func (s *Service) overviewReadOnly(next http.HandlerFunc) http.HandlerFunc {
	return s.requireAnyPermission([]string{
		"admin.system.read",
		"admin.system.write",
	}, "admin.system.read required", next)
}

func (s *Service) systemReadOnly(next http.HandlerFunc) http.HandlerFunc {
	return s.requireAnyPermission([]string{
		"admin.system.read",
		"admin.system.write",
		"admin.settings",
	}, "admin.system.read required", next)
}

func (s *Service) authzChecker() platformauthz.Checker {
	return platformauthz.Checker{DB: s.db, SessionSecret: s.config.SessionSecret}
}
