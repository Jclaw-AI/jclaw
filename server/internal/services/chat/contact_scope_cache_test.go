package chat

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"sync"
	"testing"

	"modernc.org/sqlite"
)

var registerBTRIMOnce sync.Once

func registerBTRIM() {
	registerBTRIMOnce.Do(func() {
		_ = sqlite.RegisterDeterministicScalarFunction("btrim", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			switch v := args[0].(type) {
			case nil:
				return nil, nil
			case string:
				return strings.Trim(v, " "), nil
			case []byte:
				return strings.Trim(string(v), " "), nil
			default:
				return v, nil
			}
		})
	})
}

func newScopeTestDirectory(t *testing.T) (*SQLContactDirectory, *sql.DB) {
	t.Helper()
	registerBTRIM()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	for _, stmt := range []string{
		`CREATE TABLE users (username text NOT NULL, principal_type text, metadata text)`,
		`INSERT INTO users VALUES ('Alice', 'employee', '{}')`,
		`INSERT INTO users VALUES ('bob', 'employee', NULL)`,
		`INSERT INTO users VALUES ('t1', 'test', '{"test_cohort":" QA "}')`,
		`INSERT INTO users VALUES ('t2', 'test', '{"test_cohort":"qa"}')`,
		`INSERT INTO users VALUES ('t3', 'test', '{"test_cohort":""}')`,
		`INSERT INTO users VALUES ('t4', 'test', NULL)`,
		`INSERT INTO users VALUES ('svc', NULL, NULL)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	dir := NewSQLContactDirectory(db)
	dir.scopeCache.SetTTL(defaultScopeUsersCacheTTL)
	return dir, db
}

func TestSharesScopeSnapshotMatchesSQL(t *testing.T) {
	dir, _ := newScopeTestDirectory(t)
	names := []string{"alice", "ALICE", "bob", "t1", "t2", "t3", "t4", "svc", "ghost"}
	ctx := context.Background()
	for _, v := range names {
		for _, tgt := range names {
			want, err := dir.sharesScopeSQL(ctx, v, tgt)
			if err != nil {
				t.Fatal(err)
			}
			got, err := dir.SharesScope(ctx, v, tgt)
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Fatalf("SharesScope(%s,%s)=%v, SQL=%v", v, tgt, got, want)
			}
		}
	}
}

func TestSharesScopeSnapshotCases(t *testing.T) {
	dir, _ := newScopeTestDirectory(t)
	ctx := context.Background()
	cases := []struct {
		v, t string
		want bool
	}{
		{"alice", "bob", true},
		{"ALICE", "Bob", true},
		{"t1", "t2", true},
		{"t3", "t3", false},
		{"t4", "t2", false},
		{"alice", "t1", false},
		{"svc", "svc", false},
	}
	for _, c := range cases {
		got, err := dir.SharesScope(ctx, c.v, c.t)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Fatalf("SharesScope(%s,%s)=%v want %v", c.v, c.t, got, c.want)
		}
	}
}

func TestSharesScopeUsesSnapshotUntilInvalidated(t *testing.T) {
	dir, db := newScopeTestDirectory(t)
	ctx := context.Background()
	if ok, _ := dir.SharesScope(ctx, "alice", "bob"); !ok {
		t.Fatal("want true")
	}
	if _, err := db.Exec(`UPDATE users SET principal_type = 'test' WHERE username = 'bob'`); err != nil {
		t.Fatal(err)
	}
	if ok, _ := dir.SharesScope(ctx, "alice", "bob"); !ok {
		t.Fatal("within TTL want cached true (no per-pair query)")
	}
	dir.InvalidateScopeUsers()
	if ok, _ := dir.SharesScope(ctx, "alice", "bob"); ok {
		t.Fatal("after invalidate want false")
	}
}

func TestSharesScopeNewUserFallsBackToSQL(t *testing.T) {
	dir, db := newScopeTestDirectory(t)
	ctx := context.Background()
	_, _ = dir.SharesScope(ctx, "alice", "bob")
	if _, err := db.Exec(`INSERT INTO users VALUES ('carol', 'employee', '{}')`); err != nil {
		t.Fatal(err)
	}
	got, err := dir.SharesScope(ctx, "alice", "carol")
	if err != nil {
		t.Fatal(err)
	}
	if !got {
		t.Fatal("new user missing from snapshot must fall back to SQL and be visible")
	}
}
