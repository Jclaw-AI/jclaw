package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type PushDeviceStore interface {
	Register(ctx context.Context, registration PushRegistration) (PushDeviceRecord, error)
	Unregister(ctx context.Context, unregistration PushUnregistration) (bool, error)
	TokensForUser(ctx context.Context, username string) ([]PushTokenRecord, error)
	ListTokens(ctx context.Context) ([]PushTokenRecord, error)
}

type PushRegistration struct {
	Username       string
	DeviceToken    string
	Platform       string
	Provider       string
	Environment    string
	InstallationID string
	AppVersion     string
	DeviceName     string
	Locale         string
	Timezone       string
	Metadata       map[string]any
}

type PushDeviceRecord struct {
	Username     string    `json:"username"`
	Platform     string    `json:"platform"`
	Provider     string    `json:"provider"`
	CreatedAt    time.Time `json:"created_at"`
	RegisteredAt time.Time `json:"registered_at"`
	Environment  string    `json:"environment,omitempty"`
}

type PushTokenRecord struct {
	Username       string         `json:"username"`
	DeviceID       string         `json:"device_id,omitempty"`
	DeviceToken    string         `json:"device_token"`
	Platform       string         `json:"platform"`
	Provider       string         `json:"provider"`
	Environment    string         `json:"environment,omitempty"`
	InstallationID string         `json:"installation_id,omitempty"`
	Locale         string         `json:"locale,omitempty"`
	Metadata       map[string]any `json:"metadata,omitempty"`
}

type PushUnregistration struct {
	Username string
	Token    string
	Provider string
}

type FilePushDeviceStore struct {
	path string
	mu   sync.Mutex
}

func NewFilePushDeviceStore(path string) *FilePushDeviceStore {
	return &FilePushDeviceStore{path: path}
}

func (s *FilePushDeviceStore) Register(_ context.Context, registration PushRegistration) (PushDeviceRecord, error) {
	if err := validatePushRegistration(registration); err != nil {
		return PushDeviceRecord{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return PushDeviceRecord{}, err
	}
	now := time.Now().UTC()
	key := registration.Provider + ":" + registration.DeviceToken
	entry := db[key]
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = now
	}
	entry.Username = registration.Username
	entry.Platform = registration.Platform
	entry.Provider = registration.Provider
	entry.Environment = registration.Environment
	entry.InstallationID = registration.InstallationID
	entry.Locale = registration.Locale
	entry.RegisteredAt = now
	entry.Metadata = registration.Metadata
	db[key] = entry
	if stablePushInstallationID(registration) {
		for otherKey, other := range db {
			if otherKey != key && other.InstallationID == registration.InstallationID &&
				other.Provider == registration.Provider && other.Environment == registration.Environment {
				delete(db, otherKey)
			}
		}
	}
	if err := s.saveLocked(db); err != nil {
		return PushDeviceRecord{}, err
	}
	return PushDeviceRecord{
		Username:     entry.Username,
		Platform:     entry.Platform,
		Provider:     entry.Provider,
		CreatedAt:    entry.CreatedAt,
		RegisteredAt: entry.RegisteredAt,
		Environment:  entry.Environment,
	}, nil
}

func (s *FilePushDeviceStore) Unregister(_ context.Context, unregistration PushUnregistration) (bool, error) {
	unregistration.Provider = normalizeUsername(firstString(unregistration.Provider, "webpush"))
	unregistration.Token = strings.TrimSpace(unregistration.Token)
	if err := validatePushUnregistration(unregistration); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return false, err
	}
	key := unregistration.Provider + ":" + unregistration.Token
	entry, ok := db[key]
	if !ok {
		return false, nil
	}
	if normalizeUsername(entry.Username) != normalizeUsername(unregistration.Username) {
		return false, nil
	}
	delete(db, key)
	if err := s.saveLocked(db); err != nil {
		return false, err
	}
	return true, nil
}

func (s *FilePushDeviceStore) TokensForUser(_ context.Context, username string) ([]PushTokenRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	username = normalizeUsername(username)
	out := []PushTokenRecord{}
	registeredAt := []time.Time{}
	for key, entry := range db {
		if normalizeUsername(entry.Username) != username {
			continue
		}
		provider, token, _ := strings.Cut(key, ":")
		out = append(out, PushTokenRecord{
			Username:       entry.Username,
			DeviceToken:    token,
			Platform:       entry.Platform,
			Provider:       firstString(entry.Provider, provider),
			Environment:    entry.Environment,
			InstallationID: entry.InstallationID,
			Locale:         entry.Locale,
			Metadata:       entry.Metadata,
		})
		registeredAt = append(registeredAt, entry.RegisteredAt)
	}

	order := make([]int, len(out))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return registeredAt[order[a]].After(registeredAt[order[b]]) })
	sorted := make([]PushTokenRecord, len(out))
	for i, idx := range order {
		sorted[i] = out[idx]
	}
	return sorted, nil
}

func (s *FilePushDeviceStore) ListTokens(_ context.Context) ([]PushTokenRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	out := []PushTokenRecord{}
	for key, entry := range db {
		provider, token, _ := strings.Cut(key, ":")
		out = append(out, PushTokenRecord{
			Username:       entry.Username,
			DeviceToken:    token,
			Platform:       entry.Platform,
			Provider:       firstString(entry.Provider, provider),
			Environment:    entry.Environment,
			InstallationID: entry.InstallationID,
			Locale:         entry.Locale,
			Metadata:       entry.Metadata,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Username+out[i].Provider+out[i].DeviceToken < out[j].Username+out[j].Provider+out[j].DeviceToken
	})
	return out, nil
}

type filePushEntry struct {
	Username       string         `json:"username"`
	Platform       string         `json:"platform"`
	Provider       string         `json:"provider"`
	Environment    string         `json:"environment,omitempty"`
	InstallationID string         `json:"installation_id,omitempty"`
	Locale         string         `json:"locale,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
	RegisteredAt   time.Time      `json:"registered_at"`
	Metadata       map[string]any `json:"metadata,omitempty"`
}

func (s *FilePushDeviceStore) loadLocked() (map[string]filePushEntry, error) {
	if s.path == "" {
		return map[string]filePushEntry{}, nil
	}
	body, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]filePushEntry{}, nil
		}
		return nil, err
	}
	var out map[string]filePushEntry
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *FilePushDeviceStore) saveLocked(db map[string]filePushEntry) error {
	if s.path == "" {
		return errors.New("push device file path is not configured")
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(db, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return os.WriteFile(s.path, body, 0o600)
}

type SQLPushDeviceStore struct {
	db *sql.DB
}

func NewSQLPushDeviceStore(db *sql.DB) *SQLPushDeviceStore {
	return &SQLPushDeviceStore{db: db}
}

func (s *SQLPushDeviceStore) Register(ctx context.Context, registration PushRegistration) (PushDeviceRecord, error) {
	if err := validatePushRegistration(registration); err != nil {
		return PushDeviceRecord{}, err
	}
	userID, err := s.ensureUser(ctx, registration.Username)
	if err != nil {
		return PushDeviceRecord{}, err
	}
	installationID := registration.InstallationID
	if installationID == "" {
		installationID = registration.Provider + ":" + registration.DeviceToken
	}
	var deviceID string
	var createdAt time.Time
	err = s.db.QueryRowContext(ctx, `
INSERT INTO devices (user_id, platform, installation_id, app_version, device_name, locale, timezone, last_seen_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, now())
ON CONFLICT (platform, installation_id) DO UPDATE SET
  user_id = EXCLUDED.user_id,
  app_version = EXCLUDED.app_version,
  device_name = EXCLUDED.device_name,
  locale = EXCLUDED.locale,
  timezone = EXCLUDED.timezone,
  last_seen_at = now(),
  updated_at = now()
RETURNING id, created_at`,
		userID,
		registration.Platform,
		installationID,
		registration.AppVersion,
		registration.DeviceName,
		registration.Locale,
		registration.Timezone,
	).Scan(&deviceID, &createdAt)
	if err != nil {
		return PushDeviceRecord{}, err
	}
	metadataBody, _ := json.Marshal(registration.Metadata)
	var registeredAt time.Time
	err = s.db.QueryRowContext(ctx, `
INSERT INTO push_tokens (device_id, provider, token, environment, enabled, last_registered_at, invalidated_at, metadata)
VALUES ($1, $2, $3, $4, true, now(), NULL, $5::jsonb)
ON CONFLICT (provider, token) DO UPDATE SET
  device_id = EXCLUDED.device_id,
  environment = EXCLUDED.environment,
  enabled = true,
  last_registered_at = now(),
  invalidated_at = NULL,
  metadata = push_tokens.metadata || EXCLUDED.metadata
RETURNING last_registered_at`,
		deviceID,
		registration.Provider,
		registration.DeviceToken,
		registration.Environment,
		string(metadataBody),
	).Scan(&registeredAt)
	if err != nil {
		return PushDeviceRecord{}, err
	}
	if stablePushInstallationID(registration) {

		if _, err := s.db.ExecContext(ctx, `
UPDATE push_tokens
SET enabled = false,
    invalidated_at = COALESCE(invalidated_at, now()),
    metadata = metadata || $5::jsonb
WHERE device_id = $1
  AND provider = $2
  AND COALESCE(environment, '') = $3
  AND token <> $4
  AND enabled = true`,
			deviceID,
			registration.Provider,
			registration.Environment,
			registration.DeviceToken,
			mustJSON(map[string]any{"superseded_at": time.Now().UTC().Format(time.RFC3339)}),
		); err != nil {
			log.Printf("[jclaw-worker] push token supersede failed provider=%s: %v", registration.Provider, err)
		}
	}
	return PushDeviceRecord{
		Username:     registration.Username,
		Platform:     registration.Platform,
		Provider:     registration.Provider,
		CreatedAt:    createdAt,
		RegisteredAt: registeredAt,
		Environment:  registration.Environment,
	}, nil
}

func (s *SQLPushDeviceStore) Unregister(ctx context.Context, unregistration PushUnregistration) (bool, error) {
	unregistration.Provider = normalizeUsername(firstString(unregistration.Provider, "webpush"))
	unregistration.Token = strings.TrimSpace(unregistration.Token)
	if err := validatePushUnregistration(unregistration); err != nil {
		return false, err
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE push_tokens pt
SET enabled = false,
    invalidated_at = COALESCE(invalidated_at, now()),
    metadata = pt.metadata || $4::jsonb
FROM devices d
JOIN users u ON u.id = d.user_id
WHERE pt.device_id = d.id
  AND pt.provider = $1
  AND pt.token = $2
  AND lower(u.username) = lower($3)
  AND pt.enabled = true`,
		unregistration.Provider,
		unregistration.Token,
		unregistration.Username,
		mustJSON(map[string]any{"unregistered_at": time.Now().UTC().Format(time.RFC3339)}),
	)
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	return changed > 0, err
}

func (s *SQLPushDeviceStore) TokensForUser(ctx context.Context, username string) ([]PushTokenRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT u.username, d.id::text, pt.token, d.platform, pt.provider, COALESCE(pt.environment, ''),
       COALESCE(d.installation_id, ''), COALESCE(d.locale, ''), COALESCE(pt.metadata, '{}'::jsonb)::text
FROM push_tokens pt
JOIN devices d ON d.id = pt.device_id
JOIN users u ON u.id = d.user_id
WHERE lower(u.username) = lower($1)
  AND pt.enabled = true
  AND pt.invalidated_at IS NULL
ORDER BY pt.last_registered_at DESC`, username)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PushTokenRecord{}
	for rows.Next() {
		var record PushTokenRecord
		var metadataRaw string
		if err := rows.Scan(&record.Username, &record.DeviceID, &record.DeviceToken, &record.Platform, &record.Provider, &record.Environment, &record.InstallationID, &record.Locale, &metadataRaw); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(metadataRaw), &record.Metadata)
		out = append(out, record)
	}
	return out, rows.Err()
}

func (s *SQLPushDeviceStore) ListTokens(ctx context.Context) ([]PushTokenRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT u.username, d.id::text, pt.token, d.platform, pt.provider, COALESCE(pt.environment, ''),
       COALESCE(d.installation_id, ''), COALESCE(d.locale, ''), COALESCE(pt.metadata, '{}'::jsonb)::text
FROM push_tokens pt
JOIN devices d ON d.id = pt.device_id
JOIN users u ON u.id = d.user_id
WHERE pt.enabled = true
  AND pt.invalidated_at IS NULL
ORDER BY pt.last_registered_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PushTokenRecord{}
	for rows.Next() {
		var record PushTokenRecord
		var metadataRaw string
		if err := rows.Scan(&record.Username, &record.DeviceID, &record.DeviceToken, &record.Platform, &record.Provider, &record.Environment, &record.InstallationID, &record.Locale, &metadataRaw); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(metadataRaw), &record.Metadata)
		out = append(out, record)
	}
	return out, rows.Err()
}

func (s *SQLPushDeviceStore) ensureUser(ctx context.Context, username string) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `
INSERT INTO users (username, display_name, status, source)
VALUES ($1, $1, 'active', 'push')
ON CONFLICT (username) DO UPDATE SET updated_at = now()
RETURNING id`, username).Scan(&id)
	return id, err
}

func stablePushInstallationID(registration PushRegistration) bool {
	id := strings.TrimSpace(registration.InstallationID)
	if id == "" {
		return false
	}
	token := strings.TrimSpace(registration.DeviceToken)
	return id != registration.Provider+":"+token && id != "voip:"+token
}

func validatePushRegistration(registration PushRegistration) error {
	if registration.Username == "" {
		return errors.New("no session")
	}
	if registration.DeviceToken == "" {
		return errors.New("invalid device_token")
	}
	if registration.Platform != "ios" && registration.Platform != "android" && registration.Platform != "web" {
		return errors.New("invalid platform (ios|android|web)")
	}
	if registration.Provider != "apns" && registration.Provider != "apns-voip" && registration.Provider != "fcm" && registration.Provider != "webpush" {
		return errors.New("invalid provider")
	}
	if registration.Provider == "apns-voip" && registration.Platform != "ios" {
		return errors.New("invalid platform (ios)")
	}
	if registration.Platform == "ios" {
		if len(registration.DeviceToken) < 32 || len(registration.DeviceToken) > 512 || !isHex(registration.DeviceToken) {
			return errors.New("invalid device_token")
		}
		if registration.Environment == "" {
			registration.Environment = "production"
		}
		if registration.Environment != "development" && registration.Environment != "production" {
			return errors.New("invalid aps_environment (development|production)")
		}
	}
	if registration.Platform == "android" && (len(registration.DeviceToken) < 20 || len(registration.DeviceToken) > 4096 || strings.ContainsAny(registration.DeviceToken, " \t\r\n")) {
		return errors.New("invalid device_token")
	}
	return nil
}

func validatePushUnregistration(unregistration PushUnregistration) error {
	if unregistration.Username == "" {
		return errors.New("no session")
	}
	if strings.TrimSpace(unregistration.Token) == "" {
		return errors.New("endpoint required")
	}
	if unregistration.Provider != "apns" && unregistration.Provider != "apns-voip" && unregistration.Provider != "fcm" && unregistration.Provider != "webpush" {
		return errors.New("invalid provider")
	}
	return nil
}

func isHex(value string) bool {
	for _, ch := range value {
		if (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F') {
			continue
		}
		return false
	}
	return true
}
