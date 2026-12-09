package worker

import (
	"bytes"
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/serviceauth"

	"github.com/google/uuid"
	"golang.org/x/crypto/hkdf"
)

type PushPayload struct {
	Title             string         `json:"title"`
	Body              string         `json:"body"`
	Kind              string         `json:"kind"`
	URL               string         `json:"url,omitempty"`
	Tag               string         `json:"tag,omitempty"`
	ThreadID          string         `json:"threadId,omitempty"`
	CollapseID        string         `json:"collapseId,omitempty"`
	Sound             string         `json:"sound,omitempty"`
	InterruptionLevel string         `json:"interruptionLevel,omitempty"`
	HighPriority      bool           `json:"highPriority,omitempty"`
	FullScreen        bool           `json:"fullScreen,omitempty"`
	Silent            bool           `json:"silent,omitempty"`
	Badge             *int           `json:"badge,omitempty"`
	Data              map[string]any `json:"data,omitempty"`

	Localized map[string]PushText `json:"localized,omitempty"`
	Policy    *PushPolicyMetadata `json:"-"`
}

type PushDeliveryResult struct {
	Username    string `json:"username"`
	Provider    string `json:"provider"`
	Platform    string `json:"platform"`
	Status      string `json:"status"`
	Error       string `json:"error,omitempty"`
	Invalidated bool   `json:"invalidated,omitempty"`
}

const (
	fcmAlertChannelID        = "jclaw_high_priority"
	fcmIncomingCallChannelID = "jclaw_incoming_calls_v2"
	incomingCallDispatchTTL  = 30 * time.Second
	apnsSandboxHost          = "https://api.sandbox.push.apple.com"
	apnsProductionHost       = "https://api.push.apple.com"
)

func isIncomingCallPush(payload PushPayload) bool {
	return normalizeUsername(payload.Kind) == "incoming-call"
}

func isCallControlPush(payload PushPayload) bool {
	switch normalizeUsername(payload.Kind) {
	case "call-cancel", "call-ended", "call-answered", "call-declined":
		return true
	default:
		return payload.Silent && strings.HasPrefix(normalizeUsername(payload.Kind), "call-")
	}
}

func isDataOnlyPush(payload PushPayload) bool {
	return isIncomingCallPush(payload) || isCallControlPush(payload)
}

func (s *Service) handlePushDispatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if !s.authorizePushDispatch(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	recipients := uniqueUsernames(append(stringSliceFromAny(body["recipients"]), stringFrom(body, "username")))
	payload := localizeDispatchPush(body, pushPayloadFromBody(body))
	if len(recipients) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "recipients required"})
		return
	}
	dispatchCtx := r.Context()
	if isDataOnlyPush(payload) {
		var cancel context.CancelFunc
		dispatchCtx, cancel = context.WithTimeout(context.WithoutCancel(r.Context()), incomingCallDispatchTTL)
		defer cancel()
	}
	result := s.dispatchPush(dispatchCtx, recipients, payload)
	writeJSON(w, http.StatusOK, result)
}

func (s *Service) authorizePushDispatch(r *http.Request) bool {
	if serviceauth.ValidateSharedToken(r, s.config.PushDispatchToken, "X-Push-Dispatch-Token") {
		return true
	}
	identity, ok := s.sessionIdentity(r)
	return ok && identity.Username != ""
}

func (s *Service) dispatchPush(ctx context.Context, recipients []string, payload PushPayload) map[string]any {
	if payload.Policy == nil && isCriticalPushPayload(payload) {
		now := time.Now().UTC()
		payload.Policy = &PushPolicyMetadata{EventID: uuid.NewString(), Source: "direct", Action: "immediate", Priority: "critical", ScheduledAt: now, ReleasedAt: now}
	}
	results := []PushDeliveryResult{}
	jobs := []pushTokenJob{}
	normalizedRecipients := uniqueUsernames(recipients)
	responsePayload := payload
	for index, username := range normalizedRecipients {
		userPayload := s.pushPayloadWithAttentionBadge(username, payload)
		if index == 0 {
			responsePayload = userPayload
		}
		tokens, err := s.push.TokensForUser(ctx, username)
		if err != nil {
			results = append(results, PushDeliveryResult{Username: username, Status: "failed", Error: err.Error()})
			continue
		}
		if len(tokens) == 0 {
			results = append(results, PushDeliveryResult{Username: username, Status: "skipped", Error: "no registered push token"})
			continue
		}
		tokens = filterPushTokensForPayload(tokens, userPayload)
		if len(tokens) == 0 {
			results = append(results, PushDeliveryResult{Username: username, Status: "skipped", Error: "no eligible push token"})
			continue
		}
		for _, token := range tokens {
			jobs = append(jobs, pushTokenJob{username: username, token: token, payload: localizePushPayload(userPayload, pushLocaleForDevice(token.Locale))})
		}
	}
	tokenResults := s.sendPushTokensConcurrently(ctx, jobs)
	results = append(results, tokenResults...)
	delivered := 0
	for _, result := range tokenResults {
		if result.Status == "sent" {
			delivered++
		}
	}
	history := map[string]any{
		"scope":      "push",
		"event":      "dispatch",
		"status":     pushDispatchStatus(results),
		"recipients": normalizedRecipients,
		"kind":       responsePayload.Kind,
		"title":      responsePayload.Title,
		"body":       responsePayload.Body,
		"url":        responsePayload.URL,
		"badge":      responsePayload.Badge,
		"delivered":  delivered,
		"results":    results,
		"payload":    responsePayload,
	}
	if meta := responsePayload.Policy; meta != nil {
		history["source"] = meta.Source
		history["event_id"] = meta.EventID
		history["topic_key"] = meta.TopicKey
		history["policy_action"] = meta.Action
		history["batch_id"] = meta.BatchID
		history["priority"] = meta.Priority
		if !meta.ScheduledAt.IsZero() {
			history["scheduled_at"] = meta.ScheduledAt
		}
		if !meta.ReleasedAt.IsZero() {
			history["released_at"] = meta.ReleasedAt
		}
	}
	_ = s.appendPushHistory(history)
	if shouldLogPushDispatch(responsePayload) {
		log.Printf(
			"[jclaw-worker] push dispatch kind=%s call_session=%s recipients=%v delivered=%d results=%s",
			responsePayload.Kind,
			stringFromAny(responsePayload.Data["call_session_id"]),
			normalizedRecipients,
			delivered,
			pushResultsLogString(results),
		)
	}
	return map[string]any{"ok": true, "queued": true, "delivered": delivered, "results": results, "payload": responsePayload}
}

func isCriticalPushPayload(payload PushPayload) bool {
	return isIncomingCallPush(payload) || isCallControlPush(payload) || normalizeUsername(payload.Kind) == "action-required"
}

func shouldLogPushDispatch(payload PushPayload) bool {
	return isIncomingCallPush(payload) || isCallControlPush(payload)
}

func pushResultsLogString(results []PushDeliveryResult) string {
	if len(results) == 0 {
		return "[]"
	}
	parts := make([]string, 0, len(results))
	for _, result := range results {
		part := result.Username + "/" + firstString(result.Platform, "-") + "/" + firstString(result.Provider, "-") + ":" + result.Status
		if result.Error != "" {
			part += "(" + result.Error + ")"
		}
		if result.Invalidated {
			part += "[invalidated]"
		}
		parts = append(parts, part)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

type pushTokenJob struct {
	username string
	token    PushTokenRecord
	payload  PushPayload
}

var pushTokenSendTimeout = 8 * time.Second

const (
	pushTokenSendConcurrency = 8

	pushTokenInvalidateTimeout = 5 * time.Second
)

func (s *Service) sendPushTokensConcurrently(ctx context.Context, jobs []pushTokenJob) []PushDeliveryResult {
	results := make([]PushDeliveryResult, len(jobs))
	if len(jobs) == 0 {
		return results
	}
	send := s.pushTokenSender
	if send == nil {
		send = s.sendPushToken
	}
	sem := make(chan struct{}, pushTokenSendConcurrency)
	var wg sync.WaitGroup
	for i, job := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, job pushTokenJob) {
			defer wg.Done()
			defer func() { <-sem }()
			results[i] = s.sendOnePushToken(ctx, send, job)
		}(i, job)
	}
	wg.Wait()
	return results
}

func (s *Service) sendOnePushToken(ctx context.Context, send func(context.Context, PushTokenRecord, PushPayload) error, job pushTokenJob) PushDeliveryResult {
	token := job.token
	result := PushDeliveryResult{Username: job.username, Provider: token.Provider, Platform: token.Platform, Status: "sent"}
	sendCtx, cancel := context.WithTimeout(ctx, pushTokenSendTimeout)
	err := send(sendCtx, token, job.payload)
	cancel()
	if err == nil {
		return result
	}
	result.Status = "failed"
	if errors.Is(err, errPushSkipped) {
		result.Status = "skipped"
	}
	result.Error = err.Error()
	if errors.Is(err, errPushTokenInvalid) {
		invalidateCtx, cancelInvalidate := context.WithTimeout(context.WithoutCancel(ctx), pushTokenInvalidateTimeout)
		removed, unregisterErr := s.push.Unregister(invalidateCtx, PushUnregistration{
			Username: token.Username,
			Token:    token.DeviceToken,
			Provider: token.Provider,
		})
		cancelInvalidate()
		if unregisterErr != nil {
			result.Error += "; invalidate failed: " + unregisterErr.Error()
		}
		result.Invalidated = removed
	}
	return result
}

var errPushSkipped = errors.New("push sender not configured")
var errPushTokenInvalid = errors.New("push token invalid")

func (s *Service) sendPushToken(ctx context.Context, token PushTokenRecord, payload PushPayload) error {
	switch normalizeUsername(token.Provider) {
	case "apns", "apns-voip":
		return s.sendAPNS(ctx, token, payload)
	case "fcm":
		return s.sendFCM(ctx, token, payload)
	case "webpush":
		return s.sendWebPush(ctx, token, payload)
	default:
		return fmt.Errorf("unsupported push provider: %s", token.Provider)
	}
}

func (s *Service) cachedAPNSJWT(privateKey *ecdsa.PrivateKey) (string, error) {
	s.apnsJWTMu.Lock()
	defer s.apnsJWTMu.Unlock()
	if s.apnsJWTCache != "" && time.Since(s.apnsJWTAt) < 40*time.Minute {
		return s.apnsJWTCache, nil
	}
	jwt, err := signAPNSJWT(privateKey, s.config.APNSKeyID, s.config.APNSTeamID)
	if err != nil {
		return "", err
	}
	s.apnsJWTCache = jwt
	s.apnsJWTAt = time.Now()
	return jwt, nil
}

func (s *Service) sendAPNS(ctx context.Context, token PushTokenRecord, payload PushPayload) error {
	if strings.TrimSpace(s.config.APNSKeyPath) == "" || strings.TrimSpace(s.config.APNSKeyID) == "" || strings.TrimSpace(s.config.APNSTeamID) == "" {
		return errPushSkipped
	}
	keyBody, err := os.ReadFile(s.config.APNSKeyPath)
	if err != nil {
		return err
	}
	privateKey, err := parseECDSAPrivateKey(keyBody)
	if err != nil {
		return err
	}

	jwt, err := s.cachedAPNSJWT(privateKey)
	if err != nil {
		return err
	}
	topic := firstString(s.config.APNSBundleID, "com.example.jclaw")
	pushType := "alert"
	if strings.EqualFold(token.Provider, "apns-voip") || strings.EqualFold(stringFromAny(token.Metadata["push_type"]), "voip") {
		pushType = "voip"
		topic = firstString(s.config.APNSVoIPTopic, topic+".voip")
	}
	controlPush := isCallControlPush(payload)
	aps := map[string]any{}
	if controlPush {
		aps["content-available"] = 1
		pushType = "background"
	} else {
		aps["alert"] = map[string]any{"title": payload.Title, "body": payload.Body}
		aps["sound"] = firstString(payload.Sound, "default")
	}
	if payload.Badge != nil {
		aps["badge"] = *payload.Badge
	}
	if payload.InterruptionLevel != "" && !controlPush {
		aps["interruption-level"] = payload.InterruptionLevel
	}
	if payload.ThreadID != "" {
		aps["thread-id"] = payload.ThreadID
	}
	body := map[string]any{"aps": aps}
	for key, value := range payloadDataStrings(payload) {
		body[key] = value
	}
	encoded, _ := json.Marshal(body)
	host := s.apnsHostForToken(token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, host+"/3/device/"+url.PathEscape(token.DeviceToken), bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("apns-topic", topic)
	req.Header.Set("apns-push-type", pushType)
	if controlPush {
		req.Header.Set("apns-priority", "5")
	} else {
		req.Header.Set("apns-priority", "10")
	}
	if payload.CollapseID != "" {
		req.Header.Set("apns-collapse-id", payload.CollapseID)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := pushProviderHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	resBody, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		body := strings.TrimSpace(string(resBody))
		if isAPNSInvalidTokenResponse(res.StatusCode, body) {
			return fmt.Errorf("%w: apns %d: %s", errPushTokenInvalid, res.StatusCode, body)
		}
		return fmt.Errorf("apns %d: %s", res.StatusCode, body)
	}
	return nil
}

var pushProviderHTTPClient = newPushProviderHTTPClient()

func newPushProviderHTTPClient() *http.Client {
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true)
	transport.Protocols = protocols
	transport.HTTP2 = &http.HTTP2Config{
		SendPingTimeout: 10 * time.Second,
		PingTimeout:     3 * time.Second,
	}
	return &http.Client{Transport: transport, Timeout: 15 * time.Second}
}

func (s *Service) apnsHostForToken(token PushTokenRecord) string {
	switch normalizeUsername(token.Environment) {
	case "development":
		return apnsSandboxHost
	case "production":
		return apnsProductionHost
	}
	if s.config.APNSProduction {
		return apnsProductionHost
	}
	return apnsSandboxHost
}

func (s *Service) sendFCM(ctx context.Context, token PushTokenRecord, payload PushPayload) error {
	account, err := s.fcmServiceAccount()
	if err != nil {
		return errPushSkipped
	}
	projectID := firstString(s.config.FCMProjectID, account.ProjectID)
	if projectID == "" {
		return errors.New("FCM project id not configured")
	}
	accessToken, err := s.fcmAccessToken(ctx, account)
	if err != nil {
		return err
	}
	message := fcmMessage(token.DeviceToken, payload)
	endpoint := strings.TrimRight(firstString(s.config.FCMEndpoint, "https://fcm.googleapis.com"), "/") + "/v1/projects/" + url.PathEscape(projectID) + "/messages:send"
	encoded, _ := json.Marshal(message)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	res, err := pushProviderHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	resBody, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		body := strings.TrimSpace(string(resBody))
		if isFCMInvalidTokenResponse(res.StatusCode, body) {
			return fmt.Errorf("%w: fcm %d: %s", errPushTokenInvalid, res.StatusCode, body)
		}
		return fmt.Errorf("fcm %d: %s", res.StatusCode, body)
	}
	return nil
}

func fcmMessage(deviceToken string, payload PushPayload) map[string]any {
	dataOnly := isDataOnlyPush(payload)
	incomingCall := isIncomingCallPush(payload)
	android := map[string]any{
		"priority": "HIGH",
	}
	if collapseID := strings.TrimSpace(payload.CollapseID); collapseID != "" {
		android["collapse_key"] = collapseID
	}
	if dataOnly {
		android["ttl"] = "90s"
		if !incomingCall {
			android["ttl"] = "30s"
		}
	} else {
		androidNotification := map[string]any{
			"channel_id":              fcmChannelID(payload),
			"notification_priority":   "PRIORITY_MAX",
			"visibility":              "PUBLIC",
			"default_sound":           true,
			"default_vibrate_timings": true,
		}
		if tag := strings.TrimSpace(payload.Tag); tag != "" {
			androidNotification["tag"] = tag
		}
		android["notification"] = androidNotification
	}
	message := map[string]any{
		"token":   deviceToken,
		"data":    fcmSafeData(payloadDataStrings(payload)),
		"android": android,
	}
	if !dataOnly {
		message["notification"] = map[string]any{
			"title": payload.Title,
			"body":  payload.Body,
		}
	}
	return map[string]any{
		"message": message,
	}
}

func fcmChannelID(payload PushPayload) string {
	if isIncomingCallPush(payload) {
		return fcmIncomingCallChannelID
	}
	return fcmAlertChannelID
}

func (s *Service) sendWebPush(ctx context.Context, token PushTokenRecord, payload PushPayload) error {
	endpoint := firstString(stringFromAny(token.Metadata["endpoint"]), token.DeviceToken)
	keys := mapFromBody(token.Metadata["keys"])
	p256dh := firstString(stringFromAny(keys["p256dh"]), stringFromAny(token.Metadata["p256dh"]))
	auth := firstString(stringFromAny(keys["auth"]), stringFromAny(token.Metadata["auth"]))
	if endpoint == "" || p256dh == "" || auth == "" {
		return errors.New("webpush subscription invalid: need endpoint + keys.{p256dh,auth}")
	}
	vapid, err := s.vapidKeys()
	if err != nil {
		return errPushSkipped
	}
	payloadBytes, err := json.Marshal(webPushPayload(payload))
	if err != nil {
		return err
	}
	encrypted, err := encryptWebPushPayload(p256dh, auth, payloadBytes)
	if err != nil {
		return err
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return err
	}
	audience := parsed.Scheme + "://" + parsed.Host
	jwt, err := signVapidJWT(audience, vapid.PublicKey, vapid.PrivateKey, s.config.VAPIDSubject)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encrypted))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("TTL", "86400")
	req.Header.Set("Authorization", "vapid t="+jwt+", k="+vapid.PublicKey)
	if payload.HighPriority {
		req.Header.Set("Urgency", "high")
	}
	res, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	resBody, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone {
		return fmt.Errorf("%w: webpush subscription gone (%d)", errPushTokenInvalid, res.StatusCode)
	}
	if res.StatusCode == http.StatusForbidden && strings.Contains(strings.ToLower(string(resBody)), "badjwttoken") {
		return fmt.Errorf("webpush subscription jwt-rejected (%d %s)", res.StatusCode, strings.TrimSpace(string(resBody)))
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("webpush %d: %s", res.StatusCode, strings.TrimSpace(string(resBody)))
	}
	return nil
}

func isAPNSInvalidTokenResponse(status int, body string) bool {
	if status != http.StatusBadRequest && status != http.StatusGone {
		return false
	}
	normalized := strings.ToLower(body)
	return strings.Contains(normalized, "baddevicetoken") ||
		strings.Contains(normalized, "unregistered") ||
		strings.Contains(normalized, "devicetokennotfortopic")
}

func isFCMInvalidTokenResponse(status int, body string) bool {
	normalized := strings.ToLower(body)
	return status == http.StatusNotFound ||
		strings.Contains(normalized, "unregistered") ||
		strings.Contains(normalized, "registration-token-not-registered")
}

type vapidKeyPair struct {
	PublicKey  string `json:"publicKey"`
	PrivateKey string `json:"privateKey"`
}

func (s *Service) vapidKeys() (vapidKeyPair, error) {
	if strings.TrimSpace(s.config.VAPIDPublicKey) != "" && strings.TrimSpace(s.config.VAPIDPrivateKey) != "" {
		return vapidKeyPair{PublicKey: strings.TrimSpace(s.config.VAPIDPublicKey), PrivateKey: strings.TrimSpace(s.config.VAPIDPrivateKey)}, nil
	}
	file := strings.TrimSpace(s.config.VAPIDKeysFile)
	if file == "" {
		file = filepath.Join("data", ".vapid-keys.json")
	}
	if body, err := os.ReadFile(file); err == nil {
		var keys vapidKeyPair
		if err := json.Unmarshal(body, &keys); err == nil && strings.TrimSpace(keys.PublicKey) != "" && strings.TrimSpace(keys.PrivateKey) != "" {
			keys.PublicKey = strings.TrimSpace(keys.PublicKey)
			keys.PrivateKey = strings.TrimSpace(keys.PrivateKey)
			return keys, nil
		}
	}
	privateKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return vapidKeyPair{}, err
	}
	keys := vapidKeyPair{
		PublicKey:  base64.RawURLEncoding.EncodeToString(privateKey.PublicKey().Bytes()),
		PrivateKey: base64.RawURLEncoding.EncodeToString(privateKey.Bytes()),
	}
	if file != "" {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err == nil {
			if body, err := json.MarshalIndent(keys, "", "  "); err == nil {
				_ = os.WriteFile(file, append(body, '\n'), 0o600)
			}
		}
	}
	return keys, nil
}

type fcmServiceAccount struct {
	ProjectID   string `json:"project_id"`
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
}

func (s *Service) fcmServiceAccount() (fcmServiceAccount, error) {
	body := strings.TrimSpace(s.config.FCMServiceJSON)
	if body == "" && strings.TrimSpace(s.config.FCMServiceJSONPath) != "" {
		raw, err := os.ReadFile(s.config.FCMServiceJSONPath)
		if err != nil {
			return fcmServiceAccount{}, err
		}
		body = string(raw)
	}
	if body == "" {
		return fcmServiceAccount{}, errors.New("FCM service account not configured")
	}
	var account fcmServiceAccount
	if err := json.Unmarshal([]byte(body), &account); err != nil {
		return fcmServiceAccount{}, err
	}
	if account.ClientEmail == "" || account.PrivateKey == "" {
		return fcmServiceAccount{}, errors.New("FCM service account incomplete")
	}
	return account, nil
}

func (s *Service) fcmAccessToken(ctx context.Context, account fcmServiceAccount) (string, error) {
	privateKey, err := parseRSAPrivateKey([]byte(account.PrivateKey))
	if err != nil {
		return "", err
	}
	now := time.Now().Unix()
	claims := map[string]any{
		"iss":   account.ClientEmail,
		"scope": "https://www.googleapis.com/auth/firebase.messaging",
		"aud":   firstString(s.config.FCMTokenURL, "https://oauth2.googleapis.com/token"),
		"iat":   now,
		"exp":   now + 3600,
	}
	jwt, err := signRS256JWT(privateKey, map[string]any{"alg": "RS256", "typ": "JWT"}, claims)
	if err != nil {
		return "", err
	}
	form := url.Values{}
	form.Set("grant_type", "urn:ietf:params:oauth:grant-type:jwt-bearer")
	form.Set("assertion", jwt)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, firstString(s.config.FCMTokenURL, "https://oauth2.googleapis.com/token"), strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", fmt.Errorf("fcm oauth %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
	}
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", err
	}
	token := stringFromAny(parsed["access_token"])
	if token == "" {
		return "", errors.New("fcm oauth token missing")
	}
	return token, nil
}

func pushPayloadFromBody(body map[string]any) PushPayload {
	data := mapFromBody(body["data"])
	payload := PushPayload{
		Title:             firstString(stringFrom(body, "title"), stringFrom(data, "title"), "JClaw"),
		Body:              firstString(stringFrom(body, "body"), stringFrom(data, "body"), mustNotifText(notifDefaultLocale, "notif.push.fallback.body")),
		Kind:              firstString(stringFrom(body, "kind"), stringFrom(data, "kind"), "alert"),
		URL:               firstString(stringFrom(body, "url"), stringFrom(data, "url")),
		Tag:               firstString(stringFrom(body, "tag"), stringFrom(data, "tag")),
		ThreadID:          firstString(stringFrom(body, "threadId"), stringFrom(body, "thread_id")),
		CollapseID:        firstString(stringFrom(body, "collapseId"), stringFrom(body, "collapse_id")),
		Sound:             firstString(stringFrom(body, "sound"), "default"),
		InterruptionLevel: firstString(stringFrom(body, "interruptionLevel"), stringFrom(body, "interruption_level")),
		HighPriority:      boolFromAny(body["highPriority"]) || boolFromAny(body["high_priority"]),
		FullScreen:        boolFromAny(body["fullScreen"]) || boolFromAny(body["full_screen"]),
		Silent:            boolFromAny(body["silent"]) || boolFromAny(data["silent"]),
		Data:              data,
	}
	if badge, ok := pushBadgeFromAny(firstNonNil(body["badge"], data["badge"])); ok {
		payload.Badge = &badge
	}
	return payload
}

func stringSliceFromAny(value any) []string {
	out := []string{}
	switch typed := value.(type) {
	case []string:
		out = append(out, typed...)
	case []any:
		for _, item := range typed {
			if text := strings.TrimSpace(stringFromAny(item)); text != "" {
				out = append(out, text)
			}
		}
	case string:
		for _, item := range strings.Split(typed, ",") {
			if text := strings.TrimSpace(item); text != "" {
				out = append(out, text)
			}
		}
	}
	return out
}

func uniqueUsernames(values []string) []string {
	seen := map[string]struct{}{}
	out := []string{}
	for _, value := range values {
		username := normalizeUsername(strings.TrimPrefix(value, "@"))
		if username == "" {
			continue
		}
		if _, ok := seen[username]; ok {
			continue
		}
		seen[username] = struct{}{}
		out = append(out, username)
	}
	return out
}

func dedupeSupersededPushTokens(tokens []PushTokenRecord) []PushTokenRecord {
	seen := map[string]struct{}{}
	out := make([]PushTokenRecord, 0, len(tokens))
	for _, token := range tokens {
		deviceID := firstString(token.InstallationID, stringFromAny(token.Metadata["device_id"]))
		if deviceID != "" {
			key := normalizeUsername(token.Provider) + "\x00" + normalizeUsername(token.Environment) + "\x00" + deviceID
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
		}
		out = append(out, token)
	}
	return out
}

func filterPushTokensForPayload(tokens []PushTokenRecord, payload PushPayload) []PushTokenRecord {
	tokens = dedupeSupersededPushTokens(tokens)
	incomingCall := isIncomingCallPush(payload)
	voipDeviceIDs := map[string]struct{}{}
	hasVoIP := false
	for _, token := range tokens {
		if normalizeUsername(token.Provider) != "apns-voip" {
			continue
		}
		hasVoIP = true
		if id := firstString(token.InstallationID, stringFromAny(token.Metadata["device_id"])); id != "" {
			voipDeviceIDs[id] = struct{}{}
		}
	}
	out := make([]PushTokenRecord, 0, len(tokens))
	for _, token := range tokens {
		provider := normalizeUsername(token.Provider)
		if provider == "apns-voip" && !incomingCall {
			continue
		}
		if provider == "apns" && incomingCall && hasVoIP {
			deviceID := firstString(token.InstallationID, stringFromAny(token.Metadata["device_id"]))
			if deviceID == "" {
				continue
			}
			if _, paired := voipDeviceIDs[deviceID]; paired {
				continue
			}
		}
		out = append(out, token)
	}
	return out
}

func payloadDataStrings(payload PushPayload) map[string]string {
	out := map[string]string{
		"title":         payload.Title,
		"body":          payload.Body,
		"kind":          payload.Kind,
		"sound":         firstString(payload.Sound, "default"),
		"high_priority": fmt.Sprint(payload.HighPriority),
		"full_screen":   fmt.Sprint(payload.FullScreen),
		"silent":        fmt.Sprint(payload.Silent),
	}
	if payload.Badge != nil {
		out["badge"] = strconv.Itoa(*payload.Badge)
	}
	for key, value := range payload.Data {
		if key == "badge" && payload.Badge != nil {
			continue
		}
		if strings.TrimSpace(key) != "" && value != nil {
			out[key] = stringFromAny(value)
		}
	}
	for key, value := range map[string]string{
		"url":                payload.URL,
		"tag":                payload.Tag,
		"thread_id":          payload.ThreadID,
		"collapse_id":        payload.CollapseID,
		"interruption_level": payload.InterruptionLevel,
	} {
		if strings.TrimSpace(value) != "" {
			out[key] = value
		}
	}
	return out
}

func webPushPayload(payload PushPayload) map[string]any {
	out := map[string]any{
		"title":        payload.Title,
		"body":         payload.Body,
		"kind":         payload.Kind,
		"sound":        firstString(payload.Sound, "default"),
		"highPriority": payload.HighPriority,
		"fullScreen":   payload.FullScreen,
		"silent":       payload.Silent,
	}
	if payload.Badge != nil {
		out["badge"] = *payload.Badge
	}
	for key, value := range payload.Data {
		if strings.TrimSpace(key) != "" && value != nil {
			out[key] = value
		}
	}
	for key, value := range map[string]string{
		"url":               payload.URL,
		"tag":               payload.Tag,
		"threadId":          payload.ThreadID,
		"thread_id":         payload.ThreadID,
		"collapseId":        payload.CollapseID,
		"collapse_id":       payload.CollapseID,
		"interruptionLevel": payload.InterruptionLevel,
	} {
		if strings.TrimSpace(value) != "" {
			out[key] = value
		}
	}
	return out
}

func pushBadgeFromAny(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		if typed < 0 {
			return 0, false
		}
		return typed, true
	case int64:
		if typed < 0 {
			return 0, false
		}
		if typed > int64(^uint(0)>>1) {
			return 0, false
		}
		return int(typed), true
	case float64:
		if typed < 0 {
			return 0, false
		}
		return int(typed), true
	case json.Number:
		parsed, err := strconv.Atoi(typed.String())
		if err != nil || parsed < 0 {
			return 0, false
		}
		return parsed, true
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil || parsed < 0 {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

func encryptWebPushPayload(p256dh string, authSecretText string, payload []byte) ([]byte, error) {
	userPubBytes, err := base64URLDecode(p256dh)
	if err != nil {
		return nil, err
	}
	authSecret, err := base64URLDecode(authSecretText)
	if err != nil {
		return nil, err
	}
	userPub, err := ecdh.P256().NewPublicKey(userPubBytes)
	if err != nil {
		return nil, err
	}
	localKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	localPub := localKey.PublicKey().Bytes()
	sharedSecret, err := localKey.ECDH(userPub)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	infoKey := bytes.Join([][]byte{[]byte("WebPush: info\x00"), userPubBytes, localPub}, nil)
	prkKey, err := hkdfBlock(authSecret, sharedSecret, infoKey, 32)
	if err != nil {
		return nil, err
	}
	cek, err := hkdfBlock(salt, prkKey, []byte("Content-Encoding: aes128gcm\x00"), 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdfBlock(salt, prkKey, []byte("Content-Encoding: nonce\x00"), 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	ciphertext := aead.Seal(nil, nonce, append(payload, 0x02), nil)
	header := make([]byte, 16+4+1+len(localPub))
	copy(header, salt)
	binary.BigEndian.PutUint32(header[16:20], 4096)
	header[20] = byte(len(localPub))
	copy(header[21:], localPub)
	return append(header, ciphertext...), nil
}

func hkdfBlock(salt []byte, ikm []byte, info []byte, outLen int) ([]byte, error) {
	reader := hkdf.New(sha256.New, ikm, salt, info)
	out := make([]byte, outLen)
	if _, err := io.ReadFull(reader, out); err != nil {
		return nil, err
	}
	return out, nil
}

func signVapidJWT(audience string, publicKey string, privateKey string, subject string) (string, error) {
	key, err := vapidECDSAPrivateKey(publicKey, privateKey)
	if err != nil {
		return "", err
	}
	return signES256JWT(key, map[string]any{"typ": "JWT", "alg": "ES256"}, map[string]any{
		"aud": audience,
		"exp": time.Now().Unix() + 12*3600,
		"sub": firstString(subject, "mailto:admin@jclaw.local"),
	})
}

func vapidECDSAPrivateKey(publicKey string, privateKey string) (*ecdsa.PrivateKey, error) {
	privBytes, err := base64URLDecode(privateKey)
	if err != nil {
		return nil, err
	}
	pubBytes, err := base64URLDecode(publicKey)
	if err != nil {
		return nil, err
	}
	if len(privBytes) != 32 {
		return nil, errors.New("vapid private key must be 32 bytes")
	}
	if len(pubBytes) != 65 || pubBytes[0] != 0x04 {
		return nil, errors.New("vapid public key must be 65-byte uncompressed P-256")
	}
	curve := elliptic.P256()
	x := new(big.Int).SetBytes(pubBytes[1:33])
	y := new(big.Int).SetBytes(pubBytes[33:65])
	if !curve.IsOnCurve(x, y) {
		return nil, errors.New("vapid public key is not on P-256")
	}
	return &ecdsa.PrivateKey{
		PublicKey: ecdsa.PublicKey{Curve: curve, X: x, Y: y},
		D:         new(big.Int).SetBytes(privBytes),
	}, nil
}

func base64URLDecode(value string) ([]byte, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, errors.New("base64url value is empty")
	}
	if out, err := base64.RawURLEncoding.DecodeString(value); err == nil {
		return out, nil
	}
	for len(value)%4 != 0 {
		value += "="
	}
	return base64.URLEncoding.DecodeString(value)
}

func parseECDSAPrivateKey(body []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(body)
	if block != nil {
		body = block.Bytes
	}
	if key, err := x509.ParsePKCS8PrivateKey(body); err == nil {
		if typed, ok := key.(*ecdsa.PrivateKey); ok {
			return typed, nil
		}
	}
	return x509.ParseECPrivateKey(body)
}

func parseRSAPrivateKey(body []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(body)
	if block != nil {
		body = block.Bytes
	}
	if key, err := x509.ParsePKCS8PrivateKey(body); err == nil {
		if typed, ok := key.(*rsa.PrivateKey); ok {
			return typed, nil
		}
	}
	return x509.ParsePKCS1PrivateKey(body)
}

func signAPNSJWT(key *ecdsa.PrivateKey, keyID string, teamID string) (string, error) {
	return signES256JWT(key, map[string]any{"alg": "ES256", "kid": keyID}, map[string]any{"iss": teamID, "iat": time.Now().Unix()})
}

func signES256JWT(key *ecdsa.PrivateKey, header map[string]any, claims map[string]any) (string, error) {
	input, err := jwtSigningInput(header, claims)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, key, hash[:])
	if err != nil {
		return "", err
	}
	size := 32
	signature := append(bigIntBytes(r, size), bigIntBytes(s, size)...)
	return input + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

func signRS256JWT(key *rsa.PrivateKey, header map[string]any, claims map[string]any) (string, error) {
	input, err := jwtSigningInput(header, claims)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256([]byte(input))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
	if err != nil {
		return "", err
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

func jwtSigningInput(header map[string]any, claims map[string]any) (string, error) {
	headerBody, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	claimBody, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(headerBody) + "." + base64.RawURLEncoding.EncodeToString(claimBody), nil
}

func bigIntBytes(value *big.Int, size int) []byte {
	raw := value.Bytes()
	if len(raw) >= size {
		return raw[len(raw)-size:]
	}
	out := make([]byte, size)
	copy(out[size-len(raw):], raw)
	return out
}

func fcmSafeData(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for key, value := range in {
		lower := strings.ToLower(strings.TrimSpace(key))
		switch {
		case lower == "from":
			if _, exists := in["sender"]; !exists {
				out["sender"] = value
			}
		case lower == "notification" || lower == "message_type" ||
			strings.HasPrefix(lower, "google.") || strings.HasPrefix(lower, "gcm."):
			continue
		default:
			out[key] = value
		}
	}
	return out
}
