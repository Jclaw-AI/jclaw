package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

const (
	sqlStateQueryCanceled           = "57014"
	sqlStateIdleInTransactionClosed = "25P03"
)

func openPGX(dsn string, config Config) (*sql.DB, error) {
	connConfig, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	if connConfig.RuntimeParams == nil {
		connConfig.RuntimeParams = map[string]string{}
	}
	if config.StatementTimeout > 0 {
		connConfig.RuntimeParams["statement_timeout"] = strconv.FormatInt(config.StatementTimeout.Milliseconds(), 10)
	}
	if config.IdleInTransactionTimeout > 0 {
		connConfig.RuntimeParams["idle_in_transaction_session_timeout"] = strconv.FormatInt(config.IdleInTransactionTimeout.Milliseconds(), 10)
	}

	app := connConfig.RuntimeParams["application_name"]
	if previous := connConfig.OnPgError; previous != nil {
		idle := config.IdleInTransactionTimeout
		connConfig.OnPgError = func(pc *pgconn.PgConn, pgErr *pgconn.PgError) bool {
			if pgErr != nil && pgErr.Code == sqlStateIdleInTransactionClosed {
				log.Printf("database: idle_in_transaction_timeout closed connection app=%s limit=%s msg=%q", app, idle, pgErr.Message)
			}
			return previous(pc, pgErr)
		}
	}
	connConfig.Tracer = timeoutTracer{
		app:              app,
		statementTimeout: config.StatementTimeout,
		idleTimeout:      config.IdleInTransactionTimeout,
	}
	return stdlib.OpenDB(*connConfig), nil
}

func IsStatementTimeout(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == sqlStateQueryCanceled && strings.Contains(pgErr.Message, "statement timeout")
}

func IsIdleInTransactionTimeout(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == sqlStateIdleInTransactionClosed
}

type timeoutTraceKey struct{}

type timeoutTraceStart struct {
	at  time.Time
	sql string
}

type timeoutTracer struct {
	app              string
	statementTimeout time.Duration
	idleTimeout      time.Duration
}

func (t timeoutTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, timeoutTraceKey{}, timeoutTraceStart{at: time.Now(), sql: data.SQL})
}

func (t timeoutTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if data.Err == nil {
		return
	}
	start, _ := ctx.Value(timeoutTraceKey{}).(timeoutTraceStart)
	elapsed := time.Duration(0)
	if !start.at.IsZero() {
		elapsed = time.Since(start.at).Round(time.Millisecond)
	}
	switch {
	case IsStatementTimeout(data.Err):
		log.Printf("database: statement_timeout fired app=%s limit=%s elapsed=%s sql=%q", t.app, t.statementTimeout, elapsed, compactSQL(start.sql, 300))
	case IsIdleInTransactionTimeout(data.Err):
		log.Printf("database: idle_in_transaction_timeout closed connection app=%s limit=%s next_sql=%q", t.app, t.idleTimeout, compactSQL(start.sql, 300))
	case t.idleTimeout > 0 && isConnectionLost(data.Err):

		log.Printf("database: connection lost before query app=%s idle_in_transaction_limit=%s err=%v sql=%q (likely idle_in_transaction_timeout if a transaction sat idle)", t.app, t.idleTimeout, data.Err, compactSQL(start.sql, 300))
	}
}

func isConnectionLost(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return false
	}
	return pgconn.SafeToRetry(err) || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET)
}

func compactSQL(sql string, max int) string {
	sql = strings.Join(strings.Fields(sql), " ")
	if len(sql) > max {
		return sql[:max] + "…"
	}
	return sql
}

func logSessionSettings(ctx context.Context, db *sql.DB) {
	var app, statement, idle string
	err := db.QueryRowContext(ctx, `SELECT current_setting('application_name'), current_setting('statement_timeout'), current_setting('idle_in_transaction_session_timeout')`).Scan(&app, &statement, &idle)
	if err != nil {
		log.Printf("database: session settings unavailable: %v", err)
		return
	}
	log.Printf("database: session settings app=%s statement_timeout=%s idle_in_transaction_session_timeout=%s", app, statement, idle)
}

func WithStatementTimeout(ctx context.Context, db *sql.DB, timeout time.Duration, fn func(conn *sql.Conn) error) error {
	if db == nil {
		return errors.New("database unavailable")
	}
	if timeout < 0 {
		return errors.New("statement timeout cannot be negative")
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("SET statement_timeout = %d", timeout.Milliseconds())); err != nil {
		return err
	}
	defer func() {

		resetCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.ExecContext(resetCtx, "RESET statement_timeout"); err != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	return fn(conn)
}

func WithTxStatementTimeout(ctx context.Context, tx *sql.Tx, timeout time.Duration) error {
	if tx == nil {
		return errors.New("transaction unavailable")
	}
	if timeout < 0 {
		return errors.New("statement timeout cannot be negative")
	}
	_, err := tx.ExecContext(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d", timeout.Milliseconds()))
	return err
}
