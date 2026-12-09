package serviceauth

import (
	"crypto/subtle"
	"net/http"
	"strings"
)

const (
	HeaderServiceToken = "X-JClaw-Service-Token"
	HeaderActor        = "X-JClaw-Actor"
)

func BearerToken(value string) string {
	value = strings.TrimSpace(value)
	if len(value) < len("Bearer ") || !strings.EqualFold(value[:len("Bearer ")], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(value[len("Bearer "):])
}

func TokenFromRequest(r *http.Request, aliases ...string) string {
	if r == nil {
		return ""
	}
	headers := append([]string{HeaderServiceToken}, aliases...)
	for _, header := range headers {
		if value := strings.TrimSpace(r.Header.Get(header)); value != "" {
			return value
		}
	}
	return BearerToken(r.Header.Get("Authorization"))
}

func ValidateSharedToken(r *http.Request, configured string, aliases ...string) bool {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(TokenFromRequest(r, aliases...)), []byte(configured)) == 1
}
