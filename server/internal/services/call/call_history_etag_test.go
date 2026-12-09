package call

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCallHistorySupportsConditionalRequestsOnCacheHit(t *testing.T) {
	t.Setenv("JCLAW_CALL_HISTORY_ETAG", "1")
	store := NewMemoryCallStore()
	_, err := store.UpsertHistory(context.Background(), CallHistorySession{
		ID: "call-1", InitiatorUsername: "alice", JoinedUsernames: []string{"alice", "bob"}, Status: "completed",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		config: Config{CallsBridgeToken: "bridge-secret"},
		store:  store, historyCache: newTTLCache(3*time.Second, 8),
	}

	first := httptest.NewRecorder()
	svc.handleCallHistory(first, callHistoryRequest(""))
	if first.Code != http.StatusOK || first.Header().Get("ETag") == "" || first.Header().Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("first response: status=%d etag=%q cache=%q body=%s", first.Code, first.Header().Get("ETag"), first.Header().Get("Cache-Control"), first.Body.String())
	}

	second := httptest.NewRecorder()
	svc.handleCallHistory(second, callHistoryRequest(`"other", W/`+first.Header().Get("ETag")))
	if second.Code != http.StatusNotModified || second.Body.Len() != 0 || second.Header().Get("ETag") != first.Header().Get("ETag") {
		t.Fatalf("second response: status=%d etag=%q bytes=%d", second.Code, second.Header().Get("ETag"), second.Body.Len())
	}
}

func TestCallHistoryConditionalRequestsCanBeDisabled(t *testing.T) {
	t.Setenv("JCLAW_CALL_HISTORY_ETAG", "0")
	svc := &Service{
		config: Config{CallsBridgeToken: "bridge-secret"},
		store:  NewMemoryCallStore(), historyCache: newTTLCache(3*time.Second, 8),
	}
	res := httptest.NewRecorder()
	svc.handleCallHistory(res, callHistoryRequest("*"))
	if res.Code != http.StatusOK || res.Header().Get("ETag") != "" || res.Body.Len() == 0 {
		t.Fatalf("disabled response: status=%d etag=%q bytes=%d", res.Code, res.Header().Get("ETag"), res.Body.Len())
	}
}

func TestCallHistoryAuthErrorsDoNotUseConditionalResponse(t *testing.T) {
	t.Setenv("JCLAW_CALL_HISTORY_ETAG", "1")
	svc := &Service{config: Config{CallsBridgeToken: "bridge-secret"}, store: NewMemoryCallStore()}
	req := httptest.NewRequest(http.MethodGet, "/api/calls/history?mine=1", nil)
	req.Header.Set("If-None-Match", "*")
	res := httptest.NewRecorder()
	svc.handleCallHistory(res, req)
	if res.Code != http.StatusUnauthorized || res.Header().Get("ETag") != "" {
		t.Fatalf("auth error response: status=%d etag=%q body=%s", res.Code, res.Header().Get("ETag"), res.Body.String())
	}
}

func callHistoryRequest(ifNoneMatch string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/calls/history?mine=1&limit=50", nil)
	req.Header.Set("X-Calls-Bridge-Token", "bridge-secret")
	req.Header.Set("X-JClaw-Username", "alice")
	if ifNoneMatch != "" {
		req.Header.Set("If-None-Match", ifNoneMatch)
	}
	return req
}
