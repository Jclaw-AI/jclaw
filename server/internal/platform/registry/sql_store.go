package registry

import (
	"database/sql"
	"encoding/json"
	"sort"
	"time"
)

type SQLStore struct {
	db *sql.DB
}

func NewSQLStore(db *sql.DB) *SQLStore {
	return &SQLStore{db: db}
}

func (s *SQLStore) List() []AppRecord {
	rows, err := s.db.Query(`
SELECT id, base_url, manifest, status, last_health_at, last_error
FROM apps
ORDER BY id
`)
	if err != nil {
		return nil
	}
	defer rows.Close()

	out := []AppRecord{}
	for rows.Next() {
		record, err := scanAppRecord(rows)
		if err == nil {
			out = append(out, record)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *SQLStore) Get(id string) (AppRecord, bool) {
	row := s.db.QueryRow(`
SELECT id, base_url, manifest, status, last_health_at, last_error
FROM apps
WHERE id = $1
`, id)
	record, err := scanAppRecord(row)
	return record, err == nil
}

func (s *SQLStore) Upsert(app AppRecord) error {
	body, err := json.Marshal(app.Manifest)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
INSERT INTO apps (
  id, name, type, base_url, version, description, health_path, entry_path,
  icon, manifest, status, last_health_at, last_error, updated_at
) VALUES (
  $1, $2, $3, $4, $5, $6, $7, $8,
  $9, $10::jsonb, $11, $12, $13, now()
)
ON CONFLICT (id) DO UPDATE SET
  name = EXCLUDED.name,
  type = EXCLUDED.type,
  base_url = EXCLUDED.base_url,
  version = EXCLUDED.version,
  description = EXCLUDED.description,
  health_path = EXCLUDED.health_path,
  entry_path = EXCLUDED.entry_path,
  icon = EXCLUDED.icon,
  manifest = EXCLUDED.manifest,
  status = EXCLUDED.status,
  last_health_at = EXCLUDED.last_health_at,
  last_error = EXCLUDED.last_error,
  updated_at = now()
`,
		app.ID,
		app.Manifest.Name,
		app.Manifest.Type,
		app.BaseURL,
		app.Manifest.Version,
		app.Manifest.Description,
		app.Manifest.HealthPath(),
		app.Manifest.EntryPath(),
		app.Manifest.Icon,
		string(body),
		app.Status,
		nullTime(app.LastCheckedAt),
		app.LastError,
	)
	return err
}

func (s *SQLStore) Delete(id string) error {
	_, err := s.db.Exec(`DELETE FROM apps WHERE id = $1`, id)
	return err
}

type appScanner interface {
	Scan(dest ...any) error
}

func scanAppRecord(row appScanner) (AppRecord, error) {
	var record AppRecord
	var manifestBody []byte
	var lastChecked sql.NullTime
	var lastError sql.NullString
	if err := row.Scan(&record.ID, &record.BaseURL, &manifestBody, &record.Status, &lastChecked, &lastError); err != nil {
		return AppRecord{}, err
	}
	if err := json.Unmarshal(manifestBody, &record.Manifest); err != nil {
		return AppRecord{}, err
	}
	if lastChecked.Valid {
		record.LastCheckedAt = lastChecked.Time
	}
	if lastError.Valid {
		record.LastError = lastError.String
	}
	return record, nil
}

func nullTime(value time.Time) sql.NullTime {
	if value.IsZero() {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: value, Valid: true}
}
