package database

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestRequireTablesPassesWhenAllPresent(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, arg := range []string{"public.surveys", "other.things"} {
		mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).WithArgs(arg).
			WillReturnRows(sqlmock.NewRows([]string{"present"}).AddRow(true))
	}
	if err := RequireTables(context.Background(), db, "0283", "surveys", "other.things"); err != nil {
		t.Fatalf("RequireTables() = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRequireTablesNamesEveryMissingTable(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, row := range []struct {
		table   string
		present bool
	}{{"a", false}, {"b", true}, {"c", false}} {
		mock.ExpectQuery(`SELECT to_regclass`).WithArgs("public." + row.table).
			WillReturnRows(sqlmock.NewRows([]string{"present"}).AddRow(row.present))
	}
	err = RequireTables(context.Background(), db, "0999", "a", "b", "c")
	var missing *MissingTablesError
	if !errors.As(err, &missing) || strings.Join(missing.Tables, ",") != "a,c" {
		t.Fatalf("RequireTables() = %v, want a,c missing", err)
	}
	if msg := err.Error(); !strings.Contains(msg, "a, c") || !strings.Contains(msg, "migration 0999") || !strings.Contains(msg, "run migrate") {
		t.Fatalf("error message not actionable: %s", msg)
	}
}

func TestRequireTablesSurfacesProbeFailure(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery(`SELECT to_regclass`).WillReturnError(errors.New("connection refused"))
	err = RequireTables(context.Background(), db, "0283", "surveys")
	var missing *MissingTablesError
	if err == nil || errors.As(err, &missing) || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("probe failure must not look like missing tables or success: %v", err)
	}
	if err := RequireTables(context.Background(), nil, "0283", "surveys"); err == nil {
		t.Fatal("nil db must be an error")
	}
}

func TestServicesDoNotRunSchemaDDLAtRuntime(t *testing.T) {
	allowed := map[string]string{

		"internal/services/resource/file_service.go": "separate file-service database",
	}
	ddl := regexp.MustCompile(`(?i)\b(CREATE\s+(UNIQUE\s+)?(TABLE|INDEX)|ALTER\s+TABLE)\b`)
	root := filepath.Join("..", "..", "services")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		rel := filepath.ToSlash(filepath.Join("internal", "services", strings.TrimPrefix(path, root+string(filepath.Separator))))
		if _, ok := allowed[rel]; ok {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(body), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			if ddl.MatchString(line) {
				t.Errorf("%s:%d runs schema DDL at runtime; move it to a migration and use database.RequireTables", rel, i+1)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
