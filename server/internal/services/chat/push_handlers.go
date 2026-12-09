package chat

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

func chatPushAllowedRole(roles string) bool {
	return chatHasRole(roles, "boss") || chatHasRole(roles, "ceo")
}

func (s *Service) chatPushSettingsIdentity(w http.ResponseWriter, r *http.Request) (string, bool) {
	identity, ok := s.signedSessionIdentity(w, r)
	if !ok {
		return "", false
	}

	roles, err := s.pushRoles(r.Context(), identity.Username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "无法确认角色,请稍后重试"})
		return "", false
	}
	if !pushTokenRolesAllowed(roles) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "只有社长可以开通消息推送"})
		return "", false
	}
	if s.pushStore == nil || s.push == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "消息推送需要数据库,当前不可用"})
		return "", false
	}
	return normalizeUsername(identity.Username), true
}

func (s *Service) handleChatPushSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodPut:
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	username, ok := s.chatPushSettingsIdentity(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodPut {
		var body struct {
			Enabled *bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Enabled == nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "body 必须是 {\"enabled\": true|false}"})
			return
		}
		if *body.Enabled {
			if ready, reason := s.chatPushMMTokenReady(r.Context(), username); !ready {
				writeJSON(w, http.StatusConflict, map[string]any{
					"error":          "Mattermost 令牌未就绪,不能开启推送:" + reason,
					"mm_token_ready": false,
				})
				return
			}
		}
		if _, err := s.pushStore.SetEnabled(r.Context(), username, *body.Enabled); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}

		s.reconcileChatPush(r.Context(), username)
	}
	s.writeChatPushSettings(w, r, username)
}

func (s *Service) writeChatPushSettings(w http.ResponseWriter, r *http.Request, username string) {
	sub, _, err := s.pushStore.Get(r.Context(), username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	ready, reason := s.chatPushMMTokenReady(r.Context(), username)
	issued := ""
	if !sub.TokenIssuedAt.IsZero() {
		issued = sub.TokenIssuedAt.In(chatPushJST).Format(time.RFC3339)
	}
	out := map[string]any{
		"enabled":         sub.Enabled,
		"token_hint":      sub.TokenHint,
		"token_issued_at": issued,
		"mm_token_ready":  ready,
		"ws_url":          chatPushPublicWSURL(r),

		"active_connections": s.push.count(username),
	}
	if !ready {
		out["mm_token_error"] = reason
	}
	for k, v := range s.chatPushWebhookSettings(r, sub) {
		out[k] = v
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) handleChatPushToken(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost, http.MethodDelete:
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	username, ok := s.chatPushSettingsIdentity(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodDelete {
		if _, err := s.pushStore.ClearToken(r.Context(), username); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		s.reconcileChatPush(r.Context(), username)
		s.writeChatPushSettings(w, r, username)
		return
	}
	token, err := newChatPushToken()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	sub, err := s.pushStore.SetToken(r.Context(), username, chatPushTokenHash(token), chatPushTokenHint(token), time.Now().UTC())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	s.reconcileChatPush(r.Context(), username)

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"token":           token,
		"token_hint":      sub.TokenHint,
		"token_issued_at": sub.TokenIssuedAt.In(chatPushJST).Format(time.RFC3339),
		"note":            "令牌明文只显示这一次,请立刻保存;之后只能重置,不能再查看",
	})
}

func chatPushPublicWSURL(r *http.Request) string {
	host := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0])
	if host == "" {
		host = r.Host
	}
	scheme := "wss"
	if proto := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])); proto == "http" {
		scheme = "ws"
	} else if proto == "" && r.TLS == nil && strings.HasPrefix(host, "127.0.0.1") {
		scheme = "ws"
	}
	return scheme + "://" + host + "/api/chat/push/ws"
}

var chatPushUpgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 4096,

	CheckOrigin: func(*http.Request) bool { return true },
}

func (s *Service) handleChatPushWebSocket(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}

	query := r.URL.Query()
	if query.Has("token") || query.Has("access_token") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "令牌只接受 Authorization: Bearer 请求头,不接受查询参数"})
		return
	}
	if s.pushStore == nil || s.push == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "消息推送当前不可用"})
		return
	}
	token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if !strings.HasPrefix(token, chatPushTokenPrefix) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "缺少推送令牌(Authorization: Bearer cpush_…)"})
		return
	}
	tokenHash := chatPushTokenHash(token)
	sub, found, err := s.pushStore.ByTokenHash(r.Context(), tokenHash)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "查询推送令牌失败"})
		return
	}
	if !found {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "推送令牌无效或已被重置"})
		return
	}
	if !sub.Enabled {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "推送已关闭,请在个人设置里开启"})
		return
	}
	ws, err := chatPushUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	conn := &chatPushConn{
		ws:        ws,
		username:  normalizeUsername(sub.Username),
		tokenHash: tokenHash,
		send:      make(chan []byte, chatPushSendBuffer),
		done:      make(chan struct{}),
	}
	s.push.add(conn)
	log.Printf("chat push client connected user=%s local_connections=%d", conn.username, s.push.count(conn.username))
	hello, _ := json.Marshal(map[string]any{
		"type":        "hello",
		"username":    conn.username,
		"server_time": time.Now().In(chatPushJST).Format(time.RFC3339),
	})
	conn.send <- hello
	go s.chatPushWritePump(conn)
	s.ensureChatPushListener(conn.username)
	s.chatPushReadPump(conn)
}

func (s *Service) chatPushWritePump(conn *chatPushConn) {
	ticker := time.NewTicker(chatPushPingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-conn.done:
			return
		case frame := <-conn.send:
			_ = conn.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := conn.ws.WriteMessage(websocket.TextMessage, frame); err != nil {
				conn.closeWith(websocket.CloseAbnormalClosure, "write failed")
				return
			}
		case <-ticker.C:
			if err := conn.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
				conn.closeWith(websocket.CloseAbnormalClosure, "ping failed")
				return
			}
		}
	}
}

func (s *Service) chatPushReadPump(conn *chatPushConn) {
	defer func() {
		conn.closeWith(websocket.CloseNormalClosure, "")
		remaining := s.push.remove(conn)
		if remaining == 0 {

			s.reconcileChatPush(context.Background(), conn.username)
		}
		log.Printf("chat push client disconnected user=%s local_connections=%d", conn.username, remaining)
	}()
	conn.ws.SetReadLimit(4096)
	_ = conn.ws.SetReadDeadline(time.Now().Add(chatPushPongTimeout))
	conn.ws.SetPongHandler(func(string) error {
		return conn.ws.SetReadDeadline(time.Now().Add(chatPushPongTimeout))
	})
	for {
		if _, _, err := conn.ws.ReadMessage(); err != nil {
			return
		}
		_ = conn.ws.SetReadDeadline(time.Now().Add(chatPushPongTimeout))
	}
}

func (s *Service) pushRoles(ctx context.Context, username string) ([]string, error) {
	if s.pushRolesFunc != nil {
		return s.pushRolesFunc(ctx, username)
	}
	if s.db == nil {
		return nil, nil
	}
	return pushTokenRBACRoles(ctx, s.db, username)
}
