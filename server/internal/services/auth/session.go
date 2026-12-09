package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const sessionCookieName = "jclaw_admin"

type SessionManager struct {
	secret []byte
	ttl    time.Duration
	now    func() time.Time
}

type SessionPayload struct {
	UID      string `json:"uid"`
	Username string `json:"username"`
	Email    string `json:"email,omitempty"`
	Roles    string `json:"roles,omitempty"`

	Department          string `json:"department,omitempty"`
	MattermostTokenEnc  string `json:"mm_token_enc,omitempty"`
	AuthMethod          string `json:"auth_method,omitempty"`
	SessionID           string `json:"sid,omitempty"`
	ClientPlatform      string `json:"client_platform,omitempty"`
	DeviceID            string `json:"device_id,omitempty"`
	ClientName          string `json:"client_name,omitempty"`
	IssuedAtUnixMillis  int64  `json:"iat,omitempty"`
	ExpiresAtUnixMillis int64  `json:"exp"`
}

func NewSessionManager(secret string, ttl time.Duration) (*SessionManager, error) {
	if ttl <= 0 {
		return nil, errors.New("session ttl must be positive")
	}
	if strings.TrimSpace(secret) == "" {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return nil, err
		}
		return &SessionManager{secret: buf, ttl: ttl, now: time.Now}, nil
	}
	return &SessionManager{secret: []byte(secret), ttl: ttl, now: time.Now}, nil
}

func (m *SessionManager) Sign(payload SessionPayload) (string, error) {
	now := m.now()
	if payload.IssuedAtUnixMillis == 0 {
		payload.IssuedAtUnixMillis = now.UnixMilli()
	}
	if payload.ExpiresAtUnixMillis == 0 {
		payload.ExpiresAtUnixMillis = now.Add(m.ttl).UnixMilli()
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	encodedBody := base64.RawURLEncoding.EncodeToString(body)
	sig := m.signature(encodedBody)
	return encodedBody + "." + sig, nil
}

func (m *SessionManager) Verify(token string) (SessionPayload, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return SessionPayload{}, false
	}
	want := m.signature(parts[0])
	if subtle.ConstantTimeCompare([]byte(parts[1]), []byte(want)) != 1 {
		return SessionPayload{}, false
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return SessionPayload{}, false
	}
	var payload SessionPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return SessionPayload{}, false
	}
	if payload.ExpiresAtUnixMillis == 0 || payload.ExpiresAtUnixMillis < m.now().UnixMilli() {
		return SessionPayload{}, false
	}
	return payload, true
}

func (m *SessionManager) TTL() time.Duration {
	return m.ttl
}

func (m *SessionManager) signature(body string) string {
	mac := hmac.New(sha256.New, m.secret)
	_, _ = mac.Write([]byte(body))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
