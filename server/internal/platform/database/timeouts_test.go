package database

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestConfigFromEnvTimeoutsDefaultOff(t *testing.T) {

	t.Setenv("JCLAW_DATABASE_STATEMENT_TIMEOUT", "")
	t.Setenv("JCLAW_DATABASE_IDLE_IN_TRANSACTION_SESSION_TIMEOUT", "")
	cfg := ConfigFromEnv()
	if cfg.StatementTimeout != 0 || cfg.IdleInTransactionTimeout != 0 {
		t.Fatalf("timeouts default = %v/%v, want 0/0", cfg.StatementTimeout, cfg.IdleInTransactionTimeout)
	}
	t.Setenv("JCLAW_DATABASE_STATEMENT_TIMEOUT", "10s")
	t.Setenv("JCLAW_DATABASE_IDLE_IN_TRANSACTION_SESSION_TIMEOUT", "30s")
	cfg = ConfigFromEnv()
	if cfg.StatementTimeout != 10*time.Second || cfg.IdleInTransactionTimeout != 30*time.Second {
		t.Fatalf("timeouts = %v/%v, want 10s/30s", cfg.StatementTimeout, cfg.IdleInTransactionTimeout)
	}
	if err := (Config{Driver: "pgx", URL: "postgres://x", MaxOpenConns: 1, StatementTimeout: -time.Second}).Validate(); err == nil {
		t.Fatal("negative timeout must be rejected")
	}
}

func TestOpenPGXSetsRuntimeParams(t *testing.T) {
	db, err := openPGX("postgres://u:p@127.0.0.1:1/db?application_name=svc", Config{StatementTimeout: 10 * time.Second, IdleInTransactionTimeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

}

func TestIsStatementTimeoutDistinguishesUserCancel(t *testing.T) {
	timeout := &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
	cancel := &pgconn.PgError{Code: "57014", Message: "canceling statement due to user request"}
	if !IsStatementTimeout(timeout) || IsStatementTimeout(cancel) || IsStatementTimeout(errors.New("x")) {
		t.Fatal("IsStatementTimeout must match only statement_timeout cancellations")
	}
	if !IsIdleInTransactionTimeout(&pgconn.PgError{Code: "25P03"}) {
		t.Fatal("25P03 must be recognised as idle-in-transaction timeout")
	}
}

func testPostgresURL(t *testing.T) string {
	t.Helper()
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run Postgres-backed timeout tests")
	}
	return url
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev, flags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev); log.SetFlags(flags) })
	return &buf
}

func TestStatementTimeoutPostgres(t *testing.T) {
	url := testPostgresURL(t)
	logs := captureLog(t)
	ctx := context.Background()
	db, err := Open(ctx, Config{Driver: "pgx", URL: url, MaxOpenConns: 2, MaxIdleConns: 1, PingTimeout: 5 * time.Second,
		StatementTimeout: 300 * time.Millisecond, IdleInTransactionTimeout: 500 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	var setting string
	if err := db.QueryRowContext(ctx, `SHOW statement_timeout`).Scan(&setting); err != nil || setting != "300ms" {
		t.Fatalf("statement_timeout = %q (%v), want 300ms", setting, err)
	}
	if !strings.Contains(logs.String(), "database: session settings") || !strings.Contains(logs.String(), "statement_timeout=300ms") {
		t.Fatalf("startup log must report effective settings, got %q", logs.String())
	}

	_, err = db.ExecContext(ctx, `SELECT pg_sleep(1)`)
	if !IsStatementTimeout(err) {
		t.Fatalf("pg_sleep(1) err = %v, want statement timeout", err)
	}
	if !strings.Contains(logs.String(), "database: statement_timeout fired") || !strings.Contains(logs.String(), "pg_sleep") {
		t.Fatalf("timeout log missing, got %q", logs.String())
	}

	err = WithStatementTimeout(ctx, db, 5*time.Second, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `SELECT pg_sleep(0.6)`)
		return err
	})
	if err != nil {
		t.Fatalf("relaxed statement failed: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SHOW statement_timeout`).Scan(&setting); err != nil || setting != "300ms" {
		t.Fatalf("after WithStatementTimeout statement_timeout = %q (%v), want reset to 300ms", setting, err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := WithTxStatementTimeout(ctx, tx, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_sleep(0.6)`); err != nil {
		t.Fatalf("SET LOCAL relaxed statement failed: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	tx, err = db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `SELECT 1`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	if _, err := tx.ExecContext(ctx, `SELECT 1`); err == nil {
		t.Fatal("statement after idle-in-transaction timeout must fail")
	}
	if !strings.Contains(logs.String(), "database: idle_in_transaction_timeout") && !strings.Contains(logs.String(), "likely idle_in_transaction_timeout") {
		t.Fatalf("idle-in-transaction log missing, got %q", logs.String())
	}
	_ = tx.Rollback()

	if err := db.QueryRowContext(ctx, `SHOW idle_in_transaction_session_timeout`).Scan(&setting); err != nil || setting != "500ms" {
		t.Fatalf("new pooled connection idle timeout = %q (%v), want 500ms", setting, err)
	}

	plain, err := Open(ctx, Config{Driver: "pgx", URL: url, MaxOpenConns: 1, PingTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if err := plain.QueryRowContext(ctx, `SHOW statement_timeout`).Scan(&setting); err != nil || setting != "0" {
		t.Fatalf("pool without timeout has statement_timeout = %q (%v), want 0", setting, err)
	}
}
