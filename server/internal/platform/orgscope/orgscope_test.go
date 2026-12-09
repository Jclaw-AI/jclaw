package orgscope

import (
	"context"
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

func TestDepartmentUsernamesSupportsDirectDepartmentAndTree(t *testing.T) {
	db := newOrgScopeTestDB(t)
	mustExecOrgScopeTest(t, db, `INSERT INTO users (id, username, status) VALUES
		('u1', 'manager', 'active'),
		('u2', 'direct', 'active'),
		('u3', 'child-dept', 'active'),
		('u4', 'outside', 'active'),
		('u5', 'disabled-user', 'disabled')`)
	mustExecOrgScopeTest(t, db, `INSERT INTO departments (id, name, parent_department_id) VALUES
		('d1', 'Sales', NULL),
		('d2', 'Sales East', 'd1'),
		('d3', 'Ops', NULL)`)
	mustExecOrgScopeTest(t, db, `INSERT INTO employee_profiles (user_id, department_id, active) VALUES
		('u1', 'd1', true),
		('u2', 'd1', true),
		('u3', 'd2', true),
		('u4', 'd3', true),
		('u5', 'd1', true)`)

	direct, err := DepartmentUsernames(context.Background(), db, "manager", false)
	if err != nil {
		t.Fatalf("DepartmentUsernames direct returned error: %v", err)
	}
	if got := joinUsernames(direct); got != "direct,manager" {
		t.Fatalf("direct department users = %q, want direct,manager", got)
	}
	tree, err := DepartmentUsernames(context.Background(), db, "manager", true)
	if err != nil {
		t.Fatalf("DepartmentUsernames tree returned error: %v", err)
	}
	if got := joinUsernames(tree); got != "child-dept,direct,manager" {
		t.Fatalf("department tree users = %q, want child-dept,direct,manager", got)
	}
}

func newOrgScopeTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, stmt := range []string{
		`CREATE TABLE users (id text PRIMARY KEY, username text NOT NULL, status text NOT NULL DEFAULT 'active')`,
		`CREATE TABLE departments (id text PRIMARY KEY, name text NOT NULL, parent_department_id text)`,
		`CREATE TABLE employee_profiles (user_id text NOT NULL, department_id text, active bool)`,
	} {
		mustExecOrgScopeTest(t, db, stmt)
	}
	return db
}

func mustExecOrgScopeTest(t *testing.T, db *sql.DB, stmt string) {
	t.Helper()
	if _, err := db.Exec(stmt); err != nil {
		t.Fatalf("exec %q: %v", stmt, err)
	}
}

func joinUsernames(values []string) string {
	out := ""
	for _, value := range values {
		if out != "" {
			out += ","
		}
		out += value
	}
	return out
}
