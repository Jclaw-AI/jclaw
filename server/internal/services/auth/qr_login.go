package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/sessionstate"
	redis "github.com/go-redis/redis/v8"
)

const (
	qrChallengeTTL            = 120 * time.Second
	qrApprovedTTL             = 30 * time.Second
	qrRedeemingLease          = 3 * time.Second
	qrCommittingClientTimeout = 10 * time.Second
	qrRestoreTimeout          = 2 * time.Second
	qrVerifierCookie          = "jclaw_qr_binding"
	qrKeyPrefix               = "jclaw:auth:qr:v1:"
	qrStatusPending           = "PENDING"
	qrStatusScanned           = "SCANNED"
	qrStatusApproved          = "APPROVED"
	qrStatusRedeeming         = "REDEEMING"
	qrStatusCommitting        = "COMMITTING"
	qrStatusConsumed          = "CONSUMED"
	qrStatusDenied            = "DENIED"
	qrStatusCancelled         = "CANCELLED"
	qrStatusExpired           = "EXPIRED"
	qrCreateIPLimit           = 20
	qrCreateDeviceLimit       = 8
	qrGlobalCapacity          = 50000
)

var (
	errQRNotFound    = errors.New("qr challenge not found")
	errQRConflict    = errors.New("qr challenge state conflict")
	errQRExpired     = errors.New("qr challenge expired")
	errQRRateLimited = errors.New("qr challenge creation rate limited")
	errQRCapacity    = errors.New("qr challenge capacity reached")
)

type qrLoginChallenge struct {
	ID             string         `json:"challenge_id"`
	ScanHash       string         `json:"scan_hash"`
	VerifierHash   string         `json:"verifier_hash"`
	Status         string         `json:"status"`
	DisplayCode    string         `json:"display_code"`
	ClientPlatform string         `json:"client_platform"`
	DeviceID       string         `json:"device_id"`
	ClientName     string         `json:"client_name"`
	UserAgent      string         `json:"user_agent"`
	IPHint         string         `json:"ip_hint"`
	Username       string         `json:"username,omitempty"`
	DisplayName    string         `json:"display_name,omitempty"`
	SourceSID      string         `json:"source_session_id,omitempty"`
	SourcePayload  SessionPayload `json:"source_payload,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
	ExpiresAt      time.Time      `json:"expires_at"`
	ApprovedAt     time.Time      `json:"approved_at,omitempty"`
	ClaimedAt      time.Time      `json:"claimed_at,omitempty"`
	ClaimID        string         `json:"claim_id,omitempty"`
}

type qrLoginStore interface {
	Create(context.Context, qrLoginChallenge, string, time.Duration, string, string) error
	ByID(context.Context, string) (qrLoginChallenge, error)
	ByScanHash(context.Context, string) (qrLoginChallenge, error)
	Transition(context.Context, string, []string, func(*qrLoginChallenge) error) (qrLoginChallenge, error)
}

type redisQRLoginStore struct{ client *redis.Client }

func (s *redisQRLoginStore) Close() error { return s.client.Close() }

func newRedisQRLoginStore(rawURL string) qrLoginStore {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil
	}
	opts, err := redis.ParseURL(rawURL)
	if err != nil {
		return nil
	}
	return &redisQRLoginStore{client: redis.NewClient(opts)}
}

func (s *redisQRLoginStore) Create(ctx context.Context, c qrLoginChallenge, scanHash string, ttl time.Duration, ipHash string, deviceHash string) error {
	body, err := json.Marshal(c)
	if err != nil {
		return err
	}
	keys := []string{
		qrKeyPrefix + "active",
		qrKeyPrefix + "create:ip:" + ipHash,
		qrKeyPrefix + "create:device:" + deviceHash,
		qrKeyPrefix + "challenge:" + c.ID,
		qrKeyPrefix + "scan:" + scanHash,
	}
	const script = `
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', ARGV[1])
if redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[2]) then return 2 end
local ipCount = redis.call('INCR', KEYS[2])
if ipCount == 1 then redis.call('EXPIRE', KEYS[2], 60) end
if ipCount > tonumber(ARGV[3]) then return 1 end
local deviceCount = redis.call('INCR', KEYS[3])
if deviceCount == 1 then redis.call('EXPIRE', KEYS[3], 60) end
if deviceCount > tonumber(ARGV[4]) then return 1 end
redis.call('SET', KEYS[4], ARGV[5], 'PX', ARGV[6])
redis.call('SET', KEYS[5], ARGV[7], 'PX', ARGV[6])
redis.call('ZADD', KEYS[1], ARGV[8], ARGV[7])
return 0`
	result, err := s.client.Eval(ctx, script, keys,
		time.Now().UnixMilli(), qrGlobalCapacity, qrCreateIPLimit, qrCreateDeviceLimit,
		string(body), ttl.Milliseconds(), c.ID, c.ExpiresAt.UnixMilli()).Int()
	if err != nil {
		return err
	}
	switch result {
	case 1:
		return errQRRateLimited
	case 2:
		return errQRCapacity
	default:
		return nil
	}
}

func (s *redisQRLoginStore) ByID(ctx context.Context, id string) (qrLoginChallenge, error) {
	body, err := s.client.Get(ctx, qrKeyPrefix+"challenge:"+id).Bytes()
	if errors.Is(err, redis.Nil) {
		return qrLoginChallenge{}, errQRExpired
	}
	if err != nil {
		return qrLoginChallenge{}, err
	}
	var c qrLoginChallenge
	if json.Unmarshal(body, &c) != nil {
		return qrLoginChallenge{}, errQRNotFound
	}
	if time.Now().After(c.ExpiresAt) {
		return qrLoginChallenge{}, errQRExpired
	}
	return c, nil
}

func (s *redisQRLoginStore) ByScanHash(ctx context.Context, hash string) (qrLoginChallenge, error) {
	id, err := s.client.Get(ctx, qrKeyPrefix+"scan:"+hash).Result()
	if errors.Is(err, redis.Nil) {
		return qrLoginChallenge{}, errQRNotFound
	}
	if err != nil {
		return qrLoginChallenge{}, err
	}
	return s.ByID(ctx, id)
}

func (s *redisQRLoginStore) Transition(ctx context.Context, id string, expected []string, mutate func(*qrLoginChallenge) error) (out qrLoginChallenge, err error) {
	key := qrKeyPrefix + "challenge:" + id
	err = s.client.Watch(ctx, func(tx *redis.Tx) error {
		body, getErr := tx.Get(ctx, key).Bytes()
		if errors.Is(getErr, redis.Nil) {
			return errQRExpired
		}
		if getErr != nil {
			return getErr
		}
		var c qrLoginChallenge
		if json.Unmarshal(body, &c) != nil {
			return errQRNotFound
		}
		if time.Now().After(c.ExpiresAt) {
			return errQRExpired
		}
		if !containsQRStatus(expected, c.Status) {
			return errQRConflict
		}
		if mutate != nil {
			if mutateErr := mutate(&c); mutateErr != nil {
				return mutateErr
			}
		}
		next, marshalErr := json.Marshal(c)
		if marshalErr != nil {
			return marshalErr
		}
		ttl := time.Until(c.ExpiresAt)
		if ttl <= 0 {
			return errQRExpired
		}
		_, execErr := tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
			pipe.Set(ctx, key, next, ttl)
			return nil
		})
		if execErr == nil {
			out = c
		}
		return execErr
	}, key)
	if errors.Is(err, redis.TxFailedErr) {
		err = errQRConflict
	}
	return out, err
}

type memoryQRLoginStore struct {
	mu           sync.Mutex
	items        map[string]qrLoginChallenge
	scans        map[string]string
	createCounts map[string]memoryQRCreateWindow
	capacity     int
	ipLimit      int
	deviceLimit  int
}

type memoryQRCreateWindow struct {
	started time.Time
	count   int
}

func newMemoryQRLoginStore() *memoryQRLoginStore {
	return &memoryQRLoginStore{items: map[string]qrLoginChallenge{}, scans: map[string]string{}, createCounts: map[string]memoryQRCreateWindow{}, capacity: qrGlobalCapacity, ipLimit: qrCreateIPLimit, deviceLimit: qrCreateDeviceLimit}
}
func (s *memoryQRLoginStore) Create(_ context.Context, c qrLoginChallenge, scanHash string, _ time.Duration, ipHash string, deviceHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	active := 0
	for id, item := range s.items {
		if now.After(item.ExpiresAt) {
			delete(s.items, id)
			continue
		}
		active++
	}
	if active >= s.capacity {
		return errQRCapacity
	}
	for _, key := range []struct {
		value string
		limit int
	}{{"ip:" + ipHash, s.ipLimit}, {"device:" + deviceHash, s.deviceLimit}} {
		window := s.createCounts[key.value]
		if window.started.IsZero() || now.Sub(window.started) >= time.Minute {
			window = memoryQRCreateWindow{started: now}
		}
		window.count++
		s.createCounts[key.value] = window
		if window.count > key.limit {
			return errQRRateLimited
		}
	}
	s.items[c.ID] = c
	s.scans[scanHash] = c.ID
	return nil
}
func (s *memoryQRLoginStore) ByID(_ context.Context, id string) (qrLoginChallenge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.items[id]
	if !ok {
		return c, errQRNotFound
	}
	if time.Now().After(c.ExpiresAt) {
		return c, errQRExpired
	}
	return c, nil
}
func (s *memoryQRLoginStore) ByScanHash(ctx context.Context, hash string) (qrLoginChallenge, error) {
	s.mu.Lock()
	id, ok := s.scans[hash]
	s.mu.Unlock()
	if !ok {
		return qrLoginChallenge{}, errQRNotFound
	}
	return s.ByID(ctx, id)
}
func (s *memoryQRLoginStore) Transition(_ context.Context, id string, expected []string, mutate func(*qrLoginChallenge) error) (qrLoginChallenge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.items[id]
	if !ok {
		return c, errQRNotFound
	}
	if time.Now().After(c.ExpiresAt) {
		return c, errQRExpired
	}
	if !containsQRStatus(expected, c.Status) {
		return c, errQRConflict
	}
	if err := mutate(&c); err != nil {
		return c, err
	}
	s.items[id] = c
	return c, nil
}

func (s *Service) handleQRChallenges(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if !sameSiteQRRequest(r, s.config.PublicURL) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "cross-site request rejected"})
		return
	}
	if s.qrLogin == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "qr login unavailable"})
		return
	}
	var fields loginClientFields
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&fields) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	info := sessionstate.ClientInfoFromRequestWithTrustedProxies(r, fields.platform(), fields.DeviceID, fields.ClientName, "qr-login", s.config.TrustedProxyCIDRs, s.config.TrustedProxyHeader)
	if !validQRTargetPlatform(info.Platform) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported client platform"})
		return
	}
	id, scanToken, verifier, err := randomQRValues()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "challenge generation failed"})
		return
	}
	now := time.Now().UTC()
	c := qrLoginChallenge{ID: id, ScanHash: hashQRSecret(scanToken), VerifierHash: hashQRSecret(verifier), Status: qrStatusPending, DisplayCode: displayQRCode(id, scanToken), ClientPlatform: info.Platform, DeviceID: info.DeviceID, ClientName: info.ClientName, UserAgent: info.UserAgent, IPHint: qrIPHint(info.IP), CreatedAt: now, ExpiresAt: now.Add(qrChallengeTTL)}
	if err := s.qrLogin.Create(r.Context(), c, c.ScanHash, qrChallengeTTL, hashQRSecret(info.IP), hashQRSecret(info.DeviceID)); err != nil {
		if errors.Is(err, errQRRateLimited) {
			w.Header().Set("Retry-After", "60")
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too many qr login requests"})
			return
		}
		if errors.Is(err, errQRCapacity) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "qr login temporarily at capacity"})
			return
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "qr login unavailable"})
		return
	}
	setQRVerifierCookie(w, r, id+"."+verifier, qrChallengeTTL)
	s.recordQRLoginAudit(r.Context(), "", "auth.qr.created", c, map[string]any{"platform": c.ClientPlatform})
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "challenge_id": id, "qr_payload": "jclawwork://auth/qr-login?token=" + url.QueryEscape(scanToken), "redeem_token": verifier, "display_code": c.DisplayCode, "status": c.Status, "expires_at": c.ExpiresAt.Format(time.RFC3339)})
}

func (s *Service) handleQRChallenge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	path := strings.TrimPrefix(r.URL.Path, "/api/auth/qr/challenges/")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 1 || parts[0] == "" {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	id := parts[0]
	if len(parts) > 2 {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	action := "status"
	if len(parts) == 2 {
		action = parts[1]
	}
	switch action {
	case "status":
		s.handleQRStatus(w, r, id)
	case "redeem":
		s.handleQRRedeem(w, r, id)
	case "cancel":
		s.handleQRCancel(w, r, id)
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
	}
}

func (s *Service) handleQRStatus(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	c, ok := s.boundQRChallenge(w, r, id)
	if !ok {
		return
	}
	publicStatus := c.Status
	restartRequired := false
	if publicStatus == qrStatusCommitting && !c.ClaimedAt.IsZero() && time.Since(c.ClaimedAt) >= qrCommittingClientTimeout {
		publicStatus = qrStatusExpired
		restartRequired = true
	} else if publicStatus == qrStatusRedeeming || publicStatus == qrStatusCommitting {
		publicStatus = qrStatusApproved
	}
	response := map[string]any{"challenge_id": c.ID, "status": publicStatus, "display_code": c.DisplayCode, "expires_at": c.ExpiresAt.Format(time.RFC3339)}
	if restartRequired {
		response["restart_required"] = true
		response["error"] = "login completion timed out; refresh QR code"
	} else if c.Status == qrStatusApproved || c.Status == qrStatusRedeeming || c.Status == qrStatusCommitting {
		response["approved_user"] = map[string]string{"username": c.Username, "display_name": c.DisplayName}
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Service) handleQRCancel(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if _, ok := s.boundQRChallenge(w, r, id); !ok {
		return
	}
	c, err := s.qrLogin.Transition(r.Context(), id, []string{qrStatusPending, qrStatusScanned, qrStatusApproved}, func(c *qrLoginChallenge) error {
		c.Status = qrStatusCancelled
		c.SourcePayload = SessionPayload{}
		return nil
	})
	if err != nil {
		writeQRError(w, err)
		return
	}
	s.recordQRLoginAudit(r.Context(), c.Username, "auth.qr.cancelled", c, nil)
	clearQRVerifierCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": c.Status})
}

func (s *Service) handleQRScan(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	payload, ok := s.validQRMobileSession(w, r)
	if !ok {
		return
	}
	scanToken := readQRScanToken(w, r)
	if scanToken == "" {
		return
	}
	c, err := s.qrLogin.ByScanHash(r.Context(), hashQRSecret(scanToken))
	if err != nil {
		writeQRError(w, err)
		return
	}
	displayName := ""
	if info, infoErr := s.identity.SessionInfo(r.Context(), payload); infoErr == nil {
		displayName = strings.TrimSpace(info.DisplayName)
	}
	c, err = s.qrLogin.Transition(r.Context(), c.ID, []string{qrStatusPending, qrStatusScanned}, func(next *qrLoginChallenge) error {
		if next.Status == qrStatusScanned && (next.Username != payload.Username || next.SourceSID != payload.SessionID) {
			return errQRConflict
		}
		next.Status = qrStatusScanned
		next.Username = payload.Username
		next.DisplayName = displayName
		next.SourceSID = payload.SessionID
		return nil
	})
	if err != nil {
		writeQRError(w, err)
		return
	}
	s.recordQRLoginAudit(r.Context(), payload.Username, "auth.qr.scanned", c, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": c.Status, "challenge": qrPublicChallenge(c)})
}

func (s *Service) handleQRApprove(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	payload, ok := s.validQRMobileSession(w, r)
	if !ok {
		return
	}
	var body struct {
		ScanToken   string `json:"scan_token"`
		DisplayCode string `json:"display_code"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body) != nil || strings.TrimSpace(body.ScanToken) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "scan_token required"})
		return
	}
	c, err := s.qrLogin.ByScanHash(r.Context(), hashQRSecret(body.ScanToken))
	if err != nil {
		writeQRError(w, err)
		return
	}
	c, err = s.qrLogin.Transition(r.Context(), c.ID, []string{qrStatusScanned}, func(next *qrLoginChallenge) error {
		if next.Username != payload.Username || next.SourceSID != payload.SessionID || subtle.ConstantTimeCompare([]byte(next.DisplayCode), []byte(strings.TrimSpace(body.DisplayCode))) != 1 {
			return errQRConflict
		}
		next.Status = qrStatusApproved
		next.SourcePayload = payload
		next.ApprovedAt = time.Now().UTC()
		next.ExpiresAt = next.ApprovedAt.Add(qrApprovedTTL)
		return nil
	})
	if err != nil {
		writeQRError(w, err)
		return
	}
	s.recordQRLoginAudit(r.Context(), payload.Username, "auth.qr.approved", c, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": c.Status, "expires_at": c.ExpiresAt.Format(time.RFC3339)})
}

func (s *Service) handleQRDeny(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	payload, ok := s.validQRMobileSession(w, r)
	if !ok {
		return
	}
	scanToken := readQRScanToken(w, r)
	if scanToken == "" {
		return
	}
	c, err := s.qrLogin.ByScanHash(r.Context(), hashQRSecret(scanToken))
	if err != nil {
		writeQRError(w, err)
		return
	}
	c, err = s.qrLogin.Transition(r.Context(), c.ID, []string{qrStatusScanned}, func(next *qrLoginChallenge) error {
		if next.Username != payload.Username || next.SourceSID != payload.SessionID {
			return errQRConflict
		}
		next.Status = qrStatusDenied
		next.SourcePayload = SessionPayload{}
		return nil
	})
	if err != nil {
		writeQRError(w, err)
		return
	}
	s.recordQRLoginAudit(r.Context(), payload.Username, "auth.qr.denied", c, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": c.Status})
}

func (s *Service) handleQRRedeem(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	c, ok := s.boundQRChallenge(w, r, id)
	if !ok {
		return
	}
	claimID, claimErr := randomQRSecret(16)
	if claimErr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "claim generation failed"})
		return
	}
	c, err := s.qrLogin.Transition(r.Context(), id, []string{qrStatusApproved, qrStatusRedeeming}, func(next *qrLoginChallenge) error {
		now := time.Now().UTC()
		if next.Status == qrStatusRedeeming && !next.ClaimedAt.IsZero() && now.Sub(next.ClaimedAt) < qrRedeemingLease {
			return errQRConflict
		}
		next.Status = qrStatusRedeeming
		next.ClaimedAt = now
		next.ClaimID = claimID
		return nil
	})
	if err != nil {
		writeQRError(w, err)
		return
	}
	source := c.SourcePayload
	if result, validationErr := s.activeSessionValid(r.Context(), source); validationErr != nil {
		s.restoreQRApproval(id, claimID)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "approving session validation unavailable"})
		return
	} else if !result.Active {
		s.finishQRDenied(r.Context(), id, claimID)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "approving session is no longer active"})
		return
	}
	status, err := s.identity.LoginStatus(r.Context(), LoginIdentity{Username: source.Username, Email: source.Email, MattermostUserID: source.UID})
	if err != nil {
		s.restoreQRApproval(id, claimID)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "account validation unavailable"})
		return
	}
	if !status.Allowed {
		s.finishQRDenied(r.Context(), id, claimID)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "approving account is not active"})
		return
	}
	source.SessionID = ""
	source.ClientPlatform = ""
	source.DeviceID = ""
	source.ClientName = ""
	source.IssuedAtUnixMillis = 0
	source.ExpiresAtUnixMillis = 0
	source.AuthMethod = "qr-login"
	issuer := s.qrSessionIssuer
	if issuer == nil {
		issuer = s.signSessionOnly
	}
	token, target, err := issuer(r.Context(), r, source, loginClientFields{Platform: c.ClientPlatform, DeviceID: c.DeviceID, ClientName: c.ClientName})
	if err != nil {
		s.restoreQRApproval(id, claimID)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "session issuance failed"})
		return
	}
	_, err = s.qrLogin.Transition(r.Context(), id, []string{qrStatusRedeeming}, func(next *qrLoginChallenge) error {
		if next.ClaimID != claimID {
			return errQRConflict
		}
		next.Status = qrStatusCommitting
		return nil
	})
	if err != nil {
		writeQRError(w, err)
		return
	}
	registrar := s.qrSessionRegistrar
	if registrar == nil {
		registrar = s.registerSignedSession
	}
	if err = registrar(r.Context(), r, target); err != nil {
		s.restoreQRApproval(id, claimID)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "session registration failed"})
		return
	}
	c, err = s.qrLogin.Transition(r.Context(), id, []string{qrStatusCommitting}, func(next *qrLoginChallenge) error {
		if next.ClaimID != claimID {
			return errQRConflict
		}
		next.Status = qrStatusConsumed
		next.ClaimedAt = time.Time{}
		next.ClaimID = ""
		next.SourcePayload = SessionPayload{}
		return nil
	})
	if err != nil {
		s.revokeQRTargetSession(target)
		s.restoreQRApproval(id, claimID)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "qr login completion unavailable"})
		return
	}
	setSessionCookie(w, r, token, s.session.TTL())
	clearQRVerifierCookie(w, r)
	s.recordQRLoginAudit(r.Context(), target.Username, "auth.qr.redeemed", c, map[string]any{"target_session_id": target.SessionID})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": qrStatusConsumed, "session_cookie": sessionCookieName + "=" + token, "user": map[string]any{"uid": target.UID, "username": target.Username, "email": target.Email, "client_platform": target.ClientPlatform, "device_id": target.DeviceID}})
}

func (s *Service) revokeQRTargetSession(target SessionPayload) {
	ctx, cancel := context.WithTimeout(context.Background(), qrRestoreTimeout)
	defer cancel()
	if s.qrSessionRevoker != nil {
		s.qrSessionRevoker(ctx, target)
		return
	}
	s.clearActiveSession(ctx, target)
}

func (s *Service) restoreQRApproval(id string, claimID string) {
	ctx, cancel := context.WithTimeout(context.Background(), qrRestoreTimeout)
	defer cancel()
	_, err := s.qrLogin.Transition(ctx, id, []string{qrStatusRedeeming, qrStatusCommitting}, func(next *qrLoginChallenge) error {
		if next.ClaimID != claimID {
			return errQRConflict
		}
		next.Status = qrStatusApproved
		next.ClaimedAt = time.Time{}
		next.ClaimID = ""
		return nil
	})
	if err != nil {
		log.Printf("qr login approval restore failed challenge=%s: %v", id, err)
	}
}

func (s *Service) finishQRDenied(ctx context.Context, id string, claimID string) {
	_, _ = s.qrLogin.Transition(ctx, id, []string{qrStatusRedeeming}, func(next *qrLoginChallenge) error {
		if next.ClaimID != claimID {
			return errQRConflict
		}
		next.Status = qrStatusDenied
		next.ClaimedAt = time.Time{}
		next.ClaimID = ""
		next.SourcePayload = SessionPayload{}
		return nil
	})
}

func (s *Service) validQRMobileSession(w http.ResponseWriter, r *http.Request) (SessionPayload, bool) {
	if s.qrLogin == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "qr login unavailable"})
		return SessionPayload{}, false
	}
	p, ok := s.sessionFromRequest(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return p, false
	}
	if p.ClientPlatform != "ios" && p.ClientPlatform != "android" {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "mobile session required"})
		return p, false
	}
	if result, err := s.activeSessionValid(r.Context(), p); err != nil || !result.Active {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "session is not active"})
		return p, false
	}
	status, err := s.identity.LoginStatus(r.Context(), LoginIdentity{Username: p.Username, Email: p.Email, MattermostUserID: p.UID})
	if err != nil || !status.Allowed {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "account is not active"})
		return p, false
	}
	return p, true
}

func (s *Service) boundQRChallenge(w http.ResponseWriter, r *http.Request, id string) (qrLoginChallenge, bool) {
	if s.qrLogin == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "qr login unavailable"})
		return qrLoginChallenge{}, false
	}
	c, err := s.qrLogin.ByID(r.Context(), id)
	if err != nil {
		writeQRError(w, err)
		return c, false
	}
	verifier := strings.TrimSpace(r.Header.Get("X-JClaw-QR-Verifier"))
	if verifier == "" {
		if cookie, e := r.Cookie(qrVerifierCookie); e == nil {
			parts := strings.SplitN(cookie.Value, ".", 2)
			if len(parts) == 2 && parts[0] == id {
				verifier = parts[1]
			}
		}
	}
	if verifier == "" || subtle.ConstantTimeCompare([]byte(c.VerifierHash), []byte(hashQRSecret(verifier))) != 1 {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "invalid challenge binding"})
		return c, false
	}
	return c, true
}

func readQRScanToken(w http.ResponseWriter, r *http.Request) string {
	var b struct {
		ScanToken string `json:"scan_token"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&b) != nil || strings.TrimSpace(b.ScanToken) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "scan_token required"})
		return ""
	}
	return strings.TrimSpace(b.ScanToken)
}
func qrPublicChallenge(c qrLoginChallenge) map[string]any {
	return map[string]any{"challenge_id": c.ID, "client_platform": c.ClientPlatform, "client_name": c.ClientName, "device_id": c.DeviceID, "location_hint": c.IPHint, "display_code": c.DisplayCode, "created_at": c.CreatedAt.Format(time.RFC3339), "expires_at": c.ExpiresAt.Format(time.RFC3339)}
}
func randomQRValues() (string, string, string, error) {
	a, e := randomQRSecret(16)
	if e != nil {
		return "", "", "", e
	}
	b, e := randomQRSecret(32)
	if e != nil {
		return "", "", "", e
	}
	c, e := randomQRSecret(32)
	return a, b, c, e
}
func randomQRSecret(n int) (string, error) {
	b := make([]byte, n)
	if _, e := rand.Read(b); e != nil {
		return "", e
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
func hashQRSecret(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}
func displayQRCode(id, token string) string {
	sum := sha256.Sum256([]byte(id + "\x00" + token))
	n := int(sum[0])<<16 | int(sum[1])<<8 | int(sum[2])
	return strings.Join([]string{string('0' + rune((n/100000)%10)), string('0' + rune((n/10000)%10)), string('0' + rune((n/1000)%10)), string('0' + rune((n/100)%10)), string('0' + rune((n/10)%10)), string('0' + rune(n%10))}, "")
}
func containsQRStatus(values []string, v string) bool {
	for _, x := range values {
		if x == v {
			return true
		}
	}
	return false
}
func validQRTargetPlatform(v string) bool { return v == "web" || v == "macos" || v == "windows" }
func qrIPHint(raw string) string {
	ip := net.ParseIP(strings.TrimSpace(raw))
	if ip == nil {
		return ""
	}
	if v4 := ip.To4(); v4 != nil {
		return net.IPv4(v4[0], v4[1], v4[2], 0).String() + "/24"
	}
	return "IPv6"
}
func sameSiteQRRequest(r *http.Request, publicURL string) bool {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	requestOrigin, ok := normalizedOrigin(origin)
	if !ok {
		return false
	}
	if configuredOrigin, ok := normalizedOrigin(publicURL); ok && requestOrigin == configuredOrigin {
		return true
	}
	scheme := strings.ToLower(strings.TrimSpace(r.URL.Scheme))
	if scheme == "" {
		if r.TLS != nil {
			scheme = "https"
		} else {
			scheme = "http"
		}
	}
	currentOrigin, ok := normalizedOrigin(scheme + "://" + r.Host)
	return ok && requestOrigin == currentOrigin
}

func normalizedOrigin(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	hostname := strings.ToLower(u.Hostname())
	if hostname == "" {
		return "", false
	}
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	host := hostname
	if strings.Contains(hostname, ":") {
		host = "[" + hostname + "]"
	}
	if port != "" {
		host = net.JoinHostPort(hostname, port)
	}
	return scheme + "://" + host, true
}
func setQRVerifierCookie(w http.ResponseWriter, r *http.Request, value string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{Name: qrVerifierCookie, Value: value, Path: "/api/auth/qr/challenges/", MaxAge: int(ttl.Seconds()), HttpOnly: true, Secure: secureCookieForRequest(r), SameSite: http.SameSiteStrictMode})
}
func clearQRVerifierCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: qrVerifierCookie, Path: "/api/auth/qr/challenges/", MaxAge: -1, HttpOnly: true, Secure: secureCookieForRequest(r), SameSite: http.SameSiteStrictMode})
}
func writeQRError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errQRExpired):
		writeJSON(w, http.StatusGone, map[string]any{"error": "qr challenge expired", "status": qrStatusExpired})
	case errors.Is(err, errQRConflict):
		writeJSON(w, http.StatusConflict, map[string]any{"error": "qr challenge state conflict"})
	case errors.Is(err, errQRNotFound):
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "qr challenge not found"})
	default:
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "qr login unavailable"})
	}
}
func (s *Service) recordQRLoginAudit(ctx context.Context, actor, action string, c qrLoginChallenge, extra map[string]any) {
	if s.db == nil {
		return
	}
	var actorID any
	if actor = normalizeUsername(actor); actor != "" {
		var id string
		if s.db.QueryRowContext(ctx, `SELECT id::text FROM users WHERE lower(username)=lower($1) LIMIT 1`, actor).Scan(&id) == nil {
			actorID = id
		}
	}
	metadata := map[string]any{"platform": c.ClientPlatform, "device_id": c.DeviceID, "client_name": c.ClientName, "status": c.Status}
	for k, v := range extra {
		metadata[k] = v
	}
	body, _ := json.Marshal(metadata)
	_, _ = s.db.ExecContext(ctx, `INSERT INTO audit_events (actor_user_id,action,target_type,target_id,reason,metadata,created_at) VALUES ($1,$2,'qr_login',$3,'',$4::jsonb,now())`, actorID, action, c.ID, body)
}
