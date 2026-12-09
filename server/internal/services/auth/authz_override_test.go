package auth

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestReplaceSQLAuthzUserPermissionOverridesUsesMigratedTableWithoutDDL(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT u\.id::text`).
		WithArgs("tanaka").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("user-tanaka"))
	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM permissions WHERE key = \$1\)`).
		WithArgs("admin.system.write").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectExec(`DELETE FROM user_permission_overrides`).
		WithArgs("user-tanaka").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`INSERT INTO user_permission_overrides`).
		WithArgs("user-tanaka", "admin.system.write", "grant", "").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	svc := &Service{db: db}
	found, err := svc.replaceSQLAuthzUserPermissionOverrides(
		context.Background(),
		"tanaka",
		[]string{"admin.system.write"},
		nil,
		"",
	)
	if err != nil {
		t.Fatalf("replace permission overrides: %v", err)
	}
	if !found {
		t.Fatal("expected employee to be found")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
