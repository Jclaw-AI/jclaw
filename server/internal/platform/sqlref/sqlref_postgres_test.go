package sqlref

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func openSQLRefTempDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	databaseURL := os.Getenv("JCLAW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the PostgreSQL sqlref equivalence tests")
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	for _, statement := range []string{
		`CREATE TEMP TABLE sqlref_t (
			id uuid PRIMARY KEY,
			legacy_id text UNIQUE,
			code text NOT NULL UNIQUE,
			company_id uuid,
			ref text
		)`,
		`CREATE INDEX ON sqlref_t (company_id)`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("setup %q: %v", statement, err)
		}
	}
	return db, ctx
}

const (
	sqlrefA = "0b7e3f2a-1c2d-4e5f-8a9b-0c1d2e3f4a5b"
	sqlrefB = "11111111-2222-4333-8444-555555555555"
	sqlrefC = "c0ffee00-0000-4000-8000-000000000001"
	sqlrefD = "d0d0d0d0-aaaa-4bbb-8ccc-ddddeeeeffff"
	sqlrefX = "00000000-0000-0000-0000-000000000000"
)

func seedSQLRef(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	rows := [][]any{

		{sqlrefA, "legacy-a", "CODE-A", sqlrefC, sqlrefB},
		{sqlrefB, sqlrefA, "code-b", nil, "legacy-a"},
		{sqlrefC, nil, sqlrefD, sqlrefC, strings.ToUpper(sqlrefA)},
		{sqlrefD, "", "D", sqlrefA, sqlrefD},
	}
	for _, row := range rows {
		if _, err := db.ExecContext(ctx, `INSERT INTO sqlref_t (id, legacy_id, code, company_id, ref) VALUES ($1::uuid, $2, $3, $4::uuid, $5)`, row...); err != nil {
			t.Fatalf("seed %v: %v", row, err)
		}
	}

	if _, err := db.ExecContext(ctx, `INSERT INTO sqlref_t (id, legacy_id, code, company_id)
		SELECT gen_random_uuid(), 'filler-' || g, 'F' || g, NULL FROM generate_series(1, 2000) g`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE sqlref_t`); err != nil {
		t.Fatal(err)
	}
}

func sqlrefScalarCorpus() []any {
	out := []any{nil}
	for _, s := range []string{
		sqlrefA, sqlrefB, sqlrefC, sqlrefD, sqlrefX,
		strings.ToUpper(sqlrefA), "{" + sqlrefA + "}", strings.ReplaceAll(sqlrefA, "-", ""),
		" " + sqlrefA, sqlrefA + " ", sqlrefA + "\n",
		"legacy-a", "LEGACY-A", "code-b", "CODE-A", "D", "d", "",
		"not-a-uuid", "0b7e3f2a-1c2d-4e5f-8a9b-0c1d2e3f4a5", "0b7e3f2a-1c2d-4e5f-8a9b-0c1d2e3f4a5bb",
	} {
		out = append(out, s)
	}
	return out
}

func sqlrefCSVCorpus() []any {
	out := []any{nil}
	for _, s := range []string{
		"", ",", sqlrefA, sqlrefA + "," + sqlrefB, sqlrefA + ", " + sqlrefB, " " + sqlrefA,
		strings.ToUpper(sqlrefA) + "," + sqlrefC, sqlrefX + "," + sqlrefD, "legacy-a," + sqlrefB,
		sqlrefA + "," + sqlrefA, "garbage", sqlrefA + ",", "," + sqlrefC,
	} {
		out = append(out, s)
	}
	return out
}

func truthTable(ctx context.Context, db *sql.DB, from, pred string, params [][]any) ([]string, error) {
	out := make([]string, 0, len(params))
	for _, args := range params {
		rows, err := db.QueryContext(ctx, `SELECT t.id::text FROM `+from+` WHERE COALESCE(`+pred+`, false) ORDER BY 1`, args...)
		if err != nil {
			return nil, fmt.Errorf("args %q: %w", args, err)
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			ids = append(ids, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("args %q: %w", args, err)
		}
		out = append(out, fmt.Sprintf("%q => %v", args, ids))
	}
	return out, nil
}

func diffTables(a, b []string) []string {
	var d []string
	for i := range a {
		if i >= len(b) || a[i] != b[i] {
			got := "<missing>"
			if i < len(b) {
				got = b[i]
			}
			d = append(d, "old "+a[i]+"\nnew "+got)
		}
	}
	return d
}

func single(corpus []any) [][]any {
	out := make([][]any, len(corpus))
	for i, v := range corpus {
		out[i] = []any{v}
	}
	return out
}

type sqlrefCase struct {
	name     string
	from     string
	old, new string
	params   [][]any
}

func sqlrefCases() []sqlrefCase {
	scalar := single(sqlrefScalarCorpus())
	csv := single(sqlrefCSVCorpus())
	triples := [][]any{}
	sc := sqlrefScalarCorpus()
	for i := range sc {
		triples = append(triples, []any{sc[i], sc[(i+3)%len(sc)], sc[(i+7)%len(sc)]})
	}
	return []sqlrefCase{
		{"UUIDEq", "sqlref_t t", `t.id::text = $1`, UUIDEq("t.id", "$1"), scalar},
		{"UUIDEq nullable column", "sqlref_t t", `t.company_id::text = $1`, UUIDEq("t.company_id", "$1"), scalar},
		{"UUIDEq lower($1)", "sqlref_t t", `t.id::text = lower($1)`, UUIDEq("t.id", "lower($1)"), scalar},
		{"UUIDEq $1::text", "sqlref_t t", `t.company_id::text = $1::text`, UUIDEq("t.company_id", "$1"), scalar},
		{"UUIDEq column ref (join key)", "sqlref_t t", `t.id::text = t.ref`, UUIDEq("t.id", "t.ref"), [][]any{{}}},
		{"UUIDEq LEFT JOIN text column", "sqlref_t t LEFT JOIN sqlref_t o ON o.code IN ('CODE-A', 'code-b', 'D', 'F1')", `t.id::text = o.ref`, UUIDEq("t.id", "o.ref"), [][]any{{}}},
		{"UUIDEq OR lower(code)", "sqlref_t t", `(t.id::text = $1 OR lower(t.code) = lower($1))`, `(` + UUIDEq("t.id", "$1") + ` OR lower(t.code) = lower($1))`, scalar},
		{"UUIDNe", "sqlref_t t", `($1 = '' OR t.id::text <> $1)`, `($1 = '' OR ` + UUIDNe("t.id", "$1") + `)`, scalar},
		{"IDOrLegacy legacy_id", "sqlref_t t", `(t.legacy_id = $1 OR t.id::text = $1)`, IDOrLegacy("t.id", "t.legacy_id", "$1"), scalar},
		{"IDOrLegacy code", "sqlref_t t", `(t.id::text = $1 OR t.code = $1)`, IDOrLegacy("t.id", "t.code", "$1"), scalar},
		{"UUIDInCSV", "sqlref_t t", `t.id::text = ANY(string_to_array($1, ','))`, UUIDInCSV("t.id", "$1"), csv},
		{"UUIDInCSV nullable column", "sqlref_t t", `t.company_id::text = ANY(string_to_array($1, ','))`, UUIDInCSV("t.company_id", "$1"), csv},
		{"UUIDInList", "sqlref_t t", `t.id::text IN ($1, $2, $3)`, UUIDInList("t.id", []string{"$1", "$2", "$3"}), triples},
		{"UUIDEqOnce subquery", "sqlref_t t", `t.id::text = (SELECT max(code) FROM sqlref_t WHERE code = $1 OR legacy_id = $1)`, UUIDEqOnce("t.id", "(SELECT max(code) FROM sqlref_t WHERE code = $1 OR legacy_id = $1)"), scalar},
		{"UUIDEqOnce NULL", "sqlref_t t", `t.id::text = NULL`, UUIDEqOnce("t.id", "NULL"), [][]any{{}}},
		{"UUIDEqOnce text expr", "sqlref_t t", `t.id::text = $1`, UUIDEqOnce("t.id", "$1::text"), scalar},
	}
}

func TestSQLRefHelpersMatchLegacyTextComparisonPostgres(t *testing.T) {
	db, ctx := openSQLRefTempDB(t)
	seedSQLRef(t, ctx, db)
	for _, c := range sqlrefCases() {
		want, err := truthTable(ctx, db, c.from, c.old, c.params)
		if err != nil {
			t.Fatalf("%s old: %v", c.name, err)
		}
		got, err := truthTable(ctx, db, c.from, c.new, c.params)
		if err != nil {
			t.Fatalf("%s new: %v\n%s", c.name, err, c.new)
		}
		if d := diffTables(want, got); len(d) > 0 {
			t.Fatalf("%s: new predicate disagrees with legacy on %d inputs:\n%s\npredicate: %s", c.name, len(d), strings.Join(d, "\n"), c.new)
		}

		hit := false
		for _, line := range want {
			if !strings.HasSuffix(line, "=> []") {
				hit = true
			}
		}
		if !hit && !strings.HasSuffix(c.name, "NULL") {
			t.Fatalf("%s: corpus never matches any row; the comparison proves nothing", c.name)
		}
	}
}

func TestSQLRefEquivalenceHarnessCatchesWrongRewritesPostgres(t *testing.T) {
	db, ctx := openSQLRefTempDB(t)
	seedSQLRef(t, ctx, db)
	scalar := single(sqlrefScalarCorpus())
	csv := single(sqlrefCSVCorpus())
	wrong := []sqlrefCase{

		{"cast param", "sqlref_t t", `t.id::text = $1`, `t.id = $1::uuid`, scalar},

		{"case-insensitive", "sqlref_t t", `t.id::text = $1`, `(t.id = (CASE WHEN $1::text ~* '` + canonicalUUIDPattern + `' THEN $1::text::uuid END))`, scalar},

		{"ne with <>", "sqlref_t t", `($1 = '' OR t.id::text <> $1)`, `($1 = '' OR t.id <> ` + UUIDOrNull("$1") + `)`, scalar},

		{"ne without null guard", "sqlref_t t", `($1 = '' OR t.id::text <> $1)`, `($1 = '' OR t.id IS DISTINCT FROM ` + UUIDOrNull("$1") + `)`, scalar},

		{"drop legacy branch", "sqlref_t t", `(t.legacy_id = $1 OR t.id::text = $1)`, UUIDEq("t.id", "$1"), scalar},

		{"csv trims", "sqlref_t t", `t.id::text = ANY(string_to_array($1, ','))`, `(t.id = ANY(ARRAY(SELECT btrim(x)::uuid FROM unnest(string_to_array($1::text, ',')) AS x WHERE btrim(x) ~ '` + canonicalUUIDPattern + `')))`, csv},
	}
	for _, c := range wrong {
		want, err := truthTable(ctx, db, c.from, c.old, c.params)
		if err != nil {
			t.Fatalf("%s old: %v", c.name, err)
		}
		got, err := truthTable(ctx, db, c.from, c.new, c.params)
		if err == nil && len(diffTables(want, got)) == 0 {
			t.Fatalf("反证失效:错误改法 %q 竟与旧写法一致,对拍语料覆盖不足", c.name)
		}
	}
}

func explainPlan(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN "+query, args...)
	if err != nil {
		t.Fatalf("explain: %v\n%s", err, query)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func TestSQLRefHelpersUseIndexesPostgres(t *testing.T) {
	db, ctx := openSQLRefTempDB(t)
	seedSQLRef(t, ctx, db)
	for _, s := range []string{`SET enable_seqscan = off`, `SET plan_cache_mode = force_generic_plan`} {
		if _, err := db.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	defer db.ExecContext(ctx, `RESET ALL`)
	type planCase struct {
		name, pred string
		args       []any
		legacy     bool
	}
	cases := []planCase{
		{"UUIDEq", UUIDEq("t.id", "$1"), []any{sqlrefA}, false},
		{"UUIDEq company_id", UUIDEq("t.company_id", "$1"), []any{sqlrefC}, false},
		{"IDOrLegacy", IDOrLegacy("t.id", "t.legacy_id", "$1"), []any{"legacy-a"}, false},
		{"IDOrLegacy code", IDOrLegacy("t.id", "t.code", "$1"), []any{sqlrefA}, false},
		{"UUIDInCSV", UUIDInCSV("t.id", "$1"), []any{sqlrefA + "," + sqlrefB}, false},
		{"UUIDInList", UUIDInList("t.id", []string{"$1", "$2"}), []any{sqlrefA, sqlrefB}, false},
		{"UUIDEqOnce", UUIDEqOnce("t.id", "(SELECT max(code) FROM sqlref_t WHERE code = $1)"), []any{sqlrefD}, false},
		{"legacy id::text (反证)", `t.id::text = $1`, []any{sqlrefA}, true},
		{"legacy OR (反证)", `(t.legacy_id = $1 OR t.id::text = $1)`, []any{"legacy-a"}, true},
		{"legacy ANY csv (反证)", `t.id::text = ANY(string_to_array($1, ','))`, []any{sqlrefA}, true},
		{"legacy IN list (反证)", `t.id::text IN ($1, $2)`, []any{sqlrefA, sqlrefB}, true},
	}
	for _, c := range cases {
		plan := explainPlan(t, ctx, db, `SELECT t.code FROM sqlref_t t WHERE `+c.pred, c.args...)
		seq := strings.Contains(plan, "Seq Scan on sqlref_t t")
		if c.legacy && !seq {
			t.Fatalf("反证失效:%s 旧写法应当顺序扫描,EXPLAIN 却是:\n%s", c.name, plan)
		}
		if !c.legacy && seq {
			t.Fatalf("%s still seq-scans:\n%s", c.name, plan)
		}
	}
}

func TestNoUUIDTextComparisonsInServices(t *testing.T) {
	allowed := map[string]string{

		"internal/services/call/recording_reclassify.go": "cs.id::text IN (",
		"internal/services/call/summary_backfill.go":     "cs.id::text IN (",
	}
	root := "../../.."
	if r := os.Getenv("JCLAW_SQLREF_LINT_ROOT"); r != "" {
		root = r
	}
	var offenders []string
	err := walkGo(root, func(rel, line string, n int) {
		if !legacyTextComparison(line) {
			return
		}
		if frag, ok := allowed[rel]; ok && strings.Contains(line, frag) {
			return
		}
		offenders = append(offenders, fmt.Sprintf("%s:%d: %s", rel, n, strings.TrimSpace(line)))
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(offenders)
	if len(offenders) > 0 {
		t.Fatalf("uuid 列转文本比较会让主键/索引失效,请改用 sqlref:\n%s", strings.Join(offenders, "\n"))
	}
}
