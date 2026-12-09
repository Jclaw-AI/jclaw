package chat

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

const (
	channelsFastMaxAge    = 10 * time.Minute
	channelsFastMinStable = 35 * time.Second

	channelsVersionTimeout = 800 * time.Millisecond
)

var (
	channelsFastOnce  sync.Once
	channelsFastCache *etagjson.VersionCache
)

func (s *Service) channelsFast() *etagjson.VersionCache {
	if s.channelsFastOverride != nil {
		return s.channelsFastOverride
	}
	channelsFastOnce.Do(func() {
		channelsFastCache = etagjson.NewVersionCache(channelsFastMaxAge, channelsFastMinStable, 4096)
	})
	return channelsFastCache
}

func (s *Service) channelsVersionMMDB() *sql.DB {
	if s.mmVersionDBOverride != nil {
		return s.mmVersionDBOverride
	}
	return s.mattermostSearchDB()
}

const channelsMMVersionSQL = `/* poll_version:channels_mm */
WITH my AS (SELECT * FROM channelmembers WHERE userid = $1),
ch AS (SELECT c.* FROM channels c WHERE c.id IN (SELECT channelid FROM my)),
mem AS (SELECT m.channelid, m.userid FROM channelmembers m WHERE m.channelid IN (SELECT channelid FROM my)),
us AS (SELECT u.id, u.username, u.deleteat, u.updateat FROM users u WHERE u.id IN (SELECT userid FROM mem))
SELECT concat_ws('#',
  (SELECT count(*)::text || ':' || COALESCE(sum(hashtextextended((to_jsonb(my) - 'lastviewedat' - 'lastupdateat' - 'notifyprops')::text, 0)), 0)::text FROM my),
  (SELECT count(*)::text || ':' || COALESCE(sum(hashtextextended(ch::text, 0)), 0)::text FROM ch),
  (SELECT count(*)::text || ':' || COALESCE(sum(hashtextextended(channelid || ':' || userid, 0)), 0)::text FROM mem),
  (SELECT count(*)::text || ':' || COALESCE(sum(hashtextextended(id || ':' || username || ':' || deleteat || ':' || updateat, 0)), 0)::text FROM us))`

var channelsJClawVersionQuery = etagjson.NewVersionQuery("channels", append([]etagjson.Digest{
	etagjson.RowsDigest("chat_channels", ""),
}, etagjson.OrgDigests()...)...)

func channelsFastKey(identity requestauth.Identity) string {
	return strings.Join([]string{"channels", normalizeUsername(identity.Username), strings.TrimSpace(identity.UID), strings.TrimSpace(identity.Roles)}, "|")
}

func (s *Service) channelsVersion(ctx context.Context, client mattermostUserClient) string {
	mmDB := s.channelsVersionMMDB()
	if mmDB == nil || s.db == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, channelsVersionTimeout)
	defer cancel()
	var (
		wg sync.WaitGroup
		me struct {
			ID string `json:"id"`
		}
		teams []struct {
			ID       string `json:"id"`
			UpdateAt int64  `json:"update_at"`
			DeleteAt int64  `json:"delete_at"`
		}
		meErr, teamsErr, jclawErr error
		jclawSum                  string
	)
	wg.Add(3)
	go func() { defer wg.Done(); meErr = client.doJSON(ctx, http.MethodGet, "/users/me", nil, &me) }()
	go func() { defer wg.Done(); teamsErr = client.doJSON(ctx, http.MethodGet, "/users/me/teams", nil, &teams) }()
	go func() { defer wg.Done(); jclawSum, jclawErr = channelsJClawVersionQuery.Scan(ctx, s.db) }()
	wg.Wait()
	if meErr != nil || teamsErr != nil || jclawErr != nil || strings.TrimSpace(me.ID) == "" || jclawSum == "" {
		return ""
	}
	var mmSum string
	if err := mmDB.QueryRowContext(ctx, channelsMMVersionSQL, me.ID).Scan(&mmSum); err != nil || mmSum == "" {
		return ""
	}
	teamParts := make([]string, 0, len(teams))
	for _, team := range teams {
		teamParts = append(teamParts, team.ID+":"+strconv.FormatInt(team.UpdateAt, 10)+":"+strconv.FormatInt(team.DeleteAt, 10))
	}
	sort.Strings(teamParts)
	return etagjson.Join("me="+me.ID, "teams="+strings.Join(teamParts, ","), mmSum, jclawSum)
}

func channelAccessDenied(err error) bool {
	return errors.Is(err, errCrossCompany) || errors.Is(err, errChannelScopeUnavailable) ||
		errors.Is(err, errDirectPeerUnavailable) || errors.Is(err, errDirectPeerInactive)
}
