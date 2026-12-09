package etagjson

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestVersionQueryDigestsPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the version digest integration test")
	}
	ctx := context.Background()
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	exec(`DROP TABLE IF EXISTS etagjson_vq_test`)
	exec(`CREATE TABLE etagjson_vq_test (id int PRIMARY KEY, name text, updated_at timestamptz DEFAULT now(), meta jsonb DEFAULT '{}')`)
	defer func() { _, _ = db.ExecContext(context.Background(), `DROP TABLE IF EXISTS etagjson_vq_test`) }()
	exec(`INSERT INTO etagjson_vq_test (id, name) VALUES (1, 'a'), (2, 'b')`)

	now := time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC)
	rows := NewVersionQuery("vq_rows", RowsDigest("etagjson_vq_test", "", "updated_at"))
	rows.now = func() time.Time { return now }
	tuples := NewVersionQuery("vq_tuples", TupleDigest("etagjson_vq_test", ""))
	scan := func(q *VersionQuery) string {
		t.Helper()
		v, err := q.Scan(ctx, db)
		if err != nil || v == "" {
			t.Fatalf("scan %s: %q %v", q.name, v, err)
		}
		return v
	}
	r0, t0 := scan(rows), scan(tuples)
	exec(`UPDATE etagjson_vq_test SET updated_at = now() + interval '1 hour' WHERE id = 1`)
	if r := scan(rows); r != r0 {
		t.Fatal("excluded column must not change RowsDigest")
	}
	t1 := scan(tuples)
	if t1 == t0 {
		t.Fatal("any UPDATE must change TupleDigest")
	}
	exec(`UPDATE etagjson_vq_test SET name = name WHERE id = 2`)
	t2 := scan(tuples)
	if t2 == t1 {
		t.Fatal("no-op UPDATE must still change TupleDigest (new row version)")
	}
	exec(`UPDATE etagjson_vq_test SET meta = '{"x":1}' WHERE id = 2`)
	r1 := scan(rows)
	if r1 == r0 {
		t.Fatal("non-excluded column change must change RowsDigest")
	}
	exec(`DELETE FROM etagjson_vq_test WHERE id = 1`)
	if scan(tuples) == t2 || scan(rows) == r1 {
		t.Fatal("DELETE must change both digests")
	}

	exec(`ALTER TABLE etagjson_vq_test ADD COLUMN extra text DEFAULT 'x'`)
	r2 := scan(rows)
	now = now.Add(versionColumnsTTL)
	r3 := scan(rows)
	exec(`UPDATE etagjson_vq_test SET extra = 'y'`)
	if r4 := scan(rows); r4 == r3 {
		t.Fatal("new column must be covered after the column-list TTL")
	}
	_ = r2

	if _, err := NewVersionQuery("vq_missing", RowsDigest("etagjson_vq_missing", "", "x")).Scan(ctx, db); err == nil {
		t.Fatal("missing table must error")
	}
}
