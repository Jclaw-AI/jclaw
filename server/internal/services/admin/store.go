package admin

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	settingsKey                       = "dashboard.settings"
	llmControlPlaneRevisionSettingKey = "admin.llm_control_plane.revision.v1"
	llmControlPlaneInitialRevision    = "0000000000000000000000000000000000000000000000000000000000000000"
)

var ErrLLMControlPlaneRevisionConflict = errors.New("llm control plane revision conflict")

type AdminStore interface {
	GetSettings(ctx context.Context) (map[string]any, error)
	PutSettings(ctx context.Context, patch map[string]any, actor string) (map[string]any, error)
	GetLLMConfig(ctx context.Context) (map[string]any, error)
	PutLLMConfig(ctx context.Context, patch map[string]any, actor string) error
	GetLLMControlPlane(ctx context.Context) (map[string]any, error)
	SaveLLMControlPlane(ctx context.Context, payload map[string]any, actor string, expectedRevision *string) (string, error)
	ImportSettingsIntoControlPlane(ctx context.Context, actor string) (map[string]any, error)
	ListAuditEvents(ctx context.Context, filter AuditFilter) ([]AuditEventRecord, error)
	RecordAudit(ctx context.Context, event AuditEventRecord) error
}

type AuditFilter struct {
	Actor        string
	Action       string
	ResourceType string
	ResourceID   string
	From         string
	To           string
	Limit        int
}

type AuditEventRecord struct {
	ID           string         `json:"id,omitempty"`
	Actor        string         `json:"actor,omitempty"`
	Action       string         `json:"action"`
	ResourceType string         `json:"resource_type,omitempty"`
	ResourceID   string         `json:"resource_id,omitempty"`
	Reason       string         `json:"reason,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
	CreatedAt    string         `json:"created_at"`
}

type FileAdminStore struct {
	settingsPath string
	auditPath    string
	mu           sync.Mutex
}

func NewFileAdminStore(settingsPath string, auditPath string) *FileAdminStore {
	return &FileAdminStore{settingsPath: settingsPath, auditPath: auditPath}
}

func (s *FileAdminStore) GetSettings(_ context.Context) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadSettingsLocked()
}

func (s *FileAdminStore) PutSettings(_ context.Context, patch map[string]any, actor string) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	settings, err := s.loadSettingsLocked()
	if err != nil {
		return nil, err
	}
	for key, value := range patch {
		settings[key] = value
	}
	if err := s.saveSettingsLocked(settings); err != nil {
		return nil, err
	}
	return settings, s.appendAuditLocked(AuditEventRecord{
		Actor:        actor,
		Action:       "settings.updated",
		ResourceType: "settings",
		ResourceID:   "dashboard",
		Metadata:     map[string]any{"keys": sortedKeys(patch)},
	})
}

func (s *FileAdminStore) GetLLMConfig(ctx context.Context) (map[string]any, error) {
	settings, err := s.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	llm := cloneMap(mapFrom(settings["llm"]))
	return map[string]any{"llm": maskLLMConfig(llm)}, nil
}

func (s *FileAdminStore) PutLLMConfig(ctx context.Context, patch map[string]any, actor string) error {
	if err := s.writeLLMConfig(patch); err != nil {
		return err
	}
	return s.RecordAudit(ctx, AuditEventRecord{
		Actor:        actor,
		Action:       "llm_config.updated",
		ResourceType: "settings",
		ResourceID:   "llm",
		Metadata:     map[string]any{"sections": sortedKeys(patch)},
	})
}

func (s *FileAdminStore) GetLLMControlPlane(_ context.Context) (map[string]any, error) {
	return map[string]any{
		"ok":             false,
		"mode":           "file_only",
		"database_ready": false,
		"error":          "llm control plane requires database-backed admin store",
		"capabilities":   []any{},
		"providers":      []any{},
		"models":         []any{},
		"routes":         []any{},
		"revision":       llmControlPlaneInitialRevision,
	}, nil
}

func (s *FileAdminStore) SaveLLMControlPlane(_ context.Context, _ map[string]any, _ string, _ *string) (string, error) {
	return llmControlPlaneInitialRevision, errors.New("llm control plane requires database-backed admin store")
}

func (s *FileAdminStore) ImportSettingsIntoControlPlane(_ context.Context, _ string) (map[string]any, error) {
	return nil, errors.New("llm control plane requires database-backed admin store")
}

func (s *FileAdminStore) writeLLMConfig(patch map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	settings, err := s.loadSettingsLocked()
	if err != nil {
		return err
	}
	current := cloneMap(mapFrom(settings["llm"]))
	mergeLLMConfig(current, patch)
	settings["llm"] = current
	return s.saveSettingsLocked(settings)
}

func (s *FileAdminStore) ListAuditEvents(_ context.Context, filter AuditFilter) ([]AuditEventRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	events, err := s.loadAuditLocked()
	if err != nil {
		return nil, err
	}
	return filterAuditEvents(events, filter), nil
}

func (s *FileAdminStore) RecordAudit(_ context.Context, event AuditEventRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.appendAuditLocked(event)
}

func (s *FileAdminStore) loadSettingsLocked() (map[string]any, error) {
	if s.settingsPath == "" {
		return map[string]any{}, nil
	}
	body, err := os.ReadFile(s.settingsPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	var settings map[string]any
	if err := json.Unmarshal(body, &settings); err != nil {
		return nil, err
	}
	if settings == nil {
		settings = map[string]any{}
	}
	return settings, nil
}

func (s *FileAdminStore) saveSettingsLocked(settings map[string]any) error {
	if s.settingsPath == "" {
		return errors.New("settings file path is not configured")
	}
	if err := os.MkdirAll(filepath.Dir(s.settingsPath), 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return os.WriteFile(s.settingsPath, body, 0o600)
}

func (s *FileAdminStore) loadAuditLocked() ([]AuditEventRecord, error) {
	if s.auditPath == "" {
		return []AuditEventRecord{}, nil
	}
	body, err := os.ReadFile(s.auditPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []AuditEventRecord{}, nil
		}
		return nil, err
	}
	var events []AuditEventRecord
	if err := json.Unmarshal(body, &events); err != nil {
		return nil, err
	}
	return events, nil
}

func (s *FileAdminStore) appendAuditLocked(event AuditEventRecord) error {
	events, err := s.loadAuditLocked()
	if err != nil {
		return err
	}
	event = normalizeAuditEvent(event)
	events = append(events, event)
	if s.auditPath == "" {
		return errors.New("audit file path is not configured")
	}
	if err := os.MkdirAll(filepath.Dir(s.auditPath), 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(events, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return os.WriteFile(s.auditPath, body, 0o600)
}

type SQLAdminStore struct {
	db    *sql.DB
	files *FileAdminStore
}

func NewSQLAdminStore(db *sql.DB, settingsPath string) *SQLAdminStore {
	store := &SQLAdminStore{db: db}
	if settingsPath != "" {

		store.files = NewFileAdminStore(settingsPath, "")
	}
	return store
}

func (s *SQLAdminStore) GetSettings(ctx context.Context) (map[string]any, error) {
	var body string
	err := s.db.QueryRowContext(ctx, `SELECT value::text FROM settings WHERE key = $1`, settingsKey).Scan(&body)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	var settings map[string]any
	if err := json.Unmarshal([]byte(body), &settings); err != nil {
		return nil, err
	}
	if settings == nil {
		settings = map[string]any{}
	}
	return settings, nil
}

func (s *SQLAdminStore) PutSettings(ctx context.Context, patch map[string]any, actor string) (map[string]any, error) {
	settings, err := s.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	for key, value := range patch {
		settings[key] = value
	}
	if err := s.writeSettings(ctx, settings); err != nil {
		return nil, err
	}
	return settings, s.RecordAudit(ctx, AuditEventRecord{
		Actor:        actor,
		Action:       "settings.updated",
		ResourceType: "settings",
		ResourceID:   "dashboard",
		Metadata:     map[string]any{"keys": sortedKeys(patch)},
	})
}

func (s *SQLAdminStore) GetLLMConfig(ctx context.Context) (map[string]any, error) {

	if s.db != nil {
		if legacy, ok, err := s.legacyLLMConfigFromControlPlane(ctx); err == nil && ok {
			return legacy, nil
		}
	}
	if s.files != nil {
		return s.files.GetLLMConfig(ctx)
	}
	settings, err := s.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	llm := cloneMap(mapFrom(settings["llm"]))
	return map[string]any{"llm": maskLLMConfig(llm)}, nil
}

func (s *SQLAdminStore) legacyLLMConfigFromControlPlane(ctx context.Context) (map[string]any, bool, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT r.capability_key, r.enabled, COALESCE(r.primary_model, ''),
       COALESCE(p.base_url, ''), COALESCE(ps.api_key, '')
FROM llm_routes r
LEFT JOIN llm_providers p ON p.id = r.provider_id
LEFT JOIN llm_provider_secrets ps ON ps.provider_id = r.provider_id
ORDER BY r.capability_key`)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	llm := map[string]any{}
	for rows.Next() {
		var capability, model, base, key string
		var enabled bool
		if err := rows.Scan(&capability, &enabled, &model, &base, &key); err != nil {
			return nil, false, err
		}
		if strings.TrimSpace(base) == "" && strings.TrimSpace(model) == "" {
			continue
		}
		llm[capability] = map[string]any{
			"base": base, "key": key, "model": model, "enabled": enabled,
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(llm) == 0 {
		return nil, false, nil
	}
	return map[string]any{"llm": maskLLMConfig(llm), "source": "control-plane"}, true, nil
}

var ErrLLMConfigWriteGone = errors.New("legacy llm-config write is gone; use /api/llm-control-plane")

func (s *SQLAdminStore) PutLLMConfig(ctx context.Context, patch map[string]any, actor string) error {

	return ErrLLMConfigWriteGone
}

func (s *SQLAdminStore) GetLLMControlPlane(ctx context.Context) (map[string]any, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	revision, err := readLLMControlPlaneRevision(ctx, tx, false)
	if err != nil {
		return nil, err
	}

	rows, err := tx.QueryContext(ctx, `
SELECT key, name, description, sort_order, reserved, active, COALESCE(metadata, '{}'::jsonb)::text
FROM llm_capabilities
ORDER BY sort_order ASC, key ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	capabilities := make([]map[string]any, 0)
	for rows.Next() {
		var key, name, description, metadataRaw string
		var sortOrder int
		var reserved, active bool
		if err := rows.Scan(&key, &name, &description, &sortOrder, &reserved, &active, &metadataRaw); err != nil {
			return nil, err
		}
		item := map[string]any{
			"key":         key,
			"name":        name,
			"description": description,
			"sort_order":  sortOrder,
			"reserved":    reserved,
			"active":      active,
		}
		metadata := map[string]any{}
		_ = json.Unmarshal([]byte(metadataRaw), &metadata)
		item["metadata"] = metadata
		capabilities = append(capabilities, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	providerRows, err := tx.QueryContext(ctx, `
SELECT p.id::text, p.key, p.name, p.protocol, p.base_url, p.status, p.enabled, p.owner_username,
       COALESCE(p.metadata, '{}'::jsonb)::text, COALESCE(ps.api_key, ''), p.updated_at::text
FROM llm_providers p
LEFT JOIN llm_provider_secrets ps ON ps.provider_id = p.id
ORDER BY p.updated_at DESC, p.name ASC`)
	if err != nil {
		return nil, err
	}
	defer providerRows.Close()
	providers := make([]map[string]any, 0)
	for providerRows.Next() {
		var id, key, name, protocol, baseURL, status, owner, metadataRaw, apiKey, updatedAt string
		var enabled bool
		if err := providerRows.Scan(&id, &key, &name, &protocol, &baseURL, &status, &enabled, &owner, &metadataRaw, &apiKey, &updatedAt); err != nil {
			return nil, err
		}
		item := map[string]any{
			"id":             id,
			"key":            key,
			"name":           name,
			"protocol":       protocol,
			"base_url":       baseURL,
			"status":         status,
			"enabled":        enabled,
			"owner_username": owner,
			"updated_at":     updatedAt,
			"key_preview":    maskSecret(apiKey),
		}
		metadata := map[string]any{}
		_ = json.Unmarshal([]byte(metadataRaw), &metadata)
		item["metadata"] = metadata
		providers = append(providers, item)
	}
	if err := providerRows.Err(); err != nil {
		return nil, err
	}

	modelRows, err := tx.QueryContext(ctx, `
SELECT m.id::text, COALESCE(m.provider_id::text, ''), COALESCE(p.key, ''), COALESCE(p.name, ''), COALESCE(p.protocol, 'openai_compatible'), m.key, m.name,
       m.enabled, COALESCE(m.capabilities, '[]'::jsonb)::text, m.context_window, COALESCE(m.metadata, '{}'::jsonb)::text,
       m.updated_at::text
FROM llm_models m
LEFT JOIN llm_providers p ON p.id = m.provider_id
ORDER BY p.name ASC, m.name ASC, m.key ASC`)
	if err != nil {
		return nil, err
	}
	defer modelRows.Close()
	models := make([]map[string]any, 0)
	for modelRows.Next() {
		var id, providerID, providerKey, providerName, providerProtocol, key, name string
		var enabled bool
		var capabilitiesRaw, metadataRaw, updatedAt string
		var contextWindow int
		if err := modelRows.Scan(
			&id,
			&providerID,
			&providerKey,
			&providerName,
			&providerProtocol,
			&key,
			&name,
			&enabled,
			&capabilitiesRaw,
			&contextWindow,
			&metadataRaw,
			&updatedAt,
		); err != nil {
			return nil, err
		}
		capabilities := []string{}
		_ = json.Unmarshal([]byte(capabilitiesRaw), &capabilities)
		metadata := map[string]any{}
		_ = json.Unmarshal([]byte(metadataRaw), &metadata)
		metadata = llmBuildModelMetadata(providerProtocol, key, metadata)
		models = append(models, map[string]any{
			"id":             id,
			"provider_id":    providerID,
			"provider_key":   providerKey,
			"provider_name":  providerName,
			"key":            key,
			"name":           name,
			"enabled":        enabled,
			"capabilities":   capabilities,
			"context_window": contextWindow,
			"metadata":       metadata,
			"updated_at":     updatedAt,
		})
	}
	if err := modelRows.Err(); err != nil {
		return nil, err
	}

	routeRows, err := tx.QueryContext(ctx, `
SELECT r.capability_key, r.display_name, COALESCE(r.provider_id::text, ''), COALESCE(p.name, ''), COALESCE(p.key, ''), r.primary_model,
       COALESCE(r.fallback_provider_id::text, ''), COALESCE(fp.name, ''), COALESCE(fp.key, ''), r.fallback_model, r.enabled, r.status,
       r.timeout_ms, r.retry_count, COALESCE(r.metadata, '{}'::jsonb)::text, r.updated_by, r.updated_at::text
FROM llm_routes r
LEFT JOIN llm_providers p ON p.id = r.provider_id
LEFT JOIN llm_providers fp ON fp.id = r.fallback_provider_id
ORDER BY r.capability_key ASC`)
	if err != nil {
		return nil, err
	}
	defer routeRows.Close()
	routes := make([]map[string]any, 0)
	for routeRows.Next() {
		var capabilityKey, displayName, providerID, providerName, providerKey, primaryModel string
		var fallbackProviderID, fallbackProviderName, fallbackProviderKey, fallbackModel string
		var status, metadataRaw, updatedBy, updatedAt string
		var enabled bool
		var timeoutMS, retryCount int
		if err := routeRows.Scan(
			&capabilityKey,
			&displayName,
			&providerID,
			&providerName,
			&providerKey,
			&primaryModel,
			&fallbackProviderID,
			&fallbackProviderName,
			&fallbackProviderKey,
			&fallbackModel,
			&enabled,
			&status,
			&timeoutMS,
			&retryCount,
			&metadataRaw,
			&updatedBy,
			&updatedAt,
		); err != nil {
			return nil, err
		}
		item := map[string]any{
			"capability_key":         capabilityKey,
			"display_name":           displayName,
			"provider_id":            providerID,
			"provider_name":          providerName,
			"provider_key":           providerKey,
			"primary_model":          primaryModel,
			"fallback_provider_id":   fallbackProviderID,
			"fallback_provider_name": fallbackProviderName,
			"fallback_provider_key":  fallbackProviderKey,
			"fallback_model":         fallbackModel,
			"enabled":                enabled,
			"status":                 status,
			"timeout_ms":             timeoutMS,
			"retry_count":            retryCount,
			"updated_by":             updatedBy,
			"updated_at":             updatedAt,
		}
		metadata := map[string]any{}
		_ = json.Unmarshal([]byte(metadataRaw), &metadata)
		item["metadata"] = metadata
		routes = append(routes, item)
	}
	if err := routeRows.Err(); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	committed = true
	return map[string]any{
		"ok":             true,
		"mode":           "database",
		"database_ready": true,
		"capabilities":   capabilities,
		"providers":      providers,
		"models":         models,
		"routes":         routes,
		"revision":       revision,
	}, nil
}

func (s *SQLAdminStore) SaveLLMControlPlane(ctx context.Context, payload map[string]any, actor string, expectedRevision *string) (string, error) {
	if expectedRevision != nil && !validLLMControlPlaneRevision(*expectedRevision) {
		return "", errors.New("invalid expected llm control plane revision")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	currentRevision, err := readLLMControlPlaneRevision(ctx, tx, true)
	if err != nil {
		return "", err
	}
	if expectedRevision != nil && *expectedRevision != currentRevision {
		return currentRevision, ErrLLMControlPlaneRevisionConflict
	}

	if capabilities, ok := payload["capabilities"].([]any); ok {
		for _, raw := range capabilities {
			item := mapFrom(raw)
			key := strings.TrimSpace(stringValue(item["key"]))
			name := strings.TrimSpace(stringValue(item["name"]))
			if key == "" {
				continue
			}
			if name == "" {
				name = key
			}
			description := strings.TrimSpace(stringValue(item["description"]))
			sortOrder := intValue(item["sort_order"], 0)
			reserved := boolValue(item["reserved"])
			active := boolValue(item["active"])
			metadataBody, _ := json.Marshal(mapFrom(item["metadata"]))
			if _, err := tx.ExecContext(ctx, `
INSERT INTO llm_capabilities (key, name, description, sort_order, reserved, active, metadata, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, now())
ON CONFLICT (key) DO UPDATE SET
  name = EXCLUDED.name,
  description = EXCLUDED.description,
  sort_order = EXCLUDED.sort_order,
  reserved = EXCLUDED.reserved,
  active = EXCLUDED.active,
  metadata = EXCLUDED.metadata,
  updated_at = now()`,
				key, name, description, sortOrder, reserved, active, string(metadataBody),
			); err != nil {
				return "", err
			}
		}
	}

	if providers, ok := payload["providers"].([]any); ok {
		for _, raw := range providers {
			item := mapFrom(raw)
			key := strings.TrimSpace(stringValue(item["key"]))
			name := strings.TrimSpace(stringValue(item["name"]))
			if key == "" || name == "" {
				continue
			}
			protocol := firstNonEmpty(strings.TrimSpace(stringValue(item["protocol"])), "openai_compatible")
			baseURL := strings.TrimSpace(stringValue(item["base_url"]))
			status := firstNonEmpty(strings.TrimSpace(stringValue(item["status"])), "draft")
			enabled := boolValue(item["enabled"])
			owner := strings.TrimSpace(stringValue(item["owner_username"]))
			metadataBody, _ := json.Marshal(mapFrom(item["metadata"]))
			apiKey := strings.TrimSpace(stringValue(item["api_key"]))

			var providerID string
			if err := tx.QueryRowContext(ctx, `
INSERT INTO llm_providers (key, name, protocol, base_url, status, enabled, owner_username, metadata, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, now())
ON CONFLICT (key) DO UPDATE SET
  name = EXCLUDED.name,
  protocol = EXCLUDED.protocol,
  base_url = EXCLUDED.base_url,
  status = EXCLUDED.status,
  enabled = EXCLUDED.enabled,
  owner_username = EXCLUDED.owner_username,
  metadata = EXCLUDED.metadata,
  updated_at = now()
RETURNING id::text`,
				key, name, protocol, baseURL, status, enabled, owner, string(metadataBody),
			).Scan(&providerID); err != nil {
				return "", err
			}

			if apiKey != "" && !isMaskedSecret(apiKey) {
				if _, err := tx.ExecContext(ctx, `
INSERT INTO llm_provider_secrets (provider_id, api_key, updated_at)
VALUES ($1::uuid, $2, now())
ON CONFLICT (provider_id) DO UPDATE SET api_key = EXCLUDED.api_key, updated_at = now()`,
					providerID, apiKey,
				); err != nil {
					return "", err
				}
			}
		}
	}

	if models, ok := payload["models"].([]any); ok {
		for _, raw := range models {
			item := mapFrom(raw)
			providerKey := strings.TrimSpace(stringValue(item["provider_key"]))
			key := strings.TrimSpace(stringValue(item["key"]))
			if providerKey == "" || key == "" {
				continue
			}
			var providerID string
			if err := tx.QueryRowContext(ctx, `SELECT id::text FROM llm_providers WHERE key = $1`, providerKey).Scan(&providerID); err != nil {
				return "", err
			}
			name := firstNonEmpty(strings.TrimSpace(stringValue(item["name"])), key)
			enabled := boolValue(item["enabled"])
			capabilitiesBody, _ := json.Marshal(stringSliceFromAny(item["capabilities"]))
			contextWindow := intValue(item["context_window"], 0)
			metadataBody, _ := json.Marshal(mapFrom(item["metadata"]))
			if _, err := tx.ExecContext(ctx, `
INSERT INTO llm_models (provider_id, key, name, enabled, capabilities, context_window, metadata, updated_at)
VALUES ($1::uuid, $2, $3, $4, $5::jsonb, $6, $7::jsonb, now())
ON CONFLICT (provider_id, key) DO UPDATE SET
  name = EXCLUDED.name,
  enabled = EXCLUDED.enabled,
  capabilities = EXCLUDED.capabilities,
  context_window = EXCLUDED.context_window,
  metadata = EXCLUDED.metadata,
  updated_at = now()`,
				providerID,
				key,
				name,
				enabled,
				string(capabilitiesBody),
				contextWindow,
				string(metadataBody),
			); err != nil {
				return "", err
			}
		}
	}

	if routes, ok := payload["routes"].([]any); ok {
		for _, raw := range routes {
			item := mapFrom(raw)
			capabilityKey := strings.TrimSpace(stringValue(item["capability_key"]))
			if capabilityKey == "" {
				continue
			}
			displayName := strings.TrimSpace(stringValue(item["display_name"]))
			providerKey := strings.TrimSpace(stringValue(item["provider_key"]))
			fallbackProviderKey := strings.TrimSpace(stringValue(item["fallback_provider_key"]))
			primaryModel := strings.TrimSpace(stringValue(item["primary_model"]))
			fallbackModel := strings.TrimSpace(stringValue(item["fallback_model"]))
			enabled := boolValue(item["enabled"])
			status := firstNonEmpty(strings.TrimSpace(stringValue(item["status"])), "draft")
			timeoutMS := intValue(item["timeout_ms"], 120000)
			retryCount := intValue(item["retry_count"], 0)
			metadataBody, _ := json.Marshal(mapFrom(item["metadata"]))

			var providerID any
			if providerKey != "" {
				var resolved string
				if err := tx.QueryRowContext(ctx, `SELECT id::text FROM llm_providers WHERE key = $1`, providerKey).Scan(&resolved); err == nil {
					providerID = resolved
				}
			}
			var fallbackProviderID any
			if fallbackProviderKey != "" {
				var resolved string
				if err := tx.QueryRowContext(ctx, `SELECT id::text FROM llm_providers WHERE key = $1`, fallbackProviderKey).Scan(&resolved); err == nil {
					fallbackProviderID = resolved
				}
			}
			if _, err := tx.ExecContext(ctx, `
INSERT INTO llm_routes (
  capability_key, display_name, provider_id, primary_model, fallback_provider_id, fallback_model,
  enabled, status, timeout_ms, retry_count, metadata, updated_by, updated_at
) VALUES ($1, $2, $3::uuid, $4, $5::uuid, $6, $7, $8, $9, $10, $11::jsonb, $12, now())
ON CONFLICT (capability_key) DO UPDATE SET
  display_name = EXCLUDED.display_name,
  provider_id = EXCLUDED.provider_id,
  primary_model = EXCLUDED.primary_model,
  fallback_provider_id = EXCLUDED.fallback_provider_id,
  fallback_model = EXCLUDED.fallback_model,
  enabled = EXCLUDED.enabled,
  status = EXCLUDED.status,
  timeout_ms = EXCLUDED.timeout_ms,
  retry_count = EXCLUDED.retry_count,
  metadata = EXCLUDED.metadata,
  updated_by = EXCLUDED.updated_by,
  updated_at = now()`,
				capabilityKey,
				displayName,
				providerID,
				primaryModel,
				fallbackProviderID,
				fallbackModel,
				enabled,
				status,
				timeoutMS,
				retryCount,
				string(metadataBody),
				actor,
			); err != nil {
				return "", err
			}
		}
	}

	if routes, ok := payload["routes"].([]any); ok {
		if err := deleteMissingTextRows(
			ctx,
			tx,
			"llm_routes",
			"capability_key",
			collectLLMTextKeys(routes, "capability_key"),
		); err != nil {
			return "", err
		}
	}

	if capabilities, ok := payload["capabilities"].([]any); ok {
		if err := deleteMissingTextRows(
			ctx,
			tx,
			"llm_capabilities",
			"key",
			collectLLMTextKeys(capabilities, "key"),
		); err != nil {
			return "", err
		}
	}

	if providers, ok := payload["providers"].([]any); ok {
		providerKeys := collectLLMTextKeys(providers, "key")
		if models, hasModels := payload["models"].([]any); hasModels {
			modelKeysByProvider := collectLLMModelKeysByProvider(models)
			for _, providerKey := range providerKeys {
				if err := deleteMissingProviderModels(
					ctx,
					tx,
					providerKey,
					modelKeysByProvider[providerKey],
				); err != nil {
					return "", err
				}
			}
		}
		if err := deleteMissingTextRows(
			ctx,
			tx,
			"llm_providers",
			"key",
			providerKeys,
		); err != nil {
			return "", err
		}
	}

	newRevision, err := newLLMControlPlaneRevisionAfter(currentRevision)
	if err != nil {
		return "", err
	}
	if err := writeLLMControlPlaneRevision(ctx, tx, newRevision); err != nil {
		return "", err
	}
	if err := s.recordAuditTx(ctx, tx, AuditEventRecord{
		Actor:        actor,
		Action:       "llm_control_plane.updated",
		ResourceType: "settings",
		ResourceID:   "llm_control_plane",
		Metadata: map[string]any{
			"provider_count": len(anySlice(payload["providers"])),
			"model_count":    len(anySlice(payload["models"])),
			"route_count":    len(anySlice(payload["routes"])),
			"revision":       newRevision,
		},
	}); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	committed = true
	return newRevision, nil
}

func readLLMControlPlaneRevision(ctx context.Context, tx *sql.Tx, lock bool) (string, error) {
	if lock {
		body, _ := json.Marshal(map[string]any{"revision": llmControlPlaneInitialRevision})
		if _, err := tx.ExecContext(ctx, `
INSERT INTO settings (key, value, updated_at)
VALUES ($1, $2::jsonb, now())
ON CONFLICT (key) DO NOTHING`, llmControlPlaneRevisionSettingKey, string(body)); err != nil {
			return "", err
		}
	}
	query := `SELECT value::text FROM settings WHERE key = $1`
	if lock {
		query += ` FOR UPDATE`
	}
	var body string
	err := tx.QueryRowContext(ctx, query, llmControlPlaneRevisionSettingKey).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) && !lock {
		return llmControlPlaneInitialRevision, nil
	}
	if err != nil {
		return "", err
	}
	var stored struct {
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal([]byte(body), &stored); err != nil || !validLLMControlPlaneRevision(stored.Revision) {
		return "", errors.New("invalid llm control plane revision setting")
	}
	return stored.Revision, nil
}

func writeLLMControlPlaneRevision(ctx context.Context, tx *sql.Tx, revision string) error {
	if !validLLMControlPlaneRevision(revision) {
		return errors.New("invalid llm control plane revision")
	}
	body, _ := json.Marshal(map[string]any{"revision": revision})
	result, err := tx.ExecContext(ctx, `
UPDATE settings
SET value = $2::jsonb, updated_at = now()
WHERE key = $1`, llmControlPlaneRevisionSettingKey, string(body))
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return errors.New("llm control plane revision row was not updated")
	}
	return nil
}

func newLLMControlPlaneRevision() (string, error) {
	body := make([]byte, 32)
	if _, err := rand.Read(body); err != nil {
		return "", err
	}
	return hex.EncodeToString(body), nil
}

func newLLMControlPlaneRevisionAfter(current string) (string, error) {
	for {
		revision, err := newLLMControlPlaneRevision()
		if err != nil {
			return "", err
		}
		if revision != current {
			return revision, nil
		}
	}
}

func validLLMControlPlaneRevision(revision string) bool {
	if len(revision) != 64 || revision != strings.ToLower(revision) {
		return false
	}
	_, err := hex.DecodeString(revision)
	return err == nil
}

func (s *SQLAdminStore) recordAuditTx(ctx context.Context, tx *sql.Tx, event AuditEventRecord) error {
	event = normalizeAuditEvent(event)
	var actorID any
	if event.Actor != "" {
		var id string
		if err := tx.QueryRowContext(ctx, `
INSERT INTO users (username, display_name, status, source)
VALUES ($1, $1, 'active', 'admin')
ON CONFLICT (username) DO UPDATE SET updated_at = now()
RETURNING id`, event.Actor).Scan(&id); err != nil {
			return err
		}
		actorID = id
	}
	metadata, _ := json.Marshal(event.Metadata)
	_, err := tx.ExecContext(ctx, `
INSERT INTO audit_events (actor_user_id, action, target_type, target_id, reason, metadata, created_at)
VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7)`,
		actorID,
		event.Action,
		event.ResourceType,
		event.ResourceID,
		event.Reason,
		string(metadata),
		event.CreatedAt,
	)
	return err
}

func collectLLMTextKeys(items []any, field string) []string {
	seen := map[string]struct{}{}
	for _, raw := range items {
		key := strings.TrimSpace(stringValue(mapFrom(raw)[field]))
		if key == "" {
			continue
		}
		seen[key] = struct{}{}
	}
	keys := make([]string, 0, len(seen))
	for key := range seen {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func collectLLMModelKeysByProvider(items []any) map[string][]string {
	grouped := map[string]map[string]struct{}{}
	for _, raw := range items {
		item := mapFrom(raw)
		providerKey := strings.TrimSpace(stringValue(item["provider_key"]))
		modelKey := strings.TrimSpace(stringValue(item["key"]))
		if providerKey == "" || modelKey == "" {
			continue
		}
		bucket := grouped[providerKey]
		if bucket == nil {
			bucket = map[string]struct{}{}
			grouped[providerKey] = bucket
		}
		bucket[modelKey] = struct{}{}
	}
	out := make(map[string][]string, len(grouped))
	for providerKey, bucket := range grouped {
		keys := make([]string, 0, len(bucket))
		for modelKey := range bucket {
			keys = append(keys, modelKey)
		}
		sort.Strings(keys)
		out[providerKey] = keys
	}
	return out
}

func deleteMissingTextRows(ctx context.Context, tx *sql.Tx, table string, column string, keep []string) error {
	var query strings.Builder
	query.WriteString("DELETE FROM ")
	query.WriteString(table)
	if len(keep) == 0 {
		_, err := tx.ExecContext(ctx, query.String())
		return err
	}
	query.WriteString(" WHERE ")
	query.WriteString(column)
	query.WriteString(" NOT IN (")
	args := make([]any, 0, len(keep))
	for idx, key := range keep {
		if idx > 0 {
			query.WriteString(", ")
		}
		query.WriteString("$")
		query.WriteString(strconv.Itoa(idx + 1))
		args = append(args, key)
	}
	query.WriteString(")")
	_, err := tx.ExecContext(ctx, query.String(), args...)
	return err
}

func deleteMissingProviderModels(ctx context.Context, tx *sql.Tx, providerKey string, keep []string) error {
	providerKey = strings.TrimSpace(providerKey)
	if providerKey == "" {
		return nil
	}
	var query strings.Builder
	query.WriteString(`
DELETE FROM llm_models
WHERE provider_id = (SELECT id FROM llm_providers WHERE key = $1)`)
	args := []any{providerKey}
	if len(keep) > 0 {
		query.WriteString(" AND key NOT IN (")
		for idx, key := range keep {
			if idx > 0 {
				query.WriteString(", ")
			}
			query.WriteString("$")
			query.WriteString(strconv.Itoa(idx + 2))
			args = append(args, key)
		}
		query.WriteString(")")
	}
	_, err := tx.ExecContext(ctx, query.String(), args...)
	return err
}

func (s *SQLAdminStore) ListAuditEvents(ctx context.Context, filter AuditFilter) ([]AuditEventRecord, error) {
	if filter.Limit <= 0 || filter.Limit > 500 {
		filter.Limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT ae.id::text, COALESCE(u.username, ''), ae.action, ae.target_type, ae.target_id, ae.reason, COALESCE(ae.metadata, '{}'::jsonb)::text, ae.created_at
FROM audit_events ae
LEFT JOIN users u ON u.id = ae.actor_user_id
WHERE ($1 = '' OR lower(u.username) = lower($1))
  AND ($2 = '' OR ae.action = $2)
  AND ($3 = '' OR ae.target_type = $3)
  AND ($4 = '' OR ae.target_id = $4)
  AND ($5 = '' OR ae.created_at >= $5::timestamptz)
  AND ($6 = '' OR ae.created_at <= $6::timestamptz)
ORDER BY ae.created_at DESC
LIMIT $7`, filter.Actor, filter.Action, filter.ResourceType, filter.ResourceID, filter.From, filter.To, filter.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []AuditEventRecord{}
	for rows.Next() {
		var event AuditEventRecord
		var metadata string
		var createdAt time.Time
		if err := rows.Scan(&event.ID, &event.Actor, &event.Action, &event.ResourceType, &event.ResourceID, &event.Reason, &metadata, &createdAt); err != nil {
			return nil, err
		}
		event.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		_ = json.Unmarshal([]byte(metadata), &event.Metadata)
		events = append(events, event)
	}
	return events, rows.Err()
}

func (s *SQLAdminStore) RecordAudit(ctx context.Context, event AuditEventRecord) error {
	event = normalizeAuditEvent(event)
	var actorID any
	if event.Actor != "" {
		id, err := s.ensureUser(ctx, event.Actor)
		if err != nil {
			return err
		}
		actorID = id
	}
	metadata, _ := json.Marshal(event.Metadata)
	_, err := s.db.ExecContext(ctx, `
INSERT INTO audit_events (actor_user_id, action, target_type, target_id, reason, metadata, created_at)
VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7)`,
		actorID,
		event.Action,
		event.ResourceType,
		event.ResourceID,
		event.Reason,
		string(metadata),
		event.CreatedAt,
	)
	return err
}

func (s *SQLAdminStore) writeSettings(ctx context.Context, settings map[string]any) error {
	body, _ := json.Marshal(settings)
	_, err := s.db.ExecContext(ctx, `
INSERT INTO settings (key, value, updated_at)
VALUES ($1, $2::jsonb, now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, settingsKey, string(body))
	return err
}

func (s *SQLAdminStore) ensureUser(ctx context.Context, username string) (string, error) {
	username = normalizeUsername(username)
	var id string
	err := s.db.QueryRowContext(ctx, `
INSERT INTO users (username, display_name, status, source)
VALUES ($1, $1, 'active', 'admin')
ON CONFLICT (username) DO UPDATE SET updated_at = now()
RETURNING id`, username).Scan(&id)
	return id, err
}

func normalizeAuditEvent(event AuditEventRecord) AuditEventRecord {
	event.Actor = normalizeUsername(event.Actor)
	event.Action = strings.TrimSpace(event.Action)
	if event.Action == "" {
		event.Action = "audit.event"
	}
	event.ResourceType = strings.TrimSpace(event.ResourceType)
	event.ResourceID = strings.TrimSpace(event.ResourceID)
	if event.Metadata == nil {
		event.Metadata = map[string]any{}
	}
	if strings.TrimSpace(event.CreatedAt) == "" {
		event.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if strings.TrimSpace(event.ID) == "" {
		event.ID = "audit-" + strings.ReplaceAll(time.Now().UTC().Format("20060102-150405.000000000"), ".", "-")
	}
	return event
}

func filterAuditEvents(events []AuditEventRecord, filter AuditFilter) []AuditEventRecord {
	out := make([]AuditEventRecord, 0, len(events))
	for _, event := range events {
		if filter.Actor != "" && normalizeUsername(event.Actor) != normalizeUsername(filter.Actor) {
			continue
		}
		if filter.Action != "" && event.Action != filter.Action {
			continue
		}
		if filter.ResourceType != "" && event.ResourceType != filter.ResourceType {
			continue
		}
		if filter.ResourceID != "" && event.ResourceID != filter.ResourceID {
			continue
		}
		if filter.From != "" && event.CreatedAt < filter.From {
			continue
		}
		if filter.To != "" && event.CreatedAt > filter.To {
			continue
		}
		out = append(out, event)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	if filter.Limit <= 0 || filter.Limit > 500 {
		filter.Limit = 100
	}
	if len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out
}

func mergeLLMConfig(target map[string]any, patch map[string]any) {
	for _, sectionName := range []string{"main", "chat", "voice_chat", "decompose", "transcribe", "asr", "realtime", "voice_tts", "vision", "embedding"} {
		incoming := mapFrom(patch[sectionName])
		if len(incoming) == 0 {
			continue
		}
		section := cloneMap(mapFrom(target[sectionName]))
		mergeEndpointConfig(section, incoming)
		if backup, ok := incoming["backup"]; ok {
			currentBackup := cloneMap(mapFrom(section["backup"]))
			mergeEndpointConfig(currentBackup, mapFrom(backup))
			section["backup"] = currentBackup
		}
		target[sectionName] = section
	}
}

func mergeEndpointConfig(target map[string]any, incoming map[string]any) {
	for _, key := range []string{"base", "model", "voice"} {
		if value, ok := incoming[key]; ok {
			target[key] = strings.TrimSpace(stringValue(value))
		}
	}
	if value, ok := incoming["key"]; ok {
		key := stringValue(value)
		if key != "" && key != "***" && !strings.Contains(key, "…") {
			target["key"] = key
		}
	}
	if value, ok := incoming["enabled"]; ok {
		target["enabled"] = boolValue(value)
	}
}

func maskLLMConfig(llm map[string]any) map[string]any {
	out := cloneMap(llm)
	for _, sectionName := range []string{"main", "chat", "voice_chat", "decompose", "transcribe", "asr", "realtime", "voice_tts", "vision", "embedding"} {
		section := cloneMap(mapFrom(out[sectionName]))
		if len(section) == 0 {
			continue
		}
		maskLLMSection(section)
		if backup := cloneMap(mapFrom(section["backup"])); len(backup) > 0 {
			maskLLMSection(backup)
			section["backup"] = backup
		}
		out[sectionName] = section
	}
	return out
}

func maskLLMSection(section map[string]any) {
	key := stringValue(section["key"])
	if key != "" {
		section["key_preview"] = maskSecret(key)
		delete(section, "key")
	}
}

func maskSecret(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	if len(key) < 8 {
		return "***"
	}
	return key[:4] + "…" + key[len(key)-3:]
}

func isMaskedSecret(key string) bool {
	key = strings.TrimSpace(key)
	if key == "" {
		return false
	}
	return key == "***" || strings.Contains(key, "…")
}

func cloneMap(in map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range in {
		out[key] = value
	}
	return out
}

func intValue(value any, fallback int) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int32:
		return int(typed)
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case json.Number:
		if out, err := typed.Int64(); err == nil {
			return int(out)
		}
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(typed)); err == nil {
			return parsed
		}
	}
	return fallback
}

func mapFrom(value any) map[string]any {
	if typed, ok := value.(map[string]any); ok && typed != nil {
		return typed
	}
	return map[string]any{}
}

func sortedKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func stringValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	case nil:
		return ""
	default:
		return strings.TrimSpace(strings.Trim(strings.TrimSpace(toJSON(typed)), `"`))
	}
}

func boolValue(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return typed == "true" || typed == "1" || typed == "yes"
	default:
		return false
	}
}

func toJSON(value any) string {
	body, _ := json.Marshal(value)
	return string(body)
}

func normalizeUsername(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}
