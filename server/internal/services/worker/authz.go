package worker

import (
	"context"
	"net/http"
	"strings"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

const (
	workerCapabilityAdminLike   = "worker.task.manage_team"
	workerCapabilityAssignTasks = "worker.task.create"
	workerCapabilityCompanyWide = "worker.task.manage_all"
)

func (s *Service) workerIdentityHasCapability(ctx context.Context, identity requestauth.Identity, permission string) bool {
	if s.db != nil {
		allowed, _, err := platformauthz.HasPermission(ctx, s.db, identity.Username, identity.UID, identity.Roles, permission)
		if err == nil {
			return allowed
		}

	}
	if platformauthz.HasSessionRole(identity.Roles, "system_admin") {
		return true
	}
	for _, granted := range platformauthz.DefaultPermissionsForRoles(splitWorkerRoles(identity.Roles)) {
		if granted == permission {
			return true
		}
	}
	return false
}

func splitWorkerRoles(roles string) []string {
	return strings.FieldsFunc(strings.ToLower(roles), func(r rune) bool {
		return r == ' ' || r == ',' || r == ';' || r == '|' || r == '\t' || r == '\n'
	})
}

func (s *Service) workerRequestIdentity(r *http.Request) requestauth.Identity {
	identity, _ := requestauth.FromRequest(requestauth.SanitizedRequest(r, s.config.SessionSecret), s.config.SessionSecret)
	return identity
}

func (s *Service) workerAdminLike(r *http.Request) bool {
	return s.workerAdminLikeIdentity(r.Context(), s.workerRequestIdentity(r))
}

func (s *Service) workerAdminLikeIdentity(ctx context.Context, identity requestauth.Identity) bool {
	return s.workerIdentityHasCapability(ctx, identity, workerCapabilityAdminLike)
}

func (s *Service) workerCanAssignTasks(r *http.Request) bool {
	return s.workerIdentityHasCapability(r.Context(), s.workerRequestIdentity(r), workerCapabilityAssignTasks)
}

func (s *Service) workerCompanyWideLike(r *http.Request) bool {
	return s.workerIdentityHasCapability(r.Context(), s.workerRequestIdentity(r), workerCapabilityCompanyWide)
}
