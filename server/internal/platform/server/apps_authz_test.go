package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/registry"
)

func appsTestManifestServer(t *testing.T, m manifest.Manifest) string {
	t.Helper()
	var listener net.Listener
	for port := 3499; port >= 3400; port-- {
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			listener = l
			break
		}
	}
	if listener == nil {
		t.Skip("3400–3499 没有空闲端口")
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case registry.ManifestPath:
			_ = json.NewEncoder(w).Encode(m)
		case "/healthz":
			_, _ = w.Write([]byte("ok"))
		default:
			http.NotFound(w, r)
		}
	}))
	_ = srv.Listener.Close()
	srv.Listener = listener
	srv.Start()
	t.Cleanup(srv.Close)
	return srv.URL
}

func appsTestManifest(id string, menuKeys ...string) manifest.Manifest {
	m := manifest.Manifest{ID: id, Name: id, Type: manifest.TypeAPIService, Entry: "/api/" + id, Health: "/healthz"}
	for i, key := range menuKeys {
		m.Menus = append(m.Menus, manifest.MenuItem{Key: key, Label: key, Path: "/api/" + id + "/" + key, Order: i + 1})
	}
	return m
}

type appsAuthzFixture struct {
	t       *testing.T
	store   *registry.Store
	handler http.Handler
}

func newAppsAuthzFixture(t *testing.T) *appsAuthzFixture {
	store := newTestStore(t)
	db := newMenuAuthzDB(t)
	for _, permission := range []string{"admin.system.write", "admin.system.read", "admin.console.enter"} {
		grantMenuTestPermission(t, db, "r-manager", permission)
	}
	return &appsAuthzFixture{t: t, store: store, handler: New(store, registry.New(store), WithAuthz(db, menuTestSecret)).Routes()}
}

func (f *appsAuthzFixture) do(user, method, target string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, reader)
	if user != "" {
		req.Header.Set("X-JClaw-Session", menuSessionHeader(f.t, user))
	}
	res := httptest.NewRecorder()
	f.handler.ServeHTTP(res, req)
	return res
}

func (f *appsAuthzFixture) menuCount() int {
	f.t.Helper()
	res := f.do("menu_mgr", http.MethodGet, "/api/menu", nil)
	if res.Code != http.StatusOK {
		f.t.Fatalf("/api/menu status=%d body=%s", res.Code, res.Body.String())
	}
	return len(menuKeysOf(f.t, res.Body.Bytes()))
}

func TestAppsEndpointsRequireSessionAndPermission(t *testing.T) {
	f := newAppsAuthzFixture(t)
	if err := f.store.Upsert(registry.AppRecord{ID: "existing", BaseURL: "http://127.0.0.1:3457", Status: "online", Manifest: appsTestManifest("existing")}); err != nil {
		t.Fatal(err)
	}
	baseURL := appsTestManifestServer(t, appsTestManifest("fresh-app", "a"))

	cases := []struct {
		method, target string
		body           any
	}{
		{http.MethodGet, "/api/apps", nil},
		{http.MethodPost, "/api/apps", map[string]string{"base_url": baseURL}},
		{http.MethodGet, "/api/apps/existing", nil},
		{http.MethodDelete, "/api/apps/existing", nil},
		{http.MethodPost, "/api/apps/existing/refresh", nil},
		{http.MethodGet, "/api/apps/existing/health", nil},
		{http.MethodPost, "/api/apps/existing/health", nil},
	}
	for _, tc := range cases {
		if res := f.do("", tc.method, tc.target, tc.body); res.Code != http.StatusUnauthorized {
			t.Errorf("无会话 %s %s status=%d, want 401; body=%s", tc.method, tc.target, res.Code, res.Body.String())
		}
		if res := f.do("menu_mem", tc.method, tc.target, tc.body); res.Code != http.StatusForbidden {
			t.Errorf("无权限 %s %s status=%d, want 403; body=%s", tc.method, tc.target, res.Code, res.Body.String())
		}
	}
	if _, ok := f.store.Get("existing"); !ok {
		t.Fatal("未授权的 DELETE 删掉了已有应用")
	}
	if _, ok := f.store.Get("fresh-app"); ok {
		t.Fatal("未授权的 POST 注册进了新应用")
	}

	if res := f.do("menu_mgr", http.MethodGet, "/api/apps", nil); res.Code != http.StatusOK {
		t.Fatalf("有权限 GET /api/apps status=%d body=%s", res.Code, res.Body.String())
	}
	if res := f.do("menu_mgr", http.MethodGet, "/api/apps/existing", nil); res.Code != http.StatusOK {
		t.Fatalf("有权限 GET /api/apps/existing status=%d body=%s", res.Code, res.Body.String())
	}
	if res := f.do("menu_mgr", http.MethodPost, "/api/apps", map[string]string{"base_url": baseURL}); res.Code != http.StatusCreated {
		t.Fatalf("有权限 POST /api/apps status=%d, want 201; body=%s", res.Code, res.Body.String())
	}
	if record, ok := f.store.Get("fresh-app"); !ok || record.Status != "online" {
		t.Fatalf("注册后的记录 = %+v, ok=%v", record, ok)
	}
}

func TestAppsRegisterRejectsNonLoopbackOrUnlistedBaseURL(t *testing.T) {
	f := newAppsAuthzFixture(t)

	outOfRange := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == registry.ManifestPath {
			_ = json.NewEncoder(w).Encode(appsTestManifest("out-of-range"))
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer outOfRange.Close()
	inRange := appsTestManifestServer(t, appsTestManifest("by-localhost-name"))
	localhostName := strings.Replace(inRange, "127.0.0.1", "localhost", 1)

	for _, baseURL := range []string{
		"http://" + net.IPv4(10, 0, 0, 1).String(),
		"http://169.254.169.254",
		"http://127.0.0.1:22",
		"https://evil.example",
		"http://127.0.0.1",
		"http://user@127.0.0.1:3457",
		"http://127.0.0.1:3457/sub",
		outOfRange.URL,
		localhostName,
	} {
		res := f.do("menu_mgr", http.MethodPost, "/api/apps", map[string]string{"base_url": baseURL})
		if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "base_url not allowed") {
			t.Errorf("base_url=%s status=%d body=%s, want 400 base_url not allowed", baseURL, res.Code, res.Body.String())
		}
	}
	if got := len(f.store.List()); got != 0 {
		t.Fatalf("被拒的注册写进了 %d 条记录", got)
	}
}

func TestAppsRegisterDuplicateIDConflictsAndMenuUnchanged(t *testing.T) {
	f := newAppsAuthzFixture(t)

	original := registry.AppRecord{ID: "dup-app", BaseURL: "http://127.0.0.1:3457", Status: "online", Manifest: appsTestManifest("dup-app", "orig")}
	if err := f.store.Upsert(original); err != nil {
		t.Fatal(err)
	}
	before := f.menuCount()
	if before != 1 {
		t.Fatalf("前置菜单条目数=%d, want 1", before)
	}

	attacker := appsTestManifestServer(t, appsTestManifest("dup-app", "evil1", "evil2"))
	res := f.do("menu_mgr", http.MethodPost, "/api/apps", map[string]string{"base_url": attacker})
	if res.Code != http.StatusConflict {
		t.Fatalf("重复 ID status=%d, want 409; body=%s", res.Code, res.Body.String())
	}
	record, _ := f.store.Get("dup-app")
	if record.BaseURL != original.BaseURL || len(record.Manifest.Menus) != 1 {
		t.Fatalf("已有应用被覆盖: %+v", record)
	}

	_ = f.do("menu_mgr", http.MethodPost, "/api/apps", map[string]string{"base_url": "http://169.254.169.254"})
	if after := f.menuCount(); after != before {
		t.Fatalf("/api/menu 条目数 %d → %d,应不变", before, after)
	}
}
