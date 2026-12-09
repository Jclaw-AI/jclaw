package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/legacyproxy"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/registry"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func TestGoogleLoginHandshakeSkipsActiveSessionValidation(t *testing.T) {
	for _, path := range []string{
		"/api/auth/google/desktop/start",
		"/api/auth/google/desktop/exchange",
	} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		if shouldValidateActiveSession(req) {
			t.Fatalf("%s must remain reachable when a stale desktop session is being replaced", path)
		}
	}
	if !shouldValidateActiveSession(httptest.NewRequest(http.MethodPost, "/api/auth/google/link", nil)) {
		t.Fatal("Google identity linking must continue to require an active session")
	}
}

func TestMenuReturnsOnlyOnlineAppsAndRewritesPaths(t *testing.T) {
	store := newTestStore(t)
	if err := store.Upsert(registry.AppRecord{
		ID:      "crm",
		BaseURL: "http://example.com",
		Status:  "online",
		Manifest: manifest.Manifest{
			ID:    "crm",
			Name:  "客户管理",
			Type:  manifest.TypeUIApp,
			Entry: "/",
			Menus: []manifest.MenuItem{
				{Key: "crm.customers", Label: "客户", Path: "/customers"},
			},
		},
	}); err != nil {
		t.Fatalf("Upsert(online) returned error: %v", err)
	}
	if err := store.Upsert(registry.AppRecord{
		ID:      "tasks",
		BaseURL: "http://example.com",
		Status:  "offline",
		Manifest: manifest.Manifest{
			ID:    "tasks",
			Name:  "任务",
			Type:  manifest.TypeUIApp,
			Menus: []manifest.MenuItem{{Key: "tasks.inbox", Label: "任务", Path: "/inbox"}},
		},
	}); err != nil {
		t.Fatalf("Upsert(offline) returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/menu", nil)
	res := httptest.NewRecorder()
	newMenuAdminTestServer(t, store).ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}

	var body struct {
		Menus []struct {
			AppID string              `json:"app_id"`
			Menus []manifest.MenuItem `json:"menus"`
		} `json:"menus"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatalf("response JSON decode failed: %v", err)
	}
	if len(body.Menus) != 1 {
		t.Fatalf("menu group count = %d, want 1", len(body.Menus))
	}
	if body.Menus[0].AppID != "crm" {
		t.Fatalf("AppID = %q, want crm", body.Menus[0].AppID)
	}
	if got := body.Menus[0].Menus[0].Path; got != "/apps/crm/customers" {
		t.Fatalf("menu path = %q, want /apps/crm/customers", got)
	}
}

func TestMenuIncludesUISectionsAndRoutes(t *testing.T) {
	store := newTestStore(t)
	if err := store.Upsert(registry.AppRecord{
		ID:      "admin",
		BaseURL: "http://example.com",
		Status:  "online",
		Manifest: manifest.Manifest{
			ID:    "admin",
			Name:  "管理中心",
			Type:  manifest.TypeAPIService,
			Entry: "/api/admin/compat",
			Menus: []manifest.MenuItem{
				{Key: "admin.settings", Label: "系统设置", Path: "/api/settings", Permission: "admin.settings", Order: 20, UIPaths: []string{"/vue/admin?tab=system", "/vue/admin?tab=holidays"}, UISection: "admin"},
				{Key: "library.home", Label: "资料库", Path: "/api/library/documents", Permission: "resource.read", Order: 10, UIPath: "/vue/library", UISection: "library"},
			},
		},
	}); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/menu", nil)
	res := httptest.NewRecorder()
	newMenuAdminTestServer(t, store).ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}

	var body struct {
		Source     string `json:"source"`
		UISections []struct {
			Key   string `json:"key"`
			Label string `json:"label"`
			Items []struct {
				Key     string   `json:"key"`
				UIPath  string   `json:"ui_path"`
				UIPaths []string `json:"ui_paths"`
			} `json:"items"`
		} `json:"ui_sections"`
		UIRoutes []struct {
			Path        string   `json:"path"`
			Section     string   `json:"section"`
			MenuKeys    []string `json:"menu_keys"`
			Permissions []string `json:"permissions"`
		} `json:"ui_routes"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatalf("response JSON decode failed: %v", err)
	}
	if body.Source != "manifest" {
		t.Fatalf("source = %q, want manifest", body.Source)
	}
	if len(body.UISections) != 2 {
		t.Fatalf("ui_sections len = %d, want 2; body=%s", len(body.UISections), res.Body.String())
	}
	if body.UISections[0].Key != "library" || body.UISections[0].Label != "资料库" {
		t.Fatalf("first ui section = %#v, want library", body.UISections[0])
	}
	if body.UISections[1].Key != "admin" || len(body.UISections[1].Items) != 1 {
		t.Fatalf("admin ui section = %#v", body.UISections[1])
	}
	if body.UISections[1].Items[0].Key != "admin.settings" || len(body.UISections[1].Items[0].UIPaths) != 2 {
		t.Fatalf("admin settings ui item = %#v", body.UISections[1].Items[0])
	}
	if len(body.UIRoutes) != 3 {
		t.Fatalf("ui_routes len = %d, want 3; body=%s", len(body.UIRoutes), res.Body.String())
	}
	var holidaysRoute *struct {
		Path        string   `json:"path"`
		Section     string   `json:"section"`
		MenuKeys    []string `json:"menu_keys"`
		Permissions []string `json:"permissions"`
	}
	for i := range body.UIRoutes {
		if body.UIRoutes[i].Path == "/management/admin?tab=holidays" {
			holidaysRoute = &body.UIRoutes[i]
			break
		}
	}
	if holidaysRoute == nil || holidaysRoute.Section != "admin" {
		t.Fatalf("holidays route missing or invalid: %#v", body.UIRoutes)
	}
	if len(holidaysRoute.MenuKeys) != 1 || holidaysRoute.MenuKeys[0] != "admin.settings" {
		t.Fatalf("holidays route menu keys = %#v", holidaysRoute.MenuKeys)
	}
}

func TestBuildUIMenuItemsKeepsParentGroupsAndInheritedSection(t *testing.T) {
	items := buildUIMenuItems("admin", "管理中心", []manifest.MenuItem{
		{
			Key:       "system",
			Label:     "系统",
			Path:      "/api/system",
			UISection: "admin",
			Children: []manifest.MenuItem{
				{Key: "system.logs", Label: "日志", Path: "/api/logs", UIPath: "/vue/admin?tab=logs"},
			},
		},
	}, "", "", "", "", "", 0, "web-admin")
	if len(items) != 1 {
		t.Fatalf("items len = %d, want 1", len(items))
	}
	if items[0].UISection != "admin" || len(items[0].Children) != 1 {
		t.Fatalf("parent ui item = %#v", items[0])
	}
	if items[0].Children[0].UISection != "admin" || items[0].Children[0].UIPath != "/management/admin?tab=logs" {
		t.Fatalf("child ui item = %#v", items[0].Children[0])
	}
}

func TestFilterMenusByPermission(t *testing.T) {
	items := []manifest.MenuItem{
		{Key: "chat.home", Label: "聊天", Path: "/chat", Permission: "chat.read"},
		{Key: "admin.home", Label: "后台", Path: "/admin", Permission: "admin.system.write"},
		{
			Key:   "people",
			Label: "员工",
			Path:  "/people",
			Children: []manifest.MenuItem{
				{Key: "people.read", Label: "查看员工", Path: "/people", Permission: "people.employee.read"},
				{Key: "people.write", Label: "编辑员工", Path: "/people/edit", Permission: "people.employee.write"},
			},
		},
		{Key: "public", Label: "公开", Path: "/public"},
	}
	permissions := map[string]struct{}{
		"chat.read":            {},
		"people.employee.read": {},
	}

	filtered := filterMenusByPermission(items, permissions, true)
	if len(filtered) != 3 {
		t.Fatalf("filtered menu count = %d, want 3: %#v", len(filtered), filtered)
	}
	if filtered[0].Key != "chat.home" || filtered[1].Key != "people" || filtered[2].Key != "public" {
		t.Fatalf("filtered menu order/keys = %#v", filtered)
	}
	if len(filtered[1].Children) != 1 || filtered[1].Children[0].Key != "people.read" {
		t.Fatalf("filtered children = %#v, want only people.read", filtered[1].Children)
	}

	unfiltered := filterMenusByPermission(items, nil, false)
	if len(unfiltered) != len(items) {
		t.Fatalf("unfiltered menu count = %d, want %d", len(unfiltered), len(items))
	}
}

func TestManifestUpdateImmediatelyAffectsMenu(t *testing.T) {
	store := newTestStore(t)
	if err := store.Upsert(registry.AppRecord{
		ID:      "crm",
		BaseURL: "http://example.com",
		Status:  "online",
		Manifest: manifest.Manifest{
			ID:    "crm",
			Name:  "客户管理",
			Type:  manifest.TypeUIApp,
			Entry: "/",
			Menus: []manifest.MenuItem{
				{Key: "crm.customers", Label: "客户", Path: "/customers"},
			},
		},
	}); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}

	handler := newMenuAdminTestServer(t, store)
	req := httptest.NewRequest(http.MethodPut, "/api/manifests/crm", strings.NewReader(`{
		"id": "crm",
		"name": "客户管理",
		"type": "ui-app",
		"entry": "/",
		"menus": [
			{ "key": "crm.deals", "label": "商机", "path": "/deals" }
		]
	}`))
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("manifest update status = %d, want 200; body=%s", res.Code, res.Body.String())
	}

	menuReq := httptest.NewRequest(http.MethodGet, "/api/menu", nil)
	menuRes := httptest.NewRecorder()
	handler.ServeHTTP(menuRes, menuReq)
	if menuRes.Code != http.StatusOK {
		t.Fatalf("menu status = %d, want 200; body=%s", menuRes.Code, menuRes.Body.String())
	}
	if !strings.Contains(menuRes.Body.String(), `"crm.deals"`) || !strings.Contains(menuRes.Body.String(), `"/apps/crm/deals"`) {
		t.Fatalf("menu did not use updated manifest: %s", menuRes.Body.String())
	}
}

func TestAppProxyInjectsVerifiedIdentityFromSession(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity, ok := requestauth.FromRequest(r, "test-secret")
		if !ok {
			t.Fatal("target server did not accept proxied session")
		}
		if identity.Username != "alice" || identity.Roles != "system_user" {
			t.Fatalf("proxied identity = %#v", identity)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	store := newTestStore(t)
	if err := store.Upsert(registry.AppRecord{
		ID:      "crm",
		BaseURL: target.URL,
		Status:  "online",
		Manifest: manifest.Manifest{
			ID:    "crm",
			Name:  "客户管理",
			Type:  manifest.TypeUIApp,
			Entry: "/",
			Menus: []manifest.MenuItem{{Key: "crm.home", Label: "首页", Path: "/"}},
		},
	}); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}

	handler := New(store, registry.New(store), WithAuthz(nil, "test-secret")).Routes()
	req := httptest.NewRequest(http.MethodGet, "/apps/crm/api/ping", nil)
	req.Header.Set("X-JClaw-Username", "mallory")
	req.Header.Set("X-JClaw-Roles", "system_admin")
	req.Header.Set("X-JClaw-Session", signedSessionToken(t, "test-secret", map[string]any{
		"uid":      "uid-alice",
		"username": "alice",
		"roles":    "system_user",
		"exp":      time.Now().Add(time.Hour).UnixMilli(),
	}))
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
}

func TestCoreRenewsNearExpirySession(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := requestauth.FromRequest(r, "test-secret"); !ok {
			t.Fatal("target server did not accept proxied session")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	store := newTestStore(t)
	if err := store.Upsert(registry.AppRecord{
		ID:      "crm",
		BaseURL: target.URL,
		Status:  "online",
		Manifest: manifest.Manifest{
			ID:    "crm",
			Name:  "客户管理",
			Type:  manifest.TypeUIApp,
			Entry: "/",
			Menus: []manifest.MenuItem{{Key: "crm.home", Label: "首页", Path: "/"}},
		},
	}); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}

	handler := New(store, registry.New(store), WithAuthz(nil, "test-secret", time.Hour)).Routes()
	req := httptest.NewRequest(http.MethodGet, "/apps/crm/api/ping", nil)
	req.Header.Set("X-JClaw-Session", signedSessionToken(t, "test-secret", map[string]any{
		"uid":      "uid-alice",
		"username": "alice",
		"roles":    "system_user",
		"exp":      time.Now().Add(10 * time.Minute).UnixMilli(),
	}))
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
	if got := res.Header().Get(requestauth.RenewedSessionCookieHeader); got == "" {
		t.Fatalf("missing %s header", requestauth.RenewedSessionCookieHeader)
	}
}

func TestLegacyProxyInjectsVerifiedIdentityFromSession(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity, ok := requestauth.FromRequest(r, "test-secret")
		if !ok {
			t.Fatal("target server did not accept proxied session")
		}
		if identity.Username != "alice" {
			t.Fatalf("proxied identity = %#v", identity)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	proxy, err := legacyproxy.New([]legacyproxy.Route{{
		ID:            "dashboard-api",
		PathPrefix:    "/api/",
		TargetBaseURL: target.URL,
	}})
	if err != nil {
		t.Fatalf("legacyproxy.New() returned error: %v", err)
	}

	store := newTestStore(t)
	handler := New(store, registry.New(store), WithLegacyProxy(proxy), WithAuthz(nil, "test-secret")).Routes()
	req := httptest.NewRequest(http.MethodGet, "/api/chat", nil)
	req.Header.Set("X-JClaw-Username", "mallory")
	req.Header.Set("X-JClaw-Session", signedSessionToken(t, "test-secret", map[string]any{"username": "alice", "exp": time.Now().Add(time.Hour).UnixMilli()}))
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
}

func TestManifestMenuDeleteImmediatelyAffectsMenu(t *testing.T) {
	store := newTestStore(t)
	if err := store.Upsert(registry.AppRecord{
		ID:      "crm",
		BaseURL: "http://example.com",
		Status:  "online",
		Manifest: manifest.Manifest{
			ID:    "crm",
			Name:  "客户管理",
			Type:  manifest.TypeUIApp,
			Entry: "/",
			Menus: []manifest.MenuItem{
				{Key: "crm.customers", Label: "客户", Path: "/customers"},
			},
		},
	}); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}

	handler := newMenuAdminTestServer(t, store)
	req := httptest.NewRequest(http.MethodDelete, "/api/manifests/crm/menus/crm.customers", nil)
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("manifest menu delete status = %d, want 200; body=%s", res.Code, res.Body.String())
	}

	menuReq := httptest.NewRequest(http.MethodGet, "/api/menu", nil)
	menuRes := httptest.NewRecorder()
	handler.ServeHTTP(menuRes, menuReq)
	if menuRes.Code != http.StatusOK {
		t.Fatalf("menu status = %d, want 200; body=%s", menuRes.Code, menuRes.Body.String())
	}
	if strings.Contains(menuRes.Body.String(), "crm.customers") {
		t.Fatalf("menu still contains deleted item: %s", menuRes.Body.String())
	}
}

func TestAppProxyForwardsToRegisteredService(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/customers" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-JClaw-App-ID") != "crm" {
			http.Error(w, "missing app header", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("proxied customers"))
	}))
	defer app.Close()

	store := newTestStore(t)
	if err := store.Upsert(registry.AppRecord{
		ID:      "crm",
		BaseURL: app.URL,
		Status:  "online",
		Manifest: manifest.Manifest{
			ID:   "crm",
			Name: "客户管理",
			Type: manifest.TypeUIApp,
		},
	}); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/apps/crm/customers", nil)
	res := httptest.NewRecorder()
	newTestServer(store).ServeHTTP(res, req)

	if res.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", res.Code, res.Body.String())
	}
	if got := res.Body.String(); !strings.Contains(got, "proxied customers") {
		t.Fatalf("body = %q, want proxied response", got)
	}
}

func TestAppProxyRejectsOfflineService(t *testing.T) {
	store := newTestStore(t)
	if err := store.Upsert(registry.AppRecord{
		ID:      "crm",
		BaseURL: "http://example.com",
		Status:  "offline",
		Manifest: manifest.Manifest{
			ID:   "crm",
			Name: "客户管理",
			Type: manifest.TypeUIApp,
		},
	}); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/apps/crm/customers", nil)
	res := httptest.NewRecorder()
	newTestServer(store).ServeHTTP(res, req)

	if res.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502; body=%s", res.Code, res.Body.String())
	}
}

func TestLegacyProxyHandlesUnmigratedRoutes(t *testing.T) {
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tasks" {
			t.Fatalf("legacy path = %q, want /api/tasks", r.URL.Path)
		}
		if r.Header.Get("X-JClaw-Cutover-Route") != "dashboard-api" {
			t.Fatalf("cutover route header = %q, want dashboard-api", r.Header.Get("X-JClaw-Cutover-Route"))
		}
		writeJSON(w, http.StatusOK, map[string]any{"legacy": true})
	}))
	defer legacy.Close()

	proxy, err := legacyproxy.New([]legacyproxy.Route{
		{ID: "dashboard-api", PathPrefix: "/api/", TargetBaseURL: legacy.URL},
	})
	if err != nil {
		t.Fatalf("legacyproxy.New() returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	res := httptest.NewRecorder()
	store := newTestStore(t)
	New(store, registry.New(store), WithLegacyProxy(proxy)).Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), `"legacy":true`) {
		t.Fatalf("body = %q, want legacy response", res.Body.String())
	}
}

func TestCoreRoutesOverrideLegacyProxyFallback(t *testing.T) {
	legacyCalled := false
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legacyCalled = true
		writeJSON(w, http.StatusOK, map[string]any{"legacy": true})
	}))
	defer legacy.Close()

	proxy, err := legacyproxy.New([]legacyproxy.Route{
		{ID: "dashboard-api", PathPrefix: "/api/", TargetBaseURL: legacy.URL},
	})
	if err != nil {
		t.Fatalf("legacyproxy.New() returned error: %v", err)
	}

	store := newTestStore(t)

	req := httptest.NewRequest(http.MethodGet, "/api/menu?surface=web", nil)
	res := httptest.NewRecorder()
	New(store, registry.New(store), WithLegacyProxy(proxy)).Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
	if legacyCalled {
		t.Fatal("legacy proxy was called for /api/menu")
	}
	if !strings.Contains(res.Body.String(), `"menus"`) {
		t.Fatalf("body = %q, want core menu response", res.Body.String())
	}
}

func TestCutoverRoutesAndHealth(t *testing.T) {
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			w.WriteHeader(http.StatusNoContent)
		case "/api/tasks":
			writeJSON(w, http.StatusOK, map[string]any{"legacy": true})
		default:
			http.NotFound(w, r)
			return
		}
	}))
	defer legacy.Close()

	proxy, err := legacyproxy.New([]legacyproxy.Route{
		{ID: "dashboard-api", PathPrefix: "/api/", TargetBaseURL: legacy.URL},
	})
	if err != nil {
		t.Fatalf("legacyproxy.New() returned error: %v", err)
	}

	store := newTestStore(t)
	handler := New(store, registry.New(store), WithLegacyProxy(proxy)).Routes()

	legacyReq := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	legacyRes := httptest.NewRecorder()
	handler.ServeHTTP(legacyRes, legacyReq)
	if legacyRes.Code != http.StatusOK || !strings.Contains(legacyRes.Body.String(), `"legacy":true`) {
		t.Fatalf("legacy request status = %d, want 200; body=%s", legacyRes.Code, legacyRes.Body.String())
	}

	routesReq := httptest.NewRequest(http.MethodGet, "/api/cutover/routes", nil)
	routesRes := httptest.NewRecorder()
	handler.ServeHTTP(routesRes, routesReq)
	if routesRes.Code != http.StatusOK {
		t.Fatalf("routes status = %d, want 200; body=%s", routesRes.Code, routesRes.Body.String())
	}
	if !strings.Contains(routesRes.Body.String(), "dashboard-api") || !strings.Contains(routesRes.Body.String(), `"hit_count":1`) || !strings.Contains(routesRes.Body.String(), `"legacy_hits_total":1`) {
		t.Fatalf("routes body = %q, want dashboard-api with hit stats", routesRes.Body.String())
	}

	healthReq := httptest.NewRequest(http.MethodGet, "/api/cutover/health", nil)
	healthRes := httptest.NewRecorder()
	handler.ServeHTTP(healthRes, healthReq)
	if healthRes.Code != http.StatusOK {
		t.Fatalf("health status = %d, want 200; body=%s", healthRes.Code, healthRes.Body.String())
	}
	if !strings.Contains(healthRes.Body.String(), `"ok":true`) {
		t.Fatalf("health body = %q, want ok true", healthRes.Body.String())
	}
}

func TestReadyEndpointReportsInjectedReadiness(t *testing.T) {
	store := newTestStore(t)
	okHandler := New(store, registry.New(store), WithReadiness(func() []string { return nil })).Routes()
	okReq := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	okRes := httptest.NewRecorder()
	okHandler.ServeHTTP(okRes, okReq)
	if okRes.Code != http.StatusOK || !strings.Contains(okRes.Body.String(), "\"ok\":true") {
		t.Fatalf("readyz ok status=%d body=%s", okRes.Code, okRes.Body.String())
	}

	failingHandler := New(store, registry.New(store), WithReadiness(func() []string {
		return []string{"database_uninitialized"}
	})).Routes()
	failReq := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	failRes := httptest.NewRecorder()
	failingHandler.ServeHTTP(failRes, failReq)
	if failRes.Code != http.StatusServiceUnavailable || !strings.Contains(failRes.Body.String(), "database_uninitialized") {
		t.Fatalf("readyz failure status=%d body=%s", failRes.Code, failRes.Body.String())
	}
}

func TestFrontendStaticRoutesOverrideLegacyDashboard(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "login.html", "<!doctype html><head></head><body>login page</body>")
	writeTestFile(t, root, filepath.Join("m", "index.html"), "<!doctype html><head></head><body>mobile app</body>")
	writeTestFile(t, root, filepath.Join("workbench-next", "index.html"), "<!doctype html><body>workbench app</body>")
	writeTestFile(t, root, filepath.Join("workbench-next", "bundle.web.js"), "window.__workbench = true;")
	writeTestFile(t, root, "dock-floating.js", "window.__dock = true;")
	writeTestFile(t, root, "dock.html", "<!doctype html><body>dock</body>")
	writeTestFile(t, root, filepath.Join("m", "icons", "favicon.png"), "png")

	legacyCalled := false
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legacyCalled = true
		writeJSON(w, http.StatusOK, map[string]any{"legacy": true})
	}))
	defer legacy.Close()
	proxy, err := legacyproxy.New([]legacyproxy.Route{
		{ID: "legacy-dashboard-login", PathPrefix: "/login", TargetBaseURL: legacy.URL},
		{ID: "legacy-dashboard-mobile", PathPrefix: "/m/", TargetBaseURL: legacy.URL},
		{ID: "legacy-dashboard-workbench", PathPrefix: "/workbench-next/", TargetBaseURL: legacy.URL},
	})
	if err != nil {
		t.Fatalf("legacyproxy.New() returned error: %v", err)
	}

	store := newTestStore(t)
	handler := New(store, registry.New(store), WithFrontend(FrontendConfig{RootDir: root}), WithLegacyProxy(proxy)).Routes()

	loginRes := httptest.NewRecorder()
	handler.ServeHTTP(loginRes, httptest.NewRequest(http.MethodGet, "/login", nil))
	if loginRes.Code != http.StatusOK || !strings.Contains(loginRes.Body.String(), "login page") {
		t.Fatalf("/login status=%d body=%s", loginRes.Code, loginRes.Body.String())
	}
	mobileRes := httptest.NewRecorder()
	handler.ServeHTTP(mobileRes, httptest.NewRequest(http.MethodGet, "/m/", nil))
	if mobileRes.Code != http.StatusOK || !strings.Contains(mobileRes.Body.String(), "mobile app") {
		t.Fatalf("/m/ status=%d body=%s", mobileRes.Code, mobileRes.Body.String())
	}
	workbenchRes := httptest.NewRecorder()
	handler.ServeHTTP(workbenchRes, httptest.NewRequest(http.MethodGet, "/workbench-next/", nil))
	if workbenchRes.Code != http.StatusOK || !strings.Contains(workbenchRes.Body.String(), "workbench app") {
		t.Fatalf("/workbench-next/ status=%d body=%s", workbenchRes.Code, workbenchRes.Body.String())
	}
	bundleRes := httptest.NewRecorder()
	handler.ServeHTTP(bundleRes, httptest.NewRequest(http.MethodGet, "/workbench-next/bundle.web.js", nil))
	if bundleRes.Code != http.StatusOK || !strings.Contains(bundleRes.Body.String(), "__workbench") {
		t.Fatalf("/workbench-next/bundle.web.js status=%d body=%s", bundleRes.Code, bundleRes.Body.String())
	}
	if legacyCalled {
		t.Fatal("legacy dashboard route was called for frontend static path")
	}
}

func TestSPAFrontendRoutesOverrideLegacyDashboard(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "index.html", "<!doctype html><body>vue next app</body>")
	writeTestFile(t, root, filepath.Join("assets", "app.js"), "window.__vue_next = true;")

	legacyCalled := false
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legacyCalled = true
		writeJSON(w, http.StatusOK, map[string]any{"legacy": true})
	}))
	defer legacy.Close()
	proxy, err := legacyproxy.New([]legacyproxy.Route{
		{ID: "legacy-vue-next", PathPrefix: "/vue-next/", TargetBaseURL: legacy.URL},
	})
	if err != nil {
		t.Fatalf("legacyproxy.New() returned error: %v", err)
	}

	store := newTestStore(t)
	handler := New(store, registry.New(store), WithSPAFrontend(SPAFrontendConfig{RootDir: root, BasePath: "/vue-next"}), WithLegacyProxy(proxy)).Routes()

	indexRes := httptest.NewRecorder()
	handler.ServeHTTP(indexRes, httptest.NewRequest(http.MethodGet, "/vue-next/", nil))
	if indexRes.Code != http.StatusOK || !strings.Contains(indexRes.Body.String(), "vue next app") {
		t.Fatalf("/vue-next/ status=%d body=%s", indexRes.Code, indexRes.Body.String())
	}
	deepRes := httptest.NewRecorder()
	handler.ServeHTTP(deepRes, httptest.NewRequest(http.MethodGet, "/vue-next/vue/chat", nil))
	if deepRes.Code != http.StatusOK || !strings.Contains(deepRes.Body.String(), "vue next app") {
		t.Fatalf("deep vue route status=%d body=%s", deepRes.Code, deepRes.Body.String())
	}
	assetRes := httptest.NewRecorder()
	handler.ServeHTTP(assetRes, httptest.NewRequest(http.MethodGet, "/vue-next/assets/app.js", nil))
	if assetRes.Code != http.StatusOK || !strings.Contains(assetRes.Body.String(), "__vue_next") {
		t.Fatalf("asset status=%d body=%s", assetRes.Code, assetRes.Body.String())
	}
	if legacyCalled {
		t.Fatal("legacy dashboard route was called for vue-next static path")
	}
}

func newTestStore(t *testing.T) *registry.Store {
	t.Helper()
	store, err := registry.NewStore("")
	if err != nil {
		t.Fatalf("NewStore() returned error: %v", err)
	}
	return store
}

func newTestServer(store registry.AppStore) http.Handler {
	return New(store, registry.New(store)).Routes()
}

func writeTestFile(t *testing.T, root string, rel string, body string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("MkdirAll() returned error: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("WriteFile() returned error: %v", err)
	}
}

func signedSessionToken(t *testing.T, secret string, payload map[string]any) string {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	encodedBody := base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(encodedBody))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encodedBody + "." + sig
}
