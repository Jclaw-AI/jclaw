package chat

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestLegacyMattermostFileDownloadRejectsMixedScopeChannel(t *testing.T) {
	rawDownloaded := false
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/files/legacy-file/info":
			writeJSON(w, http.StatusOK, mattermostFileInfo{ID: "legacy-file", PostID: "post-1", Name: "secret.txt"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/posts/post-1":
			writeJSON(w, http.StatusOK, mattermostPost{ID: "post-1", ChannelID: "mixed"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/mixed/members/mm-alice":
			writeJSON(w, http.StatusOK, map[string]any{"channel_id": "mixed", "user_id": "mm-alice"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/mixed":
			writeJSON(w, http.StatusOK, mattermostChannel{ID: "mixed", Type: "P"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/mixed/members":
			writeJSON(w, http.StatusOK, []mattermostChannelMemberRecord{{UserID: "mm-alice"}, {UserID: "mm-hidden"}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/users/ids":
			writeJSON(w, http.StatusOK, []mattermostUserProfile{{ID: "mm-alice", Username: "alice"}, {ID: "mm-hidden", Username: "hidden-test"}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/files/legacy-file":
			rawDownloaded = true
			_, _ = w.Write([]byte("secret"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()

	svc := newMattermostFileScopeTestService(t, mm.URL)
	res := requestMattermostFile(t, svc, "/api/chat/files/legacy-file")
	if res.Code != http.StatusNotFound || rawDownloaded {
		t.Fatalf("status=%d rawDownloaded=%v body=%s", res.Code, rawDownloaded, res.Body.String())
	}
}

func TestLegacyMattermostFileDownloadFailsClosedWithoutPostReference(t *testing.T) {
	rawDownloaded := false
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/files/orphan/info":
			writeJSON(w, http.StatusOK, mattermostFileInfo{ID: "orphan", Name: "orphan.txt"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/files/orphan":
			rawDownloaded = true
			_, _ = w.Write([]byte("secret"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()

	svc := newMattermostFileScopeTestService(t, mm.URL)
	res := requestMattermostFile(t, svc, "/api/chat/files/orphan")
	if res.Code != http.StatusNotFound || rawDownloaded {
		t.Fatalf("status=%d rawDownloaded=%v body=%s", res.Code, rawDownloaded, res.Body.String())
	}
}

func newMattermostFileScopeTestService(t *testing.T, apiURL string) *Service {
	t.Helper()
	svc, err := New(Config{
		ChatFile:         filepath.Join(t.TempDir(), "chat.json"),
		SessionSecret:    "test-secret",
		MattermostAPIURL: apiURL,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.people = scopedContactDirectoryStub{visible: []ContactRecord{{Username: "alice", MattermostUserID: "mm-alice", Active: true}}}
	return svc
}

func requestMattermostFile(t *testing.T, svc *Service, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	addChatSessionPayload(t, req, map[string]any{"username": "alice", "uid": "mm-alice"})
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	return res
}
