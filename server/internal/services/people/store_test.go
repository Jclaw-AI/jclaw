package people

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestFileEmployeeStoreListVisibleToScopesTestCohorts(t *testing.T) {
	store := NewFileEmployeeStore(writePeopleStoreFixture(t, `{
		"alice":{"username":"alice","principal_type":"employee","active":true},
		"qa-one":{"username":"qa-one","principal_type":"test","test_cohort":"manual-qa","active":true},
		"qa-two":{"username":"qa-two","principal_type":"test","metadata":{"test_cohort":"manual-qa"},"active":true},
		"qa-other":{"username":"qa-other","principal_type":"test","test_cohort":"other","active":true},
		"qa-unscoped":{"username":"qa-unscoped","principal_type":"test","active":true}
	}`))

	employeeView, err := store.ListVisibleTo(context.Background(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(employeeView) != 1 || employeeView["alice"] == nil {
		t.Fatalf("employee view=%v, want only employee principals", sortedEmployeeKeys(employeeView))
	}
	testView, err := store.ListVisibleTo(context.Background(), "qa-one")
	if err != nil {
		t.Fatal(err)
	}
	if len(testView) != 2 || testView["qa-one"] == nil || testView["qa-two"] == nil {
		t.Fatalf("test cohort view=%v, want only manual-qa", sortedEmployeeKeys(testView))
	}
	unscoped, err := store.ListVisibleTo(context.Background(), "qa-unscoped")
	if err != nil {
		t.Fatal(err)
	}
	if len(unscoped) != 0 {
		t.Fatalf("unscoped test view=%v, want fail-closed empty", sortedEmployeeKeys(unscoped))
	}
}

func TestSQLRosterUpsertPreservesExistingTestPrincipalBoundary(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := NewSQLEmployeeStore(db)

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)INSERT INTO users .*ON CONFLICT .*principal_type = CASE.*users\.principal_type = 'test'.*THEN 'test'.*EXCLUDED\.metadata - 'test_cohort'`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "mattermost_user_id"}).AddRow("11111111-1111-4111-8111-111111111111", ""))
	mock.ExpectExec(`(?s)INSERT INTO employee_profiles .*ON CONFLICT .*EXCLUDED\.profile - ARRAY\['is_test_account', 'test_cohort'\]::text\[\].*directory_visible = CASE.*principal_type = 'test'.*THEN false`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM user_roles WHERE user_id = \$1::uuid\)`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectExec(`(?s)INSERT INTO user_roles .*WHERE key = \$2`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err = store.upsert(context.Background(), "qa-one", EmployeeRecord{
		"username":          "qa-one",
		"display_name":      "QA One",
		"active":            true,
		"directory_visible": true,
		"test_cohort":       "malicious-overwrite",
		"is_test_account":   false,
		"role":              "member",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSQLUpsertLifecycleWritesMMDeactivationJobInSameTx(t *testing.T) {
	record := func(active bool) EmployeeRecord {
		return EmployeeRecord{"username": "alice", "display_name": "Alice", "active": active, "mm_user_id": "mm-alice", "role": "member"}
	}
	expectCore := func(mock sqlmock.Sqlmock, status string) {
		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)INSERT INTO users .*RETURNING id, COALESCE\(mattermost_user_id, ''\)`).
			WithArgs("alice", "", "Alice", status, "mm-alice", sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id", "mattermost_user_id"}).AddRow("11111111-1111-4111-8111-111111111111", "mm-alice"))
		mock.ExpectExec(`(?s)INSERT INTO employee_profiles`).WillReturnResult(sqlmock.NewResult(0, 1))

		mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM user_roles WHERE user_id = \$1::uuid\)`).
			WithArgs("11111111-1111-4111-8111-111111111111").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	}
	run := func(t *testing.T, setup func(sqlmock.Sqlmock), active bool, intent employeeLifecycleIntent, wantErr bool) {
		t.Helper()
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		setup(mock)
		err = NewSQLEmployeeStore(db).upsertWithLifecycle(context.Background(), "alice", record(active), intent)
		if (err != nil) != wantErr {
			t.Fatalf("err=%v wantErr=%t", err, wantErr)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("offboard enqueues before commit", func(t *testing.T) {
		run(t, func(mock sqlmock.Sqlmock) {
			expectCore(mock, "disabled")
			mock.ExpectExec(`(?s)INSERT INTO employee_mm_deactivation_jobs .*ON CONFLICT \(user_id\) DO UPDATE SET.*attempts = 0`).
				WithArgs("11111111-1111-4111-8111-111111111111", "alice", "mm-alice").
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
		}, false, lifecycleOffboard, false)
	})
	t.Run("enqueue failure rolls back offboard", func(t *testing.T) {
		run(t, func(mock sqlmock.Sqlmock) {
			expectCore(mock, "disabled")
			mock.ExpectExec(`INSERT INTO employee_mm_deactivation_jobs`).WillReturnError(errors.New("queue down"))
			mock.ExpectRollback()
		}, false, lifecycleOffboard, true)
	})
	t.Run("reactivate cancels pending job", func(t *testing.T) {
		run(t, func(mock sqlmock.Sqlmock) {
			expectCore(mock, "active")
			mock.ExpectExec(`(?s)UPDATE employee_mm_deactivation_jobs\s+SET state = 'cancelled'.*state IN \('pending', 'processing', 'failed'\)`).
				WithArgs("11111111-1111-4111-8111-111111111111").
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
		}, true, lifecycleReactivate, false)
	})
	t.Run("plain update leaves queue alone", func(t *testing.T) {
		run(t, func(mock sqlmock.Sqlmock) {
			expectCore(mock, "disabled")
			mock.ExpectCommit()
		}, false, lifecycleNone, false)
	})
	if got := employeeLifecycleIntentFromPatch(EmployeeRecord{"display_name": "x"}); got != lifecycleNone {
		t.Errorf("no active key: %v", got)
	}
	if got := employeeLifecycleIntentFromPatch(EmployeeRecord{"active": false}); got != lifecycleOffboard {
		t.Errorf("active=false: %v", got)
	}
	if got := employeeLifecycleIntentFromPatch(EmployeeRecord{"active": "true"}); got != lifecycleReactivate {
		t.Errorf("active=\"true\": %v", got)
	}
}

func writePeopleStoreFixture(t *testing.T, body string) string {
	t.Helper()
	path := t.TempDir() + "/employees.json"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func sortedEmployeeKeys(records map[string]EmployeeRecord) []string {
	keys := make([]string, 0, len(records))
	for key := range records {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func TestScanEmployeeRowClearsStaleReportsToWhenSQLValueMissing(t *testing.T) {
	record, err := scanEmployeeRow(stubEmployeeRowScanner{values: []any{
		"bob",
		"bob@example.com",
		"Bob",
		"active",
		"mm-bob",
		"dept-1",
		"ops",
		"Ops",
		"pos-1",
		"member",
		"member",
		"Asia/Shanghai",
		"CN",
		true,
		"bob",
		"",
		`[]`,
		`{"reports_to":"alice"}`,
		"",
		`{}`,
	}})
	if err != nil {
		t.Fatalf("scanEmployeeRow() error = %v", err)
	}
	if got := record.stringValue("reports_to"); got != "" {
		t.Fatalf("reports_to = %q, want empty", got)
	}
	if _, ok := record["reports_to"]; ok {
		t.Fatalf("reports_to key should be removed when SQL value is empty: %#v", record["reports_to"])
	}
}

func TestScanEmployeeRowUsesNormalizedReportsToFromSQL(t *testing.T) {
	record, err := scanEmployeeRow(stubEmployeeRowScanner{values: []any{
		"bob",
		"bob@example.com",
		"Bob",
		"active",
		"mm-bob",
		"dept-1",
		"ops",
		"Ops",
		"pos-1",
		"member",
		"member",
		"Asia/Shanghai",
		"CN",
		true,
		"bob",
		"charlie",
		`[]`,
		`{"reports_to":"alice"}`,
		"",
		`{}`,
	}})
	if err != nil {
		t.Fatalf("scanEmployeeRow() error = %v", err)
	}
	if got := record.stringValue("reports_to"); got != "charlie" {
		t.Fatalf("reports_to = %q, want charlie", got)
	}
}

func TestScanEmployeeRowUsesRBACRoleInsteadOfProfileShadow(t *testing.T) {
	record, err := scanEmployeeRow(stubEmployeeRowScanner{values: []any{
		"bob",
		"bob@example.com",
		"Bob",
		"active",
		"mm-bob",
		"dept-1",
		"ops",
		"Ops",
		"",
		"",
		"",
		"Asia/Shanghai",
		"CN",
		true,
		"bob",
		"",
		`[]`,
		`{"role":"member","can_create_tasks":true,"direct_reports":["alice"]}`,
		"manager",
		`{"manager":"部长"}`,
	}})
	if err != nil {
		t.Fatalf("scanEmployeeRow() error = %v", err)
	}
	if got := record.stringValue("role"); got != "manager" {
		t.Fatalf("role = %q, want manager", got)
	}

	if got := record.stringValue("role_key") + "/" + record.stringValue("role_label"); got != "manager/部长" {
		t.Fatalf("display role = %q, want manager/部长", got)
	}
	if _, ok := record["can_create_tasks"]; ok {
		t.Fatalf("can_create_tasks should be cleared from SQL shadow payload: %#v", record["can_create_tasks"])
	}
	if _, ok := record["direct_reports"]; ok {
		t.Fatalf("direct_reports should be cleared from SQL shadow payload: %#v", record["direct_reports"])
	}
}

func TestScanEmployeeRowExposesFormalOrgRefs(t *testing.T) {
	record, err := scanEmployeeRow(stubEmployeeRowScanner{values: []any{
		"bob",
		"bob@example.com",
		"Bob",
		"active",
		"mm-bob",
		"dept-1",
		"ops",
		"Ops",
		"pos-9",
		"supervisor",
		"Supervisor",
		"Asia/Shanghai",
		"CN",
		true,
		"bob",
		"",
		`[]`,
		`{}`,
		"member",
		`{}`,
	}})
	if err != nil {
		t.Fatalf("scanEmployeeRow() error = %v", err)
	}
	if record.stringValue("department_id") != "dept-1" || record.stringValue("department_key") != "ops" {
		t.Fatalf("department refs = %q/%q, want dept-1/ops", record.stringValue("department_id"), record.stringValue("department_key"))
	}
	if record.stringValue("position_id") != "pos-9" || record.stringValue("position_key") != "supervisor" {
		t.Fatalf("position refs = %q/%q, want pos-9/supervisor", record.stringValue("position_id"), record.stringValue("position_key"))
	}
}

func TestNormalizeEmployeeRecordForViewDerivesTaskFlagsFromRole(t *testing.T) {
	record := normalizeEmployeeRecordForView(EmployeeRecord{"role": "ceo"})
	if got := record.stringValue("role"); got != "ceo" {
		t.Fatalf("role = %q, want ceo", got)
	}
	if record["can_create_tasks"] != true || record["can_assign_to_all"] != true || record["receives_tasks"] != true {
		t.Fatalf("derived task flags = %#v", record)
	}
}

func TestApplyEmployeePatchClearsFormalRefsWhenNamesChange(t *testing.T) {
	record := EmployeeRecord{
		"department":     "Ops",
		"department_id":  "dept-1",
		"department_key": "ops",
		"position":       "Supervisor",
		"position_id":    "pos-1",
		"position_key":   "supervisor",
	}
	applyEmployeePatch(record, EmployeeRecord{
		"department": "Sales",
		"position":   "Lead",
	})
	if _, ok := record["department_id"]; ok {
		t.Fatalf("department_id should be cleared when patch changes department by name: %#v", record["department_id"])
	}
	if _, ok := record["department_key"]; ok {
		t.Fatalf("department_key should be cleared when patch changes department by name: %#v", record["department_key"])
	}
	if _, ok := record["position_id"]; ok {
		t.Fatalf("position_id should be cleared when patch changes position by name: %#v", record["position_id"])
	}
	if _, ok := record["position_key"]; ok {
		t.Fatalf("position_key should be cleared when patch changes position by name: %#v", record["position_key"])
	}
}

func TestEmployeeSQLShadowRecordRemovesStructuredFields(t *testing.T) {
	record := employeeSQLShadowRecord(EmployeeRecord{
		"username":          "alice",
		"display_name":      "Alice",
		"department":        "Ops",
		"department_id":     "dept-1",
		"department_key":    "ops",
		"role":              "manager",
		"reports_to":        "bob",
		"position_id":       "pos-1",
		"position_key":      "lead",
		"can_create_tasks":  true,
		"can_assign_to_all": false,
		"receives_tasks":    true,
		"skills":            []string{"go"},
		"profile":           map[string]any{"summary": "steady"},
		"summary":           "top level summary",
	})
	for _, key := range []string{"username", "display_name", "department", "department_id", "department_key", "role", "reports_to", "position_id", "position_key", "can_create_tasks", "can_assign_to_all", "receives_tasks"} {
		if _, ok := record[key]; ok {
			t.Fatalf("%s should be removed from SQL shadow record: %#v", key, record[key])
		}
	}
	if got := record.stringSlice("skills"); len(got) != 1 || got[0] != "go" {
		t.Fatalf("skills = %#v, want preserved extension field", got)
	}
	profile := mapFromAny(record["profile"])
	if fmt.Sprint(profile["summary"]) != "steady" {
		t.Fatalf("profile = %#v, want preserved nested profile", profile)
	}
	if record.stringValue("summary") != "top level summary" {
		t.Fatalf("summary = %q, want preserved extension summary", record.stringValue("summary"))
	}
}

type stubEmployeeRowScanner struct {
	values []any
}

func (s stubEmployeeRowScanner) Scan(dest ...any) error {
	if len(dest) != len(s.values) {
		return fmt.Errorf("scan dest len = %d, want %d", len(dest), len(s.values))
	}
	for idx, target := range dest {
		switch typed := target.(type) {
		case *string:
			value, ok := s.values[idx].(string)
			if !ok {
				return fmt.Errorf("value %d type = %T, want string", idx, s.values[idx])
			}
			*typed = value
		case *bool:
			value, ok := s.values[idx].(bool)
			if !ok {
				return fmt.Errorf("value %d type = %T, want bool", idx, s.values[idx])
			}
			*typed = value
		default:
			return fmt.Errorf("unsupported scan target %T", target)
		}
	}
	return nil
}

func TestScanEmployeeRowSuperAdminDisplayRoleFallsBackToCatalog(t *testing.T) {
	record, err := scanEmployeeRow(stubEmployeeRowScanner{values: []any{
		"zck-zr", "", "zck", "active", "", "", "", "", "", "", "", "Asia/Tokyo", "", true, "zck-zr", "", `[]`, `{}`,
		"super_admin system_user",
		`{"super_admin":""}`,
	}})
	if err != nil {
		t.Fatalf("scanEmployeeRow() error = %v", err)
	}
	if got := record.stringValue("role_key") + "/" + record.stringValue("role_label"); got != "super_admin/超级管理员" {
		t.Fatalf("display role = %q, want super_admin/超级管理员", got)
	}
}
