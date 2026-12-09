package chat

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

type stageTimer struct {
	last   time.Time
	stages []string
}

func newStageTimer() *stageTimer { return &stageTimer{last: time.Now()} }

func (t *stageTimer) mark(name string) {
	if t == nil {
		return
	}
	now := time.Now()
	t.stages = append(t.stages, fmt.Sprintf("%s;dur=%.1f", name, float64(now.Sub(t.last).Microseconds())/1000))
	t.last = now
}

func (t *stageTimer) write(w http.ResponseWriter) {
	if len(t.stages) > 0 {
		w.Header().Set("Server-Timing", strings.Join(t.stages, ", "))
	}
}

type timedResponseWriter struct {
	http.ResponseWriter
	timer *stageTimer
	sent  bool
}

func (tw *timedResponseWriter) WriteHeader(code int) {
	if !tw.sent {
		tw.sent = true
		tw.timer.write(tw.ResponseWriter)
	}
	tw.ResponseWriter.WriteHeader(code)
}

func (tw *timedResponseWriter) Write(b []byte) (int, error) {
	if !tw.sent {
		tw.WriteHeader(http.StatusOK)
	}
	return tw.ResponseWriter.Write(b)
}

func withStageTimer(w http.ResponseWriter) (*stageTimer, http.ResponseWriter) {
	timer := newStageTimer()
	return timer, &timedResponseWriter{ResponseWriter: w, timer: timer}
}
