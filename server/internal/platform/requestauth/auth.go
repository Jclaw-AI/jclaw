package requestauth

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/agentprotocol"
)

const SessionCookieName = "jclaw_admin"
const RenewedSessionCookieHeader = "X-JClaw-Session-Cookie"
const RenewedSessionTokenHeader = "X-JClaw-Session"

type Session struct {
	Identity            Identity
	Token               string
	IssuedAtUnixMillis  int64
	IssuedAt            time.Time
	ExpiresAtUnixMillis int64
	ExpiresAt           time.Time
}

type Identity struct {
	UID                string
	Username           string
	TenantID           string
	Email              string
	Roles              string
	Groups             []string
	Department         string
	Projects           []string
	MattermostTokenEnc string
	AuthMethod         string
	SessionID          string
	ClientPlatform     string
	DeviceID           string
	ClientName         string
	Delegation         *agentprotocol.DelegatedIdentity
}

func SanitizedRequest(r *http.Request, sessionSecret string) *http.Request {
	if r == nil || strings.TrimSpace(sessionSecret) == "" {
		return r
	}
	next := r.Clone(r.Context())
	next.Header = r.Header.Clone()
	RemoveSpoofableIdentityHeaders(next.Header)
	return next
}

func RemoveSpoofableIdentityHeaders(header http.Header) {
	for _, name := range []string{
		"X-JClaw-Username",
		"X-User-Username",
		"X-Username",
		"X-JClaw-User-ID",
		"X-JClaw-Tenant-ID",
		"X-JClaw-Email",
		"X-JClaw-Roles",
		"X-User-Roles",
		"X-JClaw-Role",
		"X-User-Role",
		"X-JClaw-Groups",
		"X-User-Groups",
		"X-JClaw-Department",
		"X-User-Department",
		"X-JClaw-Projects",
		"X-User-Projects",
		"X-JClaw-Project",
		"X-User-Project",
		"X-JClaw-Is-Admin",
	} {
		header.Del(name)
	}
}

func SignedIdentityFromRequest(r *http.Request, sessionSecret string) (Identity, bool) {
	return FromRequest(SanitizedRequest(r, sessionSecret), sessionSecret)
}

func FromRequest(r *http.Request, sessionSecret string) (Identity, bool) {
	for _, header := range []string{"X-JClaw-Username", "X-User-Username", "X-Username"} {
		if username := normalizeUsername(r.Header.Get(header)); username != "" {
			return Identity{
				UID:        strings.TrimSpace(r.Header.Get("X-JClaw-User-ID")),
				Username:   username,
				TenantID:   strings.TrimSpace(r.Header.Get("X-JClaw-Tenant-ID")),
				Email:      strings.TrimSpace(r.Header.Get("X-JClaw-Email")),
				Roles:      firstHeader(r, "X-JClaw-Roles", "X-User-Roles", "X-JClaw-Role", "X-User-Role"),
				Groups:     splitIdentityValues(firstHeader(r, "X-JClaw-Groups", "X-User-Groups")),
				Department: strings.TrimSpace(firstHeader(r, "X-JClaw-Department", "X-User-Department")),
				Projects:   splitIdentityValues(firstHeader(r, "X-JClaw-Projects", "X-User-Projects", "X-JClaw-Project", "X-User-Project")),
			}, true
		}
	}
	if strings.TrimSpace(sessionSecret) == "" {
		return Identity{}, false
	}
	if session, ok := SignedSessionFromRequest(r, sessionSecret); ok {
		return session.Identity, true
	}
	return Identity{}, false
}

func SignedSessionFromRequest(r *http.Request, sessionSecret string) (Session, bool) {
	if r == nil || strings.TrimSpace(sessionSecret) == "" {
		return Session{}, false
	}
	if token := sessionTokenFromRequestHeader(r); token != "" {
		if session, ok := VerifySessionToken(token, sessionSecret); ok {
			return session, true
		}
	}
	for _, cookie := range r.Cookies() {
		if cookie.Name != SessionCookieName {
			continue
		}
		if session, ok := VerifySessionToken(cookie.Value, sessionSecret); ok {
			return session, true
		}
	}
	return Session{}, false
}

func RenewSessionIfNeeded(w http.ResponseWriter, r *http.Request, sessionSecret string, ttl time.Duration) (Session, bool) {
	session, ok := SignedSessionFromRequest(SanitizedRequest(r, sessionSecret), sessionSecret)
	if !ok {
		return Session{}, false
	}
	if !ShouldRenewSession(session, ttl, time.Now()) {
		return session, true
	}
	token := SignIdentityToken(sessionSecret, session.Identity, ttl)
	if token == "" {
		return session, true
	}
	SetSessionCookie(w, r, token, ttl)
	if renewed, ok := VerifySessionToken(token, sessionSecret); ok {
		return renewed, true
	}
	session.Token = token
	return session, true
}

func ShouldRenewSession(session Session, ttl time.Duration, now time.Time) bool {
	return ShouldRenewExpiresAt(session.ExpiresAt, ttl, now)
}

func ShouldRenewExpiresAt(expiresAt time.Time, ttl time.Duration, now time.Time) bool {
	if expiresAt.IsZero() || ttl <= 0 {
		return false
	}
	if now.IsZero() {
		now = time.Now()
	}
	remaining := expiresAt.Sub(now)
	if remaining <= 0 {
		return false
	}
	window := ttl / 3
	if window > 24*time.Hour {
		window = 24 * time.Hour
	}
	if window < time.Minute && ttl >= 3*time.Minute {
		window = time.Minute
	}
	return remaining <= window
}

func SetSessionCookie(w http.ResponseWriter, r *http.Request, token string, ttl time.Duration) {
	token = strings.TrimSpace(token)
	if w == nil || token == "" || ttl <= 0 {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(ttl.Seconds()),
		HttpOnly: true,
		Secure:   secureCookieForRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
	w.Header().Set(RenewedSessionCookieHeader, SessionCookieName+"="+token)
	w.Header().Set(RenewedSessionTokenHeader, token)
	exposeResponseHeaders(w.Header(), RenewedSessionCookieHeader, RenewedSessionTokenHeader)
}

func secureCookieForRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func exposeResponseHeaders(header http.Header, names ...string) {
	if header == nil {
		return
	}
	seen := map[string]struct{}{}
	values := splitIdentityValues(header.Get("Access-Control-Expose-Headers"))
	for _, value := range values {
		seen[strings.ToLower(value)] = struct{}{}
	}
	out := append([]string(nil), values...)
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, name)
	}
	if len(out) > 0 {
		header.Set("Access-Control-Expose-Headers", strings.Join(out, ", "))
	}
}

func sessionTokenFromRequestHeader(r *http.Request) string {
	for _, value := range []string{
		r.Header.Get("X-JClaw-Session"),
		bearerToken(r.Header.Get("Authorization")),
	} {
		token := normalizeSessionToken(value)
		if token != "" {
			return token
		}
	}
	return ""
}

func bearerToken(value string) string {
	value = strings.TrimSpace(value)
	if len(value) < len("Bearer ") || !strings.EqualFold(value[:len("Bearer ")], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(value[len("Bearer "):])
}

func normalizeSessionToken(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.HasPrefix(value, SessionCookieName+"=") {
		value = strings.TrimSpace(strings.TrimPrefix(value, SessionCookieName+"="))
		if idx := strings.Index(value, ";"); idx >= 0 {
			value = strings.TrimSpace(value[:idx])
		}
	}
	return value
}

func verifySessionCookie(token string, secret string) (Identity, bool) {
	session, ok := VerifySessionToken(token, secret)
	if !ok {
		return Identity{}, false
	}
	return session.Identity, true
}

func VerifySessionToken(token string, secret string) (Session, bool) {
	token = strings.TrimSpace(token)
	secret = strings.TrimSpace(secret)
	if token == "" || secret == "" {
		return Session{}, false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return Session{}, false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(parts[0]))
	want := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(parts[1]), []byte(want)) != 1 {
		return Session{}, false
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Session{}, false
	}
	var payload struct {
		UID                string `json:"uid"`
		Username           string `json:"username"`
		TenantID           string `json:"tenant_id"`
		Email              string `json:"email"`
		Roles              string `json:"roles"`
		Groups             any    `json:"groups"`
		Department         string `json:"department"`
		Projects           any    `json:"projects"`
		MattermostTokenEnc string `json:"mm_token_enc"`
		AuthMethod         string `json:"auth_method"`
		SessionID          string `json:"sid"`
		ClientPlatform     string `json:"client_platform"`
		DeviceID           string `json:"device_id"`
		ClientName         string `json:"client_name"`
		Iat                int64  `json:"iat"`
		Exp                int64  `json:"exp"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return Session{}, false
	}
	if payload.Exp > 0 && payload.Exp < time.Now().UnixMilli() {
		return Session{}, false
	}
	username := normalizeUsername(payload.Username)
	if username == "" {
		return Session{}, false
	}
	identity := Identity{
		UID:                payload.UID,
		Username:           username,
		TenantID:           strings.TrimSpace(payload.TenantID),
		Email:              strings.TrimSpace(payload.Email),
		Roles:              strings.TrimSpace(payload.Roles),
		Groups:             identityValues(payload.Groups),
		Department:         strings.TrimSpace(payload.Department),
		Projects:           identityValues(payload.Projects),
		MattermostTokenEnc: strings.TrimSpace(payload.MattermostTokenEnc),
		AuthMethod:         strings.TrimSpace(payload.AuthMethod),
		SessionID:          strings.TrimSpace(payload.SessionID),
		ClientPlatform:     strings.TrimSpace(payload.ClientPlatform),
		DeviceID:           strings.TrimSpace(payload.DeviceID),
		ClientName:         strings.TrimSpace(payload.ClientName),
	}
	session := Session{
		Identity:            identity,
		Token:               token,
		IssuedAtUnixMillis:  payload.Iat,
		ExpiresAtUnixMillis: payload.Exp,
	}
	if payload.Iat > 0 {
		session.IssuedAt = time.UnixMilli(payload.Iat)
	}
	if payload.Exp > 0 {
		session.ExpiresAt = time.UnixMilli(payload.Exp)
	}
	return session, true
}

func normalizeUsername(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func firstHeader(r *http.Request, keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(r.Header.Get(key)); value != "" {
			return value
		}
	}
	return ""
}

func splitIdentityValues(value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n'
	})
	out := make([]string, 0, len(fields))
	seen := map[string]struct{}{}
	for _, field := range fields {
		field = strings.ToLower(strings.TrimSpace(field))
		if field == "" {
			continue
		}
		if _, ok := seen[field]; ok {
			continue
		}
		seen[field] = struct{}{}
		out = append(out, field)
	}
	return out
}

func identityValues(value any) []string {
	switch typed := value.(type) {
	case string:
		return splitIdentityValues(typed)
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok {
				out = append(out, splitIdentityValues(text)...)
			}
		}
		return splitIdentityValues(strings.Join(out, ","))
	case []string:
		return splitIdentityValues(strings.Join(typed, ","))
	default:
		return nil
	}
}
