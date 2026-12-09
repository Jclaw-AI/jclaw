package authz

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/hotcache"
)

const SummaryCacheTTLEnv = "JCLAW_AUTHZ_SUMMARY_CACHE_TTL_MS"

const defaultSummaryCacheTTL = 30 * time.Second

type summaryCacheKey struct {
	db       *sql.DB
	username string
	mmUserID string
}

type summaryCacheValue struct {
	summary Summary
	found   bool
}

var summaryCache = hotcache.New[summaryCacheKey, summaryCacheValue](
	hotcache.CacheTTL(SummaryCacheTTLEnv, defaultSummaryCacheTTL), 4096)

func SummaryForPrincipal(ctx context.Context, db *sql.DB, username string, mattermostUserID string) (Summary, bool, error) {
	if db == nil {
		return Summary{}, false, nil
	}
	key := summaryCacheKey{db: db, username: normalizePrincipal(username), mmUserID: strings.TrimSpace(mattermostUserID)}
	if key.username == "" && key.mmUserID == "" {
		return Summary{}, false, nil
	}
	sfKey := fmt.Sprintf("%p|%s|%s", db, key.username, key.mmUserID)
	value, err := summaryCache.GetOrLoad(key, sfKey, func() (summaryCacheValue, error) {
		summary, found, err := summaryForPrincipalUncached(ctx, db, username, mattermostUserID)
		return summaryCacheValue{summary: summary, found: found}, err
	})
	if err != nil {
		return value.summary, false, err
	}
	return cloneSummary(value.summary), value.found, nil
}

func InvalidateSummaryCache() {
	summaryCache.Clear()
}

func cloneSummary(in Summary) Summary {
	out := in
	out.Roles = cloneStrings(in.Roles)
	out.Permissions = cloneStrings(in.Permissions)
	out.DirectGrants = cloneStrings(in.DirectGrants)
	out.DirectDenies = cloneStrings(in.DirectDenies)
	if in.PermissionGroups != nil {
		out.PermissionGroups = make([]PermissionGroup, len(in.PermissionGroups))
		for i, g := range in.PermissionGroups {
			out.PermissionGroups[i] = g
			if g.Permissions != nil {
				out.PermissionGroups[i].Permissions = append([]Permission(nil), g.Permissions...)
			}
		}
	}
	return out
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	return append(make([]string, 0, len(in)), in...)
}
