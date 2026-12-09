package worker

import (
	"context"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

var remcoSubsidiaryCompany = "55555555-5555-4555-8555-555555555555"

func TestReminderCompanyPushdownPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed reminder company pushdown test")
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
	if err := platformauthz.SeedDefaults(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	cleanup := func() {
		for _, stmt := range []string{
			`DELETE FROM reminders WHERE title LIKE 'remco_%'`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'remco_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'remco_%')`,
			`DELETE FROM users WHERE username LIKE 'remco_%'`,
			`DELETE FROM departments WHERE name LIKE 'remco_%'`,
			`DELETE FROM companies WHERE code = 'remco_x'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	const xID = "55555555-5555-4555-8555-555555555555"
	exec(`INSERT INTO companies (id, code, name, kind) VALUES ($1, 'remco_x', '子公司RM', 'subsidiary')`, xID)
	exec(`INSERT INTO departments (key, name) VALUES ('remco_hq', 'remco_hq')`)
	exec(`INSERT INTO departments (key, name, company_id) VALUES ('remco_x', 'remco_x', $1)`, remcoSubsidiaryCompany)
	people := []struct{ name, dept, role string }{
		{"remco_hboss", "remco_hq", "boss"}, {"remco_hmember", "remco_hq", "member"},
		{"remco_xmember", "remco_x", "member"}, {"remco_xother", "remco_x", "member"},
	}
	for _, u := range people {
		exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ($1, $1, 'active', 'employee')`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u.name, u.dept)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}
	store := NewSQLReminderStore(db)
	when := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)

	for _, target := range []string{"remco_xmember", "remco_xother", "remco_hboss", "remco_hmember"} {
		if _, err := store.Create(ctx, ReminderRecord{Creator: "remco_hboss", Target: target, WhenISO: when, Content: "remco_给" + target}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}

	listFor := func(resolver *orgboundary.Resolver, viewer string, limit int) (newer, older []string) {
		t.Helper()
		v := orgboundary.Viewer{Username: viewer}
		company, err := resolver.VisibleCompanyUsernames(ctx, v)
		if err != nil {
			t.Fatal(err)
		}
		ids, err := resolver.VisibleCompanyIDs(ctx, v)
		if err != nil {
			t.Fatal(err)
		}
		base := ReminderFilter{Requester: viewer, Target: "all", Status: "pending", Limit: limit}
		restricted := base
		restricted.Company, restricted.CompanyIDs = company, ids
		got, err := store.List(ctx, restricted)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range got {
			if strings.HasPrefix(row.Content, "remco_") {
				newer = append(newer, row.Target)
			}
		}
		all, err := store.List(ctx, base)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range all {
			if !strings.HasPrefix(row.Content, "remco_") {
				continue
			}
			if _, ok := company[normalizeUsername(row.Target)]; company == nil || ok || normalizeUsername(row.Target) == "" {
				older = append(older, row.Target)
			}
		}
		sort.Strings(newer)
		sort.Strings(older)
		return newer, older
	}

	resolver := orgboundary.New(db)
	for _, u := range people {
		newer, older := listFor(resolver, u.name, 200)
		if strings.Join(newer, ",") != strings.Join(older, ",") {
			t.Errorf("提醒新旧口径不等 viewer=%s:新 %v 旧 %v", u.name, newer, older)
		}
	}
	if newer, _ := listFor(resolver, "remco_xmember", 200); strings.Join(newer, ",") != "remco_xmember,remco_xother" {
		t.Errorf("子公司员工只看到本公司的提醒: %v", newer)
	}
	if newer, _ := listFor(resolver, "remco_hboss", 200); len(newer) != 4 {
		t.Errorf("对照组:老板看全部: %v", newer)
	}

	if newer, _ := listFor(resolver, "remco_xmember", 1); strings.Join(newer, ",") != "remco_xother" {
		t.Errorf("limit=1 应正好一条本公司的提醒(原来是空页): %v", newer)
	}

	exec(`UPDATE employee_profiles SET department_id = (SELECT id FROM departments WHERE key = 'remco_hq'), department = 'remco_hq'
		WHERE user_id = (SELECT id FROM users WHERE username = 'remco_xmember')`)
	if newer, _ := listFor(orgboundary.New(db), "remco_xmember", 200); !containsWorkerUsername(newer, "remco_xmember") || containsWorkerUsername(newer, "remco_xother") {
		t.Errorf("调走后仍看得到自己的旧提醒、看不到原公司同事的: %v", newer)
	}
}
