package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestMattermostSendCarriesPendingPostID(t *testing.T) {
	var requestBody map[string]any
	mattermost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/posts" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&requestBody); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		writeJSON(w, http.StatusCreated, map[string]any{"id": "post-1", "create_at": 1780000000123})
	}))
	defer mattermost.Close()

	client := mattermostUserClient{apiBase: mattermost.URL, token: "user-token", client: mattermost.Client()}
	if _, err := client.sendWithPendingPostID(context.Background(), "channel-1", "hello", "", nil, map[string]any{
		"jclaw_client_msg_id": "client-1",
	}, "client-1"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if got := requestBody["pending_post_id"]; got != "client-1" {
		t.Fatalf("pending_post_id = %#v", got)
	}
}

func TestMattermostChatFanoutRetriesMemberLookupWithoutAuthorizationCache(t *testing.T) {
	var memberRequests atomic.Int32
	mattermost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/channels/channel-retry/members":
			if memberRequests.Add(1) == 1 {
				http.Error(w, "temporary", http.StatusServiceUnavailable)
				return
			}
			writeJSON(w, http.StatusOK, []map[string]any{{"user_id": "uid-bob"}})
		case "/users/ids":
			writeJSON(w, http.StatusOK, []map[string]any{{"id": "uid-bob", "username": "bob"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mattermost.Close()

	svc := &Service{}
	client := mattermostUserClient{apiBase: mattermost.URL, token: "token", client: mattermost.Client()}
	members, source, err := svc.resolveMattermostFanoutMembers(context.Background(), client, "channel-retry")
	if err != nil || source != "mattermost_api" || !reflect.DeepEqual(members, []string{"bob"}) || memberRequests.Load() != 2 {
		t.Fatalf("members=%v source=%s requests=%d err=%v", members, source, memberRequests.Load(), err)
	}
	members, source, err = svc.resolveMattermostFanoutMembers(context.Background(), client, "channel-retry")
	if err != nil || source != "mattermost_api" || memberRequests.Load() != 3 {
		t.Fatalf("second live lookup members=%v source=%s requests=%d err=%v", members, source, memberRequests.Load(), err)
	}
}

func TestMattermostMemberLookupFastPathDoesNotEnterRetryBackoff(t *testing.T) {
	var memberRequests atomic.Int32
	mattermost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/channels/channel-fast/members":
			memberRequests.Add(1)
			writeJSON(w, http.StatusOK, []map[string]any{{"user_id": "uid-bob"}})
		case "/users/ids":
			writeJSON(w, http.StatusOK, []map[string]any{{"id": "uid-bob", "username": "bob"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mattermost.Close()

	svc := &Service{}
	client := mattermostUserClient{apiBase: mattermost.URL, token: "token", client: mattermost.Client()}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	members, source, err := svc.resolveMattermostFanoutMembers(ctx, client, "channel-fast")
	if err != nil || source != "mattermost_api" || !reflect.DeepEqual(members, []string{"bob"}) {
		t.Fatalf("members=%v source=%s err=%v", members, source, err)
	}
	if memberRequests.Load() != 1 {
		t.Fatalf("successful uncached lookup requests=%d, want exactly one attempt", memberRequests.Load())
	}
}

func TestMattermostMemberLookupFailureReturnsNoRecipients(t *testing.T) {
	var memberRequests atomic.Int32
	mattermost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		memberRequests.Add(1)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer mattermost.Close()

	svc := &Service{}
	client := mattermostUserClient{apiBase: mattermost.URL, token: "token", client: mattermost.Client()}
	members, _, err := svc.resolveMattermostFanoutMembers(context.Background(), client, "private-channel")
	if err == nil || len(members) != 0 {
		t.Fatalf("members=%v err=%v, expired membership must fail closed", members, err)
	}
	if memberRequests.Load() != 3 {
		t.Fatalf("lookup requests=%d, want three bounded attempts", memberRequests.Load())
	}
}

func TestMattermostChatFanoutUsesLiveMembersAndCarriesReconciliationFields(t *testing.T) {
	activityPayload := make(chan map[string]any, 2)
	activity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/internal/desktop-events" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer event-token" {
			t.Fatalf("Authorization = %q", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode activity payload: %v", err)
		}
		activityPayload <- body
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "delivered": 1})
	}))
	defer activity.Close()

	mattermost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/channels/channel-1/members":
			writeJSON(w, http.StatusOK, []map[string]any{
				{"user_id": "uid-alice"},
				{"user_id": "uid-bob"},
				{"user_id": "uid-bob"},
			})
		case "/users/ids":
			writeJSON(w, http.StatusOK, []map[string]any{
				{"id": "uid-alice", "username": "Alice"},
				{"id": "uid-bob", "username": "Bob"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mattermost.Close()

	svc := &Service{config: Config{EventsURL: activity.URL, InternalEventToken: "event-token"}}
	client := mattermostUserClient{apiBase: mattermost.URL, token: "user-token", client: mattermost.Client()}
	svc.fanoutMattermostChatMessage(client, "channel-1", "alice", "hello", false, "post-1", 1780000000123, "client-1")

	reconcile := <-activityPayload
	if !reflect.DeepEqual(reconcile, map[string]any{"kind": "chat-reconcile"}) {
		t.Fatalf("reconcile payload = %#v", reconcile)
	}
	body := <-activityPayload
	recipients, _ := body["recipients"].([]any)
	if !reflect.DeepEqual(recipients, []any{"bob"}) {
		t.Fatalf("recipients = %#v", recipients)
	}
	payload, _ := body["payload"].(map[string]any)
	for key, want := range map[string]any{
		"kind":          "chat-message",
		"event_id":      "chat:post-1",
		"post_id":       "post-1",
		"client_msg_id": "client-1",
		"channel_id":    "channel-1",
		"sender":        "alice",
		"preview":       "hello",
	} {
		if got := payload[key]; got != want {
			t.Fatalf("payload[%s] = %#v, want %#v", key, got, want)
		}
	}
	if got := int64(payload["create_at"].(float64)); got != 1780000000123 {
		t.Fatalf("create_at = %d", got)
	}
}

func TestLocalChatFanoutSupportsFileStoreMembers(t *testing.T) {
	received := make(chan map[string]any, 2)
	activity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode activity payload: %v", err)
		}
		received <- body
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))
	defer activity.Close()

	store := NewFileChatStore(filepath.Join(t.TempDir(), "chat.json"))
	if _, err := store.EnsureDirect(context.Background(), "alice", "bob"); err != nil {
		t.Fatalf("EnsureDirect: %v", err)
	}
	svc := &Service{
		config: Config{EventsURL: activity.URL, InternalEventToken: "event-token"},
		store:  store,
	}
	svc.fanoutChatMessageToLocalMembers(directChannelID("alice", "bob"), "alice", "hello", false, "post-2", 1780000000456, "client-2")
	reconcile := <-received
	if !reflect.DeepEqual(reconcile, map[string]any{"kind": "chat-reconcile"}) {
		t.Fatalf("reconcile payload = %#v", reconcile)
	}
	body := <-received
	recipients, _ := body["recipients"].([]any)
	if !reflect.DeepEqual(recipients, []any{"bob"}) {
		t.Fatalf("recipients = %#v", recipients)
	}
}

func TestMemberLookupFailureStillEmitsOnlySafeImmediateReconcile(t *testing.T) {
	received := make(chan map[string]any, 2)
	activity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode activity body: %v", err)
		}
		received <- body
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))
	defer activity.Close()
	mattermost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "membership unavailable", http.StatusServiceUnavailable)
	}))
	defer mattermost.Close()

	svc := &Service{config: Config{EventsURL: activity.URL, InternalEventToken: "token"}}
	client := mattermostUserClient{apiBase: mattermost.URL, token: "user-token", client: mattermost.Client()}
	svc.fanoutMattermostChatMessage(client, "private-channel", "alice", "top secret", false, "post-secret", time.Now().UnixMilli(), "")

	select {
	case body := <-received:
		if !reflect.DeepEqual(body, map[string]any{"kind": "chat-reconcile"}) {
			t.Fatalf("unsafe failure-path body=%#v", body)
		}
	case <-time.After(time.Second):
		t.Fatal("missing immediate reconcile")
	}
	select {
	case body := <-received:
		t.Fatalf("membership failure emitted rich event: %#v", body)
	case <-time.After(100 * time.Millisecond):
	}
}
