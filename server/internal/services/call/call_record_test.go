package call

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestCallRecordStatus(t *testing.T) {
	tests := []struct {
		name   string
		status string
		joined []string
		ended  string
		want   string
	}{
		{name: "ringing", status: "ringing", want: "ringing"},
		{name: "answered", status: "answered", want: "connected"},
		{name: "completed", status: "ended", joined: []string{"lisi"}, ended: "2026-08-13T09:00:00Z", want: "completed"},
		{name: "cancelled", status: "ended", ended: "2026-08-13T09:00:00Z", want: "cancelled"},
		{name: "missed", status: "missed", want: "missed"},
		{name: "declined", status: "declined", want: "declined"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := callRecordStatus(tt.status, tt.joined, tt.ended); got != tt.want {
				t.Fatalf("callRecordStatus() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCallRecordFromInviteUsesAuthoritativeDuration(t *testing.T) {
	started := time.Date(2026, 8, 13, 9, 0, 0, 0, time.UTC)
	payload := callRecordFromInvite(CallInvite{
		CallSessionID: "call-1", ChannelID: "channel-1", Caller: "zhangsan", CallerDisplay: "张三",
		Participants: []string{"zhangsan", "lisi"}, Status: "ended", StartedAt: started,
		AnsweredAt: started.Add(3 * time.Second), EndedAt: started.Add(68 * time.Second),
	}, "hangup")
	if payload.Status != "completed" || payload.DurationSeconds != 65 {
		t.Fatalf("payload = %#v", payload)
	}
	if len(payload.TargetUsernames) != 1 || payload.TargetUsernames[0] != "lisi" {
		t.Fatalf("targets = %#v", payload.TargetUsernames)
	}
	if len(payload.AnsweredUsernames) != 0 {
		t.Fatalf("session AnsweredAt must not mark every invitee answered: %#v", payload.AnsweredUsernames)
	}
}

func TestCallRecordFromInviteZeroDurationWhenNeverAnswered(t *testing.T) {
	started := time.Date(2026, 8, 13, 9, 0, 0, 0, time.UTC)
	payload := callRecordFromInvite(CallInvite{
		CallSessionID: "call-missed", ChannelID: "channel-1", Caller: "zhangsan",
		Participants: []string{"zhangsan", "lisi"}, Status: "missed", StartedAt: started,
		EndedAt: started.Add(18 * time.Second),
	}, "no-answer")
	if payload.Status != "missed" || payload.DurationSeconds != 0 || payload.DurationMS != 0 {
		t.Fatalf("payload = %#v", payload)
	}
}

func TestCallRecordPostIDForHistoryRecoversRecordingRootPost(t *testing.T) {
	svc := &Service{}
	postID := "goryioqsffdkimhzik6br3f8ce"
	if got := svc.callRecordPostIDForHistory(context.Background(), "call-1", "room-1", postID); got != postID {
		t.Fatalf("callRecordPostIDForHistory() = %q, want %q", got, postID)
	}
}

func TestCallRecordPendingPostIDIsStablePerSession(t *testing.T) {
	first := callRecordPendingPostID("call-1")
	if len(first) != 26 || first != callRecordPendingPostID(" call-1 ") {
		t.Fatalf("pending post id is not stable: %q", first)
	}
	if first == callRecordPendingPostID("call-2") {
		t.Fatalf("different sessions share pending post id %q", first)
	}
}

func TestEnsureCallRecordConcurrentCreatesOnePost(t *testing.T) {
	const (
		callSessionID = "07f8fc26-997e-44a7-a849-e8d0d1043a2f"
		channelID     = "cccccccccccccccccccccccccc"
		postID        = "bbbbbbbbbbbbbbbbbbbbbbbbbb"
		callers       = 8
	)

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	missingPost := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"call_record_post_id"})
	}

	mock.ExpectQuery("SELECT COALESCE\\(metadata->>'call_record_post_id',''\\)").
		WithArgs(callSessionID).WillReturnRows(missingPost())
	mock.ExpectExec("SELECT pg_advisory_lock").
		WithArgs("jclaw-call-record:" + callSessionID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT COALESCE\\(metadata->>'call_record_post_id',''\\)").
		WithArgs(callSessionID).WillReturnRows(missingPost())
	mock.ExpectQuery("SELECT COALESCE\\(u.username, ''\\)").
		WithArgs(callSessionID).
		WillReturnRows(sqlmock.NewRows([]string{"username"}).AddRow("alice").AddRow("bob"))
	mock.ExpectExec("UPDATE call_sessions SET metadata=metadata").
		WithArgs(callSessionID, postID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("SELECT pg_advisory_unlock").
		WithArgs("jclaw-call-record:" + callSessionID).
		WillReturnResult(sqlmock.NewResult(0, 1))

	for i := 1; i < callers; i++ {
		mock.ExpectQuery("SELECT COALESCE\\(metadata->>'call_record_post_id',''\\)").
			WithArgs(callSessionID).
			WillReturnRows(sqlmock.NewRows([]string{"call_record_post_id"}).AddRow(postID))
	}

	var mu sync.Mutex
	posts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode Mattermost post: %v", err)
		}
		if got := body["pending_post_id"]; got != callRecordPendingPostID(callSessionID) {
			t.Errorf("pending_post_id=%v", got)
		}
		props := mapFromAny(body["props"])
		record := mapFromAny(props["jclaw_call_record"])
		answered := stringSliceFromAny(record["answered_usernames"])
		if len(answered) != 1 || answered[0] != "bob" {
			t.Errorf("answered_usernames=%v, want only bob", answered)
		}
		mu.Lock()
		posts++
		mu.Unlock()
		writeJSON(w, http.StatusCreated, map[string]any{"id": postID})
	}))
	defer server.Close()

	svc := &Service{db: db, config: Config{MattermostAPIURL: server.URL, MattermostBotToken: "bot-token"}}
	invite := CallInvite{
		CallSessionID: callSessionID, ChannelID: channelID, Caller: "alice",
		Participants: []string{"alice", "bob", "carol"}, Status: "ringing", StartedAt: time.Now().UTC(),
	}
	results := make(chan string, callers)
	for i := 0; i < callers; i++ {
		go func() { results <- svc.ensureCallRecord(context.Background(), invite) }()
	}
	for i := 0; i < callers; i++ {
		if got := <-results; got != postID {
			t.Fatalf("ensureCallRecord()=%q, want %q", got, postID)
		}
	}
	mu.Lock()
	created := posts
	mu.Unlock()
	if created != 1 {
		t.Fatalf("Mattermost creates=%d, want 1", created)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestReconcileCallAnsweredFromLiveKit(t *testing.T) {
	store := NewMemoryCallStore()
	invite, err := store.Create(context.Background(), CallInvite{
		CallSessionID: "call-livekit-answer", Room: "jclaw-room-livekit-answer",
		ChannelID: "channel-1", Caller: "alice", Participants: []string{"bob"},
	})
	if err != nil {
		t.Fatalf("create invite: %v", err)
	}
	svc := &Service{store: store}
	session := RecordingSession{Mode: "pwa-call", RoomName: invite.Room, CallSessionID: invite.CallSessionID}
	event := map[string]any{"participant": map[string]any{"identity": "bob-a1b2c3", "name": "bob"}}

	answered, reconciled, err := svc.reconcileCallAnsweredFromLiveKit(context.Background(), session, event)
	if err != nil || !reconciled {
		t.Fatalf("reconcile err=%v reconciled=%v", err, reconciled)
	}
	if answered.Status != "answered" || answered.AnsweredAt.IsZero() {
		t.Fatalf("answered invite = %#v", answered)
	}
	status, found, err := store.ParticipantStatus(context.Background(), invite.CallSessionID, "bob")
	if err != nil || !found || status != "joined" {
		t.Fatalf("participant status=%q found=%v err=%v", status, found, err)
	}

	if _, reconciled, err := svc.reconcileCallAnsweredFromLiveKit(context.Background(), session, event); err != nil || reconciled {
		t.Fatalf("duplicate reconcile err=%v reconciled=%v", err, reconciled)
	}
	callerEvent := map[string]any{"participant": map[string]any{"identity": "alice-d4e5f6", "name": "alice"}}
	if _, reconciled, err := svc.reconcileCallAnsweredFromLiveKit(context.Background(), session, callerEvent); err != nil || reconciled {
		t.Fatalf("caller reconcile err=%v reconciled=%v", err, reconciled)
	}
}

func TestPatchCallRecordReplacesPostWhenBotCannotEdit(t *testing.T) {
	const (
		oldPostID     = "aaaaaaaaaaaaaaaaaaaaaaaaaa"
		newPostID     = "bbbbbbbbbbbbbbbbbbbbbbbbbb"
		channelID     = "cccccccccccccccccccccccccc"
		callSessionID = "07f8fc26-997e-44a7-a849-e8d0d1043a2f"
	)
	patches := 0
	creates := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/api/v4/posts/"+oldPostID:
			patches++
			writeJSON(w, http.StatusForbidden, map[string]any{"message": "forbidden"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/posts":
			creates++
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if payload["channel_id"] != channelID {
				t.Fatalf("channel_id=%v", payload["channel_id"])
			}
			writeJSON(w, http.StatusCreated, map[string]any{"id": newPostID})
		default:
			t.Fatalf("unexpected Mattermost request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectExec("UPDATE call_sessions SET metadata=metadata").
		WithArgs(callSessionID, newPostID).
		WillReturnResult(sqlmock.NewResult(0, 1))

	svc := &Service{db: db, config: Config{MattermostAPIURL: server.URL, MattermostBotToken: "bot-token"}}
	got, err := svc.patchOrReplaceCallRecordPost(context.Background(), callSessionID, channelID, oldPostID, callRecordPayload{
		CallSessionID: callSessionID,
		ChannelID:     channelID,
		Status:        "completed",
		SchemaVersion: callRecordSchemaVersion,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != newPostID || patches != 1 || creates != 1 {
		t.Fatalf("post=%q patches=%d creates=%d", got, patches, creates)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestMergeCallRecordHistoryAnsweredAgentCallIsCompleted(t *testing.T) {
	seconds, ms := 1, int64(1710)
	payload := callRecordPayload{Status: "connected", InitiatorUsername: "qacall1"}
	mergeCallRecordHistory(&payload, CallHistorySession{
		ID: "call-agent", InitiatorUsername: "qacall1", Status: "ended",
		StartedAt: "2026-10-21T01:18:09Z", AnsweredAt: "2026-10-21T01:18:09.293Z", EndedAt: "2026-10-21T01:18:11Z",
		DurationSeconds: &seconds, DurationMS: &ms,
		RecordingStatus: "skipped", RecordingStatusDetail: "agent_call_not_recorded",
	})
	if payload.Status != "completed" || payload.AnsweredAt == "" || payload.DurationSeconds != 1 || payload.DurationMS != 1710 {
		t.Fatalf("payload = %+v", payload)
	}
	if payload.RecordingStatus != "skipped" || payload.RecordingDetail != "agent_call_not_recorded" {
		t.Fatalf("recording outcome not projected: %+v", payload)
	}
	props := callRecordProps(payload)["jclaw_call_record"].(map[string]any)
	if props["duration_ms"] != float64(1710) || props["recording_status_detail"] != "agent_call_not_recorded" || props["answered_at"] == nil {
		t.Fatalf("props = %v", props)
	}

	unanswered := callRecordPayload{Status: "ringing", InitiatorUsername: "qacall1"}
	mergeCallRecordHistory(&unanswered, CallHistorySession{ID: "call-x", InitiatorUsername: "qacall1", Status: "ended", EndedAt: "2026-10-21T01:18:39Z"})
	if unanswered.Status != "cancelled" || unanswered.DurationMS != 0 {
		t.Fatalf("unanswered payload = %+v", unanswered)
	}
}

func TestCallHistoryFromInviteKeepsSubSecondTalk(t *testing.T) {
	start := time.Date(2026, 10, 22, 7, 17, 15, 947_000_000, time.UTC)
	answered := start.Add(780 * time.Millisecond)
	got := callHistoryFromInvite(CallInvite{CallSessionID: "c", Caller: "qacall1", Status: "ended", StartedAt: start, AnsweredAt: answered, EndedAt: answered.Add(365 * time.Millisecond)}, nil)
	if got.AnsweredAt == "" || got.DurationSeconds == nil || *got.DurationSeconds != 0 || got.DurationMS == nil || *got.DurationMS != 365 {
		t.Fatalf("history = %+v", got)
	}
	payload := callRecordFromInvite(CallInvite{CallSessionID: "c", Caller: "qacall1", Status: "ended", StartedAt: start, AnsweredAt: answered, EndedAt: answered.Add(365 * time.Millisecond)}, "")
	if payload.Status != "completed" || payload.DurationMS != 365 || payload.DurationSeconds != 0 {
		t.Fatalf("payload = %+v", payload)
	}
}

func TestProjectUnansweredCallHistoryMarksPipelineSkipped(t *testing.T) {
	six := 6
	for _, status := range []string{"declined", "cancelled", "missed", "ended"} {
		got := projectUnansweredCallHistory(CallHistorySession{
			ID: "call-x", Status: status, InitiatorUsername: "kimura", JoinedUsernames: []string{"kimura"},
			StartedAt: "2026-10-31T04:19:09Z", EndedAt: "2026-10-31T04:19:16Z", DurationSeconds: &six,
		})
		if got.DurationSeconds == nil || *got.DurationSeconds != 0 || got.RecordingStatus != recordingStatusSkipped ||
			got.RecordingStatusDetail != recordingDetailCallNotAnswered {
			t.Fatalf("status=%s projected = %#v", status, got)
		}
	}
}

func TestProjectUnansweredCallHistoryLeavesOtherCallsAlone(t *testing.T) {
	six := 6
	cases := map[string]CallHistorySession{
		"ringing":     {Status: "ringing"},
		"answered_at": {Status: "ended", AnsweredAt: "2026-10-31T04:17:05Z"},
		"joined":      {Status: "ended", InitiatorUsername: "kimura", JoinedUsernames: []string{"zhouwen"}},
		"completed":   {Status: "completed"},
		"recording":   {Status: "ended", RecordingFileID: "fil_1"},
		"transcript":  {Status: "ended", Transcript: "你好"},
		"has_status":  {Status: "declined", RecordingStatus: "failed"},
	}
	for name, in := range cases {
		in.DurationSeconds = &six
		got := projectUnansweredCallHistory(in)
		if name == "has_status" {
			if got.RecordingStatus != "failed" || *got.DurationSeconds != 0 {
				t.Fatalf("%s: existing statuses must win, duration must zero: %#v", name, got)
			}
			continue
		}
		if *got.DurationSeconds != 6 || got.RecordingStatus != "" {
			t.Fatalf("%s: must not project: %#v", name, got)
		}
	}
}

func TestMemoryStoreUnansweredHistoryAndRecordHaveZeroDuration(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryCallStore()
	started := time.Date(2026, 10, 31, 4, 19, 48, 0, time.UTC)
	store.calls["call-d"] = CallInvite{CallSessionID: "call-d", ChannelID: "ch", Caller: "kimura", Participants: []string{"kimura", "zhouwen"},
		Status: "declined", StartedAt: started, EndedAt: started.Add(3 * time.Second)}
	history, found, err := store.GetHistory(ctx, "call-d")
	if err != nil || !found {
		t.Fatalf("GetHistory found=%v err=%v", found, err)
	}
	if history.DurationSeconds == nil || *history.DurationSeconds != 0 || history.RecordingStatus != recordingStatusSkipped {
		t.Fatalf("history = %#v", history)
	}
	payload := callRecordFromInvite(store.calls["call-d"], "declined")
	mergeCallRecordHistory(&payload, history)
	if payload.Status != "declined" || payload.DurationSeconds != 0 || payload.RecordingStatus != recordingStatusSkipped {
		t.Fatalf("payload = %#v", payload)
	}
}
