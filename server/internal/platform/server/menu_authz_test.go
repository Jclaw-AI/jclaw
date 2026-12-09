package server

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/registry"

	_ "modernc.org/sqlite"
)

const menuTestSecret = "test-secret"

func newMenuAuthzDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	for _, stmt := range []string{
		`CREATE TABLE users (id text PRIMARY KEY, username text NOT NULL, status text NOT NULL DEFAULT 'active', mattermost_user_id text)`,
		`CREATE TABLE roles (id text PRIMARY KEY, key text NOT NULL)`,
		`CREATE TABLE permissions (id text PRIMARY KEY, key text NOT NULL)`,
		`CREATE TABLE employee_profiles (user_id text NOT NULL, position text)`,
		`CREATE TABLE user_roles (user_id text NOT NULL, role_id text NOT NULL)`,
		`CREATE TABLE role_permissions (role_id text NOT NULL, permission_id text NOT NULL)`,
		`CREATE TABLE user_permission_overrides (user_id text NOT NULL, permission_id text NOT NULL, effect text NOT NULL)`,
		`INSERT INTO roles (id, key) VALUES ('r-manager', 'manager'), ('r-member', 'member')`,
		`INSERT INTO users (id, username) VALUES ('u-mgr', 'menu_mgr'), ('u-mem', 'menu_mem')`,
		`INSERT INTO user_roles (user_id, role_id) VALUES ('u-mgr', 'r-manager'), ('u-mem', 'r-member')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	return db
}

func grantMenuTestPermission(t *testing.T, db *sql.DB, role, permission string) {
	t.Helper()
	id := "p-" + permission
	if _, err := db.Exec(`INSERT INTO permissions (id, key) SELECT ?, ? WHERE NOT EXISTS (SELECT 1 FROM permissions WHERE key = ?)`, id, permission, permission); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO role_permissions (role_id, permission_id) SELECT ?, ? WHERE NOT EXISTS (SELECT 1 FROM role_permissions WHERE role_id = ? AND permission_id = ?)`, role, id, role, id); err != nil {
		t.Fatal(err)
	}
}

func menuPermissionKeys(items []manifest.MenuItem, out map[string]bool) {
	for _, item := range items {
		if item.Permission != "" {
			out[item.Permission] = true
		}
		menuPermissionKeys(item.Children, out)
	}
}

func menuSessionHeader(t *testing.T, username string) string {
	return signedSessionToken(t, menuTestSecret, map[string]any{
		"uid": "uid-" + username, "username": username, "roles": "system_user member",
		"exp": time.Now().Add(time.Hour).UnixMilli(),
	})
}

type menuAdminTestServer struct {
	t       *testing.T
	store   *registry.Store
	db      *sql.DB
	handler http.Handler
	plain   http.Handler
}

func newMenuAdminTestServer(t *testing.T, store *registry.Store) *menuAdminTestServer {
	db := newMenuAuthzDB(t)
	return &menuAdminTestServer{
		t: t, store: store, db: db,
		handler: New(store, registry.New(store), WithAuthz(db, menuTestSecret)).Routes(),
		plain:   newTestServer(store),
	}
}

func (s *menuAdminTestServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/menu" {
		keys := map[string]bool{"admin.console.enter": true}
		for _, app := range s.store.List() {
			menuPermissionKeys(app.Manifest.Menus, keys)
		}
		for key := range keys {
			grantMenuTestPermission(s.t, s.db, "r-manager", key)
		}
		r.Header.Set("X-JClaw-Session", menuSessionHeader(s.t, "menu_mgr"))
		s.handler.ServeHTTP(w, r)
		return
	}
	s.plain.ServeHTTP(w, r)
}

func menuKeysOf(t *testing.T, body []byte) []string {
	t.Helper()
	var payload struct {
		Menus []struct {
			Menus []manifest.MenuItem `json:"menus"`
		} `json:"menus"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	keys := []string{}
	for _, app := range payload.Menus {
		for _, item := range app.Menus {
			keys = append(keys, item.Key)
		}
	}
	sort.Strings(keys)
	return keys
}

var menuGateManagerGrant = true

func TestMenuAdminConsoleEnterGate(t *testing.T) {
	store := newTestStore(t)
	if err := store.Upsert(registry.AppRecord{
		ID: "admin", BaseURL: "http://example.com", Status: "online",
		Manifest: manifest.Manifest{
			ID: "admin", Name: "管理中心", Type: manifest.TypeAPIService, Entry: "/api/admin/compat",
			Menus: []manifest.MenuItem{
				{Key: "m.open", Label: "公开", Path: "/api/open", Order: 1},
				{Key: "m.library", Label: "资料库", Path: "/api/library/documents", Permission: "resource.read", Order: 3},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	db := newMenuAuthzDB(t)

	grantMenuTestPermission(t, db, "r-member", "resource.read")

	grantMenuTestPermission(t, db, "r-manager", "resource.read")
	if menuGateManagerGrant {
		grantMenuTestPermission(t, db, "r-manager", "admin.console.enter")
	}
	handler := New(store, registry.New(store), WithAuthz(db, menuTestSecret)).Routes()
	get := func(user, target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		if user != "" {
			req.Header.Set("X-JClaw-Session", menuSessionHeader(t, user))
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}

	for _, target := range []string{"/api/menu?surface=web-admin", "/api/menu"} {
		if res := get("menu_mem", target); res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), `"admin.console.enter required"`) {
			t.Errorf("member %s 应 403 admin.console.enter required: %d %s", target, res.Code, res.Body.String())
		}
	}

	res := get("menu_mgr", "/api/menu?surface=web-admin")
	if res.Code != http.StatusOK {
		t.Fatalf("manager web-admin 应 200: %d %s", res.Code, res.Body.String())
	}
	if got := strings.Join(menuKeysOf(t, res.Body.Bytes()), ","); got != "m.library,m.open" {
		t.Errorf("manager 的菜单条目应与改前相同(m.library,m.open): %q", got)
	}

	res = get("menu_mem", "/api/menu?surface=web")
	if res.Code != http.StatusOK {
		t.Fatalf("member surface=web 应 200: %d %s", res.Code, res.Body.String())
	}
	if got := strings.Join(menuKeysOf(t, res.Body.Bytes()), ","); got != "m.library,m.open" {
		t.Errorf("member surface=web 的条目不变(m.library,m.open): %q", got)
	}

	if res := get("", "/api/menu?surface=web-admin"); res.Code != http.StatusForbidden {
		t.Errorf("未登录 web-admin 应 403: %d", res.Code)
	}
}

func TestMenuWithoutAuthzOnlyReturnsUnprotectedItems(t *testing.T) {
	store := newTestStore(t)
	if err := store.Upsert(registry.AppRecord{
		ID: "admin", BaseURL: "http://example.com", Status: "online",
		Manifest: manifest.Manifest{
			ID: "admin", Name: "管理中心", Type: manifest.TypeAPIService, Entry: "/api/admin/compat",
			Menus: []manifest.MenuItem{
				{Key: "m.open", Label: "公开", Path: "/api/open", Order: 1},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	handler := newTestServer(store)
	req := httptest.NewRequest(http.MethodGet, "/api/menu?surface=web", nil)
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("surface=web 应 200: %d %s", res.Code, res.Body.String())
	}
	if got := strings.Join(menuKeysOf(t, res.Body.Bytes()), ","); got != "m.open" {
		t.Errorf("无权限库时只给无 permission 要求的条目: %q", got)
	}
	if !strings.Contains(logs.String(), "[menu] authz unavailable") {
		t.Errorf("应打 warning 日志: %q", logs.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/menu", nil)
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusForbidden {
		t.Errorf("无权限库时 web-admin 应 403(无法确认准入): %d %s", res.Code, res.Body.String())
	}
}
