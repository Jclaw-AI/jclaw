package bootstrap

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/registry"
)

func TestLoadAppSources(t *testing.T) {
	path := filepath.Join(t.TempDir(), "apps.json")
	if err := os.WriteFile(path, []byte(`[
		{"base_url":" http://127.0.0.1:4101/ "},
		{"base_url":"https://example.com/crm?ignored=1","manifest":{"id":"legacy-dashboard","name":"旧后台","type":"ui-app","version":"legacy","health":"/healthz","entry":"/"}}
	]`), 0o644); err != nil {
		t.Fatalf("WriteFile() returned error: %v", err)
	}

	sources, err := LoadAppSources(path)
	if err != nil {
		t.Fatalf("LoadAppSources() returned error: %v", err)
	}
	if len(sources) != 2 {
		t.Fatalf("len(sources) = %d, want 2", len(sources))
	}
	if sources[0].BaseURL != "http://127.0.0.1:4101/" {
		t.Fatalf("sources[0].BaseURL = %q, want trimmed url", sources[0].BaseURL)
	}
	if sources[1].Manifest == nil || sources[1].Manifest.ID != "legacy-dashboard" {
		t.Fatalf("sources[1].Manifest = %+v, want legacy-dashboard", sources[1].Manifest)
	}
}

func TestLoadAppSourcesRejectsBadConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "apps.json")
	if err := os.WriteFile(path, []byte(`[{"base_url":"ftp://example.com"}]`), 0o644); err != nil {
		t.Fatalf("WriteFile() returned error: %v", err)
	}

	if _, err := LoadAppSources(path); err == nil {
		t.Fatal("LoadAppSources() returned nil error, want unsupported scheme error")
	}
}

func TestRegisterAppsRegistersAllAndReportsFailures(t *testing.T) {
	registrar := &fakeRegistrar{
		failures: map[string]error{
			"http://down.local": errFakeDown,
		},
	}

	results := RegisterApps(context.Background(), registrar, []AppSource{
		{BaseURL: "http://crm.local"},
		{BaseURL: "http://down.local"},
		{BaseURL: "http://crm.local"},
	})

	if len(results) != 3 {
		t.Fatalf("len(results) = %d, want 3", len(results))
	}
	if results[0].Err != nil {
		t.Fatalf("first result error = %v, want nil", results[0].Err)
	}
	if results[0].Record.ID != "crm" {
		t.Fatalf("first record id = %q, want crm", results[0].Record.ID)
	}
	if results[1].Err == nil {
		t.Fatal("second result error is nil, want downstream failure")
	}
	if results[2].Err == nil {
		t.Fatal("third result error is nil, want duplicate base_url error")
	}
	if len(registrar.calls) != 2 {
		t.Fatalf("registrar calls = %d, want 2", len(registrar.calls))
	}
}

func TestRegisterAppsSupportsStaticManifest(t *testing.T) {
	registrar := &fakeRegistrar{}

	results := RegisterApps(context.Background(), registrar, []AppSource{
		{
			BaseURL: "http://legacy.local",
			Manifest: &manifest.Manifest{
				ID:      "legacy-dashboard",
				Name:    "旧后台",
				Type:    manifest.TypeUIApp,
				Version: "legacy",
				Health:  "/healthz",
				Entry:   "/",
			},
		},
	})

	if len(results) != 1 {
		t.Fatalf("len(results) = %d, want 1", len(results))
	}
	if results[0].Err != nil {
		t.Fatalf("result error = %v, want nil", results[0].Err)
	}
	if results[0].Record.ID != "legacy-dashboard" {
		t.Fatalf("record ID = %q, want legacy-dashboard", results[0].Record.ID)
	}
	if len(registrar.staticCalls) != 1 {
		t.Fatalf("static calls = %d, want 1", len(registrar.staticCalls))
	}
}

var errFakeDown = &fakeError{"down"}

type fakeRegistrar struct {
	calls       []string
	staticCalls []string
	failures    map[string]error
}

func (f *fakeRegistrar) Register(_ context.Context, rawBaseURL string) (registry.AppRecord, error) {
	f.calls = append(f.calls, rawBaseURL)
	if err := f.failures[rawBaseURL]; err != nil {
		return registry.AppRecord{}, err
	}
	return registry.AppRecord{
		ID:      "crm",
		BaseURL: rawBaseURL,
		Status:  "online",
		Manifest: manifest.Manifest{
			ID:   "crm",
			Name: "客户管理",
			Type: manifest.TypeUIApp,
		},
	}, nil
}

func (f *fakeRegistrar) RegisterStatic(_ context.Context, rawBaseURL string, m manifest.Manifest) (registry.AppRecord, error) {
	f.staticCalls = append(f.staticCalls, rawBaseURL)
	return registry.AppRecord{
		ID:       m.ID,
		BaseURL:  rawBaseURL,
		Status:   "online",
		Manifest: m,
	}, nil
}

type fakeError struct {
	message string
}

func (e *fakeError) Error() string {
	return e.message
}
