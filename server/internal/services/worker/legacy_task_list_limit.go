package worker

import (
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxLegacyTaskListLimit = 2000

const legacyTaskListSuccessorPath = "/api/tasks/page"

func resolveLegacyTaskListLimit(requested int) (limit int, reduced bool) {
	if requested < 0 || requested > maxLegacyTaskListLimit {
		return maxLegacyTaskListLimit, true
	}
	return requested, false
}

var (
	legacyTaskLimitLogMu   sync.Mutex
	legacyTaskLimitLogSeen = map[string]time.Time{}
)

func logLegacyTaskLimitCapped(userAgent string, username string, requested int, returned int, truncated bool) {
	key := strings.TrimSpace(userAgent)
	if key == "" {
		key = "(no user-agent)"
	}
	legacyTaskLimitLogMu.Lock()
	last, seen := legacyTaskLimitLogSeen[key]
	now := time.Now()
	if seen && now.Sub(last) < 5*time.Minute {
		legacyTaskLimitLogMu.Unlock()
		return
	}
	legacyTaskLimitLogSeen[key] = now
	legacyTaskLimitLogMu.Unlock()
	log.Printf("[jclaw-worker] legacy task list limit capped requested=%d max=%d returned=%d truncated=%v user=%s ua=%q",
		requested, maxLegacyTaskListLimit, returned, truncated, username, key)
}

func markLegacyTaskListDeprecated(w http.ResponseWriter) {
	w.Header().Set("Deprecation", "true")
	w.Header().Set("X-JClaw-Legacy-Compat", "true")
	w.Header().Set("X-JClaw-Replacement-Path", legacyTaskListSuccessorPath)
	w.Header().Set("Link", "<"+legacyTaskListSuccessorPath+">; rel=\"alternate\"")
}

func markLegacyTaskListLimitHeaders(w http.ResponseWriter, truncated bool) {
	if !truncated {
		return
	}
	w.Header().Add("Warning", `199 jclaw-worker "task list truncated to `+strconv.Itoa(maxLegacyTaskListLimit)+` items; use `+legacyTaskListSuccessorPath+`"`)
}
