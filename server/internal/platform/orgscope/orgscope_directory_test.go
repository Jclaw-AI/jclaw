package orgscope

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestDirectoryReturnsOnlyEmployees(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("JCLAW_TEST_DATABASE_URL 未设置，跳过 Postgres 用例")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	ctx := context.Background()
	schema := "orgscope_directory_test"
	mustExec(t, db, ctx, `DROP SCHEMA IF EXISTS `+schema+` CASCADE`)
	mustExec(t, db, ctx, `CREATE SCHEMA `+schema)
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DROP SCHEMA IF EXISTS `+schema+` CASCADE`) })
	mustExec(t, db, ctx, `SET search_path TO `+schema)

	for _, stmt := range []string{
		`CREATE TABLE users (id text PRIMARY KEY, username text NOT NULL, display_name text DEFAULT '',
			status text DEFAULT 'active', principal_type text DEFAULT 'employee')`,
		`CREATE TABLE employee_profiles (user_id text, department_id text, position_id text,
			department text, position text, timezone text, holiday_country text DEFAULT '',
			reports_to_user_id text, active boolean)`,
		`CREATE TABLE departments (id text PRIMARY KEY, name text)`,
		`CREATE TABLE positions (id text PRIMARY KEY, name text)`,
		`CREATE TABLE user_roles (user_id text, role_id text)`,
		`CREATE TABLE roles (id text PRIMARY KEY, key text, name text)`,
		`INSERT INTO users (id, username, principal_type, status) VALUES
			('u1','kimura','employee','active'),
			('u2','newhire','employee','active'),
			('u3','min-4da72a7fd991','placeholder','active'),
			('u4','canary-platform','test','active'),
			('u5','jclaw-assistant','service','active'),
			('u6','leaver','employee','disabled')`,

		`INSERT INTO employee_profiles (user_id, active) VALUES ('u1', true), ('u6', true)`,
	} {
		mustExec(t, db, ctx, stmt)
	}

	got, err := Directory(ctx, db)
	if err != nil {
		t.Fatalf("Directory: %v", err)
	}

	if _, ok := got["kimura"]; !ok {
		t.Fatalf("真人员工必须在名册里, got=%v", keysOf(got))
	}

	if employee, ok := got["newhire"]; !ok || !employee.Active {
		t.Fatalf("缺档案的真人应可见且按在职, got=%+v ok=%v", employee, ok)
	}

	if employee, ok := got["leaver"]; !ok || employee.Active {
		t.Fatalf("停用员工应在册但非在职, got=%+v ok=%v", employee, ok)
	}

	for _, username := range []string{"min-4da72a7fd991", "canary-platform", "jclaw-assistant"} {
		if _, ok := got[username]; ok {
			t.Fatalf("非员工账号 %q 不该出现在名册里, got=%v", username, keysOf(got))
		}
	}
	if len(got) != 3 {
		t.Fatalf("名册应只剩 3 个真人(kimura/newhire/leaver), got=%v", keysOf(got))
	}
}

func mustExec(t *testing.T, db *sql.DB, ctx context.Context, stmt string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, stmt); err != nil {
		t.Fatalf("exec %q: %v", stmt, err)
	}
}

func keysOf(in map[string]Employee) []string {
	out := make([]string, 0, len(in))
	for key := range in {
		out = append(out, key)
	}
	return out
}
