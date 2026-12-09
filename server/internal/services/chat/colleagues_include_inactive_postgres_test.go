package chat

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
)

func TestListVisibleToIncludingInactivePostgres(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if databaseURL == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the include_inactive contact test")
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	for _, stmt := range []string{
		`DROP SCHEMA IF EXISTS colleagues_inactive CASCADE`,
		`CREATE SCHEMA colleagues_inactive`,
		`SET search_path TO colleagues_inactive`,
		`CREATE TABLE users (id int PRIMARY KEY, username text, display_name text, email text, mattermost_user_id text, status text, principal_type text, metadata jsonb)`,
		`CREATE TABLE employee_profiles (user_id int, department text, department_id int, position text, position_id int, active boolean, directory_visible boolean)`,
		`CREATE TABLE departments (id int, name text)`,
		`CREATE TABLE positions (id int, name text)`,
		`CREATE TABLE roles (id int, key text, name text)`,
		`CREATE TABLE user_roles (user_id int, role_id int)`,
		`INSERT INTO users VALUES
			(1, 'viewer', 'Viewer', '', '', 'active', 'employee', '{}'),
			(2, 'here', 'Here', '', '', 'active', 'employee', '{}'),
			(3, 'han', '何伟', '', '', 'disabled', 'employee', '{}'),
			(4, 'gone', 'Gone', '', '', 'active', 'employee', '{}'),
			(5, 'hidden', 'Hidden', '', '', 'disabled', 'employee', '{}'),
			(6, 'qa1', 'QA', '', '', 'disabled', 'test', '{"test_cohort":"qa"}'),
			(7, 'off', 'Off', '', '', 'disabled', 'employee', '{}')`,
		`INSERT INTO employee_profiles VALUES
			(1, '', NULL, '', NULL, true, true),
			(2, '', NULL, '', NULL, true, true),
			(3, '', NULL, '', NULL, false, true),
			(4, '', NULL, '', NULL, false, true),
			(5, '', NULL, '', NULL, false, false),
			(6, '', NULL, '', NULL, false, false),
			(7, '', NULL, '', NULL, false, true)`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS colleagues_inactive CASCADE`)
	})

	dir := NewSQLContactDirectory(db)
	names := func(list []ContactRecord) string {
		out := []string{}
		for _, c := range list {
			state := "on"
			if !c.Active {
				state = "off"
			}
			out = append(out, c.Username+":"+state)
		}
		return strings.Join(out, ",")
	}
	active, err := dir.listVisibleToSQL(ctx, "viewer", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(active); got != "here:on,viewer:on" {
		t.Fatalf("默认只列在职: %s", got)
	}
	all, err := dir.ListVisibleToIncludingInactive(ctx, "viewer")
	if err != nil {
		t.Fatal(err)
	}

	if got := names(all); got != "gone:off,han:off,here:on,off:off,viewer:on" {
		t.Fatalf("include_inactive 结果不对: %s", got)
	}

	if none, err := dir.ListVisibleToIncludingInactive(ctx, "han"); err != nil || len(none) != 0 {
		t.Fatalf("停用查看人应拿不到名录: %v %v", names(none), err)
	}
}
