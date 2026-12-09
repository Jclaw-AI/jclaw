package call

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func newRowLevelRecordingService(t *testing.T) (*Service, sqlmock.Sqlmock, func()) {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	if err != nil {
		t.Fatal(err)
	}
	return &Service{db: db}, mock, func() { _ = db.Close() }
}

func recordingRows(sessions ...RecordingSession) *sqlmock.Rows {
	rows := sqlmock.NewRows([]string{"session_id", "payload"})
	for _, session := range sessions {
		payload, _ := json.Marshal(session)
		rows.AddRow(session.SessionID, payload)
	}
	return rows
}

func TestEnsurePwaRecordingRegisteredExistingRoomReadsOnlyThatRoom(t *testing.T) {
	svc, mock, done := newRowLevelRecordingService(t)
	defer done()
	room := "jclaw-chan-abc"
	mock.ExpectQuery(`SELECT session_id, payload FROM call_recording_sessions WHERE payload->>'roomName' = \$1`).
		WithArgs(room).
		WillReturnRows(recordingRows(RecordingSession{SessionID: "pwa-" + room, Mode: "pwa-call", RoomName: room, Status: "registered"}))

	session, err := svc.ensurePwaRecordingRegistered(context.Background(), map[string]any{"roomName": room, "channelId": "chan"}, callBridgeAuth{})
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if session.SessionID != "pwa-"+room {
		t.Fatalf("session=%+v", session)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestEnsurePwaRecordingRegisteredNewRoomUpsertsOneRow(t *testing.T) {
	svc, mock, done := newRowLevelRecordingService(t)
	defer done()
	room := "jclaw-chan-new"
	mock.ExpectQuery(`SELECT session_id, payload FROM call_recording_sessions WHERE payload->>'roomName' = \$1`).
		WithArgs(room).
		WillReturnRows(recordingRows())
	mock.ExpectExec(`INSERT INTO call_recording_sessions \(session_id, payload, updated_at\)\s+VALUES \(\$1, \$2, now\(\)\)\s+ON CONFLICT \(session_id\) DO UPDATE`).
		WithArgs("pwa-"+slugToken(room), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	session, err := svc.ensurePwaRecordingRegistered(context.Background(), map[string]any{
		"roomName": room, "channelId": "chan", "callSessionId": "sess-1",
	}, callBridgeAuth{Username: "qacall3"})
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if session.Mode != "pwa-call" || session.RoomName != room || session.CallSessionID != "sess-1" || session.UpdatedAt == "" {
		t.Fatalf("session=%+v", session)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPatchRecordingSessionLocksAndUpdatesOneRow(t *testing.T) {
	svc, mock, done := newRowLevelRecordingService(t)
	defer done()
	existing, _ := json.Marshal(RecordingSession{SessionID: "pwa-room", Mode: "pwa-call", RoomName: "room", Status: "registered"})
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT payload FROM call_recording_sessions WHERE session_id = \$1 FOR UPDATE`).
		WithArgs("pwa-room").
		WillReturnRows(sqlmock.NewRows([]string{"payload"}).AddRow(existing))
	mock.ExpectExec(`UPDATE call_recording_sessions SET payload = \$2, updated_at = now\(\) WHERE session_id = \$1`).
		WithArgs("pwa-room", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	session, err := svc.patchRecordingSession("pwa-room", map[string]any{"status": "recording"})
	if err != nil {
		t.Fatalf("patch: %v", err)
	}
	if session.Status != "recording" || session.RoomName != "room" {
		t.Fatalf("session=%+v", session)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPatchRecordingSessionMissingRowIsNotFound(t *testing.T) {
	svc, mock, done := newRowLevelRecordingService(t)
	defer done()
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT payload FROM call_recording_sessions WHERE session_id = \$1 FOR UPDATE`).
		WithArgs("gone").
		WillReturnRows(sqlmock.NewRows([]string{"payload"}))
	mock.ExpectRollback()

	if _, err := svc.patchRecordingSession("gone", map[string]any{"status": "recording"}); err == nil {
		t.Fatal("expected not-found error")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestFindRecordingByIDAndRoomModeQueryOnlyMatchingRows(t *testing.T) {
	svc, mock, done := newRowLevelRecordingService(t)
	defer done()
	mock.ExpectQuery(`SELECT session_id, payload FROM call_recording_sessions WHERE session_id = \$1`).
		WithArgs("pwa-room").
		WillReturnRows(recordingRows(RecordingSession{SessionID: "pwa-room", RoomName: "room", Mode: "pwa-call"}))
	if session, found, err := svc.findRecordingByID("pwa-room"); err != nil || !found || session.RoomName != "room" {
		t.Fatalf("by id: %+v %v %v", session, found, err)
	}

	mock.ExpectQuery(`SELECT session_id, payload FROM call_recording_sessions WHERE payload->>'roomName' = \$1`).
		WithArgs("room").
		WillReturnRows(recordingRows(
			RecordingSession{SessionID: "pwa-room", RoomName: "room", Mode: "pwa-call"},
			RecordingSession{SessionID: "vr-room", RoomName: "room", Mode: "voice-reminder"},
		))
	if session, found, err := svc.findRecordingByRoomAndMode("room", "voice-reminder"); err != nil || !found || session.SessionID != "vr-room" {
		t.Fatalf("by room+mode: %+v %v %v", session, found, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
