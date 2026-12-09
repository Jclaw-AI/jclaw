package requestauth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
)

func SignIdentityToken(secret string, identity Identity, ttl time.Duration) string {
	secret = strings.TrimSpace(secret)
	if secret == "" || strings.TrimSpace(identity.Username) == "" {
		return ""
	}
	if ttl <= 0 {
		ttl = 2 * time.Minute
	}
	now := time.Now()
	payload := map[string]any{
		"uid":             strings.TrimSpace(identity.UID),
		"username":        normalizeUsername(identity.Username),
		"tenant_id":       strings.TrimSpace(identity.TenantID),
		"email":           strings.TrimSpace(identity.Email),
		"roles":           strings.TrimSpace(identity.Roles),
		"department":      strings.TrimSpace(identity.Department),
		"mm_token_enc":    strings.TrimSpace(identity.MattermostTokenEnc),
		"auth_method":     strings.TrimSpace(identity.AuthMethod),
		"sid":             strings.TrimSpace(identity.SessionID),
		"client_platform": strings.TrimSpace(identity.ClientPlatform),
		"device_id":       strings.TrimSpace(identity.DeviceID),
		"client_name":     strings.TrimSpace(identity.ClientName),
		"iat":             now.UnixMilli(),
		"exp":             now.Add(ttl).UnixMilli(),
	}
	if len(identity.Groups) > 0 {
		payload["groups"] = strings.Join(identity.Groups, ",")
	}
	if len(identity.Projects) > 0 {
		payload["projects"] = strings.Join(identity.Projects, ",")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	encoded := base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(encoded))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encoded + "." + sig
}
