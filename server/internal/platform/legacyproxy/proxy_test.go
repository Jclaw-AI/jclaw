package legacyproxy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestMatchUsesLongestRoute(t *testing.T) {
	proxy, err := New([]Route{
		{ID: "api", PathPrefix: "/api/", TargetBaseURL: "http://example.com"},
		{ID: "chat-stream", PathPrefix: "/api/chat/stream", TargetBaseURL: "http://example.com"},
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	route, ok := proxy.Match(http.MethodPost, "/api/chat/stream")
	if !ok {
		t.Fatal("Match() returned false")
	}
	if route.ID != "chat-stream" {
		t.Fatalf("route.ID = %q, want chat-stream", route.ID)
	}
}

func TestProxyForwardsPathQueryAndHeaders(t *testing.T) {
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/legacy/api/tasks" {
			t.Fatalf("path = %q, want /legacy/api/tasks", r.URL.Path)
		}
		if r.URL.RawQuery != "status=open" {
			t.Fatalf("query = %q, want status=open", r.URL.RawQuery)
		}
		if r.Header.Get("X-JClaw-Cutover-Route") != "dashboard-api" {
			t.Fatalf("cutover header = %q, want dashboard-api", r.Header.Get("X-JClaw-Cutover-Route"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer legacy.Close()

	proxy, err := New([]Route{
		{
			ID:            "dashboard-api",
			PathPrefix:    "/api/",
			TargetBaseURL: legacy.URL + "/legacy",
		},
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/tasks?status=open", nil)
	res := httptest.NewRecorder()
	proxy.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
}

func TestStripPrefixAndTargetPrefix(t *testing.T) {
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/admin/login" {
			t.Fatalf("path = %q, want /admin/login", r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer legacy.Close()

	proxy, err := New([]Route{
		{
			ID:            "admin",
			PathPrefix:    "/legacy-admin/",
			TargetBaseURL: legacy.URL,
			TargetPrefix:  "/admin",
			StripPrefix:   true,
		},
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/legacy-admin/login", nil)
	res := httptest.NewRecorder()
	proxy.ServeHTTP(res, req)

	if res.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body=%s", res.Code, res.Body.String())
	}
}

func TestLoadAcceptsObjectConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "routes.json")
	if err := os.WriteFile(path, []byte(`{
		"routes": [
			{"id":"api","path_prefix":"/api/","target_base_url":"http://127.0.0.1:3500"}
		]
	}`), 0o644); err != nil {
		t.Fatalf("WriteFile() returned error: %v", err)
	}

	proxy, err := Load(path)
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}
	route, ok := proxy.Match(http.MethodGet, "/api/tasks")
	if !ok {
		t.Fatal("Match() returned false")
	}
	if route.ID != "api" {
		t.Fatalf("route.ID = %q, want api", route.ID)
	}
}

func TestExampleRoutesSendChatTaskActionToChatService(t *testing.T) {
	proxy, err := Load(filepath.Join("..", "..", "..", "config", "cutover-routes.example.json"))
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}
	route, ok := proxy.Match(http.MethodPost, "/api/chat/task-action")
	if !ok {
		t.Fatal("Match() returned false")
	}
	if route.ID != "jclaw-chat-api-chat-nested" {
		t.Fatalf("route.ID = %q, want jclaw-chat-api-chat-nested", route.ID)
	}
	if route.TargetBaseURL != "http://127.0.0.1:3464" {
		t.Fatalf("route.TargetBaseURL = %q, want jclaw-chat", route.TargetBaseURL)
	}
}

func TestRoutesAndCheckTargets(t *testing.T) {
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer legacy.Close()

	proxy, err := New([]Route{
		{ID: "api", PathPrefix: "/api/", TargetBaseURL: legacy.URL},
		{ID: "login", PathPrefix: "/login", TargetBaseURL: legacy.URL},
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	routes := proxy.Routes()
	if len(routes) != 2 {
		t.Fatalf("len(routes) = %d, want 2", len(routes))
	}
	statuses := proxy.RouteStatuses()
	if len(statuses) != 2 || statuses[0].HitCount != 0 || statuses[1].HitCount != 0 {
		t.Fatalf("route statuses = %+v, want two zero-hit routes", statuses)
	}

	health := proxy.CheckTargets(context.Background(), legacy.Client())
	if len(health) != 1 {
		t.Fatalf("len(health) = %d, want 1", len(health))
	}
	if !health[0].OK || health[0].Status != http.StatusNoContent {
		t.Fatalf("health = %+v, want ok 204", health[0])
	}
}
