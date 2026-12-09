package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/sessionstate"
)

func (s *Service) handleDesktopLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	ip := s.desktopClientIP(r)
	if !s.desktop.ok(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too many failed attempts from this IP; wait 5 min"})
		return
	}
	var body struct {
		LoginID  string `json:"login_id"`
		Password string `json:"password"`
		loginClientFields
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	loginID := strings.TrimSpace(body.LoginID)
	if loginID == "" || body.Password == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "login_id 和 password 必填"})
		return
	}

	userKey := desktopLoginUserKey(loginID)
	if !s.desktop.okUser(userKey) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too many failed attempts; wait 15 min"})
		return
	}
	login, status, token, payload, err := s.loginForDesktop(r.Context(), r, loginID, body.Password, body.loginClientFields)
	if err != nil {
		if isChatSessionInitError(err) {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": errChatSessionInit.Error()})
			return
		}
		s.desktop.record(ip, false)
		s.desktop.recordUser(userKey, false)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error()})
		return
	}
	if !status.Allowed {
		s.desktop.record(ip, false)
		s.desktop.recordUser(userKey, false)
		writeJSON(w, http.StatusForbidden, map[string]any{"error": status.Error, "inactive": true})
		return
	}
	s.desktop.record(ip, true)
	s.desktop.recordUser(userKey, true)
	username := normalizeUsername(firstNonEmpty(status.Username, login.User.Username, loginID))
	setSessionCookie(w, r, token, s.session.TTL())
	if login.Token != "" {
		setMattermostCookies(w, login.Token, login.User.ID)
	}
	response := s.desktopConfigBody(username, token, "Desktop direct-login: built-in app 登录窗写入")
	response["client_platform"] = payload.ClientPlatform
	response["device_id"] = payload.DeviceID
	writeJSON(w, http.StatusOK, response)
}

func (s *Service) loginForDesktop(ctx context.Context, r *http.Request, loginID string, password string, fields loginClientFields) (MattermostLogin, LoginStatus, string, SessionPayload, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	login, err := s.mattermost.Login(ctx, loginID, password)
	if err != nil {
		return MattermostLogin{}, LoginStatus{}, "", SessionPayload{}, err
	}
	status, err := s.identity.LoginStatus(ctx, LoginIdentity{
		LoginID:          loginID,
		Username:         login.User.Username,
		Email:            login.User.Email,
		MattermostUserID: login.User.ID,
	})
	if err != nil || !status.Allowed {
		return login, status, "", SessionPayload{}, err
	}
	mattermostTokenEnc, err := s.encryptMattermostToken(login.Token)
	if err != nil {
		return login, status, "", SessionPayload{}, err
	}
	username := normalizeUsername(firstNonEmpty(status.Username, login.User.Username, loginID))
	payload := SessionPayload{
		UID:                login.User.ID,
		Username:           username,
		Email:              login.User.Email,
		Roles:              login.User.Roles,
		MattermostTokenEnc: mattermostTokenEnc,
		AuthMethod:         "desktop-client",
		Department:         strings.TrimSpace(status.Employee.stringValue("department")),
	}
	if err := s.identity.RecordLogin(ctx, login.User, status); err != nil {
		return login, status, "", SessionPayload{}, err
	}
	token, payload, err := s.signAndRegisterSession(ctx, r, payload, fields)
	if err != nil {
		return login, status, "", SessionPayload{}, err
	}
	return login, status, token, payload, nil
}

const (
	desktopLoginIPLimit    = 10
	desktopLoginIPWindow   = 5 * time.Minute
	desktopLoginUserLimit  = 10
	desktopLoginUserWindow = 15 * time.Minute

	desktopLoginSweepThreshold = 4096
)

type desktopLoginThrottle struct {
	mu      sync.Mutex
	buckets map[string]desktopLoginBucket
	users   map[string]desktopLoginBucket
	now     func() time.Time
}

type desktopLoginBucket struct {
	FirstFailure time.Time
	Failures     int
}

func newDesktopLoginThrottle() *desktopLoginThrottle {
	return &desktopLoginThrottle{buckets: map[string]desktopLoginBucket{}, users: map[string]desktopLoginBucket{}, now: time.Now}
}

func (t *desktopLoginThrottle) ok(ip string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return desktopBucketAllows(t.buckets, ip, t.now(), desktopLoginIPLimit, desktopLoginIPWindow)
}

func (t *desktopLoginThrottle) record(ip string, success bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	desktopBucketRecord(t.buckets, ip, success, t.now(), desktopLoginIPWindow)
}

func (t *desktopLoginThrottle) okUser(user string) bool {
	if user == "" {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return desktopBucketAllows(t.users, user, t.now(), desktopLoginUserLimit, desktopLoginUserWindow)
}

func (t *desktopLoginThrottle) recordUser(user string, success bool) {
	if user == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	desktopBucketRecord(t.users, user, success, t.now(), desktopLoginUserWindow)
}

func desktopBucketAllows(buckets map[string]desktopLoginBucket, key string, now time.Time, limit int, window time.Duration) bool {
	bucket := buckets[key]
	if bucket.Failures == 0 || now.Sub(bucket.FirstFailure) >= window {
		return true
	}
	return bucket.Failures < limit
}

func desktopBucketRecord(buckets map[string]desktopLoginBucket, key string, success bool, now time.Time, window time.Duration) {
	if success {
		delete(buckets, key)
		return
	}
	if len(buckets) >= desktopLoginSweepThreshold {
		for k, b := range buckets {
			if now.Sub(b.FirstFailure) >= window {
				delete(buckets, k)
			}
		}
	}
	bucket := buckets[key]
	if bucket.Failures == 0 || now.Sub(bucket.FirstFailure) >= window {
		bucket = desktopLoginBucket{FirstFailure: now}
	}
	bucket.Failures++
	buckets[key] = bucket
}

func desktopLoginUserKey(loginID string) string {
	return strings.ToLower(strings.TrimSpace(loginID))
}

func (s *Service) desktopClientIP(r *http.Request) string {
	return sessionstate.ClientIP(r, s.config.TrustedProxyCIDRs, s.config.TrustedProxyHeader)
}

func (s *Service) desktopConfigBody(username string, token string, note string) map[string]any {
	return map[string]any{
		"_generated_at":  time.Now().UTC().Format(time.RFC3339),
		"_generated_for": username,
		"_ttl_hours":     int(s.session.TTL().Hours() + 0.5),
		"_note":          note,
		"cookie":         sessionCookieName + "=" + token,
		"api_base":       firstNonEmpty(s.config.PublicURL, defaultPublicURL),
	}
}
