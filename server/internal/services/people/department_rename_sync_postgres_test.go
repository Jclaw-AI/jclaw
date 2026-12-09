package people

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestDepartmentRenameSyncsEmployeeTextPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed department rename test")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.Config{Driver: "pgx", URL: url, MaxOpenConns: 4, MaxIdleConns: 2, PingTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	items, err := migrations.List()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Apply(ctx, db, items); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	cleanup := func() {
		for _, stmt := range []string{
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'renametest_%')`,
			`DELETE FROM users WHERE username LIKE 'renametest_%'`,
			`DELETE FROM departments WHERE key LIKE 'renametest_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	defer cleanup()
	exec(`INSERT INTO departments (key, name) VALUES ('renametest_sales', 'renametest 营业二部'), ('renametest_other', 'renametest 其他')`)
	for _, u := range []struct{ name, dept string }{{"renametest_a", "renametest_sales"}, {"renametest_b", "renametest_sales"}, {"renametest_c", "renametest_other"}} {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active)
			SELECT u.id, d.id, d.name, true FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u.name, u.dept)
	}
	texts := func() map[string]string {
		t.Helper()
		rows, err := db.QueryContext(ctx, `SELECT u.username, ep.department FROM employee_profiles ep JOIN users u ON u.id = ep.user_id WHERE u.username LIKE 'renametest_%'`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var name, dept string
			if err := rows.Scan(&name, &dept); err != nil {
				t.Fatal(err)
			}
			out[name] = dept
		}
		return out
	}
	store := NewSQLOrgStore(db)
	guard := DepartmentCompanyGuard{ViewAll: true}

	sort := 3
	if _, ok, err := store.UpdateDepartment(ctx, "renametest_sales", DepartmentPatchInput{SortOrder: &sort, Guard: guard}); err != nil || !ok {
		t.Fatalf("update sort: ok=%v err=%v", ok, err)
	}
	if got := texts()["renametest_a"]; got != "renametest 营业二部" {
		t.Fatalf("non-rename update touched text: %q", got)
	}

	name := "renametest 营业部"
	if _, ok, err := store.UpdateDepartment(ctx, "renametest_sales", DepartmentPatchInput{Name: &name, Guard: guard}); err != nil || !ok {
		t.Fatalf("rename: ok=%v err=%v", ok, err)
	}
	got := texts()
	if got["renametest_a"] != name || got["renametest_b"] != name {
		t.Fatalf("rename did not sync employee text: %v", got)
	}
	if got["renametest_c"] != "renametest 其他" {
		t.Fatalf("rename touched another department's employee: %v", got)
	}
}
