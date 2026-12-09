package chat

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestChatForwardTextOnly(t *testing.T) {
	var sentBody map[string]any
	membershipChecked := false
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer user-token" {
			t.Fatalf("authorization = %q, want user token", r.Header.Get("Authorization"))
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/posts/post-src":
			writeJSON(w, http.StatusOK, map[string]any{
				"id": "post-src", "channel_id": "channel-src", "user_id": "mm-alice", "message": "原始消息",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-dst/members/mm-bob":
			membershipChecked = true
			writeJSON(w, http.StatusOK, map[string]any{"channel_id": "channel-dst", "user_id": "mm-bob"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/posts":
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &sentBody)
			writeJSON(w, http.StatusCreated, map[string]any{"id": "post-fwd", "channel_id": "channel-dst", "create_at": 1780000000000})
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
	req := httptest.NewRequest(http.MethodPost, "/api/chat/forward",
		strings.NewReader(`{"source_post_id":"post-src","target_channel_id":"channel-dst","comment":"看下"}`))
	addChatSessionPayload(t, req, map[string]any{"username": "bob", "uid": "mm-bob"})
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"id":"post-fwd"`) {
		t.Fatalf("forward status=%d body=%s", res.Code, res.Body.String())
	}
	if !membershipChecked {
		t.Fatalf("expected target-channel membership check")
	}
	if got := sentBody["message"]; got != "看下\n\n原始消息" {
		t.Fatalf("forwarded message = %q, want %q", got, "看下\n\n原始消息")
	}
	props, _ := sentBody["props"].(map[string]any)
	from, _ := props["jclaw_forwarded_from"].(map[string]any)
	if from == nil || from["source_post_id"] != "post-src" || from["source_channel_id"] != "channel-src" {
		t.Fatalf("forwarded_from props = %#v", props)
	}
}

func TestChatForwardRequiresTarget(t *testing.T) {
	svc, err := New(Config{
		ChatFile:         filepath.Join(t.TempDir(), "chat.json"),
		SessionSecret:    "test-secret",
		MattermostAPIURL: "http://127.0.0.1:8065",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/chat/forward",
		strings.NewReader(`{"source_post_id":"post-src"}`))
	addChatSessionPayload(t, req, map[string]any{"username": "bob", "uid": "mm-bob"})
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if !strings.Contains(res.Body.String(), "至少提供一个") {
		t.Fatalf("body=%s want target-required error", res.Body.String())
	}
}

func TestChatForwardToAssistantUsername(t *testing.T) {
	var sentBody map[string]any
	directChannelCreated := false
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer user-token" {
			t.Fatalf("authorization = %q, want user token", r.Header.Get("Authorization"))
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/posts/post-src":
			writeJSON(w, http.StatusOK, map[string]any{
				"id": "post-src", "channel_id": "channel-src", "user_id": "mm-alice", "message": "给助手看看",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/channels/direct":
			var userIDs []string
			if err := json.NewDecoder(r.Body).Decode(&userIDs); err != nil {
				t.Fatalf("decode direct-channel body: %v", err)
			}
			if len(userIDs) != 2 || userIDs[0] != "mm-bob" || userIDs[1] != "mm-bot" {
				t.Fatalf("direct-channel users = %#v", userIDs)
			}
			directChannelCreated = true
			writeJSON(w, http.StatusCreated, map[string]any{"id": "channel-assistant", "type": "D"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-assistant/members/mm-bob":
			writeJSON(w, http.StatusOK, map[string]any{"channel_id": "channel-assistant", "user_id": "mm-bob"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/posts":
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &sentBody)
			writeJSON(w, http.StatusCreated, map[string]any{"id": "post-fwd", "channel_id": "channel-assistant"})
		default:
			t.Fatalf("unexpected mm request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer mm.Close()

	svc, err := New(Config{
		ChatFile:            filepath.Join(t.TempDir(), "chat.json"),
		SessionSecret:       "test-secret",
		MattermostAPIURL:    mm.URL,
		MattermostBotUserID: "mm-bot",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/chat/forward",
		strings.NewReader(`{"source_post_id":"post-src","target_username":"jclaw-assistant"}`))
	addChatSessionPayload(t, req, map[string]any{"username": "bob", "uid": "mm-bob"})
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"channel_id":"channel-assistant"`) {
		t.Fatalf("forward status=%d body=%s", res.Code, res.Body.String())
	}
	if !directChannelCreated {
		t.Fatal("expected assistant direct channel to be created")
	}
	if sentBody["channel_id"] != "channel-assistant" || sentBody["message"] != "给助手看看" {
		t.Fatalf("forwarded post = %#v", sentBody)
	}
}
