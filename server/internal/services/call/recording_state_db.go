package call

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
)

const recordingStateDBTimeout = 5 * time.Second

func (s *Service) recordingStateUseDB() bool { return s.db != nil }

func (s *Service) requireRecordingStateTable() error {
	ctx, cancel := context.WithTimeout(context.Background(), recordingStateDBTimeout)
	defer cancel()
	return database.RequireTables(ctx, s.db, "0165", "call_recording_sessions")
}

func (s *Service) loadRecordingStateDB() (recordingStateFile, error) {
	state := recordingStateFile{Sessions: map[string]RecordingSession{}}
	ctx, cancel := context.WithTimeout(context.Background(), recordingStateDBTimeout)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT session_id, payload FROM call_recording_sessions`)
	if err != nil {
		return state, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var payload []byte
		if err := rows.Scan(&id, &payload); err != nil {
			return state, err
		}
		var session RecordingSession
		if err := json.Unmarshal(payload, &session); err != nil {

			log.Printf("[jclaw-call] recording state row %s unmarshal failed: %v", id, err)
			continue
		}
		state.Sessions[id] = session
	}
	return state, rows.Err()
}

func (s *Service) saveRecordingStateDB(state recordingStateFile) error {
	ctx, cancel := context.WithTimeout(context.Background(), recordingStateDBTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM call_recording_sessions`); err != nil {
		return err
	}
	for id, session := range state.Sessions {
		payload, err := json.Marshal(session)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO call_recording_sessions (session_id, payload, updated_at)
			VALUES ($1, $2, now())`, id, payload); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Service) migrateRecordingStateFileToDB() error {
	if !s.recordingStateUseDB() {
		return nil
	}
	if err := s.requireRecordingStateTable(); err != nil {
		return fmt.Errorf("jclaw-call schema check: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), recordingStateDBTimeout)
	defer cancel()
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM call_recording_sessions`).Scan(&count); err != nil || count > 0 {
		return nil
	}
	fileState, err := s.loadRecordingStateFromFile()
	if err != nil || len(fileState.Sessions) == 0 {
		return nil
	}
	if err := s.saveRecordingStateDB(fileState); err != nil {
		log.Printf("[jclaw-call] recording state file→DB import failed: %v", err)
		return nil
	}
	log.Printf("[jclaw-call] recording state imported from file to DB: %d sessions", len(fileState.Sessions))
	return nil
}

func (s *Service) upsertRecordingSessionRowDB(session RecordingSession) error {
	payload, err := json.Marshal(session)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), recordingStateDBTimeout)
	defer cancel()
	_, err = s.db.ExecContext(ctx, `INSERT INTO call_recording_sessions (session_id, payload, updated_at)
		VALUES ($1, $2, now())
		ON CONFLICT (session_id) DO UPDATE SET payload = EXCLUDED.payload, updated_at = now()`,
		session.SessionID, payload)
	return err
}

func (s *Service) patchRecordingSessionRowDB(sessionID string, apply func(*RecordingSession)) (RecordingSession, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), recordingStateDBTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RecordingSession{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT payload FROM call_recording_sessions WHERE session_id = $1 FOR UPDATE`, sessionID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return RecordingSession{}, false, nil
	}
	if err != nil {
		return RecordingSession{}, false, err
	}
	var session RecordingSession
	if err := json.Unmarshal(raw, &session); err != nil {
		return RecordingSession{}, false, fmt.Errorf("recording session %s unmarshal: %w", sessionID, err)
	}
	apply(&session)
	payload, err := json.Marshal(session)
	if err != nil {
		return RecordingSession{}, false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE call_recording_sessions SET payload = $2, updated_at = now() WHERE session_id = $1`, sessionID, payload); err != nil {
		return RecordingSession{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return RecordingSession{}, false, err
	}
	return session, true, nil
}

func (s *Service) loadRecordingSessionsWhereDB(where string, args ...any) (recordingStateFile, error) {
	state := recordingStateFile{Sessions: map[string]RecordingSession{}}
	ctx, cancel := context.WithTimeout(context.Background(), recordingStateDBTimeout)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT session_id, payload FROM call_recording_sessions WHERE `+where, args...)
	if err != nil {
		return state, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var payload []byte
		if err := rows.Scan(&id, &payload); err != nil {
			return state, err
		}
		var session RecordingSession
		if err := json.Unmarshal(payload, &session); err != nil {
			log.Printf("[jclaw-call] recording state row %s unmarshal failed: %v", id, err)
			continue
		}
		state.Sessions[id] = session
	}
	return state, rows.Err()
}

const (
	recordingWhereSessionID = `session_id = $1`
	recordingWhereRoomName  = `payload->>'roomName' = $1`
)

const recordingSQLSpace = `' ' || chr(9) || chr(10) || chr(11) || chr(12) || chr(13)`

func recordingSQLField(key string) string {
	return `btrim(COALESCE(payload->>'` + key + `', ''), ` + recordingSQLSpace + `)`
}

var (
	recordingWhereRecordingStatus = `lower(` + recordingSQLField("status") + `) = 'recording'`

	recordingWhereCallSessionRefs = `lower(` + recordingSQLField("callSessionId") + `) = ANY(string_to_array($1, chr(31)))`

	recordingWhereActiveBridge = `COALESCE(payload->>'mode', '') = 'calls-recording-bridge' AND COALESCE(payload->>'callId', '') = $1 AND COALESCE(payload->>'status', '') NOT IN ('completed', 'archived')`

	recordingWhereMode = `COALESCE(payload->>'mode', '') = $1`
)

func (s *Service) loadRecordingStateWhere(where string, args ...any) (recordingStateFile, error) {
	if !s.recordingStateUseDB() {
		return s.loadRecordingState()
	}
	recordingStateMu.Lock()
	defer recordingStateMu.Unlock()
	return s.loadRecordingSessionsWhereDB(where, args...)
}

func (s *Service) loadRecordingStateForCallRefs(refs ...string) (recordingStateFile, error) {
	cleaned := make([]string, 0, len(refs))
	for _, ref := range refs {
		ref = strings.ToLower(strings.TrimSpace(ref))
		if ref == "" || strings.ContainsRune(ref, 0x1f) {
			continue
		}
		cleaned = append(cleaned, ref)
	}
	if len(cleaned) == 0 {
		if !s.recordingStateUseDB() {
			return s.loadRecordingState()
		}
		return recordingStateFile{Sessions: map[string]RecordingSession{}}, nil
	}
	return s.loadRecordingStateWhere(recordingWhereCallSessionRefs, strings.Join(cleaned, "\x1f"))
}

func (s *Service) loadRecordingStateForRoom(roomName string) (recordingStateFile, error) {
	if !s.recordingStateUseDB() {
		return s.loadRecordingState()
	}
	recordingStateMu.Lock()
	defer recordingStateMu.Unlock()
	return s.loadRecordingSessionsWhereDB(recordingWhereRoomName, roomName)
}

func (s *Service) loadRecordingStateForID(sessionID string) (recordingStateFile, error) {
	if !s.recordingStateUseDB() {
		return s.loadRecordingState()
	}
	recordingStateMu.Lock()
	defer recordingStateMu.Unlock()
	return s.loadRecordingSessionsWhereDB(recordingWhereSessionID, sessionID)
}
