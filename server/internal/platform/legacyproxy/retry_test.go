package legacyproxy

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func reservePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func serveLater(t *testing.T, addr string, delay time.Duration, h http.Handler) {
	t.Helper()
	srv := &http.Server{Handler: h}
	t.Cleanup(func() { _ = srv.Close() })
	go func() {
		time.Sleep(delay)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			t.Errorf("listen %s: %v", addr, err)
			return
		}
		_ = srv.Serve(ln)
	}()
}

func newTestProxy(t *testing.T, addr string, window time.Duration) *Proxy {
	t.Helper()
	t.Setenv(retryWindowEnvKey, window.String())
	p, err := New([]Route{{ID: "chat", PathPrefix: "/api/", TargetBaseURL: "http://" + addr}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRetryCoversDownstreamRestartGap(t *testing.T) {
	addr := reservePort(t)
	var hits atomic.Int32
	serveLater(t, addr, 400*time.Millisecond, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		_, _ = w.Write([]byte(r.Method + ":" + string(body)))
	}))
	p := newTestProxy(t, addr, 5*time.Second)

	for _, tc := range []struct{ method, body string }{{http.MethodGet, ""}, {http.MethodPost, `{"text":"hi"}`}} {
		var reqBody io.Reader
		if tc.body != "" {
			reqBody = strings.NewReader(tc.body)
		}
		req := httptest.NewRequest(tc.method, "/api/presence/state", reqBody)
		res := httptest.NewRecorder()
		p.ServeHTTP(res, req)
		if res.Code != http.StatusOK || res.Body.String() != tc.method+":"+tc.body {
			t.Fatalf("%s: status=%d body=%q, want 200 %q", tc.method, res.Code, res.Body.String(), tc.method+":"+tc.body)
		}
	}
	if hits.Load() != 2 {
		t.Fatalf("downstream hits = %d, want 2 (each request delivered exactly once)", hits.Load())
	}
	if rec, _ := p.retryStats.snapshot(); rec < 1 {
		t.Fatalf("recovered = %d, want >= 1", rec)
	}
}

func TestRetryGivesUpAfterWindow(t *testing.T) {
	addr := reservePort(t)
	p := newTestProxy(t, addr, 300*time.Millisecond)
	start := time.Now()
	res := httptest.NewRecorder()
	p.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/channels", nil))
	if res.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", res.Code)
	}
	if !strings.Contains(res.Body.String(), "connection refused") {
		t.Fatalf("body = %q, want connection refused", res.Body.String())
	}
	if el := time.Since(start); el < 200*time.Millisecond || el > 2*time.Second {
		t.Fatalf("elapsed = %s, want about the 300ms window", el)
	}
	if _, ex := p.retryStats.snapshot(); ex != 1 {
		t.Fatalf("exhausted = %d, want 1", ex)
	}
}

func TestRetryDisabledWithZeroWindow(t *testing.T) {
	addr := reservePort(t)
	p := newTestProxy(t, addr, 0)
	start := time.Now()
	res := httptest.NewRecorder()
	p.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/channels", nil))
	if res.Code != http.StatusBadGateway || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("status = %d after %s, want immediate 502", res.Code, time.Since(start))
	}
}

func TestPreResponseDisconnectRetriesOnlyIdempotent(t *testing.T) {
	var hits atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 || r.Method == http.MethodPost {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer backend.Close()
	p := newTestProxy(t, strings.TrimPrefix(backend.URL, "http://"), 3*time.Second)

	res := httptest.NewRecorder()
	p.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/colleagues", nil))
	if res.Code != http.StatusOK || res.Body.String() != "ok" {
		t.Fatalf("GET status=%d body=%q, want 200 ok", res.Code, res.Body.String())
	}

	hits.Store(0)
	res = httptest.NewRecorder()
	p.ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/api/chat/send", strings.NewReader(`{}`)))
	if res.Code != http.StatusBadGateway {
		t.Fatalf("POST status = %d, want 502", res.Code)
	}
	if hits.Load() != 1 {
		t.Fatalf("POST delivered %d times, want exactly 1", hits.Load())
	}
}

func TestRetryStopsWhenClientCancels(t *testing.T) {
	addr := reservePort(t)
	p := newTestProxy(t, addr, 10*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	res := httptest.NewRecorder()
	p.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/channels", nil).WithContext(ctx))
	if time.Since(start) > 2*time.Second {
		t.Fatalf("retry kept going %s after client cancel", time.Since(start))
	}
}

func TestStreamingBodyRetriedOnDialFailure(t *testing.T) {
	addr := reservePort(t)
	var hits atomic.Int32
	serveLater(t, addr, 400*time.Millisecond, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		_, _ = w.Write([]byte(r.Method + ":" + strconv.Itoa(len(body)) + ":" + string(body[len(body)-3:])))
	}))
	p := newTestProxy(t, addr, 5*time.Second)

	big := strings.Repeat("a", 2<<20) + "end"
	for _, chunked := range []bool{false, true} {
		req := httptest.NewRequest(http.MethodPost, "/api/chat/upload", io.NopCloser(strings.NewReader(big)))
		if chunked {
			req.ContentLength = -1
		} else {
			req.ContentLength = int64(len(big))
		}
		res := httptest.NewRecorder()
		p.ServeHTTP(res, req)
		want := "POST:" + strconv.Itoa(len(big)) + ":end"
		if res.Code != http.StatusOK || res.Body.String() != want {
			t.Fatalf("chunked=%v: status=%d body=%q, want 200 %q", chunked, res.Code, res.Body.String(), want)
		}
	}
	if hits.Load() != 2 {
		t.Fatalf("downstream hits = %d, want 2", hits.Load())
	}
}

func TestStreamingBodyNotRetriedOnceTouched(t *testing.T) {
	var hits atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		buf := make([]byte, 1024)
		_, _ = io.ReadFull(r.Body, buf)
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = conn.Close()
		}
	}))
	defer backend.Close()
	p := newTestProxy(t, strings.TrimPrefix(backend.URL, "http://"), 3*time.Second)
	req := httptest.NewRequest(http.MethodPost, "/api/chat/upload", io.NopCloser(strings.NewReader(strings.Repeat("b", 2<<20))))
	req.ContentLength = -1
	res := httptest.NewRecorder()
	p.ServeHTTP(res, req)
	if res.Code != http.StatusBadGateway || hits.Load() != 1 {
		t.Fatalf("status=%d hits=%d, want 502 delivered once", res.Code, hits.Load())
	}
}
