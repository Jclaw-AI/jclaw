package worker

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestTaskPageSupportsConditionalRequests(t *testing.T) {
	t.Setenv("JCLAW_WORKER_LIST_ETAG", "1")
	svc, err := New(Config{TasksFile: filepath.Join(t.TempDir(), "tasks.json")})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	firstReq := httptest.NewRequest(http.MethodGet, "/api/tasks/page?limit=50", nil)
	firstReq.Header.Set("X-JClaw-Username", "alice")
	first := httptest.NewRecorder()
	svc.Routes().ServeHTTP(first, firstReq)
	assertConditionalListResponse(t, first)

	secondReq := httptest.NewRequest(http.MethodGet, "/api/tasks/page?limit=50", nil)
	secondReq.Header.Set("X-JClaw-Username", "alice")
	secondReq.Header.Set("If-None-Match", `"other", W/`+first.Header().Get("ETag"))
	second := httptest.NewRecorder()
	svc.Routes().ServeHTTP(second, secondReq)
	assertNotModified(t, second, first.Header().Get("ETag"))
}

func TestNotificationsSupportsConditionalRequestsWithoutDatabase(t *testing.T) {
	t.Setenv("JCLAW_WORKER_LIST_ETAG", "1")
	svc := &Service{}

	firstReq := httptest.NewRequest(http.MethodGet, "/api/notifications?limit=30", nil)
	firstReq.Header.Set("X-JClaw-Username", "alice")
	first := httptest.NewRecorder()
	svc.handleNotificationsRoot(first, firstReq)
	assertConditionalListResponse(t, first)

	secondReq := httptest.NewRequest(http.MethodGet, "/api/notifications?limit=30", nil)
	secondReq.Header.Set("X-JClaw-Username", "alice")
	secondReq.Header.Set("If-None-Match", first.Header().Get("ETag"))
	second := httptest.NewRecorder()
	svc.handleNotificationsRoot(second, secondReq)
	assertNotModified(t, second, first.Header().Get("ETag"))
}

func TestWorkerListConditionalRequestsCanBeDisabled(t *testing.T) {
	t.Setenv("JCLAW_WORKER_LIST_ETAG", "0")
	svc := &Service{}
	req := httptest.NewRequest(http.MethodGet, "/api/notifications", nil)
	req.Header.Set("X-JClaw-Username", "alice")
	req.Header.Set("If-None-Match", "*")
	res := httptest.NewRecorder()
	svc.handleNotificationsRoot(res, req)
	if res.Code != http.StatusOK || res.Header().Get("ETag") != "" || res.Body.Len() == 0 {
		t.Fatalf("disabled conditional response: status=%d etag=%q bytes=%d", res.Code, res.Header().Get("ETag"), res.Body.Len())
	}
}

func TestTaskPageErrorsDoNotUseConditionalResponse(t *testing.T) {
	t.Setenv("JCLAW_WORKER_LIST_ETAG", "1")
	svc, err := New(Config{TasksFile: filepath.Join(t.TempDir(), "tasks.json")})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	req := httptest.NewRequest(http.MethodGet, "/api/tasks/page?cursor=invalid", nil)
	req.Header.Set("X-JClaw-Username", "alice")
	req.Header.Set("If-None-Match", "*")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest || res.Header().Get("ETag") != "" {
		t.Fatalf("error response: status=%d etag=%q body=%s", res.Code, res.Header().Get("ETag"), res.Body.String())
	}
}

func assertConditionalListResponse(t *testing.T, res *httptest.ResponseRecorder) {
	t.Helper()
	if res.Code != http.StatusOK || res.Header().Get("ETag") == "" || res.Header().Get("Cache-Control") != "private, no-cache" || res.Body.Len() == 0 {
		t.Fatalf("conditional response: status=%d etag=%q cache=%q bytes=%d body=%s", res.Code, res.Header().Get("ETag"), res.Header().Get("Cache-Control"), res.Body.Len(), res.Body.String())
	}
}

func assertNotModified(t *testing.T, res *httptest.ResponseRecorder, etag string) {
	t.Helper()
	if res.Code != http.StatusNotModified || res.Body.Len() != 0 || res.Header().Get("ETag") != etag {
		t.Fatalf("304 response: status=%d etag=%q want=%q bytes=%d", res.Code, res.Header().Get("ETag"), etag, res.Body.Len())
	}
}
