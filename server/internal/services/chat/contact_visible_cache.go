package chat

import (
	"context"
	"fmt"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/hotcache"
)

const VisibleContactsCacheTTLEnv = "JCLAW_CHAT_VISIBLE_CONTACTS_CACHE_TTL_MS"

const defaultVisibleContactsCacheTTL = 30 * time.Second

type visibleContactsKey struct {
	dir    *SQLContactDirectory
	viewer string
}

var visibleContactsCache = hotcache.New[visibleContactsKey, []ContactRecord](
	hotcache.CacheTTL(VisibleContactsCacheTTLEnv, defaultVisibleContactsCacheTTL), 4096)

var loadVisibleContacts = func(ctx context.Context, d *SQLContactDirectory, viewerUsername string) ([]ContactRecord, error) {
	return d.listVisibleToSQL(ctx, viewerUsername, false)
}

func (d *SQLContactDirectory) ListVisibleTo(ctx context.Context, viewerUsername string) ([]ContactRecord, error) {
	viewerUsername = normalizeUsername(viewerUsername)
	if viewerUsername == "" {
		return []ContactRecord{}, nil
	}
	if visibleContactsCache.TTL() <= 0 {
		return loadVisibleContacts(ctx, d, viewerUsername)
	}
	key := visibleContactsKey{dir: d, viewer: viewerUsername}
	cached, err := visibleContactsCache.GetOrLoad(key, fmt.Sprintf("visible|%p|%s", d, viewerUsername), func() ([]ContactRecord, error) {
		return loadVisibleContacts(ctx, d, viewerUsername)
	})
	if err != nil {
		return nil, err
	}
	return append(make([]ContactRecord, 0, len(cached)), cached...), nil
}

func (d *SQLContactDirectory) ListVisibleToIncludingInactive(ctx context.Context, viewerUsername string) ([]ContactRecord, error) {
	viewerUsername = normalizeUsername(viewerUsername)
	if viewerUsername == "" {
		return []ContactRecord{}, nil
	}
	return d.listVisibleToSQL(ctx, viewerUsername, true)
}
