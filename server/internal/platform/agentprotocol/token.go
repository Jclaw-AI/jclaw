package agentprotocol

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const DelegationHeader = "X-JClaw-Agent-Delegation"

var ErrDelegationTokenMissing = errors.New("delegation token is missing")

type TokenVerifier struct {
	Secret   string
	Issuer   string
	Audience string
	MaxTTL   time.Duration
	Now      func() time.Time
}

func SignDelegatedIdentity(secret, keyID string, identity DelegatedIdentity) (string, error) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return "", errors.New("delegation signing secret is required")
	}
	if err := identity.ValidateAt(time.Unix(identity.NotBefore, 0), identity.Issuer, identity.Audience, 0); err != nil {
		return "", err
	}
	header := map[string]string{"alg": "HS256", "typ": "JWT"}
	if keyID = strings.TrimSpace(keyID); keyID != "" {
		header["kid"] = keyID
	}
	headerJSON, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	payloadJSON, err := json.Marshal(identity)
	if err != nil {
		return "", err
	}
	encodedHeader := base64.RawURLEncoding.EncodeToString(headerJSON)
	encodedPayload := base64.RawURLEncoding.EncodeToString(payloadJSON)
	signingInput := encodedHeader + "." + encodedPayload
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(signingInput))
	signature := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return signingInput + "." + signature, nil
}

func (verifier TokenVerifier) Verify(token string) (DelegatedIdentity, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return DelegatedIdentity{}, ErrDelegationTokenMissing
	}
	secret := strings.TrimSpace(verifier.Secret)
	if secret == "" {
		return DelegatedIdentity{}, errors.New("delegation verification secret is required")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return DelegatedIdentity{}, errors.New("delegation token format is invalid")
	}
	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return DelegatedIdentity{}, errors.New("delegation token header is invalid")
	}
	var header struct {
		Algorithm string `json:"alg"`
		Type      string `json:"typ"`
	}
	if json.Unmarshal(headerJSON, &header) != nil || header.Algorithm != "HS256" || header.Type != "JWT" {
		return DelegatedIdentity{}, errors.New("delegation token algorithm is invalid")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(parts[0] + "." + parts[1]))
	want := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(parts[2]), []byte(want)) != 1 {
		return DelegatedIdentity{}, errors.New("delegation token signature is invalid")
	}
	payloadJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return DelegatedIdentity{}, errors.New("delegation token payload is invalid")
	}
	var identity DelegatedIdentity
	if err := json.Unmarshal(payloadJSON, &identity); err != nil {
		return DelegatedIdentity{}, fmt.Errorf("decode delegated identity: %w", err)
	}
	now := time.Now().UTC()
	if verifier.Now != nil {
		now = verifier.Now().UTC()
	}
	if err := identity.ValidateAt(now, strings.TrimSpace(verifier.Issuer), strings.TrimSpace(verifier.Audience), verifier.MaxTTL); err != nil {
		return DelegatedIdentity{}, err
	}
	return identity, nil
}

func TokenFromRequest(r *http.Request) (string, error) {
	if r == nil {
		return "", ErrDelegationTokenMissing
	}
	if token := strings.TrimSpace(r.Header.Get(DelegationHeader)); token != "" {
		return token, nil
	}
	authorization := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authorization) > len("Bearer ") && strings.EqualFold(authorization[:len("Bearer ")], "Bearer ") {
		token := strings.TrimSpace(authorization[len("Bearer "):])
		if strings.Count(token, ".") == 2 {
			return token, nil
		}
	}
	return "", ErrDelegationTokenMissing
}

func (verifier TokenVerifier) VerifyRequest(r *http.Request) (DelegatedIdentity, error) {
	token, err := TokenFromRequest(r)
	if err != nil {
		return DelegatedIdentity{}, err
	}
	return verifier.Verify(token)
}
