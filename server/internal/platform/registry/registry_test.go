package registry

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
)

func TestRegisterFetchesManifestChecksHealthAndPersists(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case ManifestPath:
			writeTestJSON(w, manifest.Manifest{
				ID:      "crm",
				Name:    "客户管理",
				Type:    manifest.TypeUIApp,
				Version: "0.1.0",
				Health:  "/healthz",
				Entry:   "/",
				Menus: []manifest.MenuItem{
					{Key: "crm.customers", Label: "客户", Path: "/customers"},
				},
			})
		case "/healthz":
			writeTestJSON(w, map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer app.Close()

	storePath := filepath.Join(t.TempDir(), "apps.json")
	store, err := NewStore(storePath)
	if err != nil {
		t.Fatalf("NewStore() returned error: %v", err)
	}

	record, err := New(store).Register(context.Background(), app.URL)
	if err != nil {
		t.Fatalf("Register() returned error: %v", err)
	}
	if record.ID != "crm" {
		t.Fatalf("record.ID = %q, want crm", record.ID)
	}
	if record.Status != "online" {
		t.Fatalf("record.Status = %q, want online", record.Status)
	}
	if record.LastError != "" {
		t.Fatalf("record.LastError = %q, want empty", record.LastError)
	}

	loaded, err := NewStore(storePath)
	if err != nil {
		t.Fatalf("NewStore(reload) returned error: %v", err)
	}
	persisted, ok := loaded.Get("crm")
	if !ok {
		t.Fatal("persisted record not found")
	}
	if persisted.Manifest.Name != "客户管理" {
		t.Fatalf("persisted.Manifest.Name = %q, want 客户管理", persisted.Manifest.Name)
	}
}

func TestRegisterStaticChecksHealthAndPersists(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		writeTestJSON(w, map[string]any{"ok": true})
	}))
	defer app.Close()

	store, err := NewStore("")
	if err != nil {
		t.Fatalf("NewStore() returned error: %v", err)
	}

	record, err := New(store).RegisterStatic(context.Background(), app.URL, manifest.Manifest{
		ID:      "legacy-dashboard",
		Name:    "旧后台",
		Type:    manifest.TypeUIApp,
		Version: "legacy",
		Health:  "/healthz",
		Entry:   "/",
	})
	if err != nil {
		t.Fatalf("RegisterStatic() returned error: %v", err)
	}
	if record.Status != "online" {
		t.Fatalf("record.Status = %q, want online", record.Status)
	}
	persisted, ok := store.Get("legacy-dashboard")
	if !ok {
		t.Fatal("persisted static record not found")
	}
	if persisted.BaseURL != app.URL {
		t.Fatalf("persisted.BaseURL = %q, want %q", persisted.BaseURL, app.URL)
	}
}

func TestRefreshMarksAppOfflineWhenManifestCannotBeFetched(t *testing.T) {
	store, err := NewStore("")
	if err != nil {
		t.Fatalf("NewStore() returned error: %v", err)
	}
	if err := store.Upsert(AppRecord{
		ID:      "crm",
		BaseURL: "http://127.0.0.1:1",
		Manifest: manifest.Manifest{
			ID:     "crm",
			Name:   "客户管理",
			Type:   manifest.TypeUIApp,
			Health: "/healthz",
		},
		Status: "online",
	}); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}

	_, err = New(store).Refresh(context.Background(), "crm")
	if err == nil {
		t.Fatal("Refresh() returned nil error, want connection error")
	}

	record, ok := store.Get("crm")
	if !ok {
		t.Fatal("record not found after refresh")
	}
	if record.Status != "offline" {
		t.Fatalf("record.Status = %q, want offline", record.Status)
	}
	if record.LastError == "" {
		t.Fatal("record.LastError is empty, want fetch error")
	}
}

func TestCheckHealthUpdatesStatus(t *testing.T) {
	healthy := true
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		if !healthy {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		writeTestJSON(w, map[string]any{"ok": true})
	}))
	defer app.Close()

	store, err := NewStore("")
	if err != nil {
		t.Fatalf("NewStore() returned error: %v", err)
	}
	if err := store.Upsert(AppRecord{
		ID:      "crm",
		BaseURL: app.URL,
		Manifest: manifest.Manifest{
			ID:     "crm",
			Name:   "客户管理",
			Type:   manifest.TypeUIApp,
			Health: "/healthz",
		},
	}); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}

	record, err := New(store).CheckHealth(context.Background(), "crm")
	if err != nil {
		t.Fatalf("CheckHealth() returned error: %v", err)
	}
	if record.Status != "online" {
		t.Fatalf("healthy status = %q, want online", record.Status)
	}

	healthy = false
	record, err = New(store).CheckHealth(context.Background(), "crm")
	if err != nil {
		t.Fatalf("CheckHealth(unhealthy) returned error: %v", err)
	}
	if record.Status != "offline" {
		t.Fatalf("unhealthy status = %q, want offline", record.Status)
	}
	if record.LastError == "" {
		t.Fatal("LastError is empty after unhealthy check")
	}
}

func writeTestJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(value)
}
