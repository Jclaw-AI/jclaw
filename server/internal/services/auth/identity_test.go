package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	_ "modernc.org/sqlite"
)

func TestEmployeeProfileJSONStripsStructuredIdentityFields(t *testing.T) {
	body := employeeProfileJSON(EmployeeRecord{
		"username":          "alice",
		"display_name":      "Alice",
		"department":        "Ops",
		"position":          "Lead",
		"role":              "manager",
		"reports_to":        "bob",
		"direct_reports":    []string{"charlie"},
		"can_create_tasks":  true,
		"can_assign_to_all": false,
		"receives_tasks":    true,
		"summary":           "kept",
		"profile":           map[string]any{"keywords": []string{"ops"}},
	})

	var payload map[string]any
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("unmarshal employeeProfileJSON: %v", err)
	}
	for _, key := range []string{"username", "display_name", "department", "position", "role", "reports_to", "direct_reports", "can_create_tasks", "can_assign_to_all", "receives_tasks"} {
		if _, ok := payload[key]; ok {
			t.Fatalf("%s should be stripped from profile shadow: %#v", key, payload[key])
		}
	}
	if payload["summary"] != "kept" {
		t.Fatalf("summary = %#v, want kept", payload["summary"])
	}
	profile, ok := payload["profile"].(map[string]any)
	if !ok || len(profile) == 0 {
		t.Fatalf("profile = %#v, want nested extension fields preserved", payload["profile"])
	}
}

func TestCompositeIdentityRepositoryWithDBRejectsUnknownLoginWithoutLegacyFallback(t *testing.T) {
	db := newCompositeIdentityTestDB(t)
	repo := NewCompositeIdentityRepository(NewSQLIdentityRepository(db), newLegacyIdentityRepo(t, `{
		"legacy":{"active":false,"display_name":"Legacy","role":"manager"}
	}`))

	status, err := repo.LoginStatus(context.Background(), LoginIdentity{Username: "legacy"})
	if err != nil {
		t.Fatalf("LoginStatus returned error: %v", err)
	}
	if status.Allowed || status.Inactive {
		t.Fatalf("LoginStatus = %#v, want unknown DB principal rejected without legacy fallback", status)
	}
}

func TestSQLIdentityRepositoryAllowsExplicitProvisioning(t *testing.T) {
	repo := NewSQLIdentityRepository(newCompositeIdentityTestDB(t))

	status, err := repo.LoginStatus(context.Background(), LoginIdentity{
		Username:       "new-local-user",
		AllowProvision: true,
	})
	if err != nil {
		t.Fatalf("LoginStatus returned error: %v", err)
	}
	if !status.Allowed || status.Username != "new-local-user" {
		t.Fatalf("LoginStatus = %#v, want explicitly provisioned user allowed", status)
	}
}

func TestSQLIdentityRepositoryRejectsPlaceholderWithProfile(t *testing.T) {
	db := newCompositeIdentityTestDB(t)
	if _, err := db.Exec(`INSERT INTO users (id, username, principal_type) VALUES ('u1', 'canary-platform', 'placeholder')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO employee_profiles (user_id, active, directory_visible) VALUES ('u1', true, true)`); err != nil {
		t.Fatal(err)
	}
	repo := NewSQLIdentityRepository(db)

	status, err := repo.LoginStatus(context.Background(), LoginIdentity{Username: "canary-platform"})
	if err != nil {
		t.Fatalf("LoginStatus returned error: %v", err)
	}
	if status.Allowed {
		t.Fatalf("LoginStatus = %#v, want placeholder rejected despite profile", status)
	}
}

func TestSQLIdentityRepositoryAllowsHiddenTestPrincipal(t *testing.T) {
	db := newCompositeIdentityTestDB(t)
	if _, err := db.Exec(`INSERT INTO users (id, username, principal_type) VALUES ('u1', 'canary-platform', 'test')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO employee_profiles (user_id, active, directory_visible) VALUES ('u1', true, false)`); err != nil {
		t.Fatal(err)
	}
	repo := NewSQLIdentityRepository(db)

	status, err := repo.LoginStatus(context.Background(), LoginIdentity{Username: "canary-platform"})
	if err != nil {
		t.Fatalf("LoginStatus returned error: %v", err)
	}
	if !status.Allowed || status.PrincipalType != "test" {
		t.Fatalf("LoginStatus = %#v, want hidden test principal allowed as test", status)
	}
}

func TestSQLIdentityRepositoryRecordsTestLoginWithoutDirectoryPromotion(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mock.ExpectQuery(`(?s)INSERT INTO users .* principal_type\).*VALUES .* \$8\).*principal_type = EXCLUDED\.principal_type`).
		WithArgs(
			"canary-platform",
			"",
			"canary-platform",
			"active",
			"mm-canary",
			sqlmock.AnyArg(),
			"",
			"test",
		).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("u-test"))
	mock.ExpectExec(`(?s)INSERT INTO employee_profiles .* directory_visible\).*VALUES .* \$7\).*directory_visible = CASE`).
		WithArgs(
			"u-test",
			"",
			"",
			true,
			"canary-platform",
			"{}",
			false,
		).
		WillReturnResult(sqlmock.NewResult(0, 1))

	repo := NewSQLIdentityRepository(db)
	err = repo.RecordLogin(context.Background(), MattermostUser{
		ID:       "mm-canary",
		Username: "canary-platform",
	}, LoginStatus{
		Allowed:       true,
		Username:      "canary-platform",
		PrincipalType: "test",
	})
	if err != nil {
		t.Fatalf("RecordLogin returned error: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLoginPrincipalBoundaryRejectsNonInteractiveTypes(t *testing.T) {
	for _, principalType := range []string{"placeholder", "service"} {
		if _, _, err := loginPrincipalBoundary(principalType); err == nil {
			t.Fatalf("loginPrincipalBoundary(%q) returned nil error", principalType)
		}
	}
}

func TestSQLIdentityRepositoryRejectsServicePrincipalLogin(t *testing.T) {
	db := newCompositeIdentityTestDB(t)
	if _, err := db.Exec(`INSERT INTO users (id, username, status, principal_type) VALUES ('svc1', 'jclaw-worker-report', 'active', 'service')`); err != nil {
		t.Fatal(err)
	}
	repo := NewSQLIdentityRepository(db)
	status, err := repo.LoginStatus(context.Background(), LoginIdentity{Username: "jclaw-worker-report"})
	if err != nil {
		t.Fatalf("LoginStatus returned error: %v", err)
	}
	if status.Allowed || status.PrincipalType != "service" || status.Error == "" {
		t.Fatalf("service login status=%#v, want explicit interactive login denial", status)
	}
}

func TestSQLIdentityRepositoryRefusesDeniedRecordLogin(t *testing.T) {
	db := newCompositeIdentityTestDB(t)
	repo := NewSQLIdentityRepository(db)

	err := repo.RecordLogin(context.Background(), MattermostUser{Username: "canary-platform"}, LoginStatus{Allowed: false})
	if err == nil {
		t.Fatal("RecordLogin returned nil for denied login")
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("users count = %d, want 0", count)
	}
}

func TestCompositeIdentityRepositoryWithDBDoesNotFallbackSessionInfoToEmployeesFile(t *testing.T) {
	db := newCompositeIdentityTestDB(t)
	repo := NewCompositeIdentityRepository(NewSQLIdentityRepository(db), newLegacyIdentityRepo(t, `{
		"legacy":{"active":true,"display_name":"Legacy","department":"Sales","role":"manager","direct_reports":["bob"]}
	}`))

	info, err := repo.SessionInfo(context.Background(), SessionPayload{Username: "legacy", Roles: "system_user manager"})
	if err != nil {
		t.Fatalf("SessionInfo returned error: %v", err)
	}
	if info.Department != "" {
		t.Fatalf("Department = %q, want DB-backed session to ignore employees file fallback", info.Department)
	}
	if info.TaskRole != "member" {
		t.Fatalf("TaskRole = %q, want default member without legacy file fallback", info.TaskRole)
	}
	if len(info.DirectReports) != 0 {
		t.Fatalf("DirectReports = %#v, want empty without DB org data", info.DirectReports)
	}
}

func newCompositeIdentityTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, stmt := range []string{
		`CREATE TABLE users (
			id text PRIMARY KEY,
			username text NOT NULL,
			email text,
			display_name text NOT NULL DEFAULT '',
			status text NOT NULL DEFAULT 'active',
			mattermost_user_id text,
			principal_type text NOT NULL DEFAULT 'placeholder'
		)`,
		`CREATE TABLE employee_profiles (
			user_id text NOT NULL,
			active bool NOT NULL DEFAULT true,
			department text NOT NULL DEFAULT '',
			position text NOT NULL DEFAULT '',
			mattermost_username text NOT NULL DEFAULT '',
			directory_visible bool NOT NULL DEFAULT true
		)`,
		`CREATE TABLE roles (id text PRIMARY KEY, key text NOT NULL)`,
		`CREATE TABLE user_roles (user_id text NOT NULL, role_id text NOT NULL)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}
	return db
}

func newLegacyIdentityRepo(t *testing.T, body string) *EmployeeFileRepository {
	t.Helper()
	path := filepath.Join(t.TempDir(), "employees.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write employees file: %v", err)
	}
	return NewEmployeeFileRepository(path)
}
