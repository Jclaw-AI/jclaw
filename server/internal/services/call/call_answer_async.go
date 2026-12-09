package call

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"runtime/debug"
	"strings"
	"time"
)

const callRecordAsyncTimeout = 30 * time.Second

func runCallBackground(parent context.Context, task, callSessionID string, timeout time.Duration, fn func(context.Context)) {
	if parent == nil {
		parent = context.Background()
	}
	base := context.WithoutCancel(parent)
	go func() {
		started := time.Now()
		ctx, cancel := context.WithTimeout(base, timeout)
		defer cancel()
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Printf("[jclaw-call] background %s panic call_session=%s: %v\n%s", task, callSessionID, recovered, debug.Stack())
				return
			}
			outcome := "done"
			if ctx.Err() != nil {
				outcome = "timeout"
			}
			log.Printf("[jclaw-call] background %s %s call_session=%s total_ms=%d", task, outcome, callSessionID, time.Since(started).Milliseconds())
		}()
		fn(ctx)
	}()
}

func (s *Service) updateCallRecordAsync(parent context.Context, invite CallInvite, reason string) {
	update := s.updateCallRecord
	if s.callRecordUpdater != nil {
		update = s.callRecordUpdater
	}
	runCallBackground(parent, "call-record-update", invite.CallSessionID, callRecordAsyncTimeout, func(ctx context.Context) {
		update(ctx, invite, reason)
	})
}

type callTiming struct {
	endpoint      string
	started       time.Time
	last          time.Time
	phases        []string
	callSessionID string
	username      string
	role          string
	ok            bool
	recorder      *statusRecorder
}

func newCallTiming(endpoint string, w http.ResponseWriter) (*callTiming, http.ResponseWriter) {
	now := time.Now()
	recorder := &statusRecorder{ResponseWriter: w}
	return &callTiming{endpoint: endpoint, started: now, last: now, recorder: recorder}, recorder
}

func (t *callTiming) mark(phase string) {
	now := time.Now()
	t.phases = append(t.phases, fmt.Sprintf("%s_ms=%d", phase, now.Sub(t.last).Milliseconds()))
	t.last = now
}

func (t *callTiming) log() {
	status := t.recorder.status
	if status == 0 {
		status = http.StatusOK
	}
	role := ""
	if t.role != "" {
		role = " role=" + t.role
	}
	log.Printf("[jclaw-call] timing endpoint=%s call_session=%s user=%s%s status=%d ok=%v %s total_ms=%d",
		t.endpoint, firstString(t.callSessionID, "-"), firstString(t.username, "-"), role, status, t.ok,
		strings.Join(t.phases, " "), time.Since(t.started).Milliseconds())
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(body []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(body)
}
