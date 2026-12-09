package people

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/companysettings"
)

type companySettingSource struct {
	Value             string `json:"value"`
	SourceCompanyID   string `json:"source_company_id"`
	SourceCompanyName string `json:"source_company_name"`
	Inherited         bool   `json:"inherited"`
}

func (s *Service) handleCompanySettings(w http.ResponseWriter, r *http.Request, company companyRecord) {
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		body, ok := readEmployeeBody(w, r)
		if !ok {
			return
		}
		settings, _ := body["settings"].(map[string]any)
		if len(settings) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "settings required"})
			return
		}
		identity, _ := s.sessionIdentity(r)
		tx, err := s.db.BeginTx(r.Context(), nil)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		defer tx.Rollback()
		for key, raw := range settings {
			value, err := s.normalizeCompanySetting(r, tx, key, raw)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "key": key})
				return
			}
			if value == "" {
				_, err = tx.ExecContext(r.Context(), `DELETE FROM company_settings WHERE company_id = $1::uuid AND key = $2`, company.ID, key)
			} else {
				_, err = tx.ExecContext(r.Context(), `
INSERT INTO company_settings (company_id, key, value, updated_by, updated_at)
VALUES ($1::uuid, $2, to_jsonb($3::text), (SELECT id FROM users WHERE lower(username) = lower($4) ORDER BY username LIMIT 1), now())
ON CONFLICT (company_id, key) DO UPDATE SET value = excluded.value, updated_by = excluded.updated_by, updated_at = now()`,
					company.ID, key, value, identity.Username)
			}
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
		}
		if err := tx.Commit(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	own, effective, err := s.companySettingsOf(r, company.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "company_id": company.ID, "keys": peopleCompanySettingKeys, "own": own, "effective": effective})
}

func (s *Service) normalizeCompanySetting(r *http.Request, tx *sql.Tx, key string, raw any) (string, error) {
	value := ""
	if raw != nil {
		text, ok := raw.(string)
		if !ok {
			return "", errors.New("value must be a string or null")
		}
		value = strings.TrimSpace(text)
	}
	switch key {
	case companysettings.KeyTimezone:
		if value == "" {
			return "", nil
		}
		if !strings.Contains(value, "/") {
			return "", errors.New("timezone must be an IANA name like Asia/Tokyo")
		}
		if _, err := time.LoadLocation(value); err != nil {
			return "", errors.New("unknown timezone")
		}
		return value, nil
	case companysettings.KeyHolidayCountry:
		value = strings.ToUpper(value)
		switch value {
		case "", "CN", "JP", "TW":
			return value, nil
		}
		return "", errors.New("holiday_country must be CN, JP or TW")
	}
	return "", errors.New("unknown setting key")
}

func (s *Service) companySettingsOf(r *http.Request, companyID string) (map[string]string, map[string]companySettingSource, error) {
	rows, err := s.db.QueryContext(r.Context(), `
WITH RECURSIVE up AS (
  SELECT c.id, c.parent_id, c.name, 0 AS depth FROM companies c WHERE c.id = $1::uuid
  UNION ALL
  SELECT p.id, p.parent_id, p.name, up.depth + 1 FROM companies p JOIN up ON p.id = up.parent_id WHERE up.depth < 32
)
SELECT DISTINCT ON (s.key) s.key, btrim(s.value #>> '{}'), up.id::text, up.name, up.depth
FROM up JOIN company_settings s ON s.company_id = up.id
WHERE NULLIF(btrim(s.value #>> '{}'), '') IS NOT NULL
ORDER BY s.key, up.depth`, companyID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	own := map[string]string{}
	effective := map[string]companySettingSource{}
	for rows.Next() {
		var key, value, sourceID, sourceName string
		var depth int
		if err := rows.Scan(&key, &value, &sourceID, &sourceName, &depth); err != nil {
			return nil, nil, err
		}
		if depth == 0 {
			own[key] = value
		}
		effective[key] = companySettingSource{Value: value, SourceCompanyID: sourceID, SourceCompanyName: sourceName, Inherited: depth > 0}
	}
	return own, effective, rows.Err()
}

var peopleCompanySettingKeys = []string{companysettings.KeyTimezone, companysettings.KeyHolidayCountry}
