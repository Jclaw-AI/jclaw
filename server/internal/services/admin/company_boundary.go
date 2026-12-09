package admin

import (
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

func (s *Service) companyResolver() *orgboundary.Resolver {
	if s.boundary == nil {
		s.boundary = orgboundary.New(s.db)
	}
	return s.boundary
}
