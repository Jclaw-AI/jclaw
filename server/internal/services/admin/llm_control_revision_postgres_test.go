package admin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestLLMControlPlaneCASPostgresAllowsOneInitialWriter(t *testing.T) {
	rawURL := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if rawURL == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the LLM control-plane CAS PostgreSQL contract")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	adminDB, err := sql.Open("pgx", rawURL)
	if err != nil {
		t.Fatal(err)
	}
	defer adminDB.Close()
	schema := fmt.Sprintf("jclaw_llm_cas_%d", time.Now().UnixNano())
	if _, err := adminDB.ExecContext(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = adminDB.ExecContext(context.Background(), `DROP SCHEMA `+schema+` CAS`)
	}()

	testURL, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	query := testURL.Query()
	query.Set("search_path", schema)
	testURL.RawQuery = query.Encode()
	db, err := sql.Open("pgx", testURL.String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(4)
	ddl := []string{`
CREATE TABLE settings (
  key text PRIMARY KEY,
  value jsonb NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
)
`, `
CREATE TABLE users (
  id text PRIMARY KEY DEFAULT md5(random()::text),
  username text NOT NULL UNIQUE,
  display_name text NOT NULL,
  status text NOT NULL,
  source text NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
)
`, `
CREATE TABLE audit_events (
  actor_user_id text,
  action text NOT NULL,
  target_type text NOT NULL,
  target_id text NOT NULL,
  reason text NOT NULL,
  metadata jsonb NOT NULL,
  created_at timestamptz NOT NULL
)
`}
	for _, statement := range ddl {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}

	store := NewSQLAdminStore(db, "")
	start := make(chan struct{})
	type result struct {
		revision string
		err      error
	}
	results := make(chan result, 2)
	var ready sync.WaitGroup
	ready.Add(2)
	for range 2 {
		go func() {
			ready.Done()
			<-start
			revision, err := store.SaveLLMControlPlane(ctx, map[string]any{}, "admin", stringPointer(llmControlPlaneInitialRevision))
			results <- result{revision: revision, err: err}
		}()
	}
	ready.Wait()
	close(start)

	succeeded := 0
	conflicted := 0
	winnerRevision := ""
	for range 2 {
		result := <-results
		switch {
		case result.err == nil:
			succeeded++
			winnerRevision = result.revision
		case errors.Is(result.err, ErrLLMControlPlaneRevisionConflict):
			conflicted++
		default:
			t.Fatalf("unexpected concurrent save error: %v", result.err)
		}
	}
	if succeeded != 1 || conflicted != 1 {
		t.Fatalf("succeeded=%d conflicted=%d, want 1/1", succeeded, conflicted)
	}
	var storedBody string
	if err := db.QueryRowContext(ctx, `SELECT value::text FROM settings WHERE key=$1`, llmControlPlaneRevisionSettingKey).Scan(&storedBody); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(storedBody, winnerRevision) {
		t.Fatalf("stored revision=%s, winner=%s", storedBody, winnerRevision)
	}
	var auditCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM audit_events`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 1 {
		t.Fatalf("audit count=%d, want 1 committed winner", auditCount)
	}
}
