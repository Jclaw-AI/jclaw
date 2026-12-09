package requestauth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFromRequestAcceptsSignedSessionHeader(t *testing.T) {
	token := signedSessionToken(t, "test-secret", map[string]any{
		"uid":       "uid-alice",
		"username":  "alice",
		"tenant_id": "tenant-1",
		"email":     "alice@example.com",
		"exp":       time.Now().Add(time.Hour).UnixMilli(),
	})

	req := httptest.NewRequest(http.MethodGet, "/api/chat/team", nil)
	req.Header.Set("X-JClaw-Session", token)
	identity, ok := FromRequest(req, "test-secret")
	if !ok {
		t.Fatal("FromRequest did not accept X-JClaw-Session")
	}
	if identity.Username != "alice" || identity.UID != "uid-alice" || identity.Email != "alice@example.com" {
		t.Fatalf("identity = %#v", identity)
	}
}

func TestFromRequestAcceptsSessionCookieHeaderValue(t *testing.T) {
	token := signedSessionToken(t, "test-secret", map[string]any{
		"uid":      "uid-bob",
		"username": "bob",
		"exp":      time.Now().Add(time.Hour).UnixMilli(),
	})

	req := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	req.Header.Set("X-JClaw-Session", SessionCookieName+"="+token+"; Path=/")
	identity, ok := FromRequest(req, "test-secret")
	if !ok {
		t.Fatal("FromRequest did not accept cookie-shaped X-JClaw-Session")
	}
	if identity.Username != "bob" || identity.UID != "uid-bob" {
		t.Fatalf("identity = %#v", identity)
	}
}

func TestSanitizedRequestPrefersSignedSessionOverSpoofedHeaders(t *testing.T) {
	token := signedSessionToken(t, "test-secret", map[string]any{
		"uid":       "uid-alice",
		"username":  "alice",
		"tenant_id": "tenant-1",
		"email":     "alice@example.com",
		"roles":     "system_user",
		"exp":       time.Now().Add(time.Hour).UnixMilli(),
	})

	req := httptest.NewRequest(http.MethodGet, "/api/chat/team", nil)
	req.Header.Set("X-JClaw-Username", "mallory")
	req.Header.Set("X-JClaw-Roles", "system_admin")
	req.Header.Set("X-JClaw-Tenant-ID", "tenant-evil")
	req.Header.Set("X-JClaw-Session", token)

	sanitized := SanitizedRequest(req, "test-secret")
	identity, ok := FromRequest(sanitized, "test-secret")
	if !ok {
		t.Fatal("FromRequest did not accept sanitized request")
	}
	if identity.Username != "alice" || identity.UID != "uid-alice" || identity.TenantID != "tenant-1" || identity.Email != "alice@example.com" || identity.Roles != "system_user" {
		t.Fatalf("identity = %#v", identity)
	}
	if got := sanitized.Header.Get("X-JClaw-Username"); got != "" {
		t.Fatalf("sanitized username header = %q, want empty", got)
	}
	if got := sanitized.Header.Get("X-JClaw-Roles"); got != "" {
		t.Fatalf("sanitized roles header = %q, want empty", got)
	}
	if got := sanitized.Header.Get("X-JClaw-Tenant-ID"); got != "" {
		t.Fatalf("sanitized tenant header = %q, want empty", got)
	}
}

func TestRenewSessionIfNeededRefreshesNearExpiry(t *testing.T) {
	now := time.Now()
	token := signedSessionToken(t, "test-secret", map[string]any{
		"uid":          "uid-alice",
		"username":     "alice",
		"email":        "alice@example.com",
		"roles":        "system_user",
		"mm_token_enc": "encrypted-mm-token",
		"auth_method":  "password",
		"exp":          now.Add(10 * time.Minute).UnixMilli(),
	})

	req := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: token})
	res := httptest.NewRecorder()

	session, ok := RenewSessionIfNeeded(res, req, "test-secret", time.Hour)
	if !ok {
		t.Fatal("RenewSessionIfNeeded rejected valid session")
	}
	if session.Identity.Username != "alice" {
		t.Fatalf("session identity = %#v", session.Identity)
	}
	renewedCookie := res.Header().Get(RenewedSessionCookieHeader)
	if renewedCookie == "" {
		t.Fatalf("missing %s header", RenewedSessionCookieHeader)
	}
	renewedToken := sessionTokenForTest(renewedCookie)
	if renewedToken == "" || renewedToken == token {
		t.Fatalf("renewed token = %q, old token = %q", renewedToken, token)
	}
	renewed, ok := VerifySessionToken(renewedToken, "test-secret")
	if !ok {
		t.Fatal("renewed token did not verify")
	}
	if !renewed.ExpiresAt.After(now.Add(30 * time.Minute)) {
		t.Fatalf("renewed expiry = %s, want extended", renewed.ExpiresAt)
	}
	if renewed.Identity.MattermostTokenEnc != "encrypted-mm-token" || renewed.Identity.AuthMethod != "password" {
		t.Fatalf("renewed identity lost auth fields: %#v", renewed.Identity)
	}
	if got := res.Header().Get("Access-Control-Expose-Headers"); got == "" {
		t.Fatal("renewal headers were not exposed for browser clients")
	}
}

func TestRenewSessionIfNeededSkipsFreshSession(t *testing.T) {
	token := signedSessionToken(t, "test-secret", map[string]any{
		"uid":      "uid-alice",
		"username": "alice",
		"exp":      time.Now().Add(50 * time.Minute).UnixMilli(),
	})

	req := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	req.Header.Set("X-JClaw-Session", token)
	res := httptest.NewRecorder()

	session, ok := RenewSessionIfNeeded(res, req, "test-secret", time.Hour)
	if !ok {
		t.Fatal("RenewSessionIfNeeded rejected valid session")
	}
	if session.Token != token {
		t.Fatalf("session token changed without renewal")
	}
	if got := res.Header().Get(RenewedSessionCookieHeader); got != "" {
		t.Fatalf("renewal header = %q, want empty", got)
	}
}

func TestRenewSessionIfNeededRejectsExpiredSession(t *testing.T) {
	token := signedSessionToken(t, "test-secret", map[string]any{
		"username": "alice",
		"exp":      time.Now().Add(-time.Minute).UnixMilli(),
	})

	req := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	req.Header.Set("X-JClaw-Session", token)
	res := httptest.NewRecorder()

	if _, ok := RenewSessionIfNeeded(res, req, "test-secret", time.Hour); ok {
		t.Fatal("RenewSessionIfNeeded accepted expired session")
	}
	if got := res.Header().Get(RenewedSessionCookieHeader); got != "" {
		t.Fatalf("renewal header = %q, want empty", got)
	}
}

func sessionTokenForTest(cookie string) string {
	cookie = normalizeSessionToken(cookie)
	return strings.TrimSpace(cookie)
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
