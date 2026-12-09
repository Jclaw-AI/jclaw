package worker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestPostNotificationFeedEvent(t *testing.T) {
	t.Helper()
	requestReceived := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/internal/desktop-events" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer event-token" {
			t.Fatalf("Authorization = %q", got)
		}
		if got := r.Header.Get("X-JClaw-Internal-Token"); got != "event-token" {
			t.Fatalf("X-JClaw-Internal-Token = %q", got)
		}
		var body struct {
			Kind       string         `json:"kind"`
			Recipients []string       `json:"recipients"`
			Payload    map[string]any `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body.Kind != notificationFeedUpdatedEvent {
			t.Fatalf("kind = %q", body.Kind)
		}
		if want := []string{"alice", "bob"}; !reflect.DeepEqual(body.Recipients, want) {
			t.Fatalf("recipients = %#v, want %#v", body.Recipients, want)
		}
		if body.Payload["kind"] != notificationFeedUpdatedEvent ||
			body.Payload["feed_kind"] != feedTaskAssigned ||
			body.Payload["ref_type"] != "task" ||
			body.Payload["ref_id"] != "task-1" {
			t.Fatalf("payload = %#v", body.Payload)
		}
		requestReceived <- struct{}{}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	service := &Service{config: Config{EventsURL: server.URL, InternalEventToken: "event-token"}}
	service.postNotificationFeedEvent([]string{" Alice ", "bob", "alice"}, feedTaskAssigned, "task", "task-1")
	select {
	case <-requestReceived:
	default:
		t.Fatal("notification feed event request was not received")
	}
}

func TestPostNotificationFeedEventSkipsIncompleteConfig(t *testing.T) {
	service := &Service{}
	service.postNotificationFeedEvent([]string{"alice"}, feedTaskAssigned, "task", "task-1")
}
