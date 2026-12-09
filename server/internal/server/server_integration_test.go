package server

// Integration tests against a real PostgreSQL. They run when
// JCLAW_TEST_DATABASE_URL points at an empty, disposable database
// (scripts/test-integration.sh starts one in Docker).

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jclaw-AI/jclaw/server/internal/auth"
	"github.com/Jclaw-AI/jclaw/server/internal/config"
	"github.com/Jclaw-AI/jclaw/server/internal/db"
	"github.com/Jclaw-AI/jclaw/server/internal/kv"
	"github.com/Jclaw-AI/jclaw/server/internal/users"
)

func newTestServer(t *testing.T, setupToken string) *httptest.Server {
	t.Helper()
	return newTestServerWith(t, setupToken, nil)
}

func newTestServerWith(t *testing.T, setupToken string, tweak func(*Server)) *httptest.Server {
	t.Helper()
	url := os.Getenv("JCLAW_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("JCLAW_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, "DROP SCHEMA public CASCADE; CREATE SCHEMA public"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.FromEnvFunc(func(k string) string {
		switch k {
		case "JCLAW_DATABASE_URL":
			return url
		case "JCLAW_SETUP_TOKEN":
			return setupToken
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{
		Cfg:      cfg,
		DB:       pool,
		Users:    &users.Store{DB: pool},
		Sessions: &auth.Sessions{DB: pool, TTL: time.Hour},
		Limiter:  kv.NewMemory(),
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if tweak != nil {
		tweak(s)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

type client struct {
	t    *testing.T
	base string
	http *http.Client
}

func newClient(t *testing.T, ts *httptest.Server) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: t, base: ts.URL, http: &http.Client{Jar: jar}}
}

func (c *client) do(method, path string, body any) (int, map[string]any) {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, rd)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(CSRFHeader, "1")
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func errCode(m map[string]any) string {
	e, _ := m["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

func userField(m map[string]any, f string) any {
	u, _ := m["user"].(map[string]any)
	return u[f]
}

func TestSetupLoginFlow(t *testing.T) {
	ts := newTestServer(t, "")
	c := newClient(t, ts)

	code, body := c.do("GET", "/api/instance", nil)
	if code != 200 || body["needs_setup"] != true {
		t.Fatalf("instance: %d %v", code, body)
	}

	code, body = c.do("GET", "/api/me", nil)
	if code != 401 {
		t.Fatalf("me before login: %d", code)
	}

	code, body = c.do("POST", "/api/setup", map[string]any{
		"username": "Taro", "display_name": "山田 太郎", "password": "short",
	})
	if code != 400 || errCode(body) != "weak_password" {
		t.Fatalf("weak setup: %d %v", code, body)
	}

	code, body = c.do("POST", "/api/setup", map[string]any{
		"username": "Taro", "display_name": "山田 太郎", "password": "a-long-enough-password",
	})
	if code != 201 || userField(body, "role") != "admin" || userField(body, "username") != "taro" {
		t.Fatalf("setup: %d %v", code, body)
	}

	code, body = c.do("POST", "/api/setup", map[string]any{
		"username": "hanako", "password": "a-long-enough-password",
	})
	if code != 409 || errCode(body) != "already_setup" {
		t.Fatalf("second setup: %d %v", code, body)
	}

	code, body = c.do("GET", "/api/me", nil)
	if code != 200 || userField(body, "display_name") != "山田 太郎" || userField(body, "locale") != "ja" {
		t.Fatalf("me: %d %v", code, body)
	}
	if _, ok := body["user"].(map[string]any)["password_hash"]; ok {
		t.Fatal("password hash leaked")
	}

	code, _ = c.do("POST", "/api/auth/logout", nil)
	if code != 204 {
		t.Fatalf("logout: %d", code)
	}
	code, _ = c.do("GET", "/api/me", nil)
	if code != 401 {
		t.Fatalf("me after logout: %d", code)
	}

	code, body = c.do("POST", "/api/auth/login", map[string]any{"username": "taro", "password": "wrong-password-x"})
	if code != 401 || errCode(body) != "invalid_credentials" {
		t.Fatalf("bad login: %d %v", code, body)
	}
	code, body = c.do("POST", "/api/auth/login", map[string]any{"username": "nobody", "password": "whatever-password"})
	if code != 401 || errCode(body) != "invalid_credentials" {
		t.Fatalf("unknown user login: %d %v", code, body)
	}
	code, _ = c.do("POST", "/api/auth/login", map[string]any{"username": "TARO", "password": "a-long-enough-password"})
	if code != 200 {
		t.Fatalf("login: %d", code)
	}
	code, body = c.do("PATCH", "/api/me", map[string]any{"locale": "en", "email": "taro@example.com"})
	if code != 200 || userField(body, "locale") != "en" || userField(body, "email") != "taro@example.com" {
		t.Fatalf("update me: %d %v", code, body)
	}
}

func TestSetupToken(t *testing.T) {
	ts := newTestServer(t, "s3cret-token")
	c := newClient(t, ts)
	code, body := c.do("GET", "/api/instance", nil)
	if body["setup_token_required"] != true {
		t.Fatalf("instance: %v", body)
	}
	in := map[string]any{"username": "taro", "password": "a-long-enough-password", "setup_token": "nope"}
	code, body = c.do("POST", "/api/setup", in)
	if code != 403 || errCode(body) != "invalid_setup_token" {
		t.Fatalf("wrong token: %d %v", code, body)
	}
	in["setup_token"] = "s3cret-token"
	code, _ = c.do("POST", "/api/setup", in)
	if code != 201 {
		t.Fatalf("setup with token: %d", code)
	}
}

func TestCSRFHeaderRequired(t *testing.T) {
	ts := newTestServer(t, "")
	req, _ := http.NewRequest("POST", ts.URL+"/api/auth/login", strings.NewReader(`{"username":"a","password":"b"}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("expected 403 without CSRF header, got %d", resp.StatusCode)
	}
}

func TestAdminUserManagement(t *testing.T) {
	ts := newTestServer(t, "")
	admin := newClient(t, ts)
	admin.do("POST", "/api/setup", map[string]any{"username": "taro", "password": "a-long-enough-password"})

	code, body := admin.do("POST", "/api/admin/users", map[string]any{
		"username": "hanako", "display_name": "佐藤 花子", "password": "hanako-initial-pw", "locale": "en",
	})
	if code != 201 || userField(body, "role") != "member" {
		t.Fatalf("create user: %d %v", code, body)
	}
	hanakoID := userField(body, "id").(string)

	code, body = admin.do("POST", "/api/admin/users", map[string]any{"username": "HANAKO", "password": "hanako-initial-pw"})
	if code != 409 || errCode(body) != "username_taken" {
		t.Fatalf("duplicate: %d %v", code, body)
	}
	code, body = admin.do("POST", "/api/admin/users", map[string]any{"username": "all", "password": "hanako-initial-pw"})
	if code != 400 || errCode(body) != "reserved_username" {
		t.Fatalf("reserved: %d %v", code, body)
	}

	member := newClient(t, ts)
	code, _ = member.do("POST", "/api/auth/login", map[string]any{"username": "hanako", "password": "hanako-initial-pw"})
	if code != 200 {
		t.Fatalf("member login: %d", code)
	}
	code, _ = member.do("GET", "/api/admin/users", nil)
	if code != 403 {
		t.Fatalf("member listed users: %d", code)
	}

	code, body = admin.do("GET", "/api/admin/users", nil)
	if code != 200 || len(body["users"].([]any)) != 2 {
		t.Fatalf("list: %d %v", code, body)
	}

	// Last admin cannot demote themself.
	code, body = admin.do("GET", "/api/me", nil)
	adminID := userField(body, "id").(string)
	code, body = admin.do("PATCH", "/api/admin/users/"+adminID, map[string]any{"role": "member"})
	if code != 409 || errCode(body) != "last_admin" {
		t.Fatalf("demote last admin: %d %v", code, body)
	}

	// Disabling a user ends their sessions.
	code, _ = admin.do("PATCH", "/api/admin/users/"+hanakoID, map[string]any{"status": "disabled"})
	if code != 200 {
		t.Fatalf("disable: %d", code)
	}
	code, _ = member.do("GET", "/api/me", nil)
	if code != 401 {
		t.Fatalf("disabled user still logged in: %d", code)
	}
	code, body = member.do("POST", "/api/auth/login", map[string]any{"username": "hanako", "password": "hanako-initial-pw"})
	if code != 403 || errCode(body) != "account_disabled" {
		t.Fatalf("disabled login: %d %v", code, body)
	}

	// Re-enable, reset password, old password stops working.
	admin.do("PATCH", "/api/admin/users/"+hanakoID, map[string]any{"status": "active"})
	code, _ = admin.do("POST", "/api/admin/users/"+hanakoID+"/password", map[string]any{"password": "hanako-new-password"})
	if code != 204 {
		t.Fatalf("reset: %d", code)
	}
	code, _ = member.do("POST", "/api/auth/login", map[string]any{"username": "hanako", "password": "hanako-initial-pw"})
	if code != 401 {
		t.Fatalf("old password still works: %d", code)
	}
	code, _ = member.do("POST", "/api/auth/login", map[string]any{"username": "hanako", "password": "hanako-new-password"})
	if code != 200 {
		t.Fatalf("new password: %d", code)
	}

	// Changing own password signs out other sessions but keeps this one.
	other := newClient(t, ts)
	other.do("POST", "/api/auth/login", map[string]any{"username": "hanako", "password": "hanako-new-password"})
	code, _ = member.do("POST", "/api/me/password", map[string]any{"current_password": "hanako-new-password", "new_password": "hanako-third-password"})
	if code != 204 {
		t.Fatalf("change password: %d", code)
	}
	if code, _ = member.do("GET", "/api/me", nil); code != 200 {
		t.Fatalf("current session dropped: %d", code)
	}
	if code, _ = other.do("GET", "/api/me", nil); code != 401 {
		t.Fatalf("other session kept: %d", code)
	}
}

func TestLoginRateLimit(t *testing.T) {
	ts := newTestServer(t, "")
	c := newClient(t, ts)
	c.do("POST", "/api/setup", map[string]any{"username": "taro", "password": "a-long-enough-password"})
	var code int
	for i := 0; i < 11; i++ {
		code, _ = c.do("POST", "/api/auth/login", map[string]any{"username": "taro", "password": "wrong-password-x"})
	}
	if code != 429 {
		t.Fatalf("expected 429 after 11 failures, got %d", code)
	}
}

func TestHealth(t *testing.T) {
	ts := newTestServer(t, "")
	c := newClient(t, ts)
	code, body := c.do("GET", "/api/health", nil)
	if code != 200 || body["status"] != "ok" {
		t.Fatalf("health: %d %v", code, body)
	}
}
