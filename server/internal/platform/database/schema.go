package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

type MissingTablesError struct {
	Tables    []string
	Migration string
}

func (e *MissingTablesError) Error() string {
	return fmt.Sprintf("required tables missing: %s (created by migration %s; run migrate before starting this service)",
		strings.Join(e.Tables, ", "), e.Migration)
}

func MissingTables(ctx context.Context, db *sql.DB, tables ...string) ([]string, error) {
	if db == nil {
		return nil, errors.New("database unavailable")
	}
	var missing []string
	for _, table := range tables {
		var present bool
		if err := db.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL`, qualifyTable(table)).Scan(&present); err != nil {
			return nil, fmt.Errorf("probe table %s: %w", table, err)
		}
		if !present {
			missing = append(missing, table)
		}
	}
	return missing, nil
}

func RequireTables(ctx context.Context, db *sql.DB, migration string, tables ...string) error {
	missing, err := MissingTables(ctx, db, tables...)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return &MissingTablesError{Tables: missing, Migration: migration}
	}
	return nil
}

func qualifyTable(table string) string {
	table = strings.TrimSpace(table)
	if strings.Contains(table, ".") {
		return table
	}
	return "public." + table
}
