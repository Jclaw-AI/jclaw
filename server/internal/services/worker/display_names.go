package worker

import (
	"context"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
)

func (s *Service) userDisplayNames(ctx context.Context, needed bool) map[string]string {
	out := map[string]string{}
	if !needed || s.db == nil {
		return out
	}
	directory, err := orgscope.Directory(ctx, s.db)
	if err != nil {
		return out
	}
	for username, member := range directory {
		if name := strings.TrimSpace(member.DisplayName); name != "" {
			out[normalizeUsername(username)] = name
		}
	}
	return out
}
