package call

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func presenceTestService(t *testing.T) (*Service, http.Handler) {
	t.Helper()
	svc, err := New(Config{
		LiveKitAPIKey:    "lk-key",
		LiveKitAPISecret: "lk-secret",
		LiveKitSignalURL: "wss://livekit.example",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc, svc.Routes()
}

func postAs(t *testing.T, handler http.Handler, username string, path string, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("X-JClaw-Username", username)
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	out := map[string]any{}
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %s response: %v body=%s", path, err, res.Body.String())
	}
	return res.Code, out
}

func TestPwaCallPresenceBusyBlocksDirectCall(t *testing.T) {
	svc, handler := presenceTestService(t)

	if code, out := postAs(t, handler, "bob", "/api/pwa-call/presence", `{"state":"on_phone"}`); code != http.StatusOK || out["ok"] != true {
		t.Fatalf("presence code=%d out=%#v", code, out)
	}
	code, out := postAs(t, handler, "alice", "/api/pwa-call/token", `{"channel_id":"chan-presence","is_initiator":true,"peer_usernames":["bob"]}`)
	if code != http.StatusOK || out["busy"] != true || out["busy_reason"] != "on_phone" {
		t.Fatalf("direct call to busy callee code=%d out=%#v", code, out)
	}
	if pending, err := svc.store.PendingFor(context.Background(), "bob"); err != nil || len(pending) != 0 {
		t.Fatalf("busy callee must not ring: pending=%#v err=%v", pending, err)
	}

	code, out = postAs(t, handler, "alice", "/api/pwa-call/token", `{"channel_id":"chan-presence-group","is_initiator":true,"peer_usernames":["bob","carol"]}`)
	if code != http.StatusOK || out["ok"] != true || !sameUsernameSet(stringSliceFromAny(out["busy_participants"]), []string{"bob"}) {
		t.Fatalf("group call code=%d out=%#v", code, out)
	}
	if pending, _ := svc.store.PendingFor(context.Background(), "bob"); len(pending) != 0 {
		t.Fatalf("busy group member must not ring: %#v", pending)
	}
	if pending, _ := svc.store.PendingFor(context.Background(), "carol"); len(pending) != 1 {
		t.Fatalf("free group member must ring: %#v", pending)
	}
	if _, out = postAs(t, handler, "alice", "/api/pwa-call/end", `{"call_session_id":"`+stringFromAny(out["call_session_id"])+`"}`); out["ok"] != true {
		t.Fatalf("end group call out=%#v", out)
	}

	if code, out := postAs(t, handler, "bob", "/api/pwa-call/presence", `{"state":"idle"}`); code != http.StatusOK || out["state"] != "idle" {
		t.Fatalf("idle presence code=%d out=%#v", code, out)
	}
	code, out = postAs(t, handler, "alice", "/api/pwa-call/token", `{"channel_id":"chan-presence","is_initiator":true,"peer_usernames":["bob"]}`)
	if code != http.StatusOK || out["ok"] != true {
		t.Fatalf("call after idle code=%d out=%#v", code, out)
	}

	code, out = postAs(t, handler, "carol", "/api/pwa-call/token", `{"channel_id":"chan-presence-3","is_initiator":true,"peer_usernames":["bob"]}`)
	if code != http.StatusOK || out["busy"] != true || out["busy_reason"] != "in_call" {
		t.Fatalf("in-call busy code=%d out=%#v", code, out)
	}
}

func TestPwaCallPresenceValidatesStateAndExpires(t *testing.T) {
	svc, handler := presenceTestService(t)
	if code, _ := postAs(t, handler, "bob", "/api/pwa-call/presence", `{"state":"sleeping"}`); code != http.StatusBadRequest {
		t.Fatalf("invalid state code=%d", code)
	}
	now := time.Now().UTC()
	svc.setPresence("Bob", "in_meeting", now)
	if got := svc.busyPresence("bob", now.Add(presenceTTL-time.Second)); got != "in_meeting" {
		t.Fatalf("fresh presence=%q", got)
	}
	if got := svc.busyPresence("bob", now.Add(presenceTTL)); got != "" {
		t.Fatalf("expired presence=%q, want empty", got)
	}
}

func answeredCallForSweep(t *testing.T, svc *Service, id string, participants ...string) CallInvite {
	t.Helper()
	ctx := context.Background()
	invite, err := svc.store.Create(ctx, CallInvite{
		CallSessionID: id,
		Room:          "jclaw-chan-" + id,
		ChannelID:     "chan-" + id,
		Caller:        "caller-" + id,
		Participants:  participants,
	})
	if err != nil {
		t.Fatalf("create %s: %v", id, err)
	}
	if _, found, err := svc.store.Mark(ctx, id, participants[0], "joined"); err != nil || !found {
		t.Fatalf("answer %s found=%v err=%v", id, found, err)
	}
	return invite
}

func TestSweepIdleAnsweredCallsEndsAbandonedRooms(t *testing.T) {
	svc, _ := presenceTestService(t)
	ctx := context.Background()
	answeredCallForSweep(t, svc, "empty", "bob")
	answeredCallForSweep(t, svc, "missing", "carol")
	answeredCallForSweep(t, svc, "alone", "dave")
	answeredCallForSweep(t, svc, "agent", "erin")
	answeredCallForSweep(t, svc, "unreachable", "frank")
	answeredCallForSweep(t, svc, "group", "gina", "hank")

	rooms := map[string]roomOccupancy{
		"jclaw-chan-empty":   {},
		"jclaw-chan-missing": {Missing: true},
		"jclaw-chan-alone":   {Humans: 1},
		"jclaw-chan-agent":   {Humans: 1, Agents: 1},
		"jclaw-chan-group":   {Humans: 1},
	}
	occupancy := func(_ context.Context, room string) (roomOccupancy, error) {
		if occ, ok := rooms[room]; ok {
			return occ, nil
		}
		return roomOccupancy{}, errors.New("livekit unreachable")
	}
	statusOf := func(id string) string {
		history, _, _ := svc.store.GetHistory(ctx, id)
		return history.Status
	}

	start := time.Now().UTC()
	if ended := svc.sweepIdleAnsweredCalls(ctx, start, occupancy); len(ended) != 0 {
		t.Fatalf("fresh answered calls swept: %#v", ended)
	}
	t0 := start.Add(idleAnsweredMinAge + time.Second)
	if ended := svc.sweepIdleAnsweredCalls(ctx, t0, occupancy); len(ended) != 0 {
		t.Fatalf("first idle observation must only start the grace timer: %#v", ended)
	}
	ended := svc.sweepIdleAnsweredCalls(ctx, t0.Add(idleEmptyGrace), occupancy)
	if len(ended) != 2 || statusOf("empty") != "ended" || statusOf("missing") != "ended" || statusOf("alone") != "answered" {
		t.Fatalf("after empty grace ended=%d empty=%s missing=%s alone=%s", len(ended), statusOf("empty"), statusOf("missing"), statusOf("alone"))
	}
	ended = svc.sweepIdleAnsweredCalls(ctx, t0.Add(idlePeerLeftGrace), occupancy)
	if len(ended) != 1 || ended[0].CallSessionID != "alone" || statusOf("alone") != "ended" {
		t.Fatalf("after peer-left grace ended=%#v", ended)
	}
	ended = svc.sweepIdleAnsweredCalls(ctx, t0.Add(time.Hour), occupancy)
	for _, id := range []string{"agent", "unreachable", "group"} {
		if statusOf(id) != "answered" {
			t.Fatalf("%s must stay answered, got %s (ended=%#v)", id, statusOf(id), ended)
		}
	}
}

func TestSweepIdleAnsweredCallsResetsWhenPeerReturns(t *testing.T) {
	svc, _ := presenceTestService(t)
	ctx := context.Background()
	answeredCallForSweep(t, svc, "flaky", "bob")
	occ := roomOccupancy{Humans: 1}
	occupancy := func(context.Context, string) (roomOccupancy, error) { return occ, nil }

	t0 := time.Now().UTC().Add(idleAnsweredMinAge + time.Second)
	svc.sweepIdleAnsweredCalls(ctx, t0, occupancy)
	occ = roomOccupancy{Humans: 2}
	svc.sweepIdleAnsweredCalls(ctx, t0.Add(30*time.Second), occupancy)
	occ = roomOccupancy{Humans: 1}
	if ended := svc.sweepIdleAnsweredCalls(ctx, t0.Add(idlePeerLeftGrace), occupancy); len(ended) != 0 {
		t.Fatalf("grace timer must restart after the peer returned: %#v", ended)
	}
}

func TestLiveKitRoomMissing(t *testing.T) {
	if !liveKitRoomMissing(errors.New("requested room does not exist")) {
		t.Fatal("twirp not_found must count as missing room")
	}
	if liveKitRoomMissing(errors.New("dial tcp: connection refused")) {
		t.Fatal("transport errors must not count as missing room")
	}
}

func TestMemoryCallStoreGroupCallSkipsBusyCallees(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryCallStore()
	if _, err := store.Create(ctx, CallInvite{CallSessionID: "busy-1", Room: "jclaw-a", ChannelID: "a", Caller: "xavier", Participants: []string{"bob"}}); err != nil {
		t.Fatalf("seed call: %v", err)
	}
	group, err := store.Create(ctx, CallInvite{CallSessionID: "group-1", Room: "jclaw-b", ChannelID: "b", Caller: "alice", Participants: []string{"bob", "carol"}, SkipBusyCallees: true})
	if err != nil {
		t.Fatalf("group call with one busy member: %v", err)
	}
	if !sameUsernameSet(group.BusyParticipants, []string{"bob"}) || !sameUsernameSet(group.Participants, []string{"alice", "carol"}) {
		t.Fatalf("group invite busy=%v participants=%v", group.BusyParticipants, group.Participants)
	}
	if _, err := store.Create(ctx, CallInvite{CallSessionID: "group-2", Room: "jclaw-c", ChannelID: "c", Caller: "dave", Participants: []string{"bob", "xavier"}, SkipBusyCallees: true}); !errors.Is(err, ErrCallBusy) {
		t.Fatalf("all members busy err=%v, want ErrCallBusy", err)
	}
	if _, err := store.Create(ctx, CallInvite{CallSessionID: "group-3", Room: "jclaw-d", ChannelID: "d", Caller: "bob", Participants: []string{"erin", "frank"}, SkipBusyCallees: true}); !errors.Is(err, ErrCallBusy) {
		t.Fatalf("busy caller err=%v, want ErrCallBusy", err)
	}
}
