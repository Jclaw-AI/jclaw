package resource

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
)

func expectResourceTables(mock sqlmock.Sqlmock, missing string) {
	for _, group := range resourceRuntimeTables {
		for _, table := range group.tables {
			mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).WithArgs("public." + table).
				WillReturnRows(sqlmock.NewRows([]string{"present"}).AddRow(table != missing))
			if table == missing {
				return
			}
		}
	}
}

func TestResourceRequireRuntimeTablesPassesWhenMigrationsApplied(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	expectResourceTables(mock, "")
	if err := (&Service{db: db}).requireRuntimeTables(context.Background()); err != nil {
		t.Fatalf("requireRuntimeTables() = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestResourceRequireRuntimeTablesFailsWhenTableMissing(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	expectResourceTables(mock, "dataset_api_tokens")
	err = (&Service{db: db}).requireRuntimeTables(context.Background())
	var missing *database.MissingTablesError
	if !errors.As(err, &missing) || missing.Migration != "0042" || strings.Join(missing.Tables, ",") != "dataset_api_tokens" {
		t.Fatalf("requireRuntimeTables() = %v, want dataset_api_tokens missing (0042)", err)
	}
	if !strings.Contains(err.Error(), "jclaw-resource") {
		t.Fatalf("error should name the service: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
