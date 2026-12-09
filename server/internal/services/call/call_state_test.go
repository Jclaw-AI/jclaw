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

	"github.com/DATA-DOG/go-sqlmock"
)

func TestMemoryCallStoreRejectsConflictingAndBackwardTransitions(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryCallStore()
	invite, err := store.Create(ctx, CallInvite{
		CallSessionID: "call-1",
		Room:          "room-1",
		ChannelID:     "channel-1",
		Caller:        "alice",
		Participants:  []string{"bob"},
	})
	if err != nil {
		t.Fatalf("create first call: %v", err)
	}
	if _, err := store.Create(ctx, CallInvite{CallSessionID: "call-2", Room: "room-2", ChannelID: "channel-1", Caller: "bob", Participants: []string{"alice"}}); !errors.Is(err, ErrCallBusy) {
		t.Fatalf("second active call error = %v, want ErrCallBusy", err)
	}

	answered, found, err := store.Mark(ctx, invite.CallSessionID, "bob", "joined")
	if err != nil || !found || answered.Status != "answered" {
		t.Fatalf("answer found=%v err=%v invite=%+v", found, err, answered)
	}
	if afterDecline, found, err := store.Mark(ctx, invite.CallSessionID, "bob", "declined"); err != nil || found || afterDecline.Status != "" {
		t.Fatalf("late decline found=%v err=%v invite=%+v", found, err, afterDecline)
	}
	if _, found, err := store.End(ctx, invite.CallSessionID, "mallory"); err == nil || found {
		t.Fatalf("non-participant end found=%v err=%v", found, err)
	}
	ended, found, err := store.End(ctx, invite.CallSessionID, "bob")
	if err != nil || !found || ended.Status != "ended" {
		t.Fatalf("participant end found=%v err=%v invite=%+v", found, err, ended)
	}
	if _, found, err := store.End(ctx, invite.CallSessionID, "bob"); err != nil || found {
		t.Fatalf("duplicate end found=%v err=%v", found, err)
	}
}

func TestMemoryCallStoreAllowsParticipantToRejoinActiveGroupCall(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryCallStore()
	invite, err := store.Create(ctx, CallInvite{
		CallSessionID: "call-rejoin",
		Room:          "room-rejoin",
		ChannelID:     "channel-rejoin",
		Caller:        "alice",
		Participants:  []string{"bob", "carol"},
	})
	if err != nil {
		t.Fatalf("create call: %v", err)
	}
	for _, username := range []string{"bob", "carol"} {
		if _, found, err := store.Mark(ctx, invite.CallSessionID, username, "joined"); err != nil || !found {
			t.Fatalf("join %s found=%v err=%v", username, found, err)
		}
	}
	before, _, _ := store.GetHistory(ctx, invite.CallSessionID)
	left, found, err := store.End(ctx, invite.CallSessionID, "bob")
	if err != nil || !found || left.Status != "answered" {
		t.Fatalf("leave found=%v err=%v invite=%+v", found, err, left)
	}
	if state, found, err := store.ParticipantStatus(ctx, invite.CallSessionID, "bob"); err != nil || !found || state != "left" {
		t.Fatalf("left state=%q found=%v err=%v", state, found, err)
	}
	rejoined, found, err := store.Mark(ctx, invite.CallSessionID, "bob", "joined")
	if err != nil || !found || rejoined.Status != "answered" {
		t.Fatalf("rejoin found=%v err=%v invite=%+v", found, err, rejoined)
	}
	if state, found, err := store.ParticipantStatus(ctx, invite.CallSessionID, "bob"); err != nil || !found || state != "joined" {
		t.Fatalf("rejoined state=%q found=%v err=%v", state, found, err)
	}
	after, _, _ := store.GetHistory(ctx, invite.CallSessionID)
	if before.StartedAt != "" && after.StartedAt != before.StartedAt {
		t.Fatalf("rejoin changed original start time: before=%q after=%q", before.StartedAt, after.StartedAt)
	}
}

func TestMemoryCallStoreFinalizesOnlyOnAuthoritativeRoomEnd(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryCallStore()
	invite, err := store.Create(ctx, CallInvite{
		CallSessionID: "call-room-finished",
		Room:          "room-finished",
		ChannelID:     "channel-finished",
		Caller:        "alice",
		Participants:  []string{"bob", "carol"},
	})
	if err != nil {
		t.Fatalf("create call: %v", err)
	}
	if _, found, err := store.Mark(ctx, invite.CallSessionID, "bob", "joined"); err != nil || !found {
		t.Fatalf("bob join found=%v err=%v", found, err)
	}

	endedAt := time.Date(2026, 8, 21, 8, 30, 0, 0, time.UTC)
	ended, finalized, err := store.FinalizeRoomEnded(ctx, invite.CallSessionID, endedAt)
	if err != nil || !finalized || ended.Status != "ended" || !ended.EndedAt.Equal(endedAt) {
		t.Fatalf("room finalization finalized=%v err=%v invite=%+v", finalized, err, ended)
	}
	for username, want := range map[string]string{"alice": "left", "bob": "left", "carol": "ringing"} {
		got, found, err := store.ParticipantStatus(ctx, invite.CallSessionID, username)
		if err != nil || !found || got != want {
			t.Fatalf("participant %s state=%q found=%v err=%v, want %q", username, got, found, err, want)
		}
	}
	if _, finalized, err := store.FinalizeRoomEnded(ctx, invite.CallSessionID, endedAt.Add(time.Minute)); err != nil || finalized {
		t.Fatalf("duplicate room finalization finalized=%v err=%v", finalized, err)
	}
}

func TestMemoryCallStoreRingingJoinRequestRequiresInitiatorApproval(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryCallStore()
	invite, err := store.Create(ctx, CallInvite{
		CallSessionID: "call-request",
		Room:          "room-request",
		ChannelID:     "channel-request",
		Caller:        "alice",
		Participants:  []string{"bob"},
	})
	if err != nil {
		t.Fatalf("create call: %v", err)
	}
	if _, requested, err := store.RequestJoin(ctx, invite.CallSessionID, "dave"); err != nil || !requested {
		t.Fatalf("request found=%v err=%v", requested, err)
	}
	if state, found, _ := store.ParticipantStatus(ctx, invite.CallSessionID, "dave"); !found || state != "requested" {
		t.Fatalf("request state=%q found=%v", state, found)
	}
	if _, decided, err := store.DecideJoin(ctx, invite.CallSessionID, "bob", "dave", true); err != nil || decided {
		t.Fatalf("non-initiator decision decided=%v err=%v", decided, err)
	}
	if _, decided, err := store.DecideJoin(ctx, invite.CallSessionID, "alice", "dave", true); err != nil || !decided {
		t.Fatalf("initiator decision decided=%v err=%v", decided, err)
	}
	if state, found, _ := store.ParticipantStatus(ctx, invite.CallSessionID, "dave"); !found || state != "invited" {
		t.Fatalf("approved state=%q found=%v", state, found)
	}
	if _, joined, err := store.Mark(ctx, invite.CallSessionID, "dave", "joined"); err != nil || !joined {
		t.Fatalf("approved join found=%v err=%v", joined, err)
	}
}

func TestMemoryCallStoreAllowsMissedParticipantToRequestEntry(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryCallStore()
	invite, err := store.Create(ctx, CallInvite{
		CallSessionID: "call-missed-request",
		Room:          "room-missed-request",
		ChannelID:     "channel-missed-request",
		Caller:        "alice",
		Participants:  []string{"bob", "carol"},
	})
	if err != nil {
		t.Fatalf("create call: %v", err)
	}
	if _, found, err := store.Mark(ctx, invite.CallSessionID, "bob", "joined"); err != nil || !found {
		t.Fatalf("bob join found=%v err=%v", found, err)
	}
	if _, found, err := store.Mark(ctx, invite.CallSessionID, "carol", "missed"); err != nil || !found {
		t.Fatalf("carol missed found=%v err=%v", found, err)
	}
	if _, requested, err := store.RequestJoin(ctx, invite.CallSessionID, "carol"); err != nil || !requested {
		t.Fatalf("carol request found=%v err=%v", requested, err)
	}
	if state, found, _ := store.ParticipantStatus(ctx, invite.CallSessionID, "carol"); !found || state != "requested" {
		t.Fatalf("carol request state=%q found=%v", state, found)
	}
}

func TestRecordingArchiveDoesNotEndActiveCall(t *testing.T) {
	endedAt := time.Now().UTC().Format(time.RFC3339Nano)
	duration := 12
	existing := CallHistorySession{
		ID:     "call-active",
		Status: "answered",
	}
	incoming := CallHistorySession{
		ID:              "call-active",
		Status:          "completed",
		EndedAt:         endedAt,
		DurationSeconds: &duration,
		RecordingStatus: "failed",
		RecordingError:  "CPU exhausted",
	}

	merged := mergeCallHistory(existing, incoming)
	if merged.Status != "answered" {
		t.Fatalf("active call status = %q, want answered", merged.Status)
	}
	if merged.EndedAt != "" || merged.DurationSeconds != nil {
		t.Fatalf("recording archive ended active call: %+v", merged)
	}
	if merged.RecordingStatus != "failed" || merged.RecordingError != "CPU exhausted" {
		t.Fatalf("recording diagnostics not preserved: %+v", merged)
	}
}

func TestRecordingArchiveKeepsTerminalCallEnded(t *testing.T) {
	endedAt := time.Now().UTC().Format(time.RFC3339Nano)
	duration := 12
	merged := mergeCallHistory(
		CallHistorySession{ID: "call-ended", Status: "ended", EndedAt: endedAt},
		CallHistorySession{ID: "call-ended", Status: "completed", DurationSeconds: &duration, RecordingStatus: "ready"},
	)
	if merged.Status != "completed" || merged.EndedAt != endedAt || merged.DurationSeconds == nil {
		t.Fatalf("terminal call archive did not merge: %+v", merged)
	}
}

func TestMemoryCallStoreReleasesStaleAnsweredChannelLock(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryCallStore()
	old := time.Now().UTC().Add(-staleAnsweredCallMaxAge - time.Minute)
	if _, err := store.Create(ctx, CallInvite{
		CallSessionID: "old-answered",
		Room:          "room-old",
		ChannelID:     "channel-1",
		Caller:        "alice",
		Participants:  []string{"bob"},
		Status:        "answered",
		StartedAt:     old,
		AnsweredAt:    old,
	}); err != nil {
		t.Fatalf("create stale answered call: %v", err)
	}

	created, err := store.Create(ctx, CallInvite{
		CallSessionID: "fresh-call",
		Room:          "room-fresh",
		ChannelID:     "channel-1",
		Caller:        "alice",
		Participants:  []string{"bob"},
	})
	if err != nil {
		t.Fatalf("create should release stale answered lock, got %v", err)
	}
	if created.CallSessionID != "fresh-call" {
		t.Fatalf("created call = %+v", created)
	}
}

func TestMemoryCallStoreKeepsFreshAnsweredChannelBusy(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryCallStore()
	now := time.Now().UTC()
	if _, err := store.Create(ctx, CallInvite{
		CallSessionID: "fresh-answered",
		Room:          "room-active",
		ChannelID:     "channel-1",
		Caller:        "alice",
		Participants:  []string{"bob"},
		Status:        "answered",
		StartedAt:     now,
		AnsweredAt:    now,
	}); err != nil {
		t.Fatalf("create fresh answered call: %v", err)
	}
	if _, err := store.Create(ctx, CallInvite{
		CallSessionID: "second-call",
		Room:          "room-second",
		ChannelID:     "channel-1",
		Caller:        "bob",
		Participants:  []string{"alice"},
	}); !errors.Is(err, ErrCallBusy) {
		t.Fatalf("second call error = %v, want ErrCallBusy", err)
	}
}

func TestMemoryCallStoreRejectsUsersBusyInAnotherChannel(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryCallStore()
	invite, err := store.Create(ctx, CallInvite{
		CallSessionID: "active-call",
		Room:          "room-active",
		ChannelID:     "channel-alice-bob",
		Caller:        "alice",
		Participants:  []string{"bob"},
	})
	if err != nil {
		t.Fatalf("create active call: %v", err)
	}
	if _, found, err := store.Mark(ctx, invite.CallSessionID, "bob", "joined"); err != nil || !found {
		t.Fatalf("answer active call found=%v err=%v", found, err)
	}

	for _, attempted := range []CallInvite{
		{CallSessionID: "charlie-alice", Room: "room-charlie-alice", ChannelID: "channel-charlie-alice", Caller: "charlie", Participants: []string{"alice"}},
		{CallSessionID: "bob-dana", Room: "room-bob-dana", ChannelID: "channel-bob-dana", Caller: "bob", Participants: []string{"dana"}},
	} {
		if _, err := store.Create(ctx, attempted); !errors.Is(err, ErrCallBusy) {
			t.Fatalf("create overlapping call %+v error=%v, want ErrCallBusy", attempted, err)
		}
	}

	if _, found, err := store.End(ctx, invite.CallSessionID, "alice"); err != nil || !found {
		t.Fatalf("end active call found=%v err=%v", found, err)
	}
	if _, err := store.Create(ctx, CallInvite{
		CallSessionID: "after-hangup",
		Room:          "room-after-hangup",
		ChannelID:     "channel-charlie-alice",
		Caller:        "charlie",
		Participants:  []string{"alice"},
	}); err != nil {
		t.Fatalf("create after busy user hangs up: %v", err)
	}
}

func TestMemoryCallStoreSystemCallerDoesNotSerializeDifferentTargets(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryCallStore()
	first, err := store.Create(ctx, CallInvite{
		CallSessionID:     "reminder-alice",
		Room:              "room-reminder-alice",
		ChannelID:         "channel-reminder-alice",
		Caller:            "jclaw",
		Participants:      []string{"alice"},
		NonBlockingCaller: true,
	})
	if err != nil {
		t.Fatalf("create first system call: %v", err)
	}
	if _, err := store.Create(ctx, CallInvite{
		CallSessionID:     "reminder-bob",
		Room:              "room-reminder-bob",
		ChannelID:         "channel-reminder-bob",
		Caller:            "jclaw",
		Participants:      []string{"bob"},
		NonBlockingCaller: true,
	}); err != nil {
		t.Fatalf("system caller should call a different target concurrently: %v", err)
	}
	if _, err := store.Create(ctx, CallInvite{
		CallSessionID: "charlie-alice",
		Room:          "room-charlie-alice",
		ChannelID:     "channel-charlie-alice",
		Caller:        "charlie",
		Participants:  []string{"alice"},
	}); !errors.Is(err, ErrCallBusy) {
		t.Fatalf("human target in system call error=%v, want ErrCallBusy", err)
	}
	if first.CallSessionID != "reminder-alice" {
		t.Fatalf("first system call = %+v", first)
	}
}

func TestSQLCallStorePendingForLoadsParticipants(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	callSessionID := "11111111-1111-1111-1111-111111111111"
	startedAt := time.Now().UTC()
	mock.ExpectQuery(`SELECT\s+cs.id::text`).
		WithArgs("bob").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "room_name", "channel_id", "caller", "caller_display", "status", "started_at", "expires_at",
		}).AddRow(
			callSessionID, "room-1", "channel-1", "alice", "Alice", "ringing", startedAt, startedAt.Add(90*time.Second).Format(time.RFC3339),
		))
	mock.ExpectQuery(`SELECT COALESCE\(u.username, ''\)`).
		WithArgs(callSessionID).
		WillReturnRows(sqlmock.NewRows([]string{"username"}).AddRow("alice").AddRow("bob"))

	store := &SQLCallStore{db: db}
	pending, err := store.PendingFor(context.Background(), "bob")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || !sameUsernameSet(pending[0].Participants, []string{"alice", "bob"}) {
		t.Fatalf("pending calls = %+v, want full participant set", pending)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
func TestPwaCallSessionRoomBusyAndStatusContract(t *testing.T) {
	svc, err := New(Config{
		LiveKitAPIKey:    "lk-key",
		LiveKitAPISecret: "lk-secret",
		LiveKitSignalURL: "wss://livekit.example",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	startReq := httptest.NewRequest(http.MethodPost, "/api/pwa-call/token", strings.NewReader(`{"channel_id":"channel1","is_initiator":true,"peer_usernames":["bob"]}`))
	startReq.Header.Set("X-JClaw-Username", "alice")
	startRes := httptest.NewRecorder()
	handler.ServeHTTP(startRes, startReq)
	var started map[string]any
	if err := json.Unmarshal(startRes.Body.Bytes(), &started); err != nil {
		t.Fatalf("decode start response: %v body=%s", err, startRes.Body.String())
	}
	callSessionID := stringFromAny(started["call_session_id"])
	room := stringFromAny(started["room"])
	if startRes.Code != http.StatusOK || started["ok"] != true || callSessionID == "" || room == "jclaw-channel1" || !strings.Contains(room, strings.ReplaceAll(callSessionID, "-", "")) {
		t.Fatalf("start response = %#v", started)
	}

	simultaneousReq := httptest.NewRequest(http.MethodPost, "/api/pwa-call/token", strings.NewReader(`{"channel_id":"channel1","is_initiator":true,"peer_usernames":["alice"]}`))
	simultaneousReq.Header.Set("X-JClaw-Username", "bob")
	simultaneousRes := httptest.NewRecorder()
	handler.ServeHTTP(simultaneousRes, simultaneousReq)
	var simultaneous map[string]any
	if err := json.Unmarshal(simultaneousRes.Body.Bytes(), &simultaneous); err != nil {
		t.Fatalf("decode simultaneous response: %v body=%s", err, simultaneousRes.Body.String())
	}
	if simultaneousRes.Code != http.StatusOK ||
		simultaneous["ok"] != true ||
		simultaneous["simultaneous_call_resolved"] != true ||
		stringFromAny(simultaneous["call_session_id"]) != callSessionID ||
		stringFromAny(simultaneous["room"]) != room {
		t.Fatalf("simultaneous response=%#v", simultaneous)
	}

	thirdPartyReq := httptest.NewRequest(http.MethodPost, "/api/pwa-call/token", strings.NewReader(`{"channel_id":"channel2","is_initiator":true,"peer_usernames":["alice"]}`))
	thirdPartyReq.Header.Set("X-JClaw-Username", "charlie")
	thirdPartyRes := httptest.NewRecorder()
	handler.ServeHTTP(thirdPartyRes, thirdPartyReq)
	if thirdPartyRes.Code != http.StatusOK || !strings.Contains(thirdPartyRes.Body.String(), `"busy":true`) {
		t.Fatalf("third-party busy status=%d body=%s", thirdPartyRes.Code, thirdPartyRes.Body.String())
	}

	answerReq := httptest.NewRequest(http.MethodPost, "/api/incoming-call/answer", strings.NewReader(`{"call_session_id":"`+callSessionID+`"}`))
	answerReq.Header.Set("X-JClaw-Username", "bob")
	answerRes := httptest.NewRecorder()
	handler.ServeHTTP(answerRes, answerReq)
	if answerRes.Code != http.StatusOK || !strings.Contains(answerRes.Body.String(), `"ok":true`) {
		t.Fatalf("answer status=%d body=%s", answerRes.Code, answerRes.Body.String())
	}

	statusReq := httptest.NewRequest(http.MethodGet, "/api/pwa-call/status?call_session_id="+callSessionID, nil)
	statusReq.Header.Set("X-JClaw-Username", "alice")
	statusRes := httptest.NewRecorder()
	handler.ServeHTTP(statusRes, statusReq)
	if statusRes.Code != http.StatusOK || !strings.Contains(statusRes.Body.String(), `"status":"answered"`) || !strings.Contains(statusRes.Body.String(), `"terminal":false`) {
		t.Fatalf("status=%d body=%s", statusRes.Code, statusRes.Body.String())
	}

	declineReq := httptest.NewRequest(http.MethodPost, "/api/incoming-call/dismiss", strings.NewReader(`{"call_session_id":"`+callSessionID+`"}`))
	declineReq.Header.Set("X-JClaw-Username", "bob")
	declineRes := httptest.NewRecorder()
	handler.ServeHTTP(declineRes, declineReq)
	if declineRes.Code != http.StatusOK || !strings.Contains(declineRes.Body.String(), `"stale":true`) {
		t.Fatalf("late decline status=%d body=%s", declineRes.Code, declineRes.Body.String())
	}

	endReq := httptest.NewRequest(http.MethodPost, "/api/pwa-call/end", strings.NewReader(`{"call_session_id":"`+callSessionID+`"}`))
	endReq.Header.Set("X-JClaw-Username", "bob")
	endRes := httptest.NewRecorder()
	handler.ServeHTTP(endRes, endReq)
	if endRes.Code != http.StatusOK || !strings.Contains(endRes.Body.String(), `"stale":false`) {
		t.Fatalf("end status=%d body=%s", endRes.Code, endRes.Body.String())
	}
}
