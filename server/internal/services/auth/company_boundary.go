package auth

import (
	"context"
	"net/http"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

func (s *Service) authzRequestBoundary(r *http.Request, viewer AuthzSummary) (sessionCompanyBoundary, error) {
	payload, _ := s.sessionFromRequest(r)
	return s.companyBoundaryFor(r.Context(), firstNonEmpty(viewer.Username, payload.Username), payload.UID, payload.Roles)
}

func (b sessionCompanyBoundary) allows(username string) bool {
	if b.visible == nil {
		return true
	}
	_, ok := b.visible[normalizeUsername(username)]
	return ok
}

func writeAuthzCrossCompany(w http.ResponseWriter, message string) {
	writeJSON(w, http.StatusForbidden, orgboundary.ForbiddenBody(message))
}

func (s *Service) rolesCarryViewAll(ctx context.Context, roles []string) (bool, error) {
	if s.db == nil {
		return false, nil
	}
	for _, role := range roles {
		role = strings.TrimSpace(role)
		if role == "" {
			continue
		}
		var carries bool
		if err := s.db.QueryRowContext(ctx, `
SELECT EXISTS (
  SELECT 1 FROM roles r
  JOIN role_permissions rp ON rp.role_id = r.id
  JOIN permissions p ON p.id = rp.permission_id
  WHERE lower(r.key) = lower($1) AND p.key = $2)`, role, orgboundary.PermissionViewAll).Scan(&carries); err != nil {
			return false, err
		}
		if carries {
			return true, nil
		}
	}
	return false, nil
}

type sessionCompanyBoundary struct {
	company *orgboundary.Company
	viewAll bool
	visible map[string]struct{}

	canAdminCompanies bool
}

func (s *Service) companyBoundaryFor(ctx context.Context, username, uid, sessionRoles string) (sessionCompanyBoundary, error) {
	resolver := s.boundary
	if resolver == nil {

		resolver = orgboundary.New(s.db)
	}
	viewer := orgboundary.Viewer{Username: username, UID: uid, Roles: sessionRoles}
	company, err := resolver.CompanyOf(ctx, username)
	if err != nil {
		return sessionCompanyBoundary{}, err
	}
	viewAll, err := resolver.CanSeeAllCompanies(ctx, viewer)
	if err != nil {
		return sessionCompanyBoundary{}, err
	}
	visible, err := resolver.VisibleCompanyUsernames(ctx, viewer)
	if err != nil {
		return sessionCompanyBoundary{}, err
	}
	adminAll, adminIDs, err := resolver.CompanyAdminScope(ctx, viewer)
	if err != nil {
		return sessionCompanyBoundary{}, err
	}
	return sessionCompanyBoundary{company: &company, viewAll: viewAll, visible: visible, canAdminCompanies: adminAll || len(adminIDs) > 0}, nil
}

func (b sessionCompanyBoundary) filter(usernames []string) []string {
	if b.visible == nil || usernames == nil {
		return usernames
	}
	out := make([]string, 0, len(usernames))
	for _, u := range usernames {
		if _, ok := b.visible[normalizeUsername(u)]; ok {
			out = append(out, u)
		}
	}
	return out
}

func (b sessionCompanyBoundary) applyToOrgScope(scope *OrgScopeSummary) {
	if scope == nil || b.visible == nil {
		return
	}
	scope.ScopeUsernames = b.filter(scope.ScopeUsernames)
	scope.PeopleScopeUsernames = b.filter(scope.PeopleScopeUsernames)
	scope.TeamUsernames = b.filter(scope.TeamUsernames)
	scope.ManagedUsernames = b.filter(scope.ManagedUsernames)
	scope.DirectReports = b.filter(scope.DirectReports)
	scope.DepartmentScopeUsernames = b.filter(scope.DepartmentScopeUsernames)
	scope.DepartmentTreeScopeUsernames = b.filter(scope.DepartmentTreeScopeUsernames)
}

func (s *Service) companyResolverForAuthz() *orgboundary.Resolver {
	if s.boundary == nil {
		return orgboundary.New(s.db)
	}
	return s.boundary
}
