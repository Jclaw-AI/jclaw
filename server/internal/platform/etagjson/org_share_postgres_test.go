package etagjson

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
)

func TestOrgDigestSharedQueryPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the org digest integration test")
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	exec(`DROP SCHEMA IF EXISTS etagjson_org_test CASCADE`)
	exec(`CREATE SCHEMA etagjson_org_test`)
	exec(`SET search_path TO etagjson_org_test`)
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS etagjson_org_test CASCADE`) })
	exec(`CREATE TABLE users (id int PRIMARY KEY, username text, updated_at timestamptz, last_login_at timestamptz)`)
	exec(`CREATE TABLE employee_profiles (user_id int, department_id int, updated_at timestamptz)`)
	for _, table := range []string{"departments", "positions", "companies", "company_settings", "user_roles", "roles", "role_permissions", "permissions", "user_permission_overrides", "company_scope_grants"} {
		exec(`CREATE TABLE ` + table + ` (id int, v text)`)
	}
	exec(`CREATE TABLE etagjson_org_biz (id int PRIMARY KEY)`)
	exec(`INSERT INTO users VALUES (1, 'alice', now(), now())`)

	InvalidateSharedVersions()
	t.Cleanup(InvalidateSharedVersions)
	q := NewVersionQuery("org_it", append([]Digest{TupleDigest("etagjson_org_biz", "")}, OrgDigests()...)...)
	v1, err := q.Scan(ctx, db)
	if err != nil || v1 == "" {
		t.Fatalf("scan: %q %v", v1, err)
	}

	exec(`UPDATE users SET last_login_at = now() + interval '1 minute', updated_at = now() + interval '1 minute'`)
	if v, _ := q.Scan(ctx, db); v != v1 {
		t.Fatalf("excluded columns changed version: %q → %q", v1, v)
	}

	exec(`UPDATE users SET username = 'alice2'`)
	v2, err := q.Scan(ctx, db)
	if err != nil || v2 == v1 {
		t.Fatalf("org change must change version: %q → %q (%v)", v1, v2, err)
	}

	enableSharedVersionCaches(t)
	v3, _ := q.Scan(ctx, db)
	exec(`INSERT INTO user_roles VALUES (1, 'x')`)
	if v, _ := q.Scan(ctx, db); v != v3 {
		t.Fatalf("within ttl version should be shared: %q → %q", v3, v)
	}
	InvalidateSharedVersions()
	if v, _ := q.Scan(ctx, db); v == v3 {
		t.Fatalf("after local-write invalidation version must reflect user_roles change")
	}
}
