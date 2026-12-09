package people

import (
	"context"
	"net/http"
	"strings"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func (s *Service) peopleAdminOnly(next http.HandlerFunc) http.HandlerFunc {
	permissionGate := platformauthz.Checker{DB: s.db, SessionSecret: s.config.SessionSecret}.RequirePermissionWithError("people.employee.write", "people.employee.write required", next, writeJSON)
	return func(w http.ResponseWriter, r *http.Request) {
		if identity, ok := s.sessionIdentity(r); ok {
			isTest, err := s.store.IsTestViewer(r.Context(), identity.Username)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify principal boundary"})
				return
			}
			if isTest {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "test principals cannot administer the employee directory"})
				return
			}
		}
		permissionGate(w, r)
	}
}

func (s *Service) visibleEmployeesBeforeCompany(ctx context.Context, identity requestauth.Identity) (map[string]EmployeeRecord, error) {
	if strings.TrimSpace(identity.Username) == "" {
		return map[string]EmployeeRecord{}, nil
	}
	isTest, err := s.store.IsTestViewer(ctx, identity.Username)
	if err != nil {
		return nil, err
	}
	if isTest {
		return s.store.ListVisibleTo(ctx, identity.Username)
	}
	if peopleHasRole(identity.Roles, "system_admin") {
		return s.store.List(ctx)
	}
	return s.store.ListVisibleTo(ctx, identity.Username)
}

func (s *Service) visibleEmployees(ctx context.Context, identity requestauth.Identity) (map[string]EmployeeRecord, error) {
	employees, err := s.visibleEmployeesBeforeCompany(ctx, identity)
	if err != nil || strings.TrimSpace(identity.Username) == "" {
		return employees, err
	}
	scope, err := s.companyScopeFor(ctx, identity)
	if err != nil {
		return nil, err
	}
	return scope.filterEmployees(employees), nil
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

func peopleAdminSessionAllowed(identity requestauth.Identity) bool {
	return peopleHasRole(identity.Roles, "system_admin")
}

func peopleHasRole(roles string, want string) bool {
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
