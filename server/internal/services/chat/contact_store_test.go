package chat

import (
	"context"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestSQLContactDirectoryRequiresVisibleEmployeePrincipal(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mock.ExpectQuery(regexp.QuoteMeta("JOIN employee_profiles ep ON ep.user_id = u.id") +
		`[\s\S]*WHERE u\.principal_type = 'employee'[\s\S]*AND ep\.directory_visible`).
		WillReturnRows(sqlmock.NewRows([]string{
			"username", "display_name", "email", "role", "department", "mattermost_user_id", "active", "status", "position", "role_names",
		}).AddRow("alice", "Alice", "alice@example.com", "member", "Sales", "mm-alice", true, "active", "", "{}").
			AddRow("zck-zr", "zck", "", "super_admin", "", "mm-zck", true, "active", "CTO", `{"super_admin":"超级管理员"}`))

	contacts, err := NewSQLContactDirectory(db).List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(contacts) != 2 || contacts[0].Username != "alice" || !contacts[0].Active {
		t.Fatalf("contacts = %#v", contacts)
	}

	if c := contacts[0]; c.RoleKey != "member" || c.RoleLabel != "普通员工" {
		t.Fatalf("alice display role = %q/%q", c.RoleKey, c.RoleLabel)
	}
	if c := contacts[1]; c.Role != "super_admin" || c.RoleKey != "super_admin" || c.RoleLabel != "超级管理员" || c.Position != "CTO" {
		t.Fatalf("zck-zr contact = %#v", c)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSQLContactDirectoryScopesContactsToViewerPrincipalAndTestCohort(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mock.ExpectQuery(`(?s)WITH viewer AS .*metadata->>'test_cohort'.*CROSS JOIN viewer v.*v\.principal_type = 'employee'.*u\.principal_type = 'employee'.*v\.principal_type = 'test'.*u\.principal_type = 'test'.*metadata->>'test_cohort'.*= v\.test_cohort`).
		WithArgs("zhangsan", false).
		WillReturnRows(sqlmock.NewRows([]string{
			"username", "display_name", "email", "role", "department", "mattermost_user_id", "active", "status", "position", "role_names",
		}).AddRow("zhangsan", "Zhang San", "", "member", "", "mm-zhangsan", true, "active", "", "{}").
			AddRow("lisi", "Li Si", "", "member", "", "mm-lisi", true, "active", "", "{}").
			AddRow("test", "Test", "", "member", "", "mm-test", true, "active", "", "{}"))

	contacts, err := NewSQLContactDirectory(db).ListVisibleTo(context.Background(), "zhangsan")
	if err != nil {
		t.Fatal(err)
	}
	if len(contacts) != 3 || contacts[0].Username != "lisi" || contacts[1].Username != "test" || contacts[2].Username != "zhangsan" {
		t.Fatalf("contacts = %#v", contacts)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
