// Package eventhub is the per-user realtime event stream (SSE) that browsers
// subscribe to at /api/desktop/events. Services publish events to it through
// the token-protected /api/internal/desktop-events endpoint.
package eventhub

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	heartbeatInterval = 25 * time.Second
	historyLimit      = 256
	historyTTL        = 5 * time.Minute
	queueLimit        = 512
	maxPublishBody    = 1 << 20
)

// IdentityFunc returns the signed-in username for a browser request.
type IdentityFunc func(r *http.Request) (username string, ok bool)

type event struct {
	id        uint64
	name      string
	body      []byte
	createdAt time.Time
}

type client struct {
	username    string
	connectedAt string
	writer      http.ResponseWriter
	queue       chan event
	done        chan struct{}
	closeOnce   sync.Once
}

func (c *client) disconnect() { c.closeOnce.Do(func() { close(c.done) }) }

// Hub fans events out to connected clients and keeps a short replay history.
type Hub struct {
	identity IdentityFunc
	token    string

	mu      sync.Mutex
	nextID  uint64
	clients map[string]map[*client]struct{}
	history map[string][]event
}

// New creates a hub. token protects the publish endpoint; an empty token
// disables publishing.
func New(identity IdentityFunc, token string) *Hub {
	return &Hub{
		identity: identity,
		token:    strings.TrimSpace(token),
		clients:  map[string]map[*client]struct{}{},
		history:  map[string][]event{},
	}
}

// Register mounts the subscribe and publish endpoints.
func (h *Hub) Register(mux *http.ServeMux) {
	mux.HandleFunc("/api/desktop/events", h.HandleSubscribe)
	mux.HandleFunc("/api/internal/desktop-events", h.HandlePublish)
}

// Delivery reports how many open connections received an event.
type Delivery struct {
	Users     []string       `json:"users"`
	Delivered int            `json:"delivered"`
	PerUser   map[string]int `json:"per_user"`
}

// HandleSubscribe streams events for the signed-in user.
func (h *Hub) HandleSubscribe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	username, ok := "", false
	if h.identity != nil {
		username, ok = h.identity(r)
	}
	username = normalizeUsername(username)
	if !ok || username == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	c, replay, gap := h.register(username, w, lastEventID(r))
	defer h.unregister(c)
	if !writeControl(c, "ready", map[string]any{
		"ok": true, "username": username, "connected_at": c.connectedAt, "replay_pending": len(replay) > 0,
	}) {
		return
	}
	for _, ev := range replay {
		if !writeEvent(c, ev) {
			return
		}
	}
	if !writeControl(c, "replay-complete", map[string]any{"replayed": len(replay), "replay_gap": gap}) {
		return
	}
	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-c.done:
			return
		case ev := <-c.queue:
			if !writeEvent(c, ev) {
				return
			}
		case now := <-ticker.C:
			if !writeControl(c, "heartbeat", map[string]any{"at": now.UTC().Format(time.RFC3339)}) {
				return
			}
		}
	}
}

// HandlePublish accepts {"kind", "recipients", "payload"} from other services.
func (h *Hub) HandlePublish(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if !h.validToken(tokenFromRequest(r)) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid internal token"})
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxPublishBody+1))
	if err != nil || len(raw) > maxPublishBody {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid body"})
		return
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	payload, _ := body["payload"].(map[string]any)
	kind := strings.TrimSpace(stringOf(body["kind"]))
	if kind == "" {
		kind = strings.TrimSpace(stringOf(payload["kind"]))
	}
	if !kindAllowed(kind) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported desktop event kind"})
		return
	}
	var result Delivery
	if kind == "chat-reconcile" {
		result = h.broadcastReconcile()
	} else {
		recipients := uniqueRecipients(body["recipients"])
		if len(recipients) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "recipients required"})
			return
		}
		out := map[string]any{}
		for k, v := range payload {
			out[k] = v
		}
		out["kind"] = kind
		result = h.Deliver(recipients, out, kind)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "kind": kind, "recipients": result.Users, "delivered": result.Delivered, "per_user": result.PerUser,
	})
}

// Deliver sends an event to every open connection of the given users.
func (h *Hub) Deliver(recipients []string, payload map[string]any, name string) Delivery {
	users := uniqueRecipients(recipients)
	perUser := map[string]int{}
	total := 0
	for _, username := range users {
		n := h.record(username, name, payload)
		total += n
		perUser[username] = n
	}
	return Delivery{Users: users, Delivered: total, PerUser: perUser}
}

func (h *Hub) register(username string, w http.ResponseWriter, last uint64) (*client, []event, bool) {
	c := &client{
		username:    username,
		connectedAt: time.Now().UTC().Format(time.RFC3339),
		writer:      w,
		queue:       make(chan event, queueLimit),
		done:        make(chan struct{}),
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.clients[username] == nil {
		h.clients[username] = map[*client]struct{}{}
	}
	h.clients[username][c] = struct{}{}
	history := h.pruneLocked(username, time.Now())
	replay := make([]event, 0, len(history))
	gap := last > 0 && (len(history) == 0 || last > history[len(history)-1].id)
	if last > 0 {
		if len(history) > 0 && last < history[0].id-1 {
			gap = true
		}
		for _, ev := range history {
			if ev.id > last {
				replay = append(replay, ev)
			}
		}
	}
	return c, replay, gap
}

func (h *Hub) unregister(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.removeLocked(c)
	c.disconnect()
}

func (h *Hub) removeLocked(c *client) {
	set := h.clients[c.username]
	delete(set, c)
	if len(set) == 0 {
		delete(h.clients, c.username)
	}
}

func (h *Hub) record(username, name string, payload map[string]any) int {
	body, _ := json.Marshal(payload)
	now := time.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	// Wall-clock seeding keeps IDs increasing across restarts; the counter
	// keeps them strictly increasing within one process.
	if seed := uint64(now.UnixNano()); seed > h.nextID {
		h.nextID = seed
	} else {
		h.nextID++
	}
	ev := event{id: h.nextID, name: name, body: body, createdAt: now}
	username = normalizeUsername(username)
	history := append(h.pruneLocked(username, now), ev)
	if len(history) > historyLimit {
		history = append([]event(nil), history[len(history)-historyLimit:]...)
	}
	h.history[username] = history
	delivered := 0
	for c := range h.clients[username] {
		select {
		case c.queue <- ev:
			delivered++
		default:
			// A saturated connection cannot keep ordering: drop it so the
			// next connection replays from history.
			h.removeLocked(c)
			c.disconnect()
		}
	}
	return delivered
}

func (h *Hub) broadcastReconcile() Delivery {
	h.mu.Lock()
	users := make([]string, 0, len(h.clients))
	for username := range h.clients {
		users = append(users, username)
	}
	h.mu.Unlock()
	sort.Strings(users)
	return h.Deliver(users, map[string]any{"kind": "chat-reconcile"}, "chat-reconcile")
}

func (h *Hub) pruneLocked(username string, now time.Time) []event {
	history := h.history[username]
	cutoff := now.Add(-historyTTL)
	first := 0
	for first < len(history) && history[first].createdAt.Before(cutoff) {
		first++
	}
	if first > 0 {
		history = append([]event(nil), history[first:]...)
		h.history[username] = history
	}
	return history
}

func (h *Hub) validToken(got string) bool {
	got = strings.TrimSpace(got)
	if h.token == "" || got == "" || len(got) != len(h.token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(h.token)) == 1
}

func writeEvent(c *client, ev event) bool {
	return writeFrame(c.writer, "id: "+strconv.FormatUint(ev.id, 10)+"\nevent: "+ev.name+"\ndata: "+string(ev.body)+"\n\n")
}

func writeControl(c *client, name string, payload map[string]any) bool {
	body, _ := json.Marshal(payload)
	return writeFrame(c.writer, "event: "+name+"\ndata: "+string(body)+"\n\n")
}

func writeFrame(w http.ResponseWriter, frame string) bool {
	if _, err := io.WriteString(w, frame); err != nil {
		return false
	}
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	return true
}

func lastEventID(r *http.Request) uint64 {
	value := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if value == "" {
		value = lastEventIDQuery(r.URL.RawQuery)
	}
	if value == "" {
		return 0
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return 0
		}
	}
	id, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0
	}
	return id
}

func lastEventIDQuery(rawQuery string) string {
	for _, field := range strings.Split(rawQuery, "&") {
		rawKey, rawValue, _ := strings.Cut(field, "=")
		key, err := url.QueryUnescape(rawKey)
		if err != nil || key != "last_event_id" {
			continue
		}
		// PathUnescape keeps '+', so a signed value cannot pass as decimal.
		value, err := url.PathUnescape(rawValue)
		if err != nil {
			return ""
		}
		return value
	}
	return ""
}

func tokenFromRequest(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[len("Bearer "):])
	}
	return strings.TrimSpace(r.Header.Get("X-JClaw-Internal-Token"))
}

func normalizeUsername(value string) string {
	return strings.TrimLeft(strings.ToLower(strings.TrimSpace(value)), "@")
}

func uniqueRecipients(value any) []string {
	var raw []string
	switch typed := value.(type) {
	case []string:
		raw = typed
	case []any:
		for _, item := range typed {
			raw = append(raw, stringOf(item))
		}
	default:
		if text := stringOf(typed); text != "" {
			raw = strings.Split(text, ",")
		}
	}
	seen := map[string]struct{}{}
	out := []string{}
	for _, item := range raw {
		username := normalizeUsername(item)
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

func kindAllowed(kind string) bool {
	switch kind {
	case "chat-message", "notification-feed-updated", "incoming-call", "call-answered", "call-cancel", "call-declined", "call-ended",
		"call-join-requested", "call-join-approved", "call-join-declined", "presence.changed", "chat-reconcile":
		return true
	}
	return false
}

func stringOf(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	return ""
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
