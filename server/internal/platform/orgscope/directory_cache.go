package orgscope

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/hotcache"
)

const DirectoryCacheTTLEnv = "JCLAW_ORGSCOPE_DIRECTORY_CACHE_TTL_MS"

const defaultDirectoryCacheTTL = 30 * time.Second

var directoryCache = hotcache.New[*sql.DB, map[string]Employee](
	hotcache.CacheTTL(DirectoryCacheTTLEnv, defaultDirectoryCacheTTL), 16)

var loadDirectory = directoryFromDB

func Directory(ctx context.Context, db *sql.DB) (map[string]Employee, error) {
	if db == nil || directoryCache.TTL() <= 0 {
		return loadDirectory(ctx, db)
	}
	cached, err := directoryCache.GetOrLoad(db, fmt.Sprintf("directory|%p", db), func() (map[string]Employee, error) {
		return loadDirectory(ctx, db)
	})
	if err != nil {
		return nil, err
	}
	return cloneDirectory(cached), nil
}

func InvalidateDirectory() {
	directoryCache.Clear()
}

func cloneDirectory(in map[string]Employee) map[string]Employee {
	out := make(map[string]Employee, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
