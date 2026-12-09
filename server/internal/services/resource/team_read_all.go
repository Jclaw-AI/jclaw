package resource

import (
	"context"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

var teamReadAllRoles = []string{"manager", "ceo", "boss"}

func (s *Service) teamReadAllFor(ctx context.Context, identity requestauth.Identity) bool {
	if s.teamReadAllOverride != nil {
		return s.teamReadAllOverride(identity.Username)
	}
	if s.db == nil {
		return false
	}
	summary, found, err := platformauthz.SummaryForPrincipal(ctx, s.db, identity.Username, identity.UID)
	if err != nil || !found {
		return false
	}
	return aclListMatches(teamReadAllRoles, summary.Roles)
}
