package chat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/legacyproxy"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/server"

	"github.com/gorilla/websocket"
)

func TestChatPushWebSocketThroughCoreGateway(t *testing.T) {
	createAt := time.Date(2026, 10, 6, 5, 3, 21, 0, time.UTC).UnixMilli()
	event := postedEvent("p-gw", pushTestDirectChan, pushTestAliceMMID, "经网关送达", map[string]any{"create_at": createAt})
	data := event["data"].(map[string]any)
	data["channel_type"], data["sender_name"] = "D", "@alice"
	env := newPushTestEnv(t, []map[string]any{event})
	token := env.enable(t)

	chatURL := env.server.URL
	proxy, err := legacyproxy.New([]legacyproxy.Route{
		{ID: "jclaw-chat-ws", PathPrefix: "/ws", TargetBaseURL: chatURL},
		{ID: "jclaw-chat-task-action", PathPrefix: "/api/chat/task-action", TargetBaseURL: chatURL},
		{ID: "jclaw-chat-stream", PathPrefix: "/api/chat/stream", TargetBaseURL: chatURL, Methods: []string{"POST"}},
		{ID: "jclaw-chat-completions", PathPrefix: "/api/chat", TargetBaseURL: chatURL, Methods: []string{"POST"}},
		{ID: "jclaw-chat-dashboard-api", PathPrefix: "/api/chat/", TargetBaseURL: chatURL},
	})
	if err != nil {
		t.Fatal(err)
	}
	core := server.New(nil, nil, server.WithLegacyProxy(proxy), server.WithAuthz(nil, "core-session-secret"))
	gateway := httptest.NewServer(core.Routes())
	defer gateway.Close()
	gatewayWS := "ws" + strings.TrimPrefix(gateway.URL, "http") + "/api/chat/push/ws"

	if _, res, err := websocket.DefaultDialer.Dial(gatewayWS+"?token="+token, nil); err == nil || res == nil || res.StatusCode != http.StatusBadRequest {
		t.Fatalf("经网关带 ?token= 应 400,实际 err=%v res=%v", err, res)
	}

	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)
	header.Set("X-Forwarded-Proto", "https")
	conn, res, err := websocket.DefaultDialer.Dial(gatewayWS, header)
	if err != nil {
		status := 0
		if res != nil {
			status = res.StatusCode
		}
		t.Fatalf("经 core 网关升级 WebSocket 失败: %v (HTTP %d)", err, status)
	}
	defer conn.Close()
	if route := res.Header.Get("X-JClaw-Cutover-Route"); route != "" && route != "jclaw-chat-dashboard-api" {
		t.Fatalf("应落到 jclaw-chat-dashboard-api,实际 %q", route)
	}
	hello := readPushFrame(t, conn)
	if hello["type"] != "hello" || hello["username"] != pushTestBoss {
		t.Fatalf("经网关的 hello 帧 = %v", hello)
	}
	frame := readPushFrame(t, conn)
	if frame["message_id"] != "p-gw" || frame["text"] != "经网关送达" || frame["sent_at"] != "2026-10-06T14:03:21+09:00" {
		t.Fatalf("经网关的消息帧 = %v", frame)
	}

	settingsReq, _ := http.NewRequest(http.MethodGet, gateway.URL+"/api/chat/push/settings", nil)
	settingsReq.Host = "jclaw.example.com"
	settingsReq.Header.Set("X-Forwarded-Proto", "https")
	addChatSessionPayload(t, settingsReq, map[string]any{"username": pushTestBoss, "roles": "boss"})
	settingsRes, err := http.DefaultClient.Do(settingsReq)
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	_ = json.NewDecoder(settingsRes.Body).Decode(&settings)
	settingsRes.Body.Close()
	if settingsRes.StatusCode != http.StatusOK || settings["ws_url"] != "wss://jclaw.example.com/api/chat/push/ws" {
		t.Fatalf("经网关的 ws_url = %v (HTTP %d)", settings["ws_url"], settingsRes.StatusCode)
	}

	if res, out := env.do(t, http.MethodDelete, "/api/chat/push/token", "", pushTestBoss, "boss"); res.StatusCode != http.StatusOK {
		t.Fatalf("%d %v", res.StatusCode, out)
	}
	expectPushClose(t, conn, chatPushCloseRevoked)
}
