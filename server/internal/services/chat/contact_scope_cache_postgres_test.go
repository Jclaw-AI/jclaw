package chat

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
)

func TestSharesScopeSnapshotMatchesSQLPostgres(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if databaseURL == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the SharesScope equivalence test")
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	for _, stmt := range []string{
		`DROP SCHEMA IF EXISTS scope_cache_eq CASCADE`,
		`CREATE SCHEMA scope_cache_eq`,
		`SET search_path TO scope_cache_eq`,
		`CREATE TABLE users (username text NOT NULL, principal_type text, metadata jsonb)`,
		`INSERT INTO users VALUES
			('Alice', 'employee', '{}'), ('bob', 'employee', NULL), ('BOB', 'test', '{"test_cohort":"qa"}'),
			('t1', 'test', '{"test_cohort":"  QA "}'), ('t2', 'test', '{"test_cohort":"qa"}'),
			('t3', 'test', '{"test_cohort":""}'), ('t4', 'test', NULL), ('t5', 'test', '{"test_cohort":7}'),
			('t6', 'test', '{"test_cohort":"7"}'), ('svc', NULL, NULL), ('bot', 'bot', '{}')`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS scope_cache_eq CASCADE`) })

	dir := NewSQLContactDirectory(db)
	dir.scopeCache.SetTTL(defaultScopeUsersCacheTTL)
	names := []string{"alice", "Alice", "bob", "t1", "t2", "t3", "t4", "t5", "t6", "svc", "bot", "ghost"}
	for _, v := range names {
		for _, target := range names {
			want, err := dir.sharesScopeSQL(ctx, v, target)
			if err != nil {
				t.Fatal(err)
			}
			got, err := dir.SharesScope(ctx, v, target)
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Fatalf("SharesScope(%s,%s)=%v, SQL=%v", v, target, got, want)
			}
		}
	}
}
