package call

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestRecordingStateDBRoundTrip(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := &Service{db: db}

	good, _ := json.Marshal(RecordingSession{SessionID: "sess-1", Status: "recording"})
	mock.ExpectQuery(`SELECT session_id, payload FROM call_recording_sessions`).
		WillReturnRows(sqlmock.NewRows([]string{"session_id", "payload"}).
			AddRow("sess-1", good).
			AddRow("sess-bad", []byte("{not json")))
	state, err := svc.loadRecordingStateDB()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(state.Sessions) != 1 || state.Sessions["sess-1"].Status != "recording" {
		t.Fatalf("state=%+v", state.Sessions)
	}

	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM call_recording_sessions`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO call_recording_sessions`).WithArgs("sess-1", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	if err := svc.saveRecordingStateDB(state); err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRecordingStateBackendSelection(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := &Service{db: db}
	mock.ExpectQuery(`SELECT session_id, payload FROM call_recording_sessions`).
		WillReturnRows(sqlmock.NewRows([]string{"session_id", "payload"}))
	if _, err := svc.loadRecordingStateLocked(); err != nil {
		t.Fatalf("db-backed load: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRecordingStateStartupPassesWhenSchemaCreateIsDenied(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.MatchExpectationsInOrder(false)
	mock.ExpectExec(`CREATE TABLE IF NOT EXISTS call_recording_sessions`).
		WillReturnError(&pgconn.PgError{Severity: "ERROR", Code: "42501", Message: "permission denied for schema public"})
	mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).WithArgs("public.call_recording_sessions").
		WillReturnRows(sqlmock.NewRows([]string{"present"}).AddRow(true))
	mock.ExpectQuery(`SELECT count\(\*\) FROM call_recording_sessions`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	svc := &Service{db: db, config: Config{CallsRecordingStateFile: filepath.Join(t.TempDir(), "none.json")}}

	if err := svc.migrateRecordingStateFileToDB(); err != nil {
		t.Fatalf("startup must pass when the table exists: %v", err)
	}
}

func TestRecordingStateStartupFailsWhenTableMissing(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).WithArgs("public.call_recording_sessions").
		WillReturnRows(sqlmock.NewRows([]string{"present"}).AddRow(false))
	svc := &Service{db: db}

	err = svc.migrateRecordingStateFileToDB()
	var missing *database.MissingTablesError
	if !errors.As(err, &missing) || missing.Migration != "0165" || strings.Join(missing.Tables, ",") != "call_recording_sessions" {
		t.Fatalf("migrateRecordingStateFileToDB() = %v, want missing call_recording_sessions (0165)", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
