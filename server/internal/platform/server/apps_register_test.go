package server

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/registry"
)

func TestParsePortAllowlist(t *testing.T) {
	allowlist, err := ParsePortAllowlist(" 3400-3499 , 4101 ")
	if err != nil {
		t.Fatal(err)
	}
	for port, want := range map[int]bool{3399: false, 3400: true, 3499: true, 3500: false, 4101: true, 4102: false, 22: false} {
		if got := allowlist.Allows(port); got != want {
			t.Errorf("Allows(%d)=%v, want %v", port, got, want)
		}
	}
	for _, bad := range []string{"", " , ", "abc", "0", "65536", "3499-3400", "34a0", "-1", "080"} {
		if _, err := ParsePortAllowlist(bad); err == nil {
			t.Errorf("ParsePortAllowlist(%q) 应报错", bad)
		}
	}
}

func TestValidateAPIRegisterBaseURL(t *testing.T) {
	ports := MustParsePortAllowlist(DefaultAppRegisterPorts)
	for _, ok := range []string{"http://127.0.0.1:3457", "http://127.0.0.1:3457/", "http://[::1]:3400", " http://127.0.0.1:3499 "} {
		if err := validateAPIRegisterBaseURL(ok, ports); err != nil {
			t.Errorf("%q 应放行: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"http://" + net.IPv4(10, 0, 0, 1).String(), "http://169.254.169.254", "http://127.0.0.1:22", "https://evil.example",
		"https://127.0.0.1:3457", "http://127.0.0.1", "http://localhost:3457", "http://127.1:3457",
		"http://2130706433:3457", "http://0x7f000001:3457", "http://127.0.0.2:3457", "http://[::ffff:127.0.0.1]:3457",
		"http://user:pw@127.0.0.1:3457", "http://127.0.0.1:3457/x", "http://127.0.0.1:3457?a=1",
		"http://127.0.0.1:3457#f", "http://127.0.0.1:03457", "http://127.0.0.1:3500", "", "127.0.0.1:3457",
	} {
		if err := validateAPIRegisterBaseURL(bad, ports); err == nil {
			t.Errorf("%q 应被拒", bad)
		}
	}
}

func TestAppsRegisterPortAllowlistIsConfigurable(t *testing.T) {
	manifestSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == registry.ManifestPath {
			_ = json.NewEncoder(w).Encode(appsTestManifest("custom-port"))
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer manifestSrv.Close()
	parsed, _ := url.Parse(manifestSrv.URL)
	port, _ := strconv.Atoi(parsed.Port())

	post := func(handler http.Handler) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/apps", strings.NewReader(`{"base_url":"`+manifestSrv.URL+`"}`))
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	store := newTestStore(t)
	if res := post(New(store, registry.New(store)).Routes()); res.Code != http.StatusBadRequest {
		t.Fatalf("默认白名单 port=%d status=%d, want 400", port, res.Code)
	}
	allowlist, err := ParsePortAllowlist(strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	if res := post(New(store, registry.New(store), WithAppRegisterPorts(allowlist)).Routes()); res.Code != http.StatusCreated {
		t.Fatalf("配置放行 port=%d status=%d body=%s, want 201", port, res.Code, res.Body.String())
	}
}

func TestAppsRegisterDoesNotFollowRedirect(t *testing.T) {
	hit := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))
	defer target.Close()
	store := newTestStore(t)
	reg := registry.New(store)
	redirector := httptest.NewServer(http.RedirectHandler(target.URL+registry.ManifestPath, http.StatusFound))
	defer redirector.Close()
	if _, err := reg.RegisterNew(t.Context(), redirector.URL); err == nil {
		t.Fatal("RegisterNew 跟随了重定向")
	}
	if hit {
		t.Fatal("重定向目标收到了请求")
	}
}
