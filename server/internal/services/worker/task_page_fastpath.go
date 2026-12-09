package worker

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

const (
	taskPageFastMaxAge    = 10 * time.Minute
	taskPageFastMinStable = 65 * time.Second
)

var (
	taskPageFastOnce  sync.Once
	taskPageFastCache *etagjson.VersionCache
)

func (s *Service) taskPageFast() *etagjson.VersionCache {
	if s.pageFastOverride != nil {
		return s.pageFastOverride
	}
	taskPageFastOnce.Do(func() {
		taskPageFastCache = etagjson.NewVersionCache(taskPageFastMaxAge, taskPageFastMinStable, 4096)
	})
	return taskPageFastCache
}

var taskPageVersionQuery = etagjson.NewVersionQuery("tasks_page", append([]etagjson.Digest{
	etagjson.TupleDigest("tasks", ""),
	etagjson.TupleDigest("recurring_task_templates", ""),
	etagjson.RowsDigest("chat_user_restrictions", ""),
}, etagjson.OrgDigests()...)...)

func taskPageFastKey(identity requestauth.Identity, r *http.Request) string {
	return strings.Join([]string{"tasks/page", normalizeUsername(identity.Username), strings.TrimSpace(identity.UID), strings.TrimSpace(identity.Roles), r.URL.Query().Encode()}, "|")
}

func (s *Service) taskPageVersion(ctx context.Context, now time.Time) (string, time.Time) {
	if s.db == nil {
		return "", time.Time{}
	}
	sum, err := taskPageVersionQuery.Scan(ctx, s.db)
	if err != nil || sum == "" {
		return "", time.Time{}
	}
	local := now.In(workerLocation())
	nextMidnight := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, local.Location())
	return etagjson.Join(sum, "recurring="+recurringIndexFingerprint(), "day="+local.Format("2006-01-02")), nextMidnight
}
