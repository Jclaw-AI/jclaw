package call

import (
	"testing"
)

func TestRecordingWatchdogReadsOnlyRecordingStatusRows(t *testing.T) {
	svc, mock, done := newRowLevelRecordingService(t)
	defer done()

	mock.ExpectQuery(`SELECT session_id, payload FROM call_recording_sessions WHERE lower\(btrim\(COALESCE\(payload->>'status', ''\), .+\)\) = 'recording'$`).
		WillReturnRows(recordingRows(RecordingSession{
			SessionID: "pwa-x", Mode: "pwa-call", Status: "recording", RecordingEgressID: "EG_1",
			RecordingStopRequestedAt: nowISO(), CreatedAt: "2026-10-01T00:00:00Z",
		}))

	svc.sweepStuckRecordings()
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRecordingStateForCallRefsNormalizesRefs(t *testing.T) {
	svc, mock, done := newRowLevelRecordingService(t)
	defer done()
	mock.ExpectQuery(`SELECT session_id, payload FROM call_recording_sessions WHERE lower\(btrim\(COALESCE\(payload->>'callSessionId', ''\), .+\)\) = ANY\(string_to_array\(\$1, chr\(31\)\)\)$`).
		WithArgs("sess-a\x1frun-b").
		WillReturnRows(recordingRows(RecordingSession{SessionID: "pwa-a", Mode: "pwa-call", CallSessionID: "SESS-A"}))

	state, err := svc.loadRecordingStateForCallRefs(" Sess-A ", "", "RUN-b")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := state.Sessions["pwa-a"]; !ok || len(state.Sessions) != 1 {
		t.Fatalf("sessions=%+v", state.Sessions)
	}

	empty, err := svc.loadRecordingStateForCallRefs("", "  ")
	if err != nil || len(empty.Sessions) != 0 {
		t.Fatalf("empty refs: %+v %v", empty, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestFindActiveBridgeUsesFilteredRead(t *testing.T) {
	svc, mock, done := newRowLevelRecordingService(t)
	defer done()
	mock.ExpectQuery(`SELECT session_id, payload FROM call_recording_sessions WHERE COALESCE\(payload->>'mode', ''\) = 'calls-recording-bridge' AND COALESCE\(payload->>'callId', ''\) = \$1 AND`).
		WithArgs("call-1").
		WillReturnRows(recordingRows(RecordingSession{SessionID: "bridge-1", Mode: "calls-recording-bridge", CallID: "call-1", Status: "recording", CreatedAt: "2026-10-26T00:00:00Z"}))

	bridge, found, err := svc.findActiveBridgeByCall("call-1")
	if err != nil || !found || bridge.SessionID != "bridge-1" {
		t.Fatalf("bridge=%+v found=%v err=%v", bridge, found, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRecordingStatusSnapshotFiltersByMode(t *testing.T) {
	svc, mock, done := newRowLevelRecordingService(t)
	defer done()
	mock.ExpectQuery(`SELECT session_id, payload FROM call_recording_sessions WHERE COALESCE\(payload->>'mode', ''\) = \$1$`).
		WithArgs("calls-recording-bridge").
		WillReturnRows(recordingRows(RecordingSession{SessionID: "b1", Mode: "calls-recording-bridge", Status: "recording"}))
	active, latest := svc.recordingStatusSnapshot("calls-recording-bridge")
	if active != 1 || len(latest) != 1 {
		t.Fatalf("active=%d latest=%d", active, len(latest))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
