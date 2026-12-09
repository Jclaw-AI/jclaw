package call

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestIncomingCallPushBudgetCoversWorkerPerTokenWorstCase(t *testing.T) {
	const workerPerTokenWorstCase = 8*time.Second + 5*time.Second
	if incomingCallPushDispatchTimeout <= workerPerTokenWorstCase {
		t.Fatalf("incomingCallPushDispatchTimeout = %s, want > %s", incomingCallPushDispatchTimeout, workerPerTokenWorstCase)
	}
}

func TestDispatchIncomingCallPushDoesNotRetryOnWorkerFailure(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	store := NewMemoryCallStore()
	s := &Service{config: Config{WorkerURL: srv.URL, PushDispatchToken: "tok"}, store: store}
	invite, err := store.Create(context.Background(), CallInvite{
		CallSessionID: "no-retry-call",
		Caller:        "kimura",
		Participants:  []string{"tanaka"},
		Room:          "room-1",
		ChannelID:     "channel-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	s.dispatchIncomingCallNotification(invite)
	if got := requests.Load(); got != 1 {
		t.Fatalf("worker push requests = %d, want exactly 1 (no retry)", got)
	}
}
