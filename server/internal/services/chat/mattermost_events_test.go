package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type fakeMattermostWebSocket struct {
	server         *httptest.Server
	connections    atomic.Int32
	mu             sync.Mutex
	authTokens     []string
	events         []map[string]any
	closeAfterSend bool
}

func newFakeMattermostWebSocket(t *testing.T, events []map[string]any, closeAfterSend bool) *fakeMattermostWebSocket {
	t.Helper()
	fake := &fakeMattermostWebSocket{events: events, closeAfterSend: closeAfterSend}
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v4/websocket" {
			http.NotFound(w, r)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		fake.connections.Add(1)
		var challenge map[string]any
		if err := conn.ReadJSON(&challenge); err != nil {
			return
		}
		data, _ := challenge["data"].(map[string]any)
		fake.mu.Lock()
		fake.authTokens = append(fake.authTokens, anyString(data["token"]))
		fake.mu.Unlock()
		for _, event := range fake.events {
			if err := conn.WriteJSON(event); err != nil {
				return
			}
		}
		if fake.closeAfterSend {
			return
		}

		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func (f *fakeMattermostWebSocket) websocketURL(t *testing.T) string {
	t.Helper()
	url, err := mattermostWebSocketURL(f.server.URL + "/api/v4")
	if err != nil {
		t.Fatal(err)
	}
	return url
}

func (f *fakeMattermostWebSocket) tokens() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.authTokens...)
}

func postedEvent(postID, channelID, userID, message string, extra map[string]any) map[string]any {
	post := map[string]any{"id": postID, "channel_id": channelID, "user_id": userID, "message": message, "create_at": time.Now().UnixMilli()}
	for k, v := range extra {
		post[k] = v
	}
	body, _ := json.Marshal(post)
	return map[string]any{"event": "posted", "data": map[string]any{"post": string(body)}}
}

func newBotListenerTestService() *Service {
	return &Service{
		config:           Config{MattermostBotToken: "bot-token", MattermostBotUserID: "bot-uid"},
		mattermostEvents: &mattermostEventState{posts: make(chan mattermostPost, 16)},
	}
}

func TestBotMattermostListenerDeliversOnlyNonBotPosts(t *testing.T) {
	fake := newFakeMattermostWebSocket(t, []map[string]any{
		{"event": "typing", "data": map[string]any{}},
		postedEvent("p-bot", "c1", "bot-uid", "机器人自己发的", nil),
		postedEvent("p-human", "c1", "u-alice", "@jclaw 帮我查一下", nil),
	}, false)
	svc := newBotListenerTestService()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = svc.consumeMattermostEvents(ctx, fake.websocketURL(t)) }()

	select {
	case post := <-svc.mattermostEvents.posts:
		if post.ID != "p-human" || post.UserID != "u-alice" {
			t.Fatalf("应只投递非机器人的帖,第一条却是 %+v", post)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等不到非机器人发的帖")
	}
	select {
	case post := <-svc.mattermostEvents.posts:
		t.Fatalf("不该再有投递(机器人自己发的应被丢弃): %+v", post)
	case <-time.After(300 * time.Millisecond):
	}
	if tokens := fake.tokens(); len(tokens) != 1 || tokens[0] != "bot-token" {
		t.Fatalf("鉴权挑战应带机器人 token,实际 %v", tokens)
	}
	if !svc.mattermostEvents.connected.Load() {
		t.Fatal("连接期间 connected 应为 true")
	}
}

func TestBotMattermostListenerReconnectsAfterDisconnect(t *testing.T) {
	fake := newFakeMattermostWebSocket(t, nil, true)
	svc := newBotListenerTestService()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go svc.runMattermostEventLoop(ctx, fake.websocketURL(t))
	deadline := time.Now().Add(5 * time.Second)
	for fake.connections.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if got := fake.connections.Load(); got < 2 {
		t.Fatalf("断线后应重连,5 秒内只连了 %d 次", got)
	}
	for _, token := range fake.tokens() {
		if token != "bot-token" {
			t.Fatalf("每次重连的鉴权 token 都应是机器人 token,实际 %q", token)
		}
	}
}

func TestBotMattermostListenerStopsOnCancel(t *testing.T) {
	fake := newFakeMattermostWebSocket(t, nil, false)
	svc := newBotListenerTestService()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.runMattermostEventLoop(ctx, fake.websocketURL(t)); close(done) }()
	deadline := time.Now().Add(3 * time.Second)
	for fake.connections.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ctx 取消后监听循环应退出")
	}
	if strings.TrimSpace(fake.server.URL) == "" {
		t.Fatal("unreachable")
	}
}
