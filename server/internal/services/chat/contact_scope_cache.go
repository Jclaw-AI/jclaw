package chat

import (
	"context"
	"strings"
	"time"
	"unicode"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/hotcache"
)

const ScopeUsersCacheTTLEnv = "JCLAW_CHAT_SCOPE_USERS_CACHE_TTL_MS"

const defaultScopeUsersCacheTTL = 30 * time.Second

type scopeUserRow struct {
	principalType string
	cohort        string
}

type scopeUserSnapshot map[string][]scopeUserRow

func newScopeUserCache() *hotcache.Cache[struct{}, scopeUserSnapshot] {
	return hotcache.New[struct{}, scopeUserSnapshot](hotcache.CacheTTL(ScopeUsersCacheTTLEnv, defaultScopeUsersCacheTTL), 1)
}

func (d *SQLContactDirectory) SharesScope(ctx context.Context, viewerUsername string, targetUsername string) (bool, error) {
	viewerUsername = normalizeUsername(viewerUsername)
	targetUsername = normalizeUsername(targetUsername)
	if viewerUsername == "" || targetUsername == "" {
		return false, nil
	}
	if d.scopeCache == nil || d.scopeCache.TTL() <= 0 || !isASCII(viewerUsername) || !isASCII(targetUsername) {

		return d.sharesScopeSQL(ctx, viewerUsername, targetUsername)
	}
	snapshot, err := d.scopeCache.GetOrLoad(struct{}{}, "scope-users", func() (scopeUserSnapshot, error) {
		return d.loadScopeUserSnapshot(ctx)
	})
	if err != nil {
		return d.sharesScopeSQL(ctx, viewerUsername, targetUsername)
	}
	viewerRows, viewerOK := snapshot[strings.ToLower(viewerUsername)]
	targetRows, targetOK := snapshot[strings.ToLower(targetUsername)]
	if !viewerOK || !targetOK {

		return d.sharesScopeSQL(ctx, viewerUsername, targetUsername)
	}
	return sharesScopeFromSnapshot(viewerRows, targetRows), nil
}

func (d *SQLContactDirectory) InvalidateScopeUsers() {
	if d != nil && d.scopeCache != nil {
		d.scopeCache.Clear()
	}
	visibleContactsCache.Clear()
}

func sharesScopeFromSnapshot(viewerRows, targetRows []scopeUserRow) bool {
	for _, v := range viewerRows {
		for _, t := range targetRows {
			if v.principalType == "employee" && t.principalType == "employee" {
				return true
			}
			if v.principalType == "test" && t.principalType == "test" && v.cohort != "" && v.cohort == t.cohort {
				return true
			}
		}
	}
	return false
}

func (d *SQLContactDirectory) loadScopeUserSnapshot(ctx context.Context) (scopeUserSnapshot, error) {
	rows, err := d.db.QueryContext(ctx, `
SELECT lower(username),
       COALESCE(principal_type, ''),
       lower(TRIM(COALESCE(metadata->>'test_cohort', '')))
FROM users`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := scopeUserSnapshot{}
	for rows.Next() {
		var name string
		var row scopeUserRow
		if err := rows.Scan(&name, &row.principalType, &row.cohort); err != nil {
			return nil, err
		}
		out[name] = append(out[name], row)
	}
	return out, rows.Err()
}

func isASCII(s string) bool {
	for _, r := range s {
		if r > unicode.MaxASCII {
			return false
		}
	}
	return true
}
