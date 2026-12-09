package call

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"
)

const (
	callHistoryFastMaxAge    = 10 * time.Minute
	callHistoryFastMinStable = 35 * time.Second
)

func newCallHistoryFastCache() *etagjson.VersionCache {
	return etagjson.NewVersionCache(callHistoryFastMaxAge, callHistoryFastMinStable, 4096)
}

var callHistoryVersionQuery = etagjson.NewVersionQuery("call_history", append([]etagjson.Digest{
	etagjson.TupleDigest("call_sessions", ""),
	etagjson.TupleDigest("call_participants", ""),
}, etagjson.OrgDigests()...)...)

func (s *Service) callHistoryVersion(ctx context.Context, channelMembers []string) string {
	if s.db == nil || s.historyFast == nil {
		return ""
	}
	sum, err := callHistoryVersionQuery.Scan(ctx, s.db)
	if err != nil || sum == "" {
		return ""
	}
	members := make([]string, 0, len(channelMembers))
	for _, member := range channelMembers {
		members = append(members, normalizeUsername(member))
	}
	sort.Strings(members)
	return etagjson.Join(sum, "members="+strings.Join(members, ","))
}

type callScopeLookupError struct{ err error }

func (e callScopeLookupError) Error() string { return e.err.Error() }
func (e callScopeLookupError) Unwrap() error { return e.err }
