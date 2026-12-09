package chat

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChatDeletePost(t *testing.T) {
	tests := []struct {
		name       string
		username   string
		roles      string
		uid        string
		postOwner  string
		createAt   int64
		wantDelete bool
		wantErr    string
	}{
		{name: "owner recalls own", username: "alice", uid: "mm-alice", postOwner: "mm-alice", createAt: time.Now().Add(-2 * time.Minute).UnixMilli(), wantDelete: true},
		{name: "owner too old blocked", username: "alice", uid: "mm-alice", postOwner: "mm-alice", createAt: time.Now().Add(-6 * time.Minute).UnixMilli(), wantDelete: false, wantErr: "超过 5 分钟"},
		{name: "non-owner blocked", username: "bob", uid: "mm-bob", postOwner: "mm-alice", createAt: time.Now().Add(-2 * time.Minute).UnixMilli(), wantDelete: false, wantErr: "只能撤回"},
		{name: "admin override", username: "root", roles: "system_admin", uid: "mm-root", postOwner: "mm-alice", createAt: time.Now().Add(-10 * time.Minute).UnixMilli(), wantDelete: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deleted := false
			mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer user-token" {
					t.Fatalf("authorization = %q, want user token", r.Header.Get("Authorization"))
				}
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/v4/posts/post-1":
					writeJSON(w, http.StatusOK, map[string]any{"id": "post-1", "channel_id": "channel-1", "user_id": tt.postOwner, "message": "hi", "create_at": tt.createAt})
				case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-1/members/"+tt.uid:
					writeJSON(w, http.StatusOK, map[string]any{"channel_id": "channel-1", "user_id": tt.uid})
				case r.Method == http.MethodDelete && r.URL.Path == "/api/v4/posts/post-1":
					deleted = true
					writeJSON(w, http.StatusOK, map[string]any{"status": "OK"})
				default:
					t.Fatalf("unexpected mm request %s %s", r.Method, r.URL.Path)
				}
			}))
			defer mm.Close()

			svc, err := New(Config{
				ChatFile:         filepath.Join(t.TempDir(), "chat.json"),
				SessionSecret:    "test-secret",
				MattermostAPIURL: mm.URL,
			})
			if err != nil {
				t.Fatalf("New() returned error: %v", err)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/chat/delete-post", strings.NewReader(`{"post_id":"post-1"}`))
			addChatSessionPayload(t, req, map[string]any{"username": tt.username, "roles": tt.roles, "uid": tt.uid})
			req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
			res := httptest.NewRecorder()
			svc.Routes().ServeHTTP(res, req)

			if res.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
			}
			if deleted != tt.wantDelete {
				t.Fatalf("deleted=%v want %v (body=%s)", deleted, tt.wantDelete, res.Body.String())
			}
			if tt.wantErr != "" && !strings.Contains(res.Body.String(), tt.wantErr) {
				t.Fatalf("body=%s want error containing %q", res.Body.String(), tt.wantErr)
			}
			if tt.wantErr == "" && !strings.Contains(res.Body.String(), `"ok":true`) {
				t.Fatalf("body=%s want ok:true", res.Body.String())
			}
		})
	}
}

func TestChatDeletePostRejectsMixedScopeChannel(t *testing.T) {
	deleted := false
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/posts/post-1":
			writeJSON(w, http.StatusOK, mattermostPost{ID: "post-1", ChannelID: "mixed", UserID: "mm-alice", CreateAt: time.Now().UnixMilli()})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/mixed/members/mm-alice":
			writeJSON(w, http.StatusOK, map[string]any{"channel_id": "mixed", "user_id": "mm-alice"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/mixed":
			writeJSON(w, http.StatusOK, mattermostChannel{ID: "mixed", Type: "P"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/mixed/members":
			writeJSON(w, http.StatusOK, []mattermostChannelMemberRecord{{UserID: "mm-alice"}, {UserID: "mm-hidden"}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/users/ids":
			writeJSON(w, http.StatusOK, []mattermostUserProfile{{ID: "mm-alice", Username: "alice"}, {ID: "mm-hidden", Username: "hidden-test"}})
		case r.Method == http.MethodDelete:
			deleted = true
			writeJSON(w, http.StatusOK, map[string]any{"status": "OK"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()

	svc, err := New(Config{ChatFile: filepath.Join(t.TempDir(), "chat.json"), SessionSecret: "test-secret", MattermostAPIURL: mm.URL})
	if err != nil {
		t.Fatal(err)
	}
	svc.people = scopedContactDirectoryStub{visible: []ContactRecord{{Username: "alice", MattermostUserID: "mm-alice", Active: true}}}
	req := httptest.NewRequest(http.MethodPost, "/api/chat/delete-post", strings.NewReader(`{"post_id":"post-1"}`))
	addChatSessionPayload(t, req, map[string]any{"username": "alice", "uid": "mm-alice"})
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusForbidden || deleted {
		t.Fatalf("status=%d deleted=%v body=%s", res.Code, deleted, res.Body.String())
	}
}
