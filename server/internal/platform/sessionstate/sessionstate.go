package sessionstate

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"
)

type ClientInfo struct {
	Platform   string
	DeviceID   string
	ClientName string
	UserAgent  string
	IP         string
}

type ActiveSession struct {
	Username   string
	Platform   string
	DeviceID   string
	SessionID  string
	AuthMethod string
	ClientName string
	UserAgent  string
	IP         string
	ExpiresAt  time.Time
}

type ValidationResult struct {
	Active bool
	Reason string
}

func NewSessionID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return strings.ReplaceAll(time.Now().UTC().Format("20060102150405.000000000"), ".", "")
	}
	return hex.EncodeToString(buf)
}

func ClientInfoFromRequest(r *http.Request, explicitPlatform string, explicitDeviceID string, explicitClientName string, authMethod string) ClientInfo {
	return ClientInfoFromRequestWithTrustedProxies(r, explicitPlatform, explicitDeviceID, explicitClientName, authMethod, "", "X-Forwarded-For")
}

func ClientInfoFromRequestWithTrustedProxies(r *http.Request, explicitPlatform string, explicitDeviceID string, explicitClientName string, authMethod string, trustedProxyCIDRs string, trustedProxyHeader string) ClientInfo {
	info := ClientInfo{
		Platform:   NormalizePlatform(explicitPlatform),
		DeviceID:   strings.TrimSpace(explicitDeviceID),
		ClientName: strings.TrimSpace(explicitClientName),
	}
	if r != nil {
		info.UserAgent = strings.TrimSpace(r.UserAgent())
		info.IP = clientIP(r, trustedProxyCIDRs, trustedProxyHeader)
		if info.Platform == "" {
			info.Platform = NormalizePlatform(firstHeader(r, "X-JClaw-Client-Platform", "X-JClaw-Platform", "X-Client-Platform", "X-Platform"))
		}
		if info.DeviceID == "" {
			info.DeviceID = strings.TrimSpace(firstHeader(r, "X-JClaw-Device-ID", "X-JClaw-Device-Id", "X-Device-ID", "X-Client-Device-ID"))
		}
		if info.ClientName == "" {
			info.ClientName = strings.TrimSpace(firstHeader(r, "X-JClaw-Client-Name", "X-Client-Name"))
		}
	}
	if info.Platform == "" {
		info.Platform = InferPlatform(info.UserAgent, authMethod)
	}
	if info.Platform == "" {
		info.Platform = "unknown"
	}
	if info.DeviceID == "" {
		info.DeviceID = "unknown"
	}
	return info
}

func NormalizePlatform(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.ReplaceAll(value, "_", "-")
	value = strings.TrimPrefix(value, "jclaw-")
	value = strings.TrimPrefix(value, "desktop-")
	switch value {
	case "iphone", "ipad", "ipados":
		return "ios"
	case "ios", "android", "web", "linux", "desktop", "unknown":
		return value
	case "mac", "macos", "darwin", "osx", "mac-os", "mac-os-x":
		return "macos"
	case "win", "win32", "win64", "windows", "windows-nt":
		return "windows"
	case "browser", "pwa", "h5":
		return "web"
	default:
		return ""
	}
}

func InferPlatform(userAgent string, authMethod string) string {
	ua := strings.ToLower(strings.TrimSpace(userAgent))
	method := strings.ToLower(strings.TrimSpace(authMethod))
	switch {
	case strings.Contains(ua, "android"):
		return "android"
	case strings.Contains(ua, "iphone"), strings.Contains(ua, "ipad"), strings.Contains(ua, "ios"):
		return "ios"
	case strings.Contains(ua, "mac os x"), strings.Contains(ua, "macintosh"):
		return "macos"
	case strings.Contains(ua, "windows"):
		return "windows"
	case strings.Contains(ua, "linux"):
		return "linux"
	case strings.Contains(method, "native"):
		return "unknown"
	case strings.Contains(method, "desktop"):
		return "desktop"
	default:
		return "web"
	}
}

func Register(ctx context.Context, db *sql.DB, session ActiveSession) error {
	if db == nil {
		return nil
	}
	session.Username = normalizeUsername(session.Username)
	session.Platform = NormalizePlatform(session.Platform)
	session.SessionID = strings.TrimSpace(session.SessionID)
	if session.Username == "" || session.Platform == "" || session.SessionID == "" {
		return nil
	}
	if session.ExpiresAt.IsZero() {
		session.ExpiresAt = time.Now().Add(12 * time.Hour)
	}
	args := []any{
		session.Username,
		session.Platform,
		strings.TrimSpace(session.DeviceID),
		session.SessionID,
		strings.TrimSpace(session.AuthMethod),
		strings.TrimSpace(session.ClientName),
		strings.TrimSpace(session.UserAgent),
		strings.TrimSpace(session.IP),
		session.ExpiresAt.UTC(),
	}
	updateDevice := `UPDATE active_login_sessions SET
  session_id = $4,
  auth_method = $5,
  client_name = $6,
  user_agent = $7,
  ip = $8,
  created_at = now(),
  last_seen_at = now(),
  expires_at = $9,
	  revoked_at = NULL
WHERE username=$1 AND platform=$2 AND device_id=$3`
	result, err := db.ExecContext(ctx, updateDevice, args...)
	if isMissingActiveSessionTable(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected > 0 {
		return nil
	}
	_, err = db.ExecContext(ctx, `INSERT INTO active_login_sessions (
  username, platform, device_id, session_id, auth_method, client_name, user_agent, ip, created_at, last_seen_at, expires_at, revoked_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,now(),now(),$9,NULL)`, args...)
	if err == nil || isMissingActiveSessionTable(err) {
		return nil
	}
	if !isUniqueConstraintError(err) {
		return err
	}

	result, retryErr := db.ExecContext(ctx, updateDevice, args...)
	if retryErr != nil {
		return retryErr
	}
	if affected, _ := result.RowsAffected(); affected > 0 {
		return nil
	}

	if !isLegacyPlatformConstraintError(err) {
		return err
	}
	legacyUpdate := strings.Replace(updateDevice,
		"  session_id = $4,",
		"  device_id = $3,\n  session_id = $4,", 1)
	legacyUpdate = strings.Replace(legacyUpdate,
		"WHERE username=$1 AND platform=$2 AND device_id=$3",
		"WHERE username=$1 AND platform=$2", 1)
	_, retryErr = db.ExecContext(ctx, legacyUpdate, args...)
	return retryErr
}

func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "unique") || strings.Contains(text, "duplicate key")
}

const legacyPlatformConstraint = "active_login_sessions_username_platform_key"

func isLegacyPlatformConstraintError(err error) bool {
	return err != nil && strings.Contains(err.Error(), legacyPlatformConstraint)
}

func Validate(ctx context.Context, db *sql.DB, username string, platform string, deviceID string, sessionID string, now time.Time) (ValidationResult, error) {
	if db == nil {
		return ValidationResult{Active: true}, nil
	}
	username = normalizeUsername(username)
	platform = NormalizePlatform(platform)
	deviceID = strings.TrimSpace(deviceID)
	sessionID = strings.TrimSpace(sessionID)
	if username == "" || platform == "" || deviceID == "" || sessionID == "" {
		return ValidationResult{Active: true, Reason: "legacy_session"}, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	var currentSessionID string
	var expiresAt time.Time
	var revokedAt sql.NullTime
	err := db.QueryRowContext(ctx, `
SELECT session_id, expires_at, revoked_at
FROM active_login_sessions
WHERE username = $1 AND platform = $2 AND device_id = $3
	LIMIT 1`, username, platform, deviceID).Scan(&currentSessionID, &expiresAt, &revokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ValidationResult{Active: false, Reason: "session_not_found"}, nil
	}
	if isMissingActiveSessionTable(err) {
		return ValidationResult{Active: true, Reason: "session_table_missing"}, nil
	}
	if err != nil {
		return ValidationResult{}, err
	}
	if revokedAt.Valid {
		return ValidationResult{Active: false, Reason: "session_revoked"}, nil
	}
	if expiresAt.Before(now) {
		return ValidationResult{Active: false, Reason: "session_expired"}, nil
	}
	if strings.TrimSpace(currentSessionID) != sessionID {
		return ValidationResult{Active: false, Reason: "session_replaced"}, nil
	}
	return ValidationResult{Active: true}, nil
}

func Touch(ctx context.Context, db *sql.DB, username string, platform string, deviceID string, sessionID string, expiresAt time.Time) error {
	if db == nil {
		return nil
	}
	username = normalizeUsername(username)
	platform = NormalizePlatform(platform)
	deviceID = strings.TrimSpace(deviceID)
	sessionID = strings.TrimSpace(sessionID)
	if username == "" || platform == "" || deviceID == "" || sessionID == "" {
		return nil
	}
	_, err := db.ExecContext(ctx, `
UPDATE active_login_sessions
SET last_seen_at = now(),
	    expires_at = CASE WHEN $5::timestamptz > expires_at THEN $5::timestamptz ELSE expires_at END
	WHERE username = $1 AND platform = $2 AND device_id = $3 AND session_id = $4 AND revoked_at IS NULL`, username, platform, deviceID, sessionID, expiresAt.UTC())
	if isMissingActiveSessionTable(err) {
		return nil
	}
	return err
}

func Clear(ctx context.Context, db *sql.DB, username string, platform string, deviceID string, sessionID string) error {
	if db == nil {
		return nil
	}
	username = normalizeUsername(username)
	platform = NormalizePlatform(platform)
	deviceID = strings.TrimSpace(deviceID)
	sessionID = strings.TrimSpace(sessionID)
	if username == "" || platform == "" || deviceID == "" || sessionID == "" {
		return nil
	}
	_, err := db.ExecContext(ctx, `
UPDATE active_login_sessions
SET revoked_at = now(), last_seen_at = now()
WHERE username = $1 AND platform = $2 AND device_id = $3 AND session_id = $4 AND revoked_at IS NULL`, username, platform, deviceID, sessionID)
	if isMissingActiveSessionTable(err) {
		return nil
	}
	return err
}

func ShouldEnforce(username string, platform string, sessionID string) bool {
	return normalizeUsername(username) != "" && NormalizePlatform(platform) != "" && strings.TrimSpace(sessionID) != ""
}

func isMissingActiveSessionTable(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "active_login_sessions") &&
		(strings.Contains(text, "does not exist") || strings.Contains(text, "no such table"))
}

func normalizeUsername(value string) string {
	return strings.ToLower(strings.TrimSpace(strings.TrimPrefix(value, "@")))
}

func firstHeader(r *http.Request, keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(r.Header.Get(key)); value != "" {
			return value
		}
	}
	return ""
}

func ClientIP(r *http.Request, trustedProxyCIDRs string, trustedProxyHeader string) string {
	if r == nil {
		return ""
	}
	return clientIP(r, trustedProxyCIDRs, trustedProxyHeader)
}

func clientIP(r *http.Request, trustedProxyCIDRs string, trustedProxyHeader string) string {
	remote := parseRequestIP(r.RemoteAddr)
	trusted := parseTrustedProxyNetworks(trustedProxyCIDRs)
	if remote == nil || !ipInNetworks(remote, trusted) {
		if remote != nil {
			return remote.String()
		}
		return strings.TrimSpace(r.RemoteAddr)
	}
	var chain []net.IP
	switch strings.ToLower(strings.TrimSpace(trustedProxyHeader)) {
	case "", "x-forwarded-for":
		chain = xForwardedIPChain(r.Header.Get("X-Forwarded-For"))
	case "forwarded":
		chain = forwardedIPChain(r.Header.Get("Forwarded"))
	case "x-real-ip":
		if realIP := parseRequestIP(r.Header.Get("X-Real-IP")); realIP != nil {
			chain = []net.IP{realIP}
		}
	default:

	}
	for index := len(chain) - 1; index >= 0; index-- {
		if !ipInNetworks(chain[index], trusted) {
			return chain[index].String()
		}
	}
	if len(chain) > 0 {
		return chain[0].String()
	}
	return remote.String()
}

func parseTrustedProxyNetworks(raw string) []*net.IPNet {
	var out []*net.IPNet
	for _, value := range strings.Split(raw, ",") {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if !strings.Contains(value, "/") {
			if ip := net.ParseIP(value); ip != nil {
				if ip.To4() != nil {
					value += "/32"
				} else {
					value += "/128"
				}
			}
		}
		if _, network, err := net.ParseCIDR(value); err == nil {
			out = append(out, network)
		}
	}
	return out
}

func ipInNetworks(ip net.IP, networks []*net.IPNet) bool {
	for _, network := range networks {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func parseRequestIP(value string) net.IP {
	value = strings.Trim(strings.TrimSpace(value), `"`)
	if strings.HasPrefix(value, "[") {
		if end := strings.Index(value, "]"); end > 0 {
			value = value[1:end]
		}
	} else if host, _, err := net.SplitHostPort(value); err == nil {
		value = host
	}
	return net.ParseIP(strings.TrimSpace(value))
}

func xForwardedIPChain(raw string) []net.IP {
	var out []net.IP
	for _, value := range strings.Split(raw, ",") {
		if ip := parseRequestIP(value); ip != nil {
			out = append(out, ip)
		}
	}
	return out
}

func forwardedIPChain(raw string) []net.IP {
	var out []net.IP
	for _, element := range strings.Split(raw, ",") {
		for _, parameter := range strings.Split(element, ";") {
			parts := strings.SplitN(strings.TrimSpace(parameter), "=", 2)
			if len(parts) != 2 || !strings.EqualFold(parts[0], "for") {
				continue
			}
			if ip := parseRequestIP(parts[1]); ip != nil {
				out = append(out, ip)
			}
		}
	}
	return out
}
