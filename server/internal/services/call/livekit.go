package call

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

func signLiveKitAccessToken(apiKey string, apiSecret string, identity string, room string, name string, ttl time.Duration, publishSources ...string) (string, error) {
	if apiKey == "" || apiSecret == "" {
		return "", errors.New("LIVEKIT_API_KEY / LIVEKIT_API_SECRET 未配置")
	}
	if identity == "" {
		return "", errors.New("identity required")
	}
	if room == "" {
		return "", errors.New("room required")
	}
	if ttl <= 0 {
		ttl = 6 * time.Hour
	}
	now := time.Now().Unix()
	header := map[string]string{"alg": "HS256", "typ": "JWT"}
	payload := map[string]any{
		"iss":  apiKey,
		"sub":  identity,
		"iat":  now,
		"nbf":  now,
		"exp":  now + int64(ttl.Seconds()),
		"name": firstString(name, identity),
		"video": map[string]any{
			"room":              room,
			"roomJoin":          true,
			"canPublish":        true,
			"canPublishSources": liveKitPublishSources(publishSources),
			"canSubscribe":      true,
			"canPublishData":    true,
		},
	}
	headerBody, _ := json.Marshal(header)
	payloadBody, _ := json.Marshal(payload)
	signingInput := b64url(headerBody) + "." + b64url(payloadBody)
	mac := hmac.New(sha256.New, []byte(apiSecret))
	_, _ = mac.Write([]byte(signingInput))
	return signingInput + "." + b64url(mac.Sum(nil)), nil
}

func liveKitPublishSources(sources []string) []string {
	allowed := map[string]bool{
		"microphone":         true,
		"screen_share":       true,
		"screen_share_audio": true,
	}
	out := make([]string, 0, len(sources))
	seen := map[string]bool{}
	for _, source := range sources {
		source = strings.ToLower(strings.TrimSpace(source))
		if !allowed[source] || seen[source] {
			continue
		}
		seen[source] = true
		out = append(out, source)
	}
	if len(out) == 0 {
		return []string{"microphone"}
	}
	return out
}

func signLiveKitAdminToken(apiKey string, apiSecret string, room string, ingressAdmin bool, ttl time.Duration) (string, error) {
	if apiKey == "" || apiSecret == "" {
		return "", errors.New("LIVEKIT_API_KEY / LIVEKIT_API_SECRET 未配置")
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	now := time.Now().Unix()
	videoGrant := map[string]any{
		"roomCreate":   true,
		"roomList":     true,
		"roomRecord":   true,
		"roomAdmin":    true,
		"ingressAdmin": ingressAdmin,
	}
	if strings.TrimSpace(room) != "" {
		videoGrant["room"] = room
	}
	header := map[string]string{"alg": "HS256", "typ": "JWT"}
	payload := map[string]any{
		"iss":   apiKey,
		"sub":   "jclaw-livekit-admin",
		"iat":   now,
		"nbf":   now,
		"exp":   now + int64(ttl.Seconds()),
		"video": videoGrant,
	}
	headerBody, _ := json.Marshal(header)
	payloadBody, _ := json.Marshal(payload)
	signingInput := b64url(headerBody) + "." + b64url(payloadBody)
	mac := hmac.New(sha256.New, []byte(apiSecret))
	_, _ = mac.Write([]byte(signingInput))
	return signingInput + "." + b64url(mac.Sum(nil)), nil
}

func randomIdentity(username string) string {
	buf := make([]byte, 3)
	if _, err := rand.Read(buf); err != nil {
		return username
	}
	return fmt.Sprintf("%s-%x", username, buf)
}

func newUUID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", buf[0:4], buf[4:6], buf[6:8], buf[8:10], buf[10:16])
}

func b64url(body []byte) string {
	return strings.TrimRight(base64.URLEncoding.EncodeToString(body), "=")
}

func verifyLiveKitWebhook(body []byte, authorization, apiKey, secret string, now time.Time) error {
	token := strings.TrimSpace(authorization)
	if len(token) > 7 && strings.EqualFold(token[:7], "Bearer ") {
		token = strings.TrimSpace(token[7:])
	}
	return verifyWebhookToken(body, token, apiKey, secret, now)
}

func signLiveKitWebhookToken(apiKey, secret string, body []byte, now time.Time) string {
	digest := sha256.Sum256(body)
	header, _ := json.Marshal(map[string]string{"alg": "HS256", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		"iss":    apiKey,
		"nbf":    now.Unix(),
		"exp":    now.Add(5 * time.Minute).Unix(),
		"sha256": base64.StdEncoding.EncodeToString(digest[:]),
	})
	unsigned := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(unsigned))
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

const (
	liveKitWebhookClockSkew   = 30 * time.Second
	liveKitWebhookMaxTokenAge = 10 * time.Minute
)

func verifyWebhookToken(body []byte, token, apiKey, secret string, now time.Time) error {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || strings.TrimSpace(apiKey) == "" || strings.TrimSpace(secret) == "" {
		return errors.New("invalid webhook token")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return errors.New("invalid webhook token")
	}
	var header struct {
		Algorithm string `json:"alg"`
	}
	if json.Unmarshal(headerBytes, &header) != nil || header.Algorithm != "HS256" {
		return errors.New("invalid webhook token")
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return errors.New("invalid webhook token")
	}
	var claims struct {
		Issuer    string `json:"iss"`
		Expiry    int64  `json:"exp"`
		NotBefore int64  `json:"nbf"`
		SHA256    string `json:"sha256"`
	}
	if json.Unmarshal(payloadBytes, &claims) != nil || claims.Issuer != apiKey || claims.Expiry <= 0 || claims.SHA256 == "" {
		return errors.New("invalid webhook token")
	}
	if claims.Expiry < now.Add(-liveKitWebhookClockSkew).Unix() || claims.Expiry > now.Add(liveKitWebhookMaxTokenAge).Unix() || claims.NotBefore > now.Add(liveKitWebhookClockSkew).Unix() {
		return errors.New("invalid webhook token")
	}
	providedSignature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return errors.New("invalid webhook token")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(parts[0] + "." + parts[1]))
	if subtle.ConstantTimeCompare(providedSignature, mac.Sum(nil)) != 1 {
		return errors.New("invalid webhook token")
	}
	digest := sha256.Sum256(body)
	expectedHash := base64.StdEncoding.EncodeToString(digest[:])
	if subtle.ConstantTimeCompare([]byte(claims.SHA256), []byte(expectedHash)) != 1 {
		return errors.New("invalid webhook token")
	}
	return nil
}
