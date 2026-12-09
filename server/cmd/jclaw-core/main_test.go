package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/bootstrap"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/registry"
)

func TestProductionRuntimeConfigValidation(t *testing.T) {
	cfg := validProductionCoreRuntimeConfig(t)
	if err := cfg.ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error for valid production config: %v", err)
	}

	fileConfig := cfg
	fileConfig.RegistryStoreMode = "file"
	fileConfig.DataDir = filepath.Join(t.TempDir(), "core")
	fileConfig.DatabaseURL = ""
	fileConfig.SessionSecret = ""
	if err := fileConfig.ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error for file registry config: %v", err)
	}

	cases := []struct {
		name       string
		mutate     func(*RuntimeConfig)
		wantReason string
	}{
		{
			name:       "missing database for postgres registry",
			mutate:     func(c *RuntimeConfig) { c.DatabaseURL = "" },
			wantReason: "database_url_required",
		},
		{
			name:       "invalid database URL",
			mutate:     func(c *RuntimeConfig) { c.DatabaseURL = "://bad-url" },
			wantReason: "database_url_invalid",
		},
		{
			name:       "missing session secret",
			mutate:     func(c *RuntimeConfig) { c.SessionSecret = "" },
			wantReason: "session_secret_required",
		},
		{
			name:       "invalid registry store mode",
			mutate:     func(c *RuntimeConfig) { c.RegistryStoreMode = "memory" },
			wantReason: "registry_store_mode_invalid",
		},
		{
			name:       "missing vue frontend directory",
			mutate:     func(c *RuntimeConfig) { c.VueFrontendDir = "" },
			wantReason: "vue_frontend_dir_required",
		},
		{
			name:       "missing legacy route config",
			mutate:     func(c *RuntimeConfig) { c.LegacyRoutesConfig = filepath.Join(t.TempDir(), "missing.json") },
			wantReason: "legacy_routes_config_unreadable",
		},
		{
			name:       "missing apps config",
			mutate:     func(c *RuntimeConfig) { c.AppsConfig = filepath.Join(t.TempDir(), "missing.json") },
			wantReason: "apps_config_unreadable",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			candidate := cfg
			tt.mutate(&candidate)
			err := candidate.ValidateRuntimeConfig()
			if err == nil {
				t.Fatal("ValidateRuntimeConfig() returned nil, want error")
			}
			if !strings.Contains(err.Error(), tt.wantReason) {
				t.Fatalf("ValidateRuntimeConfig() error = %v, want %s", err, tt.wantReason)
			}
		})
	}
}

func TestDevelopmentRuntimeConfigValidationIsLenient(t *testing.T) {
	if err := (RuntimeConfig{Environment: "dev"}).ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error in dev mode: %v", err)
	}
}

func TestConfigFromEnvUsesStrictProductionWithoutDevGuessing(t *testing.T) {
	clearCoreRuntimeEnv(t)
	t.Setenv("JCLAW_ENV", "production")
	t.Setenv("JCLAW_CORE_REGISTRY_STORE", "postgres")

	cfg := ConfigFromEnv()
	if cfg.Environment != "production" {
		t.Fatalf("Environment = %q, want production", cfg.Environment)
	}
	err := cfg.ValidateRuntimeConfig()
	if err == nil {
		t.Fatal("ValidateRuntimeConfig() returned nil, want production runtime config failure")
	}
	for _, want := range []string{
		"database_url_required",
		"session_secret_required",
		"frontend_dir_required",
		"vue_frontend_dir_required",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want reason %q", err.Error(), want)
		}
	}
}

func TestCoreReadinessReportsStoreFailures(t *testing.T) {
	cfg := validProductionCoreRuntimeConfig(t)
	readiness := coreReadiness{config: cfg}
	failures := readiness.Failures()
	for _, want := range []string{"registry_store_uninitialized", "database_uninitialized", "authz_database_uninitialized"} {
		if !containsString(failures, want) {
			t.Fatalf("failures = %#v, want %s", failures, want)
		}
	}

	store, err := registry.NewStore("")
	if err != nil {
		t.Fatalf("NewStore() returned error: %v", err)
	}
	fileCfg := cfg
	fileCfg.RegistryStoreMode = "file"
	fileCfg.DatabaseURL = ""
	fileCfg.SessionSecret = ""
	fileCfg.DataDir = filepath.Join(t.TempDir(), "core")
	if failures := (coreReadiness{config: fileCfg, store: store}).Failures(); len(failures) != 0 {
		t.Fatalf("file readiness failures = %#v, want none", failures)
	}
}

func TestCheckReadyUsesLocalReadyzEndpoint(t *testing.T) {
	readyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			t.Fatalf("path = %s, want /readyz", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer readyServer.Close()
	if err := CheckReady(context.Background(), readyServer.Listener.Addr().String()); err != nil {
		t.Fatalf("CheckReady() returned error: %v", err)
	}

	notReadyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "not ready", http.StatusServiceUnavailable)
	}))
	defer notReadyServer.Close()
	if err := CheckReady(context.Background(), notReadyServer.Listener.Addr().String()); err == nil {
		t.Fatal("CheckReady() returned nil, want non-ready error")
	}
}

func TestReadyURLFromAddr(t *testing.T) {
	cases := map[string]string{
		"":                  "http://127.0.0.1:4100/readyz",
		":4100":             "http://127.0.0.1:4100/readyz",
		"0.0.0.0:4100":      "http://127.0.0.1:4100/readyz",
		"127.0.0.1:4100":    "http://127.0.0.1:4100/readyz",
		"http://test:4100/": "http://test:4100/readyz",
	}
	for input, want := range cases {
		if got := ReadyURLFromAddr(input); got != want {
			t.Fatalf("ReadyURLFromAddr(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestRefreshAppsReconcilesConfiguredDynamicManifests(t *testing.T) {
	registrar := &countingRegistrar{calls: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go refreshApps(ctx, registrar, []bootstrap.AppSource{{BaseURL: "http://activity.local"}}, time.Millisecond)

	select {
	case <-registrar.calls:
	case <-time.After(time.Second):
		t.Fatal("refreshApps did not reconcile configured apps")
	}
}

type countingRegistrar struct {
	calls chan struct{}
}

func (r *countingRegistrar) Register(_ context.Context, rawBaseURL string) (registry.AppRecord, error) {
	select {
	case r.calls <- struct{}{}:
	default:
	}
	return registry.AppRecord{
		ID: "jclaw-activity", BaseURL: rawBaseURL, Status: "online",
		Manifest: manifest.Manifest{ID: "jclaw-activity", Name: "Activity", Type: manifest.TypeAPIService},
	}, nil
}

func validProductionCoreRuntimeConfig(t *testing.T) RuntimeConfig {
	t.Helper()
	dir := t.TempDir()
	frontend := filepath.Join(dir, "frontend")
	vue := filepath.Join(dir, "vue")
	for _, path := range []string{frontend, vue} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	legacyConfig := filepath.Join(dir, "cutover-routes.json")
	appsConfig := filepath.Join(dir, "apps.json")
	for _, path := range []string{legacyConfig, appsConfig} {
		if err := os.WriteFile(path, []byte("[]"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return RuntimeConfig{
		Environment:        "production",
		Addr:               ":4100",
		RegistryStoreMode:  "postgres",
		DatabaseURL:        "postgres://jclaw:secret@127.0.0.1:5432/jclaw?sslmode=disable",
		SessionSecret:      "core-session-secret",
		FrontendDir:        frontend,
		VueFrontendDir:     vue,
		LegacyRoutesConfig: legacyConfig,
		AppsConfig:         appsConfig,
	}
}

func clearCoreRuntimeEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"JCLAW_ENV",
		"APP_ENV",
		"ENVIRONMENT",
		"JCLAW_CORE_ADDR",
		"JCLAW_CORE_DATA_DIR",
		"JCLAW_CORE_REGISTRY_STORE",
		"JCLAW_DATABASE_URL",
		"DATABASE_URL",
		"JCLAW_CORE_SESSION_SECRET",
		"JCLAW_AUTH_SESSION_SECRET",
		"DASHBOARD_SESSION_SECRET",
		"JCLAW_CORE_FRONTEND_DIR",
		"JCLAW_CORE_VUE_FRONTEND_DIR",
		"JCLAW_CORE_LEGACY_ROUTES_CONFIG",
		"JCLAW_CORE_APPS_CONFIG",
	} {
		t.Setenv(key, "")
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
