package chat

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	chatPushTokenPrefix = "cpush_"

	chatPushCloseRevoked = 4401

	chatPushCloseSlowConsumer = 1013

	chatPushPingInterval      = 30 * time.Second
	chatPushPongTimeout       = 60 * time.Second
	chatPushSendBuffer        = 64
	chatPushReconcileInterval = 20 * time.Second
)

var chatPushJST = func() *time.Location {
	if loc, err := time.LoadLocation("Asia/Tokyo"); err == nil {
		return loc
	}
	return time.FixedZone("JST", 9*60*60)
}()

type chatPushSubscription struct {
	Username      string
	Enabled       bool
	TokenHash     string
	TokenHint     string
	TokenIssuedAt time.Time

	WebhookEnabled        bool
	WebhookURL            string
	WebhookSecretEnc      string
	WebhookSecretHint     string
	WebhookSecretIssuedAt time.Time
}

type chatPushStore interface {
	Get(ctx context.Context, username string) (chatPushSubscription, bool, error)
	SetEnabled(ctx context.Context, username string, enabled bool) (chatPushSubscription, error)
	SetToken(ctx context.Context, username, tokenHash, tokenHint string, issuedAt time.Time) (chatPushSubscription, error)
	ClearToken(ctx context.Context, username string) (chatPushSubscription, error)
	ByTokenHash(ctx context.Context, tokenHash string) (chatPushSubscription, bool, error)
	SetWebhook(ctx context.Context, username string, enabled bool, url string) (chatPushSubscription, error)
	SetWebhookSecret(ctx context.Context, username, secretEnc, secretHint string, issuedAt time.Time) (chatPushSubscription, error)

	WebhookActiveUsernames(ctx context.Context) ([]string, error)
	chatPushDeliveryStore
}

type sqlChatPushStore struct{ db *sql.DB }

const chatPushColumns = `username, enabled, COALESCE(token_hash,''), COALESCE(token_hint,''), token_issued_at,
  webhook_enabled, COALESCE(webhook_url,''), COALESCE(webhook_secret_enc,''), COALESCE(webhook_secret_hint,''), webhook_secret_issued_at`

func scanChatPushSubscription(row interface{ Scan(...any) error }) (chatPushSubscription, error) {
	var sub chatPushSubscription
	var issued, webhookIssued sql.NullTime
	if err := row.Scan(&sub.Username, &sub.Enabled, &sub.TokenHash, &sub.TokenHint, &issued,
		&sub.WebhookEnabled, &sub.WebhookURL, &sub.WebhookSecretEnc, &sub.WebhookSecretHint, &webhookIssued); err != nil {
		return chatPushSubscription{}, err
	}
	if issued.Valid {
		sub.TokenIssuedAt = issued.Time
	}
	if webhookIssued.Valid {
		sub.WebhookSecretIssuedAt = webhookIssued.Time
	}
	return sub, nil
}

func (s *sqlChatPushStore) Get(ctx context.Context, username string) (chatPushSubscription, bool, error) {
	sub, err := scanChatPushSubscription(s.db.QueryRowContext(ctx,
		`SELECT `+chatPushColumns+` FROM chat_push_subscriptions WHERE username = $1`, username))
	if errors.Is(err, sql.ErrNoRows) {
		return chatPushSubscription{Username: username}, false, nil
	}
	return sub, err == nil, err
}

func (s *sqlChatPushStore) SetEnabled(ctx context.Context, username string, enabled bool) (chatPushSubscription, error) {
	return scanChatPushSubscription(s.db.QueryRowContext(ctx, `
INSERT INTO chat_push_subscriptions (username, enabled) VALUES ($1, $2)
ON CONFLICT (username) DO UPDATE SET enabled = EXCLUDED.enabled, updated_at = now()
RETURNING `+chatPushColumns, username, enabled))
}

func (s *sqlChatPushStore) SetToken(ctx context.Context, username, tokenHash, tokenHint string, issuedAt time.Time) (chatPushSubscription, error) {
	return scanChatPushSubscription(s.db.QueryRowContext(ctx, `
INSERT INTO chat_push_subscriptions (username, token_hash, token_hint, token_issued_at) VALUES ($1, $2, $3, $4)
ON CONFLICT (username) DO UPDATE SET token_hash = EXCLUDED.token_hash, token_hint = EXCLUDED.token_hint,
  token_issued_at = EXCLUDED.token_issued_at, updated_at = now()
RETURNING `+chatPushColumns, username, tokenHash, tokenHint, issuedAt))
}

func (s *sqlChatPushStore) ClearToken(ctx context.Context, username string) (chatPushSubscription, error) {
	sub, err := scanChatPushSubscription(s.db.QueryRowContext(ctx, `
UPDATE chat_push_subscriptions SET token_hash = NULL, token_hint = NULL, token_issued_at = NULL, updated_at = now()
WHERE username = $1
RETURNING `+chatPushColumns, username))
	if errors.Is(err, sql.ErrNoRows) {
		return chatPushSubscription{Username: username}, nil
	}
	return sub, err
}

func (s *sqlChatPushStore) ByTokenHash(ctx context.Context, tokenHash string) (chatPushSubscription, bool, error) {
	sub, err := scanChatPushSubscription(s.db.QueryRowContext(ctx,
		`SELECT `+chatPushColumns+` FROM chat_push_subscriptions WHERE token_hash = $1`, tokenHash))
	if errors.Is(err, sql.ErrNoRows) {
		return chatPushSubscription{}, false, nil
	}
	return sub, err == nil, err
}

func (s *sqlChatPushStore) SetWebhook(ctx context.Context, username string, enabled bool, url string) (chatPushSubscription, error) {
	return scanChatPushSubscription(s.db.QueryRowContext(ctx, `
INSERT INTO chat_push_subscriptions (username, webhook_enabled, webhook_url) VALUES ($1, $2, NULLIF($3, ''))
ON CONFLICT (username) DO UPDATE SET webhook_enabled = EXCLUDED.webhook_enabled, webhook_url = EXCLUDED.webhook_url, updated_at = now()
RETURNING `+chatPushColumns, username, enabled, url))
}

func (s *sqlChatPushStore) SetWebhookSecret(ctx context.Context, username, secretEnc, secretHint string, issuedAt time.Time) (chatPushSubscription, error) {
	return scanChatPushSubscription(s.db.QueryRowContext(ctx, `
INSERT INTO chat_push_subscriptions (username, webhook_secret_enc, webhook_secret_hint, webhook_secret_issued_at) VALUES ($1, $2, $3, $4)
ON CONFLICT (username) DO UPDATE SET webhook_secret_enc = EXCLUDED.webhook_secret_enc, webhook_secret_hint = EXCLUDED.webhook_secret_hint,
  webhook_secret_issued_at = EXCLUDED.webhook_secret_issued_at, updated_at = now()
RETURNING `+chatPushColumns, username, secretEnc, secretHint, issuedAt))
}

func (s *sqlChatPushStore) WebhookActiveUsernames(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT username FROM chat_push_subscriptions WHERE enabled AND webhook_enabled ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func newChatPushToken() (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return chatPushTokenPrefix + base64.RawURLEncoding.EncodeToString(buf[:]), nil
}

func chatPushTokenHash(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}

func chatPushTokenHint(token string) string {
	token = strings.TrimSpace(token)
	if len(token) <= len(chatPushTokenPrefix)+4 {
		return chatPushTokenPrefix + "…"
	}
	return chatPushTokenPrefix + "…" + token[len(token)-4:]
}

type chatPushConn struct {
	ws        *websocket.Conn
	username  string
	tokenHash string
	send      chan []byte
	closeOnce sync.Once
	done      chan struct{}
}

func (c *chatPushConn) closeWith(code int, reason string) {
	c.closeOnce.Do(func() {
		_ = c.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(2*time.Second))
		_ = c.ws.Close()
		close(c.done)
	})
}

type chatPushRuntime struct {
	mu        sync.Mutex
	conns     map[string]map[*chatPushConn]struct{}
	listeners map[string]context.CancelFunc
}

func newChatPushRuntime() *chatPushRuntime {
	return &chatPushRuntime{conns: map[string]map[*chatPushConn]struct{}{}, listeners: map[string]context.CancelFunc{}}
}

func (rt *chatPushRuntime) add(c *chatPushConn) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	set := rt.conns[c.username]
	if set == nil {
		set = map[*chatPushConn]struct{}{}
		rt.conns[c.username] = set
	}
	set[c] = struct{}{}
}

func (rt *chatPushRuntime) remove(c *chatPushConn) int {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	set := rt.conns[c.username]
	delete(set, c)
	if len(set) == 0 {
		delete(rt.conns, c.username)
		return 0
	}
	return len(set)
}

func (rt *chatPushRuntime) connsOf(username string) []*chatPushConn {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	out := make([]*chatPushConn, 0, len(rt.conns[username]))
	for c := range rt.conns[username] {
		out = append(out, c)
	}
	return out
}

func (rt *chatPushRuntime) count(username string) int {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return len(rt.conns[username])
}

func (rt *chatPushRuntime) usernames() []string {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	out := make([]string, 0, len(rt.conns)+len(rt.listeners))
	seen := map[string]bool{}
	for u := range rt.conns {
		out, seen[u] = append(out, u), true
	}
	for u := range rt.listeners {
		if !seen[u] {
			out = append(out, u)
		}
	}
	return out
}

func (rt *chatPushRuntime) listening(username string) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	_, ok := rt.listeners[username]
	return ok
}

func (rt *chatPushRuntime) broadcast(username string, frame []byte) int {
	sent := 0
	for _, c := range rt.connsOf(username) {
		select {
		case c.send <- frame:
			sent++
		case <-c.done:
		default:
			c.closeWith(chatPushCloseSlowConsumer, "send buffer full")
		}
	}
	return sent
}

func (rt *chatPushRuntime) closeAll(username string, code int, reason string) int {
	conns := rt.connsOf(username)
	for _, c := range conns {
		c.closeWith(code, reason)
	}
	return len(conns)
}

func (s *Service) chatPushCredential(ctx context.Context, username string) (string, string, error) {
	if s.pushCredentialFunc != nil {
		return s.pushCredentialFunc(ctx, username)
	}
	client, mmUserID, err := s.storedUserClient(ctx, username)
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(mmUserID) == "" {
		return "", "", errors.New("无法确定订阅人的 Mattermost user id")
	}
	return client.token, mmUserID, nil
}

func (s *Service) chatPushMMTokenReady(ctx context.Context, username string) (bool, string) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	token, mmUserID, err := s.chatPushCredential(ctx, username)
	if err != nil {
		return false, err.Error()
	}
	if s.pushCredentialFunc != nil {
		return true, ""
	}
	selfID, err := mattermostSelfUserID(ctx, normalizeChatMattermostAPIURL(s.config.MattermostAPIURL), token)
	if err != nil {
		return false, "Mattermost 令牌不可用（可能已过期或被吊销）：" + err.Error()
	}
	if !strings.EqualFold(selfID, mmUserID) {
		return false, "Mattermost 令牌不属于该用户"
	}
	return true, ""
}

func (s *Service) ensureChatPushListener(username string) {
	rt := s.push
	rt.mu.Lock()
	if _, running := rt.listeners[username]; running {
		rt.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	rt.listeners[username] = cancel
	rt.mu.Unlock()
	go s.runChatPushListener(ctx, username)
}

func (s *Service) stopChatPushListener(username string) {
	rt := s.push
	rt.mu.Lock()
	cancel, ok := rt.listeners[username]
	delete(rt.listeners, username)
	rt.mu.Unlock()
	if ok {
		cancel()
	}
}

func (s *Service) runChatPushListener(ctx context.Context, username string) {
	label := "chat push stream user=" + username
	runMattermostReconnectLoop(ctx, label, func(ctx context.Context) error {
		token, selfMMUserID, err := s.chatPushCredential(ctx, username)
		if err != nil {
			return fmt.Errorf("credential: %w", err)
		}
		websocketURL, err := mattermostWebSocketURL(s.config.MattermostAPIURL)
		if err != nil {
			return err
		}
		return consumeMattermostWebSocket(ctx, websocketURL, token, label, nil, func(event mattermostWebSocketEvent) error {
			frame, ok := s.chatPushFrameFromEvent(ctx, event, username, selfMMUserID)
			if !ok {
				return nil
			}
			body, err := json.Marshal(frame)
			if err != nil {
				return nil
			}
			s.push.broadcast(username, body)
			s.enqueueChatPushWebhook(ctx, username, frame, body)
			return nil
		})
	})
}

func chatPushShouldListen(sub chatPushSubscription, found bool, localConnections int) bool {
	return found && sub.Enabled && (localConnections > 0 || sub.WebhookEnabled)
}

func (s *Service) reconcileChatPush(ctx context.Context, username string) {
	if s.push == nil {
		return
	}
	if s.pushStore == nil {
		if s.push.count(username) == 0 {
			s.stopChatPushListener(username)
		}
		return
	}
	sub, found, err := s.pushStore.Get(ctx, username)
	if err != nil {
		log.Printf("chat push reconcile user=%s: %v", username, err)
		return
	}
	for _, c := range s.push.connsOf(username) {
		switch {
		case !found || !sub.Enabled:
			c.closeWith(chatPushCloseRevoked, "push disabled")
		case sub.TokenHash == "" || sub.TokenHash != c.tokenHash:
			c.closeWith(chatPushCloseRevoked, "token revoked")
		}
	}
	if chatPushShouldListen(sub, found, s.push.count(username)) {
		s.ensureChatPushListener(username)
		return
	}
	s.stopChatPushListener(username)
}

func (s *Service) reconcileAllChatPush(ctx context.Context) {
	users := map[string]bool{}
	for _, u := range s.push.usernames() {
		users[u] = true
	}
	if s.pushStore != nil {
		if active, err := s.pushStore.WebhookActiveUsernames(ctx); err == nil {
			for _, u := range active {
				users[u] = true
			}
		} else {
			log.Printf("chat push reconcile webhook users: %v", err)
		}
	}
	for u := range users {
		s.reconcileChatPush(ctx, u)
	}
}

func (s *Service) StartChatPush(ctx context.Context) {
	if s.pushStore == nil || s.push == nil {
		return
	}
	if s.pushWebhookKick == nil {
		s.pushWebhookKick = make(chan struct{}, 1)
	}
	go s.runChatPushWebhookWorker(ctx)
	go func() {

		s.reconcileAllChatPush(ctx)
		ticker := time.NewTicker(chatPushReconcileInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				for _, u := range s.push.usernames() {
					s.stopChatPushListener(u)
					s.push.closeAll(u, websocket.CloseGoingAway, "server shutting down")
				}
				return
			case <-ticker.C:
				s.reconcileAllChatPush(ctx)
			}
		}
	}()
}

type chatPushFrame struct {
	Type        string            `json:"type"`
	EventID     string            `json:"event_id"`
	MessageID   string            `json:"message_id"`
	ChannelID   string            `json:"channel_id"`
	ChannelName string            `json:"channel_name"`
	ChannelType string            `json:"channel_type"`
	Sender      chatPushFrameUser `json:"sender"`
	SentAt      string            `json:"sent_at"`
	Text        string            `json:"text"`
	FileIDs     []string          `json:"file_ids"`
	RootID      string            `json:"root_id"`
}

type chatPushFrameUser struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

func chatPushChannelType(mmType string) string {
	if strings.EqualFold(strings.TrimSpace(mmType), "D") {
		return "direct"
	}
	return "group"
}

func chatPushSentAt(createAtMillis int64, now time.Time) string {
	at := now
	if createAtMillis > 0 {
		at = time.UnixMilli(createAtMillis)
	}
	return at.In(chatPushJST).Format(time.RFC3339)
}

func chatPushFileIDs(post mattermostPost) []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, id := range post.FileIDs {
		add(id)
	}
	if files, ok := post.Props["jclaw_files"].([]any); ok {
		for _, raw := range files {
			if file, ok := raw.(map[string]any); ok {
				add(anyString(file["id"]))
			}
		}
	}
	return out
}

func chatPushShouldPush(post mattermostPost, selfMMUserID string) bool {
	if strings.EqualFold(strings.TrimSpace(post.UserID), strings.TrimSpace(selfMMUserID)) {
		return false
	}
	return strings.TrimSpace(post.Type) == ""
}

func (s *Service) chatPushFrameFromEvent(ctx context.Context, event mattermostWebSocketEvent, username, selfMMUserID string) (chatPushFrame, bool) {
	if event.Event != "posted" {
		return chatPushFrame{}, false
	}
	post, ok := mattermostPostFromEvent(event)
	if !ok || !chatPushShouldPush(post, selfMMUserID) {
		return chatPushFrame{}, false
	}

	if blocked, err := s.publicChannelBlockedForCompany(ctx, username, anyString(event.Data["channel_type"]), anyString(event.Data["team_id"])); err != nil || blocked {
		return chatPushFrame{}, false
	}
	sender := s.chatPushSender(ctx, post.UserID, anyString(event.Data["sender_name"]))
	channelType := chatPushChannelType(anyString(event.Data["channel_type"]))
	channelName := ""
	if channelType == "direct" {

		channelName = sender.DisplayName
	} else {
		channelName = s.chatPushGroupName(ctx, post.ChannelID, anyString(event.Data["channel_display_name"]))
	}
	return chatPushFrame{
		Type:        "message",
		EventID:     "chat:" + post.ID,
		MessageID:   post.ID,
		ChannelID:   post.ChannelID,
		ChannelName: channelName,
		ChannelType: channelType,
		Sender:      sender,
		SentAt:      chatPushSentAt(post.CreateAt, time.Now()),
		Text:        post.Message,
		FileIDs:     chatPushFileIDs(post),
		RootID:      post.RootID,
	}, true
}

func (s *Service) chatPushSender(ctx context.Context, mmUserID, senderName string) chatPushFrameUser {
	if s.people != nil && strings.TrimSpace(mmUserID) != "" {
		if contacts, err := s.people.List(ctx); err == nil {
			for _, c := range contacts {
				if strings.EqualFold(strings.TrimSpace(c.MattermostUserID), strings.TrimSpace(mmUserID)) {
					return chatPushFrameUser{Username: c.Username, DisplayName: firstNonEmptyString(c.DisplayName, c.Username)}
				}
			}
		}
	}
	fallback := strings.TrimPrefix(strings.TrimSpace(senderName), "@")
	if fallback == "" {
		fallback = strings.TrimSpace(mmUserID)
	}
	return chatPushFrameUser{Username: fallback, DisplayName: fallback}
}

func (s *Service) chatPushGroupName(ctx context.Context, channelID, mmDisplayName string) string {
	if s.store != nil {
		if names, err := s.store.ChannelDisplayNames(ctx); err == nil {
			if name := strings.TrimSpace(names[channelID]); name != "" {
				return name
			}
		}
	}
	return firstNonEmptyString(strings.TrimSpace(mmDisplayName), channelID)
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
