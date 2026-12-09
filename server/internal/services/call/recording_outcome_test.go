package call

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func intPtr(v int) *int { return &v }

func TestMissingRecordingOutcomeClassifiesWhyThereIsNoFile(t *testing.T) {
	cases := []struct {
		name    string
		session RecordingSession
		talk    *int
		status  string
		detail  string
		errText string
	}{
		{
			name:    "任务提醒接线员通话(无 agentMode)同样不录音",
			session: RecordingSession{Mode: "voice-reminder", Status: "agent"},
			talk:    intPtr(40),
			status:  "skipped", detail: "agent_call_not_recorded",
		},
		{
			name:    "接通不足阈值、egress 没来得及开",
			session: RecordingSession{Mode: "pwa-call", Status: pwaRecordingStatusWaitingForParticipants},
			talk:    intPtr(1),
			status:  "skipped", detail: "call_too_short",
		},
		{
			name:    "长通话没开录音是真失败,带上等人原因",
			session: RecordingSession{Mode: "pwa-call", Status: pwaRecordingStatusWaitingTimeout, LastWebhookError: "answer: waiting for participants timed out after 30s"},
			talk:    intPtr(60),
			status:  "failed", detail: "recording_not_started", errText: "answer: waiting for participants timed out after 30s",
		},
		{
			name:    "egress 启动报错",
			session: RecordingSession{Mode: "pwa-call", Status: "error", LastWebhookError: "twirp 503"},
			talk:    intPtr(1),
			status:  "failed", detail: "recording_start_failed", errText: "twirp 503",
		},
		{
			name:    "短通话 egress 被 LiveKit aborted",
			session: RecordingSession{Mode: "pwa-call", RecordingEgressID: "EG_1", LastWebhookError: "egress_aborted: Start signal not received"},
			talk:    intPtr(2),
			status:  "skipped", detail: "call_too_short",
		},
		{
			name:    "长通话 egress 失败要带 LiveKit 原因",
			session: RecordingSession{Mode: "pwa-call", RecordingEgressID: "EG_1", LastWebhookError: "egress_failed: pipeline error"},
			talk:    intPtr(90),
			status:  "failed", detail: "recording_egress_failed", errText: "pipeline error",
		},
		{
			name:    "egress 完成却没文件",
			session: RecordingSession{Mode: "pwa-call", RecordingEgressID: "EG_1"},
			talk:    intPtr(90),
			status:  "failed", detail: "recording_path_empty", errText: "recording_path_empty",
		},
		{
			name:    "时长未知不判过短",
			session: RecordingSession{Mode: "pwa-call", RecordingEgressID: "EG_1", LastWebhookError: "egress_aborted"},
			status:  "failed", detail: "recording_egress_aborted", errText: "recording_egress_aborted",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, detail, errText := missingRecordingOutcome(tc.session, tc.talk)
			if status != tc.status || detail != tc.detail || errText != tc.errText {
				t.Fatalf("got (%q,%q,%q) want (%q,%q,%q)", status, detail, errText, tc.status, tc.detail, tc.errText)
			}
		})
	}
	if status, _, _ := missingRecordingOutcome(RecordingSession{Mode: "pwa-call", RecordingEgressID: "EG_1", RecordingPath: "/r/a.ogg"}, intPtr(30)); status != "" {
		t.Fatalf("file present must defer to archive-failure detail, got %q", status)
	}
}

func TestEgressEndedSummaryRoundTrip(t *testing.T) {
	summary := egressEndedSummary(map[string]any{"egressInfo": map[string]any{"status": "EGRESS_ABORTED", "error": "Start signal not received"}})
	if summary != "egress_aborted: Start signal not received" {
		t.Fatalf("summary=%q", summary)
	}
	if status, errText := egressEndedStatus(summary); status != "aborted" || errText != "Start signal not received" {
		t.Fatalf("parsed=%q %q", status, errText)
	}
	if got := egressEndedSummary(map[string]any{"egressInfo": map[string]any{"status": 3}}); got != "egress_complete" {
		t.Fatalf("numeric status=%q", got)
	}
	if got := egressEndedSummary(map[string]any{}); got != "" {
		t.Fatalf("empty=%q", got)
	}
}

func TestRecordingHistoryWindowPrefersCallStateOverStaleUpdatedAt(t *testing.T) {
	store := NewMemoryCallStore()
	if _, err := store.UpsertHistory(context.Background(), CallHistorySession{
		ID: "agent-42s", Status: "ended",
		StartedAt: "2026-10-21T01:18:09Z", EndedAt: "2026-10-21T01:18:58Z",
	}); err != nil {
		t.Fatal(err)
	}
	svc := &Service{store: store}
	session := RecordingSession{
		Mode: "voice-reminder", CallSessionID: "agent-42s",
		CreatedAt: "2026-10-21T01:18:09Z", UpdatedAt: "2026-10-21T01:18:11Z",
	}
	history, err := svc.recordCallHistoryFromRecording(context.Background(), session, map[string]any{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if history.EndedAt == "" || history.DurationSeconds == nil || *history.DurationSeconds != 49 {
		t.Fatalf("duration must be 49s from call state, got ended=%q duration=%v", history.EndedAt, history.DurationSeconds)
	}
	if history.RecordingStatus != "skipped" || history.RecordingStatusDetail != "agent_call_not_recorded" {
		t.Fatalf("recording=%s/%s", history.RecordingStatus, history.RecordingStatusDetail)
	}
}

func TestEgressEndedWithoutFileOnShortCallIsNotAFailure(t *testing.T) {
	store := NewMemoryCallStore()
	svc := &Service{config: Config{
		CallsRecordingStateFile: filepath.Join(t.TempDir(), "recordings.json"),
	}, store: store}
	requested := time.Now().UTC().Add(-2 * time.Second).Format(time.RFC3339Nano)
	if _, err := svc.upsertRecordingSession(RecordingSession{
		SessionID: "pwa-short", Mode: "pwa-call", Status: "recording",
		RoomName: "jclaw-short", ChannelID: "short", CallSessionID: "call-short",
		RecordingEgressID: "EG_short", RecordingRequestedAt: requested, RecordingStopRequestedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{
		"event": "egress_ended",
		"egressInfo": map[string]any{
			"egressId": "EG_short", "roomName": "jclaw-short",
			"status": "EGRESS_ABORTED", "error": "Start signal not received",
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/livekit/webhook", bytes.NewReader(body))
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, signLiveKitWebhookRequest(t, svc, req))
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	persisted, found, err := svc.findRecordingByID("pwa-short")
	if err != nil || !found || persisted.LastWebhookError != "egress_aborted: Start signal not received" {
		t.Fatalf("egress end state not kept: found=%v err=%v session=%+v", found, err, persisted)
	}
	history := waitForHistory(t, store, "call-short", func(h CallHistorySession) bool { return h.RecordingStatus != "" })
	if history.RecordingStatus != "skipped" || history.RecordingStatusDetail != "call_too_short" {
		t.Fatalf("short aborted egress must be call_too_short: %#v", history)
	}
}

func TestRoomFinishedArchivesAgentCallWhoseEndNeverArrived(t *testing.T) {
	store := NewMemoryCallStore()
	svc := &Service{config: Config{
		CallsRecordingStateFile: filepath.Join(t.TempDir(), "recordings.json"),
	}, store: store}
	for _, session := range []RecordingSession{
		{SessionID: "vr-lost-end", Mode: "voice-reminder", Status: "agent", RoomName: "jclaw-vr-lost", CallSessionID: "call-lost-end",
			IngressID: "agent:jclaw-voice-agent-call-lost-end", CreatedAt: "2026-10-21T09:00:26Z"},
		{SessionID: "pwa-lost-end", Mode: "pwa-call", Status: pwaRecordingStatusWaitingForParticipants, RoomName: "jclaw-vr-lost", CallSessionID: "call-lost-end",
			CreatedAt: "2026-10-21T09:01:07Z"},
	} {
		if _, err := svc.upsertRecordingSession(session); err != nil {
			t.Fatal(err)
		}
	}
	body, _ := json.Marshal(map[string]any{"event": "room_finished", "room": map[string]any{"name": "jclaw-vr-lost"}})
	req := httptest.NewRequest(http.MethodPost, "/api/livekit/webhook", bytes.NewReader(body))
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, signLiveKitWebhookRequest(t, svc, req))
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	history := waitForHistory(t, store, "call-lost-end", func(h CallHistorySession) bool { return h.RecordingStatus != "" })
	if history.RecordingStatus != "skipped" || history.RecordingStatusDetail != "agent_call_not_recorded" {
		t.Fatalf("room_finished fallback must archive agent call: %#v", history)
	}
}

func TestRoomFinishedLeavesRecordedAndUnansweredCallsAlone(t *testing.T) {
	store := NewMemoryCallStore()
	svc := &Service{config: Config{
		CallsRecordingStateFile: filepath.Join(t.TempDir(), "recordings.json"),
	}, store: store}

	if _, err := svc.upsertRecordingSession(RecordingSession{
		SessionID: "pwa-missed", Mode: "pwa-call", Status: pwaRecordingStatusWaitingForParticipants,
		RoomName: "jclaw-missed", CallSessionID: "call-missed",
	}); err != nil {
		t.Fatal(err)
	}
	svc.archiveUnrecordedCallAfterRoomFinished(RecordingSession{SessionID: "pwa-missed", Mode: "pwa-call", RoomName: "jclaw-missed", CallSessionID: "call-missed"})
	if history, found, _ := store.GetHistory(context.Background(), "call-missed"); found && history.RecordingStatus != "" {
		t.Fatalf("unanswered call must not get a recording status: %#v", history)
	}

	if _, err := svc.upsertRecordingSession(RecordingSession{
		SessionID: "vr-never-joined", Mode: "voice-reminder", Status: "ringing",
		RoomName: "jclaw-vr-never", CallSessionID: "call-never",
	}); err != nil {
		t.Fatal(err)
	}
	svc.archiveUnrecordedCallAfterRoomFinished(RecordingSession{SessionID: "vr-never-joined", Mode: "voice-reminder", RoomName: "jclaw-vr-never", CallSessionID: "call-never"})
	if history, found, _ := store.GetHistory(context.Background(), "call-never"); found && history.RecordingStatus != "" {
		t.Fatalf("never-answered agent call must not get a recording status: %#v", history)
	}
}

func waitForHistory(t *testing.T, store CallStore, id string, ready func(CallHistorySession) bool) CallHistorySession {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if history, found, err := store.GetHistory(context.Background(), id); err == nil && found && ready(history) {
			return history
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("history %s did not reach the expected state", id)
	return CallHistorySession{}
}

func TestPwaSessionInAgentRoomIsClassifiedAsAgentCall(t *testing.T) {
	svc := &Service{config: Config{CallsRecordingStateFile: filepath.Join(t.TempDir(), "recordings.json")}, store: NewMemoryCallStore()}
	if _, err := svc.upsertRecordingSession(RecordingSession{SessionID: "vr-x", Mode: "voice-reminder", Status: "agent", RoomName: "jclaw-vr-x", CallSessionID: "call-x"}); err != nil {
		t.Fatal(err)
	}
	pwa := RecordingSession{SessionID: "pwa-x", Mode: "pwa-call", Status: pwaRecordingStatusWaitingForParticipants, RoomName: "jclaw-vr-x", CallSessionID: "call-x",
		RecordingRequestedAt: "2026-10-21T08:50:11Z", RecordingStopRequestedAt: "2026-10-21T08:50:20Z"}
	history, err := svc.recordCallHistoryFromRecording(context.Background(), pwa, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if history.RecordingStatus != "skipped" || history.RecordingStatusDetail != "agent_call_not_recorded" {
		t.Fatalf("pwa session in an agent room must be classified as agent call: %s/%s", history.RecordingStatus, history.RecordingStatusDetail)
	}
}

func TestEgressPathWithoutArchivedFileOnShortCallIsNotAFailure(t *testing.T) {
	svc := &Service{config: Config{CallsRecordingStateFile: filepath.Join(t.TempDir(), "recordings.json")}, store: NewMemoryCallStore()}
	base := RecordingSession{SessionID: "pwa-s", Mode: "pwa-call", RoomName: "room-s", RecordingEgressID: "EG_short",
		RecordingPath: "/recordings/room-s.mp4", Status: "completed"}
	short := base
	short.CallSessionID = "call-short"
	short.RecordingRequestedAt, short.RecordingStopRequestedAt = "2026-10-22T07:23:18Z", "2026-10-22T07:23:19.5Z"
	history, err := svc.recordCallHistoryFromRecording(context.Background(), short, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if history.RecordingStatus != "skipped" || history.RecordingStatusDetail != "call_too_short" || history.RecordingError != "" {
		t.Fatalf("short call = %s/%s/%s", history.RecordingStatus, history.RecordingStatusDetail, history.RecordingError)
	}
	long := base
	long.CallSessionID = "call-long"
	long.RecordingRequestedAt, long.RecordingStopRequestedAt = "2026-10-22T07:23:18Z", "2026-10-22T07:23:40Z"
	history, err = svc.recordCallHistoryFromRecording(context.Background(), long, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if history.RecordingStatus != "failed" || history.RecordingStatusDetail != "file_service_not_configured" {
		t.Fatalf("long call with archive failure must stay failed: %s/%s", history.RecordingStatus, history.RecordingStatusDetail)
	}
}
