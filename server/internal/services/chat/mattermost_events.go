package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"

	"github.com/gorilla/websocket"
)

type mattermostWebSocketEvent struct {
	Event string         `json:"event"`
	Data  map[string]any `json:"data"`
}

type mattermostEventState struct {
	connected       atomic.Bool
	lastConnectedAt atomic.Int64
	posts           chan mattermostPost
}

func (s *Service) StartMattermostEvents(ctx context.Context) error {
	if !s.config.MattermostEvents {
		return nil
	}
	if strings.TrimSpace(s.config.MattermostBotToken) == "" || strings.TrimSpace(s.config.MattermostBotUserID) == "" {
		return errors.New("Mattermost realtime events require the bot token and bot user ID")
	}
	if s.mattermostEvents == nil {
		s.mattermostEvents = &mattermostEventState{posts: make(chan mattermostPost, 512)}
	} else if s.mattermostEvents.posts == nil {
		s.mattermostEvents.posts = make(chan mattermostPost, 512)
	}
	go s.consumeMattermostEventPosts(ctx)
	websocketURL, err := mattermostWebSocketURL(s.config.MattermostAPIURL)
	if err != nil {
		return err
	}
	go s.runMattermostEventLoop(ctx, websocketURL)
	return nil
}

func mattermostWebSocketURL(apiURL string) (string, error) {
	parsed, err := url.Parse(normalizeChatMattermostAPIURL(apiURL))
	if err != nil || parsed.Host == "" {
		return "", errors.New("Mattermost API URL is invalid")
	}
	switch parsed.Scheme {
	case "http":
		parsed.Scheme = "ws"
	case "https":
		parsed.Scheme = "wss"
	default:
		return "", errors.New("Mattermost API URL must use HTTP(S)")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/websocket"
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String(), nil
}

func (s *Service) runMattermostEventLoop(ctx context.Context, websocketURL string) {
	runMattermostReconnectLoop(ctx, "chat Mattermost event stream", func(ctx context.Context) error {
		return s.consumeMattermostEvents(ctx, websocketURL)
	})
}

func runMattermostReconnectLoop(ctx context.Context, label string, connect func(context.Context) error) {
	backoff := time.Second
	for ctx.Err() == nil {
		connectedAt := time.Now()
		err := connect(ctx)
		if ctx.Err() != nil {
			return
		}
		log.Printf("%s disconnected: %v", label, err)
		if time.Since(connectedAt) >= time.Minute {
			backoff = time.Second
		}
		jitter := time.Duration(rand.Int63n(int64(backoff/2 + 1)))
		timer := time.NewTimer(backoff + jitter)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff *= 2
		if backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
}

func (s *Service) consumeMattermostEvents(ctx context.Context, websocketURL string) error {
	onConnected := func() func() {
		if s.mattermostEvents == nil {
			return func() {}
		}
		s.mattermostEvents.connected.Store(true)
		s.mattermostEvents.lastConnectedAt.Store(time.Now().UnixMilli())
		return func() { s.mattermostEvents.connected.Store(false) }
	}
	return consumeMattermostWebSocket(ctx, websocketURL, s.config.MattermostBotToken, "chat Mattermost event stream", onConnected, func(event mattermostWebSocketEvent) error {
		if event.Event != "posted" {
			return nil
		}
		post, ok := mattermostPostFromEvent(event)
		if !ok || strings.EqualFold(strings.TrimSpace(post.UserID), strings.TrimSpace(s.config.MattermostBotUserID)) {
			return nil
		}
		receivedAt := time.Now()
		latencyMS := mattermostEventTransitLatency(post, receivedAt)
		log.Printf(
			"chat Mattermost event received post=%s channel=%s transport_latency_ms=%d",
			post.ID, post.ChannelID, latencyMS,
		)
		select {
		case s.mattermostEvents.posts <- post:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
}

func consumeMattermostWebSocket(
	ctx context.Context,
	websocketURL string,
	token string,
	label string,
	onConnected func() func(),
	handle func(mattermostWebSocketEvent) error,
) error {
	token = strings.TrimSpace(token)
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+token)
	conn, response, err := websocket.DefaultDialer.DialContext(ctx, websocketURL, headers)
	if err != nil {
		if response != nil {
			return fmt.Errorf("Mattermost WebSocket handshake returned HTTP %d: %w", response.StatusCode, err)
		}
		return err
	}
	defer conn.Close()
	conn.SetReadLimit(2 << 20)
	if err := conn.SetReadDeadline(time.Now().Add(70 * time.Second)); err != nil {
		return err
	}
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(70 * time.Second))
	})
	if err := conn.WriteJSON(map[string]any{
		"seq":    1,
		"action": "authentication_challenge",
		"data":   map[string]any{"token": token},
	}); err != nil {
		return err
	}
	if onConnected != nil {
		if done := onConnected(); done != nil {
			defer done()
		}
	}

	connectionDone := make(chan struct{})
	defer close(connectionDone)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-connectionDone:
		}
	}()

	pingDone := make(chan struct{})
	defer close(pingDone)
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-pingDone:
				return
			case <-ticker.C:
				deadline := time.Now().Add(5 * time.Second)
				if err := conn.WriteControl(websocket.PingMessage, nil, deadline); err != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()

	log.Printf("%s connected", label)
	for ctx.Err() == nil {
		var event mattermostWebSocketEvent
		if err := conn.ReadJSON(&event); err != nil {
			return err
		}
		if err := handle(event); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func mattermostEventTransitLatency(post mattermostPost, receivedAt time.Time) int64 {
	if post.CreateAt <= 0 {
		return 0
	}
	latency := receivedAt.UnixMilli() - post.CreateAt
	if latency < 0 {
		return 0
	}
	return latency
}

func (s *Service) consumeMattermostEventPosts(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case post := <-s.mattermostEvents.posts:
			s.enqueueMattermostEventPost(post)
		}
	}
}

func mattermostPostFromEvent(event mattermostWebSocketEvent) (mattermostPost, bool) {
	raw := event.Data["post"]
	var body []byte
	switch typed := raw.(type) {
	case string:
		body = []byte(typed)
	case map[string]any:
		body, _ = json.Marshal(typed)
	default:
		return mattermostPost{}, false
	}
	var post mattermostPost
	if json.Unmarshal(body, &post) != nil || strings.TrimSpace(post.ID) == "" || strings.TrimSpace(post.ChannelID) == "" {
		return mattermostPost{}, false
	}
	return post, true
}

func (s *Service) enqueueMattermostEventPost(post mattermostPost) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	identity, found, err := s.identityForMattermostUser(ctx, post.UserID)
	if err != nil {
		log.Printf("chat Mattermost event identity lookup failed user_id=%s post=%s: %v", post.UserID, post.ID, err)
		return
	}
	if !found {
		return
	}
	bot, err := s.mattermostBotUserClient()
	if err != nil {
		log.Printf("chat Mattermost event bot client unavailable: %v", err)
		return
	}
	s.queueBotReply(bot, identity, post.ChannelID, post.Message, post)
}

func (s *Service) identityForMattermostUser(ctx context.Context, userID string) (requestauth.Identity, bool, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" || s.people == nil {
		return requestauth.Identity{}, false, nil
	}
	contacts, err := s.people.List(ctx)
	if err != nil {
		return requestauth.Identity{}, false, err
	}
	for _, contact := range contacts {
		if !contact.Active || !strings.EqualFold(strings.TrimSpace(contact.MattermostUserID), userID) {
			continue
		}
		return requestauth.Identity{
			UID:            userID,
			Username:       contact.Username,
			TenantID:       "default",
			Email:          contact.Email,
			Roles:          contact.Role,
			Department:     contact.Department,
			AuthMethod:     "mattermost_realtime_event",
			ClientPlatform: "mattermost",
		}, true, nil
	}
	return requestauth.Identity{}, false, nil
}
