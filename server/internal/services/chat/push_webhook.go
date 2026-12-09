package chat

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	chatPushWebhookSecretPrefix = "whsec_"
	chatPushWebhookTimeout      = 10 * time.Second

	chatPushWebhookLease        = 30 * time.Second
	chatPushWebhookClaimBatch   = 20
	chatPushWebhookPollInterval = 2 * time.Second
	chatPushWebhookRetention    = 30 * 24 * time.Hour
	chatPushWebhookMaxErrorLen  = 500
)

var chatPushWebhookRetryDelays = []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute}

func chatPushWebhookNextAttempt(attempts int, now time.Time) (time.Time, bool) {
	if attempts < 1 || attempts > len(chatPushWebhookRetryDelays) {
		return time.Time{}, false
	}
	return now.Add(chatPushWebhookRetryDelays[attempts-1]), true
}

type chatPushDelivery struct {
	ID             int64
	Username       string
	MessageID      string
	EventID        string
	Payload        []byte
	Status         string
	Attempts       int
	NextAttemptAt  time.Time
	LastStatusCode int
	LastError      string
	CreatedAt      time.Time
	DeliveredAt    time.Time
}

type chatPushDeliveryStats struct {
	Pending         int
	Failed24h       int
	LastDeliveredAt time.Time
}

type chatPushDeliveryStore interface {
	EnqueueDelivery(ctx context.Context, d chatPushDelivery, now time.Time) (bool, error)

	ClaimDueDeliveries(ctx context.Context, now, leaseUntil time.Time, limit int) ([]chatPushDelivery, error)
	FinishDelivery(ctx context.Context, d chatPushDelivery) error
	ListDeliveries(ctx context.Context, username, status string, limit int) ([]chatPushDelivery, error)
	DeliveryStats(ctx context.Context, username string, now time.Time) (chatPushDeliveryStats, error)
	CleanupDeliveries(ctx context.Context, before time.Time) (int64, error)
}

const chatPushDeliveryColumns = `id, username, message_id, event_id, payload, status, attempts, next_attempt_at,
  COALESCE(last_status_code, 0), COALESCE(last_error, ''), created_at, delivered_at`

func scanChatPushDelivery(row interface{ Scan(...any) error }) (chatPushDelivery, error) {
	var d chatPushDelivery
	var delivered sql.NullTime
	if err := row.Scan(&d.ID, &d.Username, &d.MessageID, &d.EventID, &d.Payload, &d.Status, &d.Attempts, &d.NextAttemptAt,
		&d.LastStatusCode, &d.LastError, &d.CreatedAt, &delivered); err != nil {
		return chatPushDelivery{}, err
	}
	if delivered.Valid {
		d.DeliveredAt = delivered.Time
	}
	return d, nil
}

func scanChatPushDeliveries(rows *sql.Rows) ([]chatPushDelivery, error) {
	defer rows.Close()
	out := []chatPushDelivery{}
	for rows.Next() {
		d, err := scanChatPushDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *sqlChatPushStore) EnqueueDelivery(ctx context.Context, d chatPushDelivery, now time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
INSERT INTO chat_push_webhook_deliveries (username, message_id, event_id, payload, status, attempts, next_attempt_at, created_at)
VALUES ($1, $2, $3, $4::jsonb, 'pending', 0, $5, $5)
ON CONFLICT (username, message_id) DO NOTHING`, d.Username, d.MessageID, d.EventID, string(d.Payload), now)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *sqlChatPushStore) ClaimDueDeliveries(ctx context.Context, now, leaseUntil time.Time, limit int) ([]chatPushDelivery, error) {
	rows, err := s.db.QueryContext(ctx, `
WITH due AS (
  SELECT id FROM chat_push_webhook_deliveries
  WHERE status = 'pending' AND next_attempt_at <= $1
  ORDER BY next_attempt_at, id
  LIMIT $3
  FOR UPDATE SKIP LOCKED
)
UPDATE chat_push_webhook_deliveries d SET next_attempt_at = $2
FROM due WHERE d.id = due.id
RETURNING d.id, d.username, d.message_id, d.event_id, d.payload, d.status, d.attempts, d.next_attempt_at,
  COALESCE(d.last_status_code, 0), COALESCE(d.last_error, ''), d.created_at, d.delivered_at`, now, leaseUntil, limit)
	if err != nil {
		return nil, err
	}
	return scanChatPushDeliveries(rows)
}

func (s *sqlChatPushStore) FinishDelivery(ctx context.Context, d chatPushDelivery) error {
	var delivered any
	if !d.DeliveredAt.IsZero() {
		delivered = d.DeliveredAt
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE chat_push_webhook_deliveries
SET status = $2, attempts = $3, next_attempt_at = $4, last_status_code = NULLIF($5, 0), last_error = NULLIF($6, ''), delivered_at = $7
WHERE id = $1`, d.ID, d.Status, d.Attempts, d.NextAttemptAt, d.LastStatusCode, d.LastError, delivered)
	return err
}

func (s *sqlChatPushStore) ListDeliveries(ctx context.Context, username, status string, limit int) ([]chatPushDelivery, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT `+chatPushDeliveryColumns+` FROM chat_push_webhook_deliveries
WHERE username = $1 AND ($2 = '' OR status = $2)
ORDER BY created_at DESC, id DESC
LIMIT $3`, username, status, limit)
	if err != nil {
		return nil, err
	}
	return scanChatPushDeliveries(rows)
}

func (s *sqlChatPushStore) DeliveryStats(ctx context.Context, username string, now time.Time) (chatPushDeliveryStats, error) {
	var st chatPushDeliveryStats
	var last sql.NullTime
	err := s.db.QueryRowContext(ctx, `
SELECT count(*) FILTER (WHERE status = 'pending'),
       count(*) FILTER (WHERE status = 'failed' AND created_at >= $2),
       max(delivered_at)
FROM chat_push_webhook_deliveries WHERE username = $1`, username, now.Add(-24*time.Hour)).Scan(&st.Pending, &st.Failed24h, &last)
	if last.Valid {
		st.LastDeliveredAt = last.Time
	}
	return st, err
}

func (s *sqlChatPushStore) CleanupDeliveries(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM chat_push_webhook_deliveries WHERE created_at < $1`, before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func newChatPushWebhookSecret() (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return chatPushWebhookSecretPrefix + base64.RawURLEncoding.EncodeToString(buf[:]), nil
}

func chatPushWebhookSecretHint(secret string) string {
	secret = strings.TrimSpace(secret)
	if len(secret) <= len(chatPushWebhookSecretPrefix)+4 {
		return chatPushWebhookSecretPrefix + "…"
	}
	return chatPushWebhookSecretPrefix + "…" + secret[len(secret)-4:]
}

func (s *Service) encryptVaultValue(plaintext string) (string, error) {
	key, err := s.vaultKey()
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	iv := make([]byte, 12)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, iv, []byte(plaintext), nil)
	tagOffset := len(sealed) - gcm.Overhead()
	out := make([]byte, 0, len(iv)+len(sealed))
	out = append(out, iv...)
	out = append(out, sealed[tagOffset:]...)
	out = append(out, sealed[:tagOffset]...)
	return base64.StdEncoding.EncodeToString(out), nil
}

func chatPushWebhookSignature(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

var chatPushBlockedNets = func() []*net.IPNet {
	out := []*net.IPNet{{IP: net.IPv4(100, 64, 0, 0).To4(), Mask: net.CIDRMask(10, 32)}}
	for _, cidr := range []string{
		"0.0.0.0/8",
		"192.0.0.0/24",
		"198.18.0.0/15",
	} {
		_, n, _ := net.ParseCIDR(cidr)
		out = append(out, n)
	}
	return out
}()

func chatPushBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, n := range chatPushBlockedNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func (s *Service) chatPushWebhookHostAllowed(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	for _, allowed := range s.config.PushWebhookAllowedHosts {
		if host != "" && host == strings.ToLower(strings.TrimSpace(allowed)) {
			return true
		}
	}
	return false
}

var errChatPushWebhookURL = errors.New("webhook url rejected")

func (s *Service) validateChatPushWebhookURL(ctx context.Context, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%w: 不是合法的 URL", errChatPushWebhookURL)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", fmt.Errorf("%w: 只接受 https://", errChatPushWebhookURL)
	}
	if u.User != nil {
		return "", fmt.Errorf("%w: URL 里不许带账号密码", errChatPushWebhookURL)
	}
	host := u.Hostname()
	if s.chatPushWebhookHostAllowed(host) {
		return u.String(), nil
	}
	if ip := net.ParseIP(host); ip != nil {
		if chatPushBlockedIP(ip) {
			return "", fmt.Errorf("%w: 不许指向内网 / 回环 / 链路本地地址", errChatPushWebhookURL)
		}
		return u.String(), nil
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	addrs, err := s.chatPushResolver().LookupIPAddr(lookupCtx, host)
	if err != nil || len(addrs) == 0 {
		return "", fmt.Errorf("%w: 域名解析失败", errChatPushWebhookURL)
	}
	for _, a := range addrs {
		if chatPushBlockedIP(a.IP) {
			return "", fmt.Errorf("%w: 域名解析到了内网 / 回环 / 链路本地地址", errChatPushWebhookURL)
		}
	}
	return u.String(), nil
}

type chatPushIPResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

func (s *Service) chatPushResolver() chatPushIPResolver {
	if s.pushWebhookResolver != nil {
		return s.pushWebhookResolver
	}
	return net.DefaultResolver
}

func (s *Service) chatPushWebhookClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	guarded := &net.Dialer{
		Timeout: 5 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			if chatPushBlockedIP(net.ParseIP(host)) {
				return fmt.Errorf("拒绝连接内网 / 回环 / 链路本地地址 %s", host)
			}
			return nil
		},
	}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err == nil && s.chatPushWebhookHostAllowed(host) {
				return dialer.DialContext(ctx, network, addr)
			}
			return guarded.DialContext(ctx, network, addr)
		},
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: chatPushWebhookTimeout,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
	}
	if s.pushWebhookTLS != nil {
		transport.TLSClientConfig = s.pushWebhookTLS.Clone()
	}
	return &http.Client{
		Timeout:   chatPushWebhookTimeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type chatPushWebhookResult struct {
	StatusCode int
	Err        string
	Latency    time.Duration
}

func (r chatPushWebhookResult) ok() bool {
	return r.Err == "" && r.StatusCode >= 200 && r.StatusCode < 300
}

func (s *Service) sendChatPushWebhook(ctx context.Context, rawURL, secret, eventID string, body []byte) chatPushWebhookResult {
	started := time.Now()
	if _, err := url.Parse(rawURL); err != nil || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawURL)), "https://") {
		return chatPushWebhookResult{Err: "webhook url 不是 https"}
	}
	timestamp := s.chatPushNow().In(chatPushJST).Format(time.RFC3339)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		return chatPushWebhookResult{Err: "构造请求失败"}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "jclaw-chat-push/1")
	req.Header.Set("X-JClaw-Push-Secret", secret)
	req.Header.Set("X-JClaw-Event-Id", eventID)
	req.Header.Set("X-JClaw-Timestamp", timestamp)
	req.Header.Set("X-JClaw-Signature", chatPushWebhookSignature(secret, timestamp, body))
	res, err := s.chatPushWebhookClient().Do(req)
	latency := time.Since(started)
	if err != nil {
		return chatPushWebhookResult{Err: truncateChatPushError(scrubChatPushSecret(err.Error(), secret)), Latency: latency}
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	result := chatPushWebhookResult{StatusCode: res.StatusCode, Latency: latency}
	if !result.ok() {
		result.Err = fmt.Sprintf("HTTP %d", res.StatusCode)
		if res.StatusCode >= 300 && res.StatusCode < 400 {
			result.Err += "（重定向不跟随）"
		}
	}
	return result
}

func truncateChatPushError(msg string) string {
	if r := []rune(msg); len(r) > chatPushWebhookMaxErrorLen {
		return string(r[:chatPushWebhookMaxErrorLen]) + "…"
	}
	return msg
}

func scrubChatPushSecret(msg, secret string) string {
	if strings.TrimSpace(secret) == "" {
		return msg
	}
	return strings.ReplaceAll(msg, secret, "[redacted]")
}

func (s *Service) chatPushNow() time.Time {
	if s.pushNow != nil {
		return s.pushNow()
	}
	return time.Now()
}

func (s *Service) enqueueChatPushWebhook(ctx context.Context, username string, frame chatPushFrame, body []byte) {
	if s.pushStore == nil {
		return
	}
	sub, found, err := s.pushStore.Get(ctx, username)
	if err != nil || !found || !sub.Enabled || !sub.WebhookEnabled {
		return
	}
	inserted, err := s.pushStore.EnqueueDelivery(ctx, chatPushDelivery{
		Username: username, MessageID: frame.MessageID, EventID: frame.EventID, Payload: body,
	}, s.chatPushNow())
	if err != nil {
		log.Printf("chat push webhook enqueue user=%s message=%s: %v", username, frame.MessageID, err)
		return
	}
	if inserted {
		s.kickChatPushWebhookWorker()
	}
}

func (s *Service) kickChatPushWebhookWorker() {
	if s.pushWebhookKick == nil {
		return
	}
	select {
	case s.pushWebhookKick <- struct{}{}:
	default:
	}
}

func (s *Service) deliverDueChatPushWebhooks(ctx context.Context) int {
	if s.pushStore == nil {
		return 0
	}
	now := s.chatPushNow()
	due, err := s.pushStore.ClaimDueDeliveries(ctx, now, now.Add(chatPushWebhookLease), chatPushWebhookClaimBatch)
	if err != nil {
		log.Printf("chat push webhook claim: %v", err)
		return 0
	}
	var wg sync.WaitGroup
	for _, d := range due {
		wg.Add(1)
		go func(d chatPushDelivery) {
			defer wg.Done()
			s.deliverChatPushWebhook(ctx, d)
		}(d)
	}
	wg.Wait()
	return len(due)
}

func (s *Service) deliverChatPushWebhook(ctx context.Context, d chatPushDelivery) {
	finish := func(d chatPushDelivery) {
		if err := s.pushStore.FinishDelivery(ctx, d); err != nil {
			log.Printf("chat push webhook finish id=%d: %v", d.ID, err)
		}
	}
	sub, found, err := s.pushStore.Get(ctx, d.Username)
	if err != nil {
		return
	}
	if !found || !sub.Enabled || !sub.WebhookEnabled || sub.WebhookURL == "" || sub.WebhookSecretEnc == "" {
		d.Status, d.LastError, d.LastStatusCode = "failed", "推送或 Webhook 已关闭 / 未配置", 0
		finish(d)
		return
	}
	secret, err := s.decryptVaultValue(sub.WebhookSecretEnc)
	if err != nil || strings.TrimSpace(secret) == "" {
		d.Status, d.LastError, d.LastStatusCode = "failed", "Webhook 密钥无法解密", 0
		finish(d)
		return
	}
	result := s.sendChatPushWebhook(ctx, sub.WebhookURL, secret, d.EventID, d.Payload)
	now := s.chatPushNow()
	d.Attempts++
	d.LastStatusCode, d.LastError = result.StatusCode, result.Err
	if result.ok() {
		d.Status, d.DeliveredAt, d.LastError = "delivered", now, ""
		finish(d)
		return
	}
	if next, ok := chatPushWebhookNextAttempt(d.Attempts, now); ok {
		d.Status, d.NextAttemptAt = "pending", next
	} else {
		d.Status = "failed"
	}
	host := ""
	if u, err := url.Parse(sub.WebhookURL); err == nil {
		host = u.Host
	}
	log.Printf("chat push webhook attempt failed user=%s host=%s event=%s attempts=%d status=%s err=%s",
		d.Username, host, d.EventID, d.Attempts, d.Status, result.Err)
	finish(d)
}

func (s *Service) runChatPushWebhookWorker(ctx context.Context) {
	ticker := time.NewTicker(chatPushWebhookPollInterval)
	defer ticker.Stop()
	cleanup := time.NewTicker(time.Hour)
	defer cleanup.Stop()
	s.cleanupChatPushWebhooks(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.deliverDueChatPushWebhooks(ctx)
		case <-s.pushWebhookKick:
			s.deliverDueChatPushWebhooks(ctx)
		case <-cleanup.C:
			s.cleanupChatPushWebhooks(ctx)
		}
	}
}

func (s *Service) cleanupChatPushWebhooks(ctx context.Context) {
	if s.pushStore == nil {
		return
	}
	if n, err := s.pushStore.CleanupDeliveries(ctx, s.chatPushNow().Add(-chatPushWebhookRetention)); err != nil {
		log.Printf("chat push webhook cleanup: %v", err)
	} else if n > 0 {
		log.Printf("chat push webhook cleanup removed=%d", n)
	}
}

func chatPushDeliveryView(d chatPushDelivery) map[string]any {
	jst := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.In(chatPushJST).Format(time.RFC3339)
	}
	view := map[string]any{
		"id": d.ID, "message_id": d.MessageID, "event_id": d.EventID, "status": d.Status, "attempts": d.Attempts,
		"last_status_code": d.LastStatusCode, "last_error": d.LastError,
		"created_at": jst(d.CreatedAt), "delivered_at": jst(d.DeliveredAt), "next_attempt_at": "",
	}
	if d.Status == "pending" {
		view["next_attempt_at"] = jst(d.NextAttemptAt)
	}
	return view
}

func chatPushWebhookTestBody(username string, now time.Time) ([]byte, string) {
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	eventID := "test:" + hex.EncodeToString(buf[:])
	body, _ := json.Marshal(map[string]any{
		"type": "test", "event_id": eventID, "username": username,
		"sent_at": now.In(chatPushJST).Format(time.RFC3339),
		"text":    "JClaw 消息推送 Webhook 测试",
	})
	return body, eventID
}
