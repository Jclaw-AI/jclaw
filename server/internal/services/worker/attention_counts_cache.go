package worker

import (
	"fmt"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/hotcache"
)

type attentionCacheKey struct {
	svc      *Service
	username string
	gen      uint64
}

var attentionCountsCache = hotcache.New[attentionCacheKey, attentionCounts](
	hotcache.CacheTTL("JCLAW_WORKER_ATTENTION_COUNTS_TTL_MS", 30*time.Second), 2048)

func init() {
	hotcache.OnLocalWrite(attentionCountsCache.Clear)
}

func (s *Service) taskWriteGeneration() uint64 {
	if g, ok := s.tasks.(*generationTaskStore); ok && g != nil {
		return g.gen.Load()
	}
	return 0
}

func (s *Service) cachedAttentionCountsForUser(username string) attentionCounts {
	key := attentionCacheKey{svc: s, username: normalizeUsername(username), gen: s.taskWriteGeneration()}
	counts, _ := attentionCountsCache.GetOrLoad(key, fmt.Sprintf("%p|%s|%d", s, key.username, key.gen), func() (attentionCounts, error) {
		return loadAttentionCounts(s, username), nil
	})
	return counts
}

var loadAttentionCounts = func(s *Service, username string) attentionCounts {
	return s.attentionCountsForUser(username, nil)
}
