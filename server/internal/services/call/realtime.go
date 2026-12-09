package call

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const pwaRealtimeWSPath = "/api/livekit/pwa-realtime-transcription/ws"
const callWebSocketGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

type pwaRealtimeTokenPayload struct {
	RoomName      string `json:"roomName"`
	ChannelID     string `json:"channelId"`
	CallSessionID string `json:"callSessionId,omitempty"`
	CallStartedAt int64  `json:"callStartedAtMs,omitempty"`
	UserID        string `json:"userId,omitempty"`
	Username      string `json:"username"`
	ExpiresAt     int64  `json:"exp"`
}

func (s *Service) handlePwaRealtimeToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	auth, ok := s.resolveCallBridgeAuth(w, r)
	if !ok {
		return
	}
	body, valid := readBodyMap(w, r)
	if !valid {
		return
	}
	roomName := firstString(stringFrom(body, "roomName"), stringFrom(body, "room"))
	channelID := firstString(stringFrom(body, "channelId"), stringFrom(body, "channel_id"))
	username := normalizeUsername(firstString(auth.Username, stringFrom(body, "requesterUsername"), stringFrom(body, "username")))
	if roomName == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "roomName required"})
		return
	}
	if channelID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "channelId required"})
		return
	}
	if username == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "username required"})
		return
	}
	ttlSec := int64(1800)
	if value := int64FromAny(body["ttlSec"]); value >= 60 && value <= 3600 {
		ttlSec = value
	}
	callSessionID := firstString(stringFrom(body, "callSessionId"), stringFrom(body, "call_session_id"), stringFrom(body, "rootPostId"), stringFrom(body, "root_post_id"))
	if err := s.queueCallSummaryPipeline(r.Context(), callSessionID); err != nil {
		log.Printf("[jclaw-call] queue realtime transcript session=%s: %v", callSessionID, err)
	}
	startedAt, startedAtFound := s.callStartedAt(r.Context(), callSessionID)
	var startedAtMs int64
	if startedAtFound {
		startedAtMs = startedAt.UnixMilli()
	}
	payload := pwaRealtimeTokenPayload{
		RoomName:      roomName,
		ChannelID:     channelID,
		CallSessionID: callSessionID,
		CallStartedAt: startedAtMs,
		UserID:        firstString(auth.UserID, stringFrom(body, "requesterUserId")),
		Username:      username,
		ExpiresAt:     time.Now().Unix() + ttlSec,
	}
	token, err := s.signPwaRealtimeToken(payload)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"token":         token,
		"callSessionId": callSessionID,
		"wsPath":        pwaRealtimeWSPath,
		"ttlSec":        ttlSec,
		"status":        s.pwaRealtimeStatusPayload(),
	})
}

func (s *Service) handlePwaRealtimeWebSocket(w http.ResponseWriter, r *http.Request) {
	payload, ok := s.verifyPwaRealtimeToken(r.URL.Query().Get("token"))
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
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
	accept := callWebSocketAccept(key)
	_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	_, _ = rw.WriteString("Upgrade: websocket\r\n")
	_, _ = rw.WriteString("Connection: Upgrade\r\n")
	_, _ = rw.WriteString("Sec-WebSocket-Accept: " + accept + "\r\n\r\n")
	_ = rw.Flush()
	client := &pwaRealtimeClient{service: s, conn: conn, payload: payload}
	s.realtime.add(client)
	client.sendJSON(map[string]any{
		"type":            "realtime_transcription_status",
		"status":          "connected",
		"room":            payload.RoomName,
		"call_session_id": payload.CallSessionID,
		"username":        payload.Username,
	})
	client.readLoop()
}

type pwaRealtimeClient struct {
	service *Service
	conn    net.Conn
	payload pwaRealtimeTokenPayload
	asr     realtimeStream

	asrUnavailable bool
	mu             sync.Mutex
}

type pwaRealtimeHub struct {
	mu         sync.Mutex
	clients    map[*pwaRealtimeClient]struct{}
	transcript *realtimeTranscriptBuffer
}

func newPwaRealtimeHub() *pwaRealtimeHub {
	return &pwaRealtimeHub{clients: map[*pwaRealtimeClient]struct{}{}, transcript: newRealtimeTranscriptBuffer()}
}

func (c *pwaRealtimeClient) readLoop() {
	defer func() {
		c.service.realtime.remove(c)
		if c.asr != nil {
			c.asr.finishGracefully(realtimeFinishTimeout())
		}
		_ = c.conn.Close()
	}()
	reader := bufio.NewReader(c.conn)
	for {
		opcode, payload, err := readCallWebSocketFrame(reader)
		if err != nil {
			return
		}
		switch opcode {
		case 0x1:
			c.handleText(payload)
		case 0x2:
			c.handleAudio(payload)
		case 0x8:
			_ = c.writeFrame(0x8, nil)
			return
		case 0x9:
			_ = c.writeFrame(0xA, payload)
		}
	}
}

func (c *pwaRealtimeClient) handleText(payload []byte) {
	var msg map[string]any
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}
	if chatType := strings.TrimSpace(stringFromAny(msg["type"])); chatType == "finish" {
		if c.asr != nil {
			c.asr.requestFinish()
		}
		_ = c.sendJSON(map[string]any{"type": "realtime_transcription_status", "status": "finishing"})
	}
}

func (c *pwaRealtimeClient) handleAudio(payload []byte) {
	if !boolEnv("PWA_REALTIME_TRANSCRIPTION_ENABLED", true) {
		_ = c.sendJSON(map[string]any{"type": "realtime_transcription_status", "status": "disabled", "message": "PWA realtime transcription disabled"})
		return
	}
	if c.asrUnavailable {
		return
	}
	if c.asr == nil {
		if !c.service.asrEnabled() {
			c.asrUnavailable = true
			_ = c.sendJSON(map[string]any{"type": "realtime_transcription_status", "status": "disabled", "message": "speech-to-text is not configured"})
			return
		}
		stream := newChunkedRealtimeStream(c)
		stream.start()
		c.asr = stream
	}
	c.asr.sendAudio(payload)
}

func (c *pwaRealtimeClient) sendJSON(payload map[string]any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return c.writeFrame(0x1, body)
}

func (c *pwaRealtimeClient) writeFrame(opcode byte, payload []byte) error {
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

func (h *pwaRealtimeHub) add(client *pwaRealtimeClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.clients[client] = struct{}{}
}

func (h *pwaRealtimeHub) remove(client *pwaRealtimeClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients, client)
}

func (h *pwaRealtimeHub) broadcastCaption(source *pwaRealtimeClient, segment realtimeCaptionSegment) {
	h.mu.Lock()
	clients := make([]*pwaRealtimeClient, 0, len(h.clients))
	for client := range h.clients {
		if client.payload.RoomName == source.payload.RoomName && client.payload.CallSessionID == source.payload.CallSessionID {
			clients = append(clients, client)
		}
	}
	h.mu.Unlock()
	payload := map[string]any{
		"type":            "realtime_caption",
		"room":            source.payload.RoomName,
		"call_session_id": source.payload.CallSessionID,
		"username":        source.payload.Username,
		"text":            segment.Text,
		"final":           segment.Final,
		"start_ms":        segment.StartMs,
		"end_ms":          segment.EndMs,
		"captured_at":     segment.CapturedAt.UTC().Format(time.RFC3339Nano),
		"call_offset_ms":  segment.CallOffsetMs,
		"stream_id":       segment.StreamID,
		"sequence":        segment.Sequence,
	}
	for _, client := range clients {
		_ = client.sendJSON(payload)
	}

	if segment.Final && h.transcript != nil {
		stored := realtimeTranscriptSegment{
			Username:     source.payload.Username,
			StreamID:     segment.StreamID,
			Sequence:     segment.Sequence,
			StartMs:      segment.StartMs,
			EndMs:        segment.EndMs,
			CapturedAt:   segment.CapturedAt,
			CallOffsetMs: segment.CallOffsetMs,
			Text:         segment.Text,
		}
		h.transcript.append(source.payload.CallSessionID, stored)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := source.service.persistRealtimeTranscriptSegment(ctx, source.payload.CallSessionID, stored); err != nil {
			log.Printf("[jclaw-call] persist realtime transcript session=%s stream=%s sequence=%d: %v", source.payload.CallSessionID, segment.StreamID, segment.Sequence, err)
		}
	}
}

type realtimeCaptionSegment struct {
	Text         string
	StartMs      int64
	EndMs        int64
	Final        bool
	StreamID     string
	Sequence     int64
	CapturedAt   time.Time
	CallOffsetMs int64
}

func (s *Service) signPwaRealtimeToken(payload pwaRealtimeTokenPayload) (string, error) {
	secret := firstString(s.config.CallsBridgeToken, env("CALLS_BRIDGE_SHARED_TOKEN", ""), env("CHAT_TOKEN", ""))
	if secret == "" {
		return "", badRequest("CALLS_BRIDGE_SHARED_TOKEN or CHAT_TOKEN required")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(encoded))
	return encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (s *Service) verifyPwaRealtimeToken(token string) (pwaRealtimeTokenPayload, bool) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 2 {
		return pwaRealtimeTokenPayload{}, false
	}
	secret := firstString(s.config.CallsBridgeToken, env("CALLS_BRIDGE_SHARED_TOKEN", ""), env("CHAT_TOKEN", ""))
	if secret == "" {
		return pwaRealtimeTokenPayload{}, false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(parts[0]))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if len(expected) != len(parts[1]) || subtle.ConstantTimeCompare([]byte(expected), []byte(parts[1])) != 1 {
		return pwaRealtimeTokenPayload{}, false
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return pwaRealtimeTokenPayload{}, false
	}
	var payload pwaRealtimeTokenPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return pwaRealtimeTokenPayload{}, false
	}
	if payload.ExpiresAt < time.Now().Unix() || payload.RoomName == "" || payload.ChannelID == "" || payload.Username == "" {
		return pwaRealtimeTokenPayload{}, false
	}
	return payload, true
}

func readCallWebSocketFrame(r *bufio.Reader) (byte, []byte, error) {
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
	if length > 4<<20 {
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

func callWebSocketAccept(key string) string {
	sum := sha1.Sum([]byte(key + callWebSocketGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func randomRealtimeTaskID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		fallback := sha256.Sum256([]byte(fmt.Sprintf("realtime-task-%d", time.Now().UnixNano())))
		copy(buf[:], fallback[:16])
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", buf[0:4], buf[4:6], buf[6:8], buf[8:10], buf[10:16])
}

func int64FromAny(value any) int64 {
	switch typed := value.(type) {
	case float64:
		return int64(typed)
	case int64:
		return typed
	case int:
		return int64(typed)
	case string:
		var out int64
		_, _ = fmt.Sscanf(strings.TrimSpace(typed), "%d", &out)
		return out
	default:
		return 0
	}
}
