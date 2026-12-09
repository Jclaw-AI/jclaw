package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const (
	skillLabelsSettingsKey = "admin.skill_labels"
	holidaysMetaKey        = "admin.holidays.meta"
)

func (s *Service) loadJSONSetting(ctx context.Context, key string) (map[string]any, bool, error) {
	if s.db == nil {
		return nil, false, nil
	}
	var body string
	err := s.db.QueryRowContext(ctx, `SELECT value::text FROM settings WHERE key = $1`, key).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	out := map[string]any{}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		return nil, true, err
	}
	return out, true, nil
}

func (s *Service) saveJSONSetting(ctx context.Context, key string, value map[string]any) error {
	if s.db == nil {
		return errors.New("database not configured")
	}
	body, _ := json.Marshal(value)
	_, err := s.db.ExecContext(ctx, `
INSERT INTO settings (key, value, updated_at)
VALUES ($1, $2::jsonb, now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, key, string(body))
	return err
}

func (s *Service) loadHolidaysFromDB(ctx context.Context) ([]map[string]any, map[string]any, bool, error) {
	if s.db == nil {
		return nil, nil, false, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT holiday_date::text, country, name, source, status, COALESCE(metadata, '{}'::jsonb)::text, COALESCE(added_at::text, ''), updated_at::text
FROM admin_holidays
ORDER BY holiday_date ASC, country ASC`)
	if err != nil {
		return nil, nil, true, err
	}
	defer rows.Close()
	holidays := []map[string]any{}
	for rows.Next() {
		var date, country, name, source, status, metadataRaw, addedAt, updatedAt string
		if err := rows.Scan(&date, &country, &name, &source, &status, &metadataRaw, &addedAt, &updatedAt); err != nil {
			return nil, nil, true, err
		}
		holiday := map[string]any{
			"date":       date,
			"country":    country,
			"name":       name,
			"source":     source,
			"status":     normalizeHolidayStatus(status, "approved"),
			"updated_at": updatedAt,
		}
		if addedAt != "" {
			holiday["added_at"] = addedAt
		}
		metadata := map[string]any{}
		if err := json.Unmarshal([]byte(metadataRaw), &metadata); err == nil {
			for key, value := range metadata {
				if _, exists := holiday[key]; !exists {
					holiday[key] = value
				}
			}
		}
		holidays = append(holidays, holiday)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, true, err
	}
	raw, _, err := s.loadJSONSetting(ctx, holidaysMetaKey)
	if err != nil {
		return nil, nil, true, err
	}
	if raw == nil {
		raw = map[string]any{}
	}
	raw["holidays"] = holidays
	return holidays, raw, true, nil
}

func (s *Service) saveHolidaysToDB(ctx context.Context, raw map[string]any, holidays []map[string]any, timestampKey string, timestamp string) error {
	if s.db == nil {
		return errors.New("database not configured")
	}
	if raw == nil {
		raw = map[string]any{}
	}
	if timestampKey != "" {
		raw[timestampKey] = timestamp
	}
	delete(raw, "holidays")
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.ExecContext(ctx, `DELETE FROM admin_holidays`); err != nil {
		return err
	}
	for _, holiday := range holidays {
		date := stringFromAny(holiday["date"])
		if !validHolidayDate(date) {
			continue
		}
		country := strings.ToUpper(strings.TrimSpace(stringFromAny(holiday["country"])))
		metadata := cloneMap(holiday)
		for _, key := range []string{"date", "country", "name", "source", "status", "added_at", "updated_at"} {
			delete(metadata, key)
		}
		metadataBody, _ := json.Marshal(metadata)
		addedAt := nullableString(holiday["added_at"])
		updatedAt := firstNonEmpty(stringFromAny(holiday["updated_at"]), timestamp, time.Now().UTC().Format(time.RFC3339))
		if _, err := tx.ExecContext(ctx, `
INSERT INTO admin_holidays (holiday_date, country, name, source, status, metadata, added_at, updated_at)
VALUES ($1::date, $2, $3, $4, $5, $6::jsonb, NULLIF($7, '')::timestamptz, $8::timestamptz)`,
			date,
			country,
			stringFromAny(holiday["name"]),
			stringFromAny(holiday["source"]),
			normalizeHolidayStatus(stringFromAny(holiday["status"]), "approved"),
			string(metadataBody),
			stringFromAny(addedAt),
			updatedAt,
		); err != nil {
			return err
		}
	}
	metaBody, _ := json.Marshal(raw)
	if _, err := tx.ExecContext(ctx, `
INSERT INTO settings (key, value, updated_at)
VALUES ($1, $2::jsonb, now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, holidaysMetaKey, string(metaBody)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}
