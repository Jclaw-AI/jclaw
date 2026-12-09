package call

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestDispatchIncomingCallPushSkipsAnsweredRecipient(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	store := NewMemoryCallStore()
	s := &Service{
		config: Config{WorkerURL: srv.URL, PushDispatchToken: "tok"},
		store:  store,
	}
	invite, err := store.Create(context.Background(), CallInvite{
		CallSessionID: "simultaneous-call",
		Caller:        "alice",
		Participants:  []string{"bob"},
		Room:          "room-1",
		ChannelID:     "channel-1",
	})
	if err != nil {
		t.Fatal(err)
	}

	s.dispatchIncomingCallNotification(invite)
	if got := requests.Load(); got != 1 {
		t.Fatalf("ringing push requests = %d, want 1", got)
	}
	if _, found, err := store.Mark(context.Background(), invite.CallSessionID, "bob", "joined"); err != nil || !found {
		t.Fatalf("mark answered found=%v err=%v", found, err)
	}

	s.dispatchIncomingCallNotification(invite)
	if got := requests.Load(); got != 1 {
		t.Fatalf("late incoming push requests = %d, want no additional request", got)
	}
}

func TestDispatchCallMissedPush(t *testing.T) {
	var got map[string]any
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusOK)
		close(done)
	}))
	defer srv.Close()

	s := &Service{config: Config{WorkerURL: srv.URL, PushDispatchToken: "tok"}}
	s.dispatchCallMissedPush(CallInvite{
		CallSessionID: "cs1", Caller: "Alice", CallerDisplay: "白 A", Room: "r1", ChannelID: "c1",
	}, []string{"bob"})
	<-done

	if got["kind"] != "call-missed" || got["title"] != "未接来电" || got["body"] != "白 A" {
		t.Fatalf("推送外层不对:kind=%v title=%v body=%v", got["kind"], got["title"], got["body"])
	}
	if silent, _ := got["silent"].(bool); silent {
		t.Fatalf("未接来电推送不该 silent(要弹横幅让被叫知道)")
	}
	recips, _ := got["recipients"].([]any)
	if len(recips) != 1 || recips[0] != "bob" {
		t.Fatalf("recipients 应 [bob],得 %v", got["recipients"])
	}
	data, _ := got["data"].(map[string]any)
	if data["kind"] != "call_missed" || data["caller_name"] != "白 A" || data["caller"] != "alice" || data["call_session_id"] != "cs1" {
		t.Fatalf("data 不对(前端认 kind=call_missed + caller_name):%v", data)
	}
}
