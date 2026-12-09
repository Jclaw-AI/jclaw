package call

import (
	"context"
	"errors"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

var errCallCrossCompany = errors.New(orgboundary.ErrorCode)

type callCrossCompanyError struct{ participant string }

func (e callCrossCompanyError) Error() string {
	return "@" + e.participant + " 在其他公司，不能发起通话"
}

func (e callCrossCompanyError) Is(target error) bool { return target == errCallCrossCompany }

func (s *Service) companyResolver() *orgboundary.Resolver {
	if s.boundary == nil {
		s.boundary = orgboundary.New(s.db)
	}
	return s.boundary
}

func (s *Service) callCompanyAllows(ctx context.Context, caller string, target string) (bool, error) {
	return s.companyResolver().ReachableForChat(ctx, orgboundary.Viewer{Username: normalizeUsername(caller)}, target)
}
