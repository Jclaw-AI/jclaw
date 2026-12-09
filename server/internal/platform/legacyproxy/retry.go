package legacyproxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	defaultRetryWindow   = 25 * time.Second
	maxReplayableBody    = 1 << 20
	initialRetryBackoff  = 50 * time.Millisecond
	maxRetryBackoff      = 250 * time.Millisecond
	retryWindowEnvKey    = "JCLAW_CORE_PROXY_RETRY_WINDOW"
	idleConnsPerUpstream = 64
)

func RetryWindowFromEnv() time.Duration {
	raw := strings.TrimSpace(os.Getenv(retryWindowEnvKey))
	if raw == "" {
		return defaultRetryWindow
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		log.Printf("legacy proxy: invalid %s=%q, using %s", retryWindowEnvKey, raw, defaultRetryWindow)
		return defaultRetryWindow
	}
	return d
}

func newUpstreamTransport() *http.Transport {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return &http.Transport{Proxy: http.ProxyFromEnvironment, MaxIdleConnsPerHost: idleConnsPerUpstream}
	}
	t := base.Clone()
	t.MaxIdleConns = 512
	t.MaxIdleConnsPerHost = idleConnsPerUpstream
	return t
}

type retryTransport struct {
	base    http.RoundTripper
	window  time.Duration
	routeID string
	sleep   func(context.Context, time.Duration) error
	now     func() time.Time
	logf    func(string, ...any)
	stats   *retryStats
}

type retryStats struct {
	mu        sync.Mutex
	recovered int64
	exhausted int64
}

func (s *retryStats) snapshot() (int64, int64) {
	if s == nil {
		return 0, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recovered, s.exhausted
}

func (t *retryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.window <= 0 {
		return t.base.RoundTrip(req)
	}
	replay, err := replayableBody(req)
	if err != nil {
		return nil, err
	}
	idempotent := isIdempotent(req.Method) && replay != nil && len(replay.data) == 0
	start := t.now()
	deadline := start.Add(t.window)
	backoff := initialRetryBackoff
	attempt := 0
	var firstErr error
	for {
		attemptReq := req
		if attempt > 0 {
			attemptReq = req.Clone(req.Context())
		}
		var stream *untouchedBody
		if replay != nil {
			attemptReq.Body = replay.reader()
			attemptReq.GetBody = func() (io.ReadCloser, error) { return replay.reader(), nil }
		} else if req.Body != nil && req.Body != http.NoBody {

			stream = &untouchedBody{rc: req.Body}
			attemptReq.Body = stream
			attemptReq.GetBody = nil
		}
		res, err := t.base.RoundTrip(attemptReq)
		if err == nil {
			if attempt > 0 {
				t.record(true)
				t.logf("legacy proxy: route=%s %s %s recovered after %d retries in %s (first error: %v)",
					t.routeID, req.Method, req.URL.Path, attempt, t.now().Sub(start).Round(time.Millisecond), firstErr)
			}
			return res, nil
		}
		if firstErr == nil {
			firstErr = err
		}
		var retryable bool
		if replay != nil {
			retryable = isDialError(err) || (idempotent && isPreResponseDisconnect(err))
		} else {
			retryable = stream != nil && !stream.touched.Load() && isDialError(err)
		}
		if !retryable || req.Context().Err() != nil {
			return nil, err
		}
		remaining := deadline.Sub(t.now())
		if remaining <= 0 {
			t.record(false)
			t.logf("legacy proxy: route=%s %s %s gave up after %d retries in %s: %v",
				t.routeID, req.Method, req.URL.Path, attempt, t.now().Sub(start).Round(time.Millisecond), err)
			return nil, err
		}
		wait := backoff
		if wait > remaining {
			wait = remaining
		}
		if sleepErr := t.sleep(req.Context(), wait); sleepErr != nil {
			return nil, err
		}
		attempt++
		backoff *= 2
		if backoff > maxRetryBackoff {
			backoff = maxRetryBackoff
		}
	}
}

func (t *retryTransport) record(recovered bool) {
	if t.stats == nil {
		return
	}
	t.stats.mu.Lock()
	defer t.stats.mu.Unlock()
	if recovered {
		t.stats.recovered++
	} else {
		t.stats.exhausted++
	}
}

type untouchedBody struct {
	rc      io.ReadCloser
	touched atomic.Bool
}

func (b *untouchedBody) Read(p []byte) (int, error) {
	b.touched.Store(true)
	return b.rc.Read(p)
}

func (b *untouchedBody) Close() error { return nil }

type bufferedBody struct{ data []byte }

func (b *bufferedBody) reader() io.ReadCloser {
	if len(b.data) == 0 {
		return http.NoBody
	}
	return io.NopCloser(bytes.NewReader(b.data))
}

func replayableBody(req *http.Request) (*bufferedBody, error) {
	if req.Body == nil || req.Body == http.NoBody || req.ContentLength == 0 {
		return &bufferedBody{}, nil
	}
	if req.ContentLength < 0 || req.ContentLength > maxReplayableBody {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(req.Body, req.ContentLength+1))
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	return &bufferedBody{data: data}, nil
}

func isIdempotent(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	return false
}

func isDialError(err error) bool {
	if errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	var opErr *net.OpError
	return errors.As(err, &opErr) && opErr.Op == "dial"
}

func isPreResponseDisconnect(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
