package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
)

const ManifestPath = "/.well-known/jclaw-app.json"

var ErrAppExists = errors.New("app already registered")

type Registry struct {
	store  AppStore
	client *http.Client

	noRedirectClient *http.Client
}

func New(store AppStore) *Registry {
	return &Registry{
		store: store,
		client: &http.Client{
			Timeout: 5 * time.Second,
		},
		noRedirectClient: &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (r *Registry) Register(ctx context.Context, rawBaseURL string) (AppRecord, error) {
	return r.register(ctx, rawBaseURL, r.client, false)
}

func (r *Registry) RegisterNew(ctx context.Context, rawBaseURL string) (AppRecord, error) {
	return r.register(ctx, rawBaseURL, r.noRedirectClient, true)
}

func (r *Registry) register(ctx context.Context, rawBaseURL string, client *http.Client, rejectExisting bool) (AppRecord, error) {
	baseURL, err := manifest.NormalizeBaseURL(rawBaseURL)
	if err != nil {
		return AppRecord{}, err
	}
	m, err := r.fetchManifestWith(ctx, client, manifest.JoinURL(baseURL, ManifestPath))
	if err != nil {
		return AppRecord{}, err
	}
	if err := m.Validate(); err != nil {
		return AppRecord{}, err
	}
	if rejectExisting {
		if _, exists := r.store.Get(m.ID); exists {
			return AppRecord{}, fmt.Errorf("%w: %q", ErrAppExists, m.ID)
		}
	}

	record := AppRecord{
		ID:       m.ID,
		BaseURL:  baseURL.String(),
		Manifest: m,
		Status:   "registered",
	}
	record = r.checkHealthWith(ctx, client, record)
	if err := r.store.Upsert(record); err != nil {
		return AppRecord{}, err
	}
	return record, nil
}

func (r *Registry) RegisterStatic(ctx context.Context, rawBaseURL string, m manifest.Manifest) (AppRecord, error) {
	baseURL, err := manifest.NormalizeBaseURL(rawBaseURL)
	if err != nil {
		return AppRecord{}, err
	}
	if err := m.Validate(); err != nil {
		return AppRecord{}, err
	}
	record := AppRecord{
		ID:       m.ID,
		BaseURL:  baseURL.String(),
		Manifest: m,
		Status:   "registered",
	}
	record = r.checkHealth(ctx, record)
	if err := r.store.Upsert(record); err != nil {
		return AppRecord{}, err
	}
	return record, nil
}

func (r *Registry) Refresh(ctx context.Context, id string) (AppRecord, error) {
	record, ok := r.store.Get(id)
	if !ok {
		return AppRecord{}, fmt.Errorf("app %q not found", id)
	}
	baseURL, err := manifest.NormalizeBaseURL(record.BaseURL)
	if err != nil {
		return AppRecord{}, err
	}
	m, err := r.fetchManifest(ctx, manifest.JoinURL(baseURL, ManifestPath))
	if err != nil {
		record.Status = "offline"
		record.LastCheckedAt = time.Now().UTC()
		record.LastError = err.Error()
		_ = r.store.Upsert(record)
		return record, err
	}
	if err := m.Validate(); err != nil {
		return AppRecord{}, err
	}
	record.Manifest = m
	record = r.checkHealth(ctx, record)
	if err := r.store.Upsert(record); err != nil {
		return AppRecord{}, err
	}
	return record, nil
}

func (r *Registry) CheckHealth(ctx context.Context, id string) (AppRecord, error) {
	record, ok := r.store.Get(id)
	if !ok {
		return AppRecord{}, fmt.Errorf("app %q not found", id)
	}
	record = r.checkHealth(ctx, record)
	if err := r.store.Upsert(record); err != nil {
		return AppRecord{}, err
	}
	return record, nil
}

func (r *Registry) fetchManifest(ctx context.Context, url string) (manifest.Manifest, error) {
	return r.fetchManifestWith(ctx, r.client, url)
}

func (r *Registry) fetchManifestWith(ctx context.Context, client *http.Client, url string) (manifest.Manifest, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return manifest.Manifest{}, err
	}
	res, err := client.Do(req)
	if err != nil {
		return manifest.Manifest{}, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return manifest.Manifest{}, fmt.Errorf("manifest returned HTTP %d", res.StatusCode)
	}
	var m manifest.Manifest
	if err := json.NewDecoder(res.Body).Decode(&m); err != nil {
		return manifest.Manifest{}, err
	}
	return m, nil
}

func (r *Registry) checkHealth(ctx context.Context, record AppRecord) AppRecord {
	return r.checkHealthWith(ctx, r.client, record)
}

func (r *Registry) checkHealthWith(ctx context.Context, client *http.Client, record AppRecord) AppRecord {
	record.LastCheckedAt = time.Now().UTC()
	baseURL, err := manifest.NormalizeBaseURL(record.BaseURL)
	if err != nil {
		record.Status = "offline"
		record.LastError = err.Error()
		return record
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifest.JoinURL(baseURL, record.Manifest.HealthPath()), nil)
	if err != nil {
		record.Status = "offline"
		record.LastError = err.Error()
		return record
	}
	res, err := client.Do(req)
	if err != nil {
		record.Status = "offline"
		record.LastError = err.Error()
		return record
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		record.Status = "offline"
		record.LastError = fmt.Sprintf("health returned HTTP %d", res.StatusCode)
		return record
	}
	record.Status = "online"
	record.LastError = ""
	return record
}
