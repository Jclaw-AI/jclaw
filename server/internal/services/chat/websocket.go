package chat

import (
	"bufio"
	"context"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const websocketGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

type chatWSHub struct {
	service *Service
	mu      sync.Mutex
	clients map[*chatWSClient]struct{}
}

type chatWSClient struct {
	hub    *chatWSHub
	conn   net.Conn
	userID string
	mu     sync.Mutex
}

func newChatWSHub() *chatWSHub {
	return &chatWSHub{clients: map[*chatWSClient]struct{}{}}
}

func (s *Service) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.resolveWebSocketUser(r)
	if !ok {
		http.Error(w, "Invalid token", http.StatusUnauthorized)
		return
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "websocket upgrade required", http.StatusBadRequest)
		return
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" {
		http.Error(w, "missing websocket key", http.StatusBadRequest)
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "websocket unsupported", http.StatusInternalServerError)
		return
	}
	conn, rw, err := hijacker.Hijack()
	if err != nil {
		return
	}
	accept := websocketAccept(key)
	_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	_, _ = rw.WriteString("Upgrade: websocket\r\n")
	_, _ = rw.WriteString("Connection: Upgrade\r\n")
	_, _ = rw.WriteString("Sec-WebSocket-Accept: " + accept + "\r\n\r\n")
	_ = rw.Flush()

	client := &chatWSClient{hub: s.hub, conn: conn, userID: userID}
	s.hub.add(client)
	client.sendJSON(map[string]any{"type": "system", "content": "connected"})
	client.readLoop(r)
}

func (s *Service) handleBroadcast(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	message := chatAnyString(body["message"])
	if message == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "no message"})
		return
	}
	if !s.broadcastTokenOK(chatAnyString(body["token"])) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return
	}
	delivered := s.hub.broadcast(map[string]any{"type": "status", "content": message})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "delivered": delivered})
}

func (s *Service) resolveWebSocketUser(r *http.Request) (string, bool) {
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	uid := strings.TrimSpace(r.URL.Query().Get("uid"))
	if s.broadcastTokenOK(token) {
		return firstString(uid, "admin"), true
	}
	if userID, ok := s.lookupLegacyUserToken(token); ok {
		return userID, true
	}
	if identity, ok := s.sessionIdentity(r); ok && identity.Username != "" {
		return identity.Username, true
	}
	if strings.TrimSpace(s.config.ChatToken) == "" && token != "" {
		return firstString(uid, "user"), true
	}
	return "", false
}

func (s *Service) broadcastTokenOK(token string) bool {
	expected := strings.TrimSpace(s.config.ChatToken)
	token = strings.TrimSpace(token)
	if expected == "" || token == "" || len(expected) != len(token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(expected)) == 1
}

func (s *Service) lookupLegacyUserToken(token string) (string, bool) {
	token = strings.TrimSpace(token)
	if token == "" || strings.TrimSpace(s.config.UsersFile) == "" {
		return "", false
	}
	body, err := os.ReadFile(s.config.UsersFile)
	if err != nil {
		return "", false
	}
	var users map[string]map[string]any
	if err := json.Unmarshal(body, &users); err != nil {
		return "", false
	}
	for email, user := range users {
		if chatAnyString(user["token"]) != token {
			continue
		}
		return firstString(chatAnyString(user["userId"]), chatAnyString(user["user_id"]), email), true
	}
	return "", false
}

func (h *chatWSHub) add(client *chatWSClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.clients[client] = struct{}{}
}

func (h *chatWSHub) remove(client *chatWSClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients, client)
}

func (h *chatWSHub) broadcast(payload map[string]any) int {
	h.mu.Lock()
	clients := make([]*chatWSClient, 0, len(h.clients))
	for client := range h.clients {
		clients = append(clients, client)
	}
	h.mu.Unlock()
	delivered := 0
	for _, client := range clients {
		if client.sendJSON(payload) == nil {
			delivered++
		}
	}
	return delivered
}

func (c *chatWSClient) readLoop(r *http.Request) {
	defer func() {
		c.hub.remove(c)
		_ = c.conn.Close()
	}()
	_ = c.conn.SetReadDeadline(time.Now().Add(24 * time.Hour))
	reader := bufio.NewReader(c.conn)
	for {
		opcode, payload, err := readWebSocketFrame(reader)
		if err != nil {
			return
		}
		switch opcode {
		case 0x1:
			c.handleText(r, payload)
		case 0x8:
			_ = c.writeFrame(0x8, nil)
			return
		case 0x9:
			_ = c.writeFrame(0xA, payload)
		}
	}
}

func (c *chatWSClient) handleText(r *http.Request, payload []byte) {
	var msg map[string]any
	if err := json.Unmarshal(payload, &msg); err != nil {
		_ = c.sendJSON(map[string]any{"type": "error", "content": "Parse error"})
		return
	}
	if chatAnyString(msg["type"]) != "message" {
		return
	}
	text := strings.TrimSpace(chatAnyString(msg["content"]))
	if text == "" {
		return
	}
	if strings.EqualFold(text, "/reset") {
		_ = c.sendJSON(map[string]any{"type": "system", "content": "会话已重置"})
		return
	}
	_ = c.sendJSON(map[string]any{"type": "status", "content": "AI 处理中..."})
	_ = c.sendJSON(map[string]any{"type": "start"})
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	req := r.Clone(ctx)
	reply, model, err := c.hub.service.generateAIReply(req, map[string]any{
		"message": text,
		"userId":  c.userID,
	})
	if err != nil {
		_ = c.sendJSON(map[string]any{"type": "error", "content": "AI error: " + err.Error()})
		return
	}
	_ = c.sendJSON(map[string]any{"type": "chunk", "content": reply})
	_ = c.sendJSON(map[string]any{"type": "done", "tps": model})
}

func (c *chatWSClient) sendJSON(payload map[string]any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return c.writeFrame(0x1, body)
}

func (c *chatWSClient) writeFrame(opcode byte, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	header := []byte{0x80 | opcode}
	length := len(payload)
	switch {
	case length < 126:
		header = append(header, byte(length))
	case length <= 65535:
		header = append(header, 126, byte(length>>8), byte(length))
	default:
		header = append(header, 127)
		var buf [8]byte
		binary.BigEndian.PutUint64(buf[:], uint64(length))
		header = append(header, buf[:]...)
	}
	if _, err := c.conn.Write(header); err != nil {
		return err
	}
	if length > 0 {
		_, err := c.conn.Write(payload)
		return err
	}
	return nil
}

func readWebSocketFrame(r *bufio.Reader) (byte, []byte, error) {
	var header [2]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	opcode := header[0] & 0x0F
	masked := header[1]&0x80 != 0
	length := uint64(header[1] & 0x7F)
	switch length {
	case 126:
		var buf [2]byte
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(buf[:]))
	case 127:
		var buf [8]byte
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(buf[:])
	}
	if length > 1<<20 {
		return 0, nil, fmt.Errorf("websocket frame too large")
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return opcode, payload, nil
}

func websocketAccept(key string) string {
	sum := sha1.Sum([]byte(key + websocketGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}
