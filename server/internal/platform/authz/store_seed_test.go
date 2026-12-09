package authz

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestSeedDefaultsUsesDMLOnly(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectBegin()
	for _, permission := range Permissions() {
		mock.ExpectExec(`INSERT INTO permissions`).
			WithArgs(permission.Key, permission.Name, permission.Description, permission.Service).
			WillReturnResult(sqlmock.NewResult(0, 1))
	}
	for _, role := range Roles() {
		mock.ExpectExec(`INSERT INTO roles`).
			WithArgs(role.Key, role.Name, role.Description).
			WillReturnResult(sqlmock.NewResult(0, 1))
		for _, permission := range role.Permissions {
			mock.ExpectExec(`INSERT INTO role_permissions`).
				WithArgs(role.Key, permission).
				WillReturnResult(sqlmock.NewResult(0, 1))
		}
	}
	mock.ExpectCommit()

	if err := SeedDefaults(context.Background(), db); err != nil {
		t.Fatalf("SeedDefaults: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SeedDefaults SQL contract: %v", err)
	}
}
