package migrations

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

const createSchemaMigrationsTable = `
CREATE TABLE IF NOT EXISTS jclaw_schema_migrations (
  version integer PRIMARY KEY,
  name text NOT NULL,
  checksum text NOT NULL,
  applied_at timestamptz NOT NULL DEFAULT now()
);
`

type Result struct {
	Applied []Migration
	Skipped []Migration
}

func AppliedVersions(ctx context.Context, db *sql.DB) (map[int]bool, error) {
	records, _, err := appliedMigrationRecords(ctx, db)
	if err != nil {
		return nil, err
	}
	out := make(map[int]bool, len(records))
	for version := range records {
		out[version] = true
	}
	return out, nil
}

type appliedMigrationRecord struct {
	Name     string
	Checksum string
}

func appliedMigrationRecords(ctx context.Context, db *sql.DB) (map[int]appliedMigrationRecord, bool, error) {
	var exists bool
	if err := db.QueryRowContext(ctx,
		`SELECT to_regclass('jclaw_schema_migrations') IS NOT NULL`,
	).Scan(&exists); err != nil {
		return nil, false, fmt.Errorf("probe migration ledger: %w", err)
	}
	out := map[int]appliedMigrationRecord{}
	if !exists {
		return out, false, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT version, name, checksum FROM jclaw_schema_migrations ORDER BY version`)
	if err != nil {
		return nil, false, fmt.Errorf("read migration ledger: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var version int
		var record appliedMigrationRecord
		if err := rows.Scan(&version, &record.Name, &record.Checksum); err != nil {
			return nil, false, fmt.Errorf("scan migration ledger: %w", err)
		}
		out[version] = record
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate migration ledger: %w", err)
	}
	return out, true, nil
}

func VerifiedAppliedVersions(ctx context.Context, db *sql.DB, items []Migration) (map[int]bool, error) {
	records, _, err := appliedMigrationRecords(ctx, db)
	if err != nil {
		return nil, err
	}
	return verifiedAppliedVersions(items, records)
}

func verifiedAppliedVersions(items []Migration, records map[int]appliedMigrationRecord) (map[int]bool, error) {
	if err := verifyAppliedMigrationRecords(items, records); err != nil {
		return nil, err
	}
	out := make(map[int]bool, len(records))
	for version := range records {
		out[version] = true
	}
	return out, nil
}

func verifyAppliedMigrationRecords(items []Migration, records map[int]appliedMigrationRecord) error {
	for _, item := range items {
		record, found := records[item.Version]
		if found && record.Name != item.Name {
			return fmt.Errorf("migration version %04d is already recorded as %q, expected %q", item.Version, record.Name, item.Name)
		}
	}
	return nil
}

func Apply(ctx context.Context, db *sql.DB, items []Migration) (Result, error) {
	if err := Validate(items); err != nil {
		return Result{}, err
	}
	records, ledgerExists, err := appliedMigrationRecords(ctx, db)
	if err != nil {
		return Result{}, err
	}
	if !ledgerExists {
		if _, err := db.ExecContext(ctx, createSchemaMigrationsTable); err != nil {
			return Result{}, fmt.Errorf("initialize migration ledger: %w", err)
		}
		records, ledgerExists, err = appliedMigrationRecords(ctx, db)
		if err != nil {
			return Result{}, err
		}
		if !ledgerExists {
			return Result{}, fmt.Errorf("migration ledger is missing after initialization")
		}
	}
	applied, err := verifiedAppliedVersions(items, records)
	if err != nil {
		return Result{}, err
	}
	pending := Plan(applied, items)
	result := Result{
		Applied: make([]Migration, 0, len(pending)),
		Skipped: make([]Migration, 0, len(items)-len(pending)),
	}
	for _, item := range items {
		if applied[item.Version] {
			result.Skipped = append(result.Skipped, item)
		}
	}
	for _, item := range pending {
		if err := prepare(ctx, db, item); err != nil {
			return result, err
		}
		if err := applyOne(ctx, db, item); err != nil {
			return result, err
		}
		result.Applied = append(result.Applied, item)
	}
	return result, nil
}

func prepare(ctx context.Context, db *sql.DB, item Migration) error {
	return nil
}

func applyOne(ctx context.Context, db *sql.DB, item Migration) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.ExecContext(ctx, item.SQL); err != nil {
		return fmt.Errorf("apply migration %04d_%s: %w", item.Version, item.Name, err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO jclaw_schema_migrations (version, name, checksum, applied_at) VALUES ($1, $2, $3, $4)`,
		item.Version, item.Name, checksum(item.SQL), time.Now().UTC(),
	); err != nil {
		return fmt.Errorf("record migration %04d_%s: %w", item.Version, item.Name, err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}
