package resource

import (
	"context"
	"errors"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"
	"net/http"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

const visibilityGroup = "group"

var errResourceCrossCompany = errors.New(orgboundary.ErrorCode)

func (s *Service) companyResolver() *orgboundary.Resolver {
	if s.boundary == nil {
		s.boundary = orgboundary.New(s.db)
	}
	return s.boundary
}

func resourceViewer(identity requestauth.Identity) orgboundary.Viewer {
	return orgboundary.Viewer{Username: identity.Username, UID: identity.UID, Roles: identity.Roles}
}

func writeResourceCrossCompany(w http.ResponseWriter, message string) {
	writeJSON(w, http.StatusForbidden, orgboundary.ForbiddenBody(message))
}

var aclGrantUserKeys = map[string]bool{
	"users": true, "editors": true, "writers": true, "readers": true, "viewers": true,
	"editor": true, "writer": true, "reader": true, "viewer": true,
	"edit": true, "write": true, "read": true, "view": true,
}

func collectACLGrantees(acl map[string]any, payload map[string]any) (users []string, departments []string) {
	var walk func(value map[string]any)
	walk = func(value map[string]any) {
		for key, raw := range value {
			switch typed := raw.(type) {
			case map[string]any:
				walk(typed)
			default:
				list := aclStrings(raw)
				if len(list) == 0 {
					continue
				}
				if key == "departments" {
					departments = append(departments, list...)
				} else if aclGrantUserKeys[key] {
					users = append(users, list...)
				}
			}
		}
	}
	if acl != nil {
		walk(acl)
	}
	for _, key := range []string{"shared_with", "row_writers"} {
		if payload != nil {
			users = append(users, aclStrings(payload[key])...)
		}
	}
	return users, departments
}

func aclStrings(value any) []string {
	out := []string{}
	switch typed := value.(type) {
	case []string:
		for _, item := range typed {
			if item = strings.TrimSpace(item); item != "" {
				out = append(out, item)
			}
		}
	case []any:
		for _, item := range typed {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, strings.TrimSpace(text))
			}
		}
	}
	return out
}

func (s *Service) validateResourceCompanyGrants(ctx context.Context, identity requestauth.Identity, visibility string, acl map[string]any, payload map[string]any) error {
	resolver := s.companyResolver()
	viewer := resourceViewer(identity)
	viewAll, err := resolver.CanSeeAllCompanies(ctx, viewer)
	if err != nil {
		return err
	}
	if strings.EqualFold(strings.TrimSpace(visibility), visibilityGroup) && !viewAll {
		return errResourceCrossCompany
	}
	if viewAll {
		return nil
	}
	users, departments := collectACLGrantees(acl, payload)
	for _, username := range users {
		allowed, err := resolver.Allows(ctx, viewer, username)
		if err != nil {
			return err
		}
		if !allowed {
			return errResourceCrossCompany
		}
	}
	if len(departments) == 0 || s.db == nil {
		return nil
	}
	own, err := resolver.CompanyOf(ctx, identity.Username)
	if err != nil {
		return err
	}
	for _, name := range departments {
		var companyID string
		err := s.db.QueryRowContext(ctx, `
SELECT company_id::text FROM departments
WHERE lower(name) = lower($1) OR lower(key) = lower($1) OR `+sqlref.UUIDEq("id", "$1")+`
LIMIT 1`, name).Scan(&companyID)
		if err != nil {
			continue
		}
		if companyID != own.ID {
			return errResourceCrossCompany
		}
	}
	return nil
}

func (s *Service) resourceGrantGateFailed(w http.ResponseWriter, r *http.Request, visibility string, acl map[string]any, payload map[string]any) bool {
	identity, ok := s.sessionIdentity(r)
	if !ok || strings.TrimSpace(identity.Username) == "" {
		return false
	}
	err := s.validateResourceCompanyGrants(r.Context(), identity, visibility, acl, payload)
	if err == nil {
		return false
	}
	if errors.Is(err, errResourceCrossCompany) {
		writeResourceCrossCompany(w, "只能把资料授给本公司的人或部门;全集团可见需要「查看全部公司」权限")
		return true
	}
	writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"})
	return true
}
