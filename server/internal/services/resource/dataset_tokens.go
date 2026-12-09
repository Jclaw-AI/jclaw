package resource

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"
	"net/http"
	"strings"
	"sync"
	"time"
)

type DatasetToken struct {
	ID         string     `json:"id"`
	ResourceID string     `json:"-"`
	Hash       string     `json:"-"`
	Suffix     string     `json:"suffix"`
	Mode       string     `json:"mode"`
	Label      string     `json:"label"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

func newDatasetTokenPlaintext() string {
	buf := make([]byte, 24)
	_, _ = rand.Read(buf)
	return "dst_" + hex.EncodeToString(buf)
}

func hashDatasetToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

var (
	memTokensMu sync.Mutex
	memTokens   = map[string]*DatasetToken{}
)

func (s *Service) createDatasetToken(ctx context.Context, resourceID, mode, label, createdBy string) (DatasetToken, string, error) {
	plaintext := newDatasetTokenPlaintext()
	token := DatasetToken{
		ID:         "dstk-" + strings.ReplaceAll(time.Now().UTC().Format("20060102-150405.000000000"), ".", "-"),
		ResourceID: resourceID,
		Hash:       hashDatasetToken(plaintext),
		Suffix:     plaintext[len(plaintext)-4:],
		Mode:       mode,
		Label:      label,
		CreatedBy:  createdBy,
		CreatedAt:  time.Now().UTC(),
	}
	if s.db == nil {
		memTokensMu.Lock()
		memTokens[token.Hash] = &token
		memTokensMu.Unlock()
		return token, plaintext, nil
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO dataset_api_tokens (id, resource_id, token_hash, suffix, mode, label, created_by, created_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		token.ID, token.ResourceID, token.Hash, token.Suffix, token.Mode, token.Label, token.CreatedBy, token.CreatedAt)
	if err != nil {
		return DatasetToken{}, "", err
	}
	return token, plaintext, nil
}

func (s *Service) listDatasetTokens(ctx context.Context, resourceID string) ([]DatasetToken, error) {
	if s.db == nil {
		memTokensMu.Lock()
		defer memTokensMu.Unlock()
		out := []DatasetToken{}
		for _, t := range memTokens {
			if t.ResourceID == resourceID {
				out = append(out, *t)
			}
		}
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, resource_id, token_hash, suffix, mode, label, created_by, created_at, last_used_at
FROM dataset_api_tokens WHERE resource_id = $1 AND revoked_at IS NULL ORDER BY created_at DESC`, resourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DatasetToken{}
	for rows.Next() {
		var t DatasetToken
		var lastUsed sql.NullTime
		if err := rows.Scan(&t.ID, &t.ResourceID, &t.Hash, &t.Suffix, &t.Mode, &t.Label, &t.CreatedBy, &t.CreatedAt, &lastUsed); err != nil {
			return nil, err
		}
		if lastUsed.Valid {
			at := lastUsed.Time
			t.LastUsedAt = &at
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Service) revokeDatasetToken(ctx context.Context, resourceID, tokenID string) (bool, error) {
	if s.db == nil {
		memTokensMu.Lock()
		defer memTokensMu.Unlock()
		for h, t := range memTokens {
			if t.ID == tokenID && t.ResourceID == resourceID {
				delete(memTokens, h)
				return true, nil
			}
		}
		return false, nil
	}
	res, err := s.db.ExecContext(ctx, `
UPDATE dataset_api_tokens SET revoked_at = now()
WHERE id = $1 AND resource_id = $2 AND revoked_at IS NULL`, tokenID, resourceID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Service) findDatasetToken(ctx context.Context, plaintext string) (DatasetToken, bool) {
	hash := hashDatasetToken(plaintext)
	if s.db == nil {
		memTokensMu.Lock()
		defer memTokensMu.Unlock()
		for h, t := range memTokens {
			if subtle.ConstantTimeCompare([]byte(h), []byte(hash)) == 1 {
				return *t, true
			}
		}
		return DatasetToken{}, false
	}
	var t DatasetToken
	err := s.db.QueryRowContext(ctx, `
SELECT id, resource_id, token_hash, suffix, mode, label, created_by, created_at
FROM dataset_api_tokens WHERE token_hash = $1 AND revoked_at IS NULL`, hash).Scan(
		&t.ID, &t.ResourceID, &t.Hash, &t.Suffix, &t.Mode, &t.Label, &t.CreatedBy, &t.CreatedAt)
	if err != nil {
		return DatasetToken{}, false
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE dataset_api_tokens SET last_used_at = now() WHERE id = $1`, t.ID)
	return t, true
}

func (s *Service) revokeAllDatasetTokens(ctx context.Context, resourceID string) error {
	if s.db == nil {
		memTokensMu.Lock()
		defer memTokensMu.Unlock()
		for h, t := range memTokens {
			if t.ResourceID == resourceID {
				delete(memTokens, h)
			}
		}
		return nil
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE dataset_api_tokens SET revoked_at = now() WHERE resource_id = $1 AND revoked_at IS NULL`, resourceID)
	return err
}

func (s *Service) deleteDatasetTx(ctx context.Context, id string) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM resource_table_rows WHERE resource_id = $1`, id)
	if err != nil {
		return 0, fmt.Errorf("清行失败: %w", err)
	}
	purged, _ := res.RowsAffected()
	if _, err := tx.ExecContext(ctx,
		`UPDATE dataset_api_tokens SET revoked_at = now() WHERE resource_id = $1 AND revoked_at IS NULL`, id); err != nil {
		return 0, fmt.Errorf("吊销 token 失败: %w", err)
	}

	delRes, err := tx.ExecContext(ctx,
		`UPDATE resources SET deleted_at = now(), updated_at = now() WHERE deleted_at IS NULL AND (`+sqlref.IDOrLegacy("id", "legacy_id", "$1")+`)`, id)
	if err != nil {
		return 0, fmt.Errorf("删除资源失败: %w", err)
	}
	if n, _ := delRes.RowsAffected(); n == 0 {
		return 0, errors.New("resource not found")
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(purged), nil
}

func (s *Service) handleDatasetTokens(w http.ResponseWriter, r *http.Request, record ResourceRecord, principal resourcePrincipal, parts []string) {
	if !isRowStorageDataset(record) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "not a dataset"})
		return
	}
	resolver := s.newResolver(r.Context())
	if !s.canEditDatasetRows(r, resolver, record, principal) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "editors only"})
		return
	}
	switch {
	case len(parts) == 2 && r.Method == http.MethodGet:
		tokens, err := s.listDatasetTokens(r.Context(), record.ID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "tokens": tokens})
	case len(parts) == 2 && r.Method == http.MethodPost:
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		mode := strings.ToLower(strings.TrimSpace(stringFrom(body, "mode")))
		if mode != "read" && mode != "write" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "mode must be read or write"})
			return
		}
		label := truncate(strings.TrimSpace(stringFrom(body, "label")), 60)
		token, plaintext, err := s.createDatasetToken(r.Context(), record.ID, mode, label, principal.Username)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		s.auditRowEvent("resource.dataset.token_create", record.ID, "", principal.Username,
			map[string]any{"token_id": token.ID, "mode": mode, "label": label})

		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "token": token, "plaintext": plaintext})
	case len(parts) == 3 && r.Method == http.MethodDelete:
		revoked, err := s.revokeDatasetToken(r.Context(), record.ID, parts[2])
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !revoked {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		s.auditRowEvent("resource.dataset.token_revoke", record.ID, "", principal.Username, map[string]any{"token_id": parts[2]})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleDatasetOpenAPI(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/resources/open/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[1] != "rows" {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	datasetID := parts[0]
	plaintext := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer"))
	if plaintext == "" || !strings.HasPrefix(plaintext, "dst_") {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "missing bearer token (dst_...)"})
		return
	}
	token, found := s.findDatasetToken(r.Context(), plaintext)
	if !found || token.ResourceID != datasetID {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid token"})
		return
	}
	record, ok, err := s.store.Get(r.Context(), datasetID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !ok || !isRowStorageDataset(record) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	needWrite := r.Method != http.MethodGet
	if needWrite && token.Mode != "write" {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "read-only token"})
		return
	}
	actor := "api:" + firstString(token.Label, token.Suffix)
	switch {
	case len(parts) == 2 && r.Method == http.MethodGet:
		page, err := s.rows.List(r.Context(), record.ID, rowQueryFromRequest(r))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rows": page.Rows, "total": page.Total, "next_cursor": page.NextCursor})
	case len(parts) == 2 && r.Method == http.MethodPost:
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		cols := datasetColumns(record)
		data, err := validateRowData(cols, mapFromAny(firstNonNil(body["data"], body)), false)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if err := s.checkRowUnique(r.Context(), record.ID, cols, data, ""); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		row, err := s.rows.Create(r.Context(), TableRow{ResourceID: record.ID, Data: data, Source: "api", CreatedBy: actor})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		s.auditRowEvent("resource.row.create", record.ID, row.ID, actor, map[string]any{"via": "open_api"})
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "row": row})
	case len(parts) == 3 && r.Method == http.MethodGet:
		row, found, err := s.rows.Get(r.Context(), record.ID, parts[2])
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !found {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "row": row})
	case len(parts) == 3 && (r.Method == http.MethodPatch || r.Method == http.MethodPut):
		row, found, err := s.rows.Get(r.Context(), record.ID, parts[2])
		if err != nil || !found {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		cols := datasetColumns(record)
		patch, err := validateRowData(cols, mapFromAny(firstNonNil(body["data"], body)), true)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		merged := map[string]any{}
		for k, v := range row.Data {
			merged[k] = v
		}
		for k, v := range patch {
			merged[k] = v
		}
		if err := s.checkRowUnique(r.Context(), record.ID, cols, patch, parts[2]); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		updated, found, err := s.rows.Update(r.Context(), record.ID, parts[2], merged)
		if err != nil || !found {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		s.auditRowEvent("resource.row.update", record.ID, parts[2], actor, map[string]any{"via": "open_api"})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "row": updated})
	case len(parts) == 3 && r.Method == http.MethodDelete:
		deleted, err := s.rows.SoftDelete(r.Context(), record.ID, parts[2])
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !deleted {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		s.auditRowEvent("resource.row.delete", record.ID, parts[2], actor, map[string]any{"via": "open_api"})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": parts[2]})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}
