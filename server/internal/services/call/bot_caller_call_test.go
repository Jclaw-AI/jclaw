package call

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func syntheticChannelMattermostStub(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/v4/channels/vr-"):
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "Unable to find the channel."})
		case r.URL.Path == "/api/v4/channels/channel1/members":
			_, _ = w.Write([]byte(`[{"user_id":"alice-id"},{"user_id":"bob-id"}]`))
		case r.URL.Path == "/api/v4/users/ids":
			_, _ = w.Write([]byte(`[{"id":"alice-id","username":"alice"},{"id":"bob-id","username":"bob"}]`))
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "not found"})
		}
	}))
}

func TestBotCallerCallCanBeAnsweredAndHungUp(t *testing.T) {
	mm := syntheticChannelMattermostStub(t)
	defer mm.Close()

	svc, err := New(Config{
		LiveKitAPIKey:      "lk-key",
		LiveKitAPISecret:   "lk-secret",
		LiveKitSignalURL:   "wss://livekit.example",
		LiveKitTokenTTL:    3600,
		MattermostAPIURL:   mm.URL,
		MattermostBotToken: "bot-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	ctx := context.Background()
	handler := svc.Routes()

	answerInvite, err := svc.store.Create(ctx, CallInvite{
		CallSessionID:     "3f1c2d4e-5a6b-47c8-9d0e-1f2a3b4c5d6e",
		Room:              "jclaw-vr-task-3f1c2d4e",
		ChannelID:         "vr-task-reminder-20260918",
		Caller:            "jclaw",
		CallerDisplay:     "JClaw 任务提醒",
		Participants:      []string{"bob"},
		NonBlockingCaller: true,
	})
	if err != nil {
		t.Fatalf("create bot caller call: %v", err)
	}

	answerReq := httptest.NewRequest(http.MethodPost, "/api/incoming-call/answer",
		strings.NewReader(`{"call_session_id":"`+answerInvite.CallSessionID+`"}`))
	answerReq.Header.Set("X-JClaw-Username", "bob")
	answerRes := httptest.NewRecorder()
	handler.ServeHTTP(answerRes, answerReq)
	if answerRes.Code != http.StatusOK || !strings.Contains(answerRes.Body.String(), `"ok":true`) {
		t.Fatalf("接听 bot 主叫的提醒电话应成功,got status=%d body=%s", answerRes.Code, answerRes.Body.String())
	}

	dismissInvite, err := svc.store.Create(ctx, CallInvite{
		CallSessionID:     "7a8b9c0d-1e2f-43a4-b5c6-d7e8f9a0b1c2",
		Room:              "jclaw-vr-task-7a8b9c0d",
		ChannelID:         "vr-task-reminder-20260918-2",
		Caller:            "jclaw",
		CallerDisplay:     "JClaw 任务提醒",
		Participants:      []string{"carol"},
		NonBlockingCaller: true,
	})
	if err != nil {
		t.Fatalf("create second bot caller call: %v", err)
	}

	dismissReq := httptest.NewRequest(http.MethodPost, "/api/incoming-call/dismiss",
		strings.NewReader(`{"call_session_id":"`+dismissInvite.CallSessionID+`"}`))
	dismissReq.Header.Set("X-JClaw-Username", "carol")
	dismissRes := httptest.NewRecorder()
	handler.ServeHTTP(dismissRes, dismissReq)
	if dismissRes.Code != http.StatusOK || strings.Contains(dismissRes.Body.String(), `"stale":true`) {
		t.Fatalf("挂断 bot 主叫的提醒电话应成功,got status=%d body=%s", dismissRes.Code, dismissRes.Body.String())
	}
}

func TestBotCallerCallStillRejectsUninvitedUser(t *testing.T) {
	mm := syntheticChannelMattermostStub(t)
	defer mm.Close()

	svc, err := New(Config{
		LiveKitAPIKey:      "lk-key",
		LiveKitAPISecret:   "lk-secret",
		LiveKitSignalURL:   "wss://livekit.example",
		LiveKitTokenTTL:    3600,
		MattermostAPIURL:   mm.URL,
		MattermostBotToken: "bot-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	invite, err := svc.store.Create(context.Background(), CallInvite{
		CallSessionID:     "c1d2e3f4-a5b6-47c8-99d0-e1f2a3b4c5d6",
		Room:              "jclaw-vr-task-c1d2e3f4",
		ChannelID:         "vr-task-reminder-20260918-3",
		Caller:            "jclaw",
		Participants:      []string{"bob"},
		NonBlockingCaller: true,
	})
	if err != nil {
		t.Fatalf("create call: %v", err)
	}
	handler := svc.Routes()

	for _, path := range []string{"/api/incoming-call/answer", "/api/incoming-call/dismiss"} {
		req := httptest.NewRequest(http.MethodPost, path,
			strings.NewReader(`{"call_session_id":"`+invite.CallSessionID+`"}`))
		req.Header.Set("X-JClaw-Username", "mallory")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if !strings.Contains(res.Body.String(), "call expired or already ended") {
			t.Fatalf("%s 对未受邀用户应拒绝,got status=%d body=%s", path, res.Code, res.Body.String())
		}
	}
}

func TestRingTimeoutNotifiesCalleeNotOnlyCaller(t *testing.T) {
	var (
		mu     sync.Mutex
		events []map[string]any
	)
	activity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		events = append(events, body)
		mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "delivered": 0, "per_user": map[string]int{}})
	}))
	defer activity.Close()

	svc, err := New(Config{
		LiveKitAPIKey:      "lk-key",
		LiveKitAPISecret:   "lk-secret",
		LiveKitSignalURL:   "wss://livekit.example",
		LiveKitTokenTTL:    3600,
		EventsURL:          activity.URL,
		InternalEventToken: "event-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	memory, ok := svc.store.(*MemoryCallStore)
	if !ok {
		t.Fatalf("expected in-memory store, got %T", svc.store)
	}
	invite, err := svc.store.Create(context.Background(), CallInvite{
		CallSessionID:     "9e8d7c6b-5a49-4382-9170-6f5e4d3c2b1a",
		Room:              "jclaw-vr-task-9e8d7c6b",
		ChannelID:         "vr-task-reminder-20260918-4",
		Caller:            "jclaw",
		Participants:      []string{"bob"},
		NonBlockingCaller: true,
	})
	if err != nil {
		t.Fatalf("create call: %v", err)
	}

	memory.mu.Lock()
	stale := memory.calls[invite.CallSessionID]
	stale.ExpiresAt = time.Now().UTC().Add(-time.Minute)
	memory.calls[invite.CallSessionID] = stale
	memory.mu.Unlock()

	svc.sweepExpiredCalls()

	mu.Lock()
	defer mu.Unlock()
	for _, event := range events {
		payload, _ := event["payload"].(map[string]any)
		if payload == nil || payload["kind"] != "call-ended" {
			continue
		}
		for _, recipient := range stringSliceFromAny(event["recipients"]) {
			if normalizeUsername(recipient) == "bob" {
				return
			}
		}
	}
	t.Fatalf("振铃超时后被叫应收到 call-ended,实际事件=%#v", events)
}
