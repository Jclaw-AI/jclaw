package etagjson

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/hotcache"
)

const (
	OrgDigestTTLEnv        = "JCLAW_POLL_ORG_DIGEST_TTL_MS"
	PollVersionShareTTLEnv = "JCLAW_POLL_VERSION_SHARE_TTL_MS"
)

var (
	orgDigestCache   = hotcache.New[*sql.DB, string](hotcache.CacheTTL(OrgDigestTTLEnv, 10*time.Second), 64)
	orgDigestQuery   = NewVersionQuery("org", orgDigestParts()...)
	pollVersionShare = hotcache.New[pollShareKey, string](hotcache.CacheTTL(PollVersionShareTTLEnv, 3*time.Second), 4096)
)

type pollShareKey struct {
	db   *sql.DB
	q    *VersionQuery
	args string
}

func orgDigest(ctx context.Context, db *sql.DB) (string, error) {
	return orgDigestCache.GetOrLoad(db, fmt.Sprintf("org|%p", db), func() (string, error) {
		text, err := orgDigestQuery.text(ctx, db)
		if err != nil {
			return "", err
		}
		var sum string
		if err := db.QueryRowContext(ctx, text).Scan(&sum); err != nil {
			return "", err
		}
		return sum, nil
	})
}

func sharedPollVersion(q *VersionQuery, db *sql.DB, args []any, load func() (string, error)) (string, error) {
	argKey := fmt.Sprintf("%#v", args)
	key := pollShareKey{db: db, q: q, args: argKey}
	return pollVersionShare.GetOrLoad(key, fmt.Sprintf("%p|%p|%s", db, q, argKey), load)
}

func init() {
	hotcache.OnLocalWrite(InvalidateSharedVersions)
}

func InvalidateSharedVersions() {
	orgDigestCache.Clear()
	pollVersionShare.Clear()
}

func InvalidateSharedOnWrite(next http.Handler) http.Handler {
	if next == nil {
		return nil
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
		default:
			hotcache.NotifyLocalWrite()
			defer hotcache.NotifyLocalWrite()
			next.ServeHTTP(w, r)
		}
	})
}
