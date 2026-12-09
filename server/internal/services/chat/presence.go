package chat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

const presenceKeyPrefix = "jclaw:presence:v1:"

type presenceState string

const (
	presenceOnline  presenceState = "online"
	presenceAway    presenceState = "away"
	presenceOffline presenceState = "offline"
)

type presenceSession struct {
	Username  string        `json:"username"`
	SessionID string        `json:"session_id"`
	Platform  string        `json:"platform"`
	DeviceID  string        `json:"device_id,omitempty"`
	State     presenceState `json:"state"`
	UpdatedAt time.Time     `json:"updated_at"`
	ExpiresAt time.Time     `json:"expires_at"`
}

type presenceView struct {
	Username   string        `json:"username"`
	State      presenceState `json:"state"`
	LastSeenAt string        `json:"last_seen_at,omitempty"`
	UpdatedAt  string        `json:"updated_at,omitempty"`
	Version    int64         `json:"version"`
	Devices    int           `json:"devices"`
}

type presenceStore interface {
	Put(context.Context, presenceSession, time.Duration) (int64, error)
	Delete(context.Context, string, string) (int64, error)
	Sessions(context.Context, string, time.Time) ([]presenceSession, error)
	LastSeen(context.Context, string) (time.Time, error)
	Version(context.Context, string) (int64, error)
	BumpVersion(context.Context, string) (int64, error)
}

type presenceBatchStore interface {
	BatchSessions(context.Context, []string, time.Time) (map[string][]presenceSession, map[string]time.Time, map[string]int64, error)
}

type presenceDiscoverableStore interface {
	Usernames(context.Context) ([]string, error)
}

type presenceService struct {
	owner        *Service
	store        presenceStore
	ttl          time.Duration
	mu           sync.Mutex
	last         map[string]presenceState
	stop         context.CancelFunc
	done         chan struct{}
	recipients   []string
	recipientsAt time.Time
	closeOnce    sync.Once
}

func newPresenceService(owner *Service, config Config) *presenceService {
	ttl := config.PresenceTTL
	if ttl < 30*time.Second {
		ttl = 75 * time.Second
	}
	var store presenceStore = newMemoryPresenceStore()
	if client := newRedisCacheClient(config.PresenceRedisAddr, config.PresenceRedisURL); client != nil {
		store = &redisPresenceStore{client: client}
	}
	p := &presenceService{owner: owner, store: store, ttl: ttl, last: map[string]presenceState{}, done: make(chan struct{})}
	if owner != nil {
		ctx, cancel := context.WithCancel(context.Background())
		p.stop = cancel
		go p.runExpiryScanner(ctx)
	} else {
		close(p.done)
	}
	return p
}

func (p *presenceService) close() {
	if p == nil || p.stop == nil {
		return
	}
	p.closeOnce.Do(func() {
		p.stop()
		<-p.done
	})
}

func (p *presenceService) runExpiryScanner(ctx context.Context) {
	defer close(p.done)
	interval := p.ttl / 3
	if interval > 25*time.Second {
		interval = 25 * time.Second
	}
	if interval < time.Second {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.sweepExpired(ctx)
		}
	}
}

func (p *presenceService) sweepExpired(parent context.Context) {
	p.mu.Lock()
	usernames := make([]string, 0, len(p.last))
	for username, state := range p.last {
		if state != presenceOffline {
			usernames = append(usernames, username)
		}
	}
	p.mu.Unlock()
	if discoverable, ok := p.store.(presenceDiscoverableStore); ok {
		ctx, cancel := context.WithTimeout(parent, 5*time.Second)
		discovered, err := discoverable.Usernames(ctx)
		cancel()
		if err != nil {
			log.Printf("[presence] expiry user discovery failed: %v", err)
		} else {
			usernames = append(usernames, discovered...)
		}
	}
	usernames = uniquePresenceNames(usernames, 5000)
	if len(usernames) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	views, err := p.snapshots(ctx, usernames)
	if err != nil {
		log.Printf("[presence] expiry scan failed users=%d error=%v", len(usernames), err)
		return
	}
	for _, view := range views {
		p.reconcile(ctx, view)
	}
}

func (s *Service) handlePresenceHeartbeat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	s.handlePresenceMutation(w, r, false)
}

func (s *Service) handlePresenceState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	s.handlePresenceMutation(w, r, true)
}

func (s *Service) handlePresenceMutation(w http.ResponseWriter, r *http.Request, explicit bool) {
	identity, ok := s.signedSessionIdentity(w, r)
	if !ok {
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	rawState := strings.ToLower(firstString(chatAnyString(body["state"]), "online"))
	state := presenceOnline
	switch rawState {
	case "online", "active", "foreground":
		state = presenceOnline
	case "away", "idle":
		state = presenceAway
	case "offline", "background", "signed_out":
		state = presenceOffline
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid presence state"})
		return
	}
	sessionID := presenceSessionID(identity, body)
	if sessionID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "session identity required"})
		return
	}
	view, err := s.presence.update(r.Context(), identity, sessionID, state, explicit)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "presence unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "presence": view, "heartbeat_interval_seconds": 25, "ttl_seconds": int(s.presence.ttl.Seconds())})
}

func presenceSessionID(identity requestauth.Identity, body map[string]any) string {
	device := firstString(chatAnyString(body["device_id"]), identity.DeviceID, identity.ClientName)
	if len(device) > 128 {
		device = device[:128]
	}
	platform := firstString(identity.ClientPlatform, chatAnyString(body["platform"]), "legacy")
	if value := strings.TrimSpace(identity.SessionID); value != "" {
		if device == "" {
			return value
		}
		return value + ":" + platform + ":" + device
	}
	if device == "" {
		return ""
	}
	return platform + ":" + device
}

func (s *Service) handlePresenceSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.signedSessionIdentity(w, r)
	if !ok {
		return
	}
	names := splitCSV(r.URL.Query().Get("usernames"))
	if scoped, strict := s.people.(ScopedContactDirectory); strict {
		contacts, err := scoped.ListVisibleTo(r.Context(), identity.Username)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "directory unavailable"})
			return
		}
		allowed := map[string]struct{}{normalizeUsername(identity.Username): {}}
		for _, contact := range contacts {
			if contact.Active {
				allowed[normalizeUsername(contact.Username)] = struct{}{}
			}
		}
		if len(names) == 0 {
			for username := range allowed {
				names = append(names, username)
			}
		} else {
			filtered := names[:0]
			for _, username := range names {
				if _, ok := allowed[normalizeUsername(username)]; ok {
					filtered = append(filtered, username)
				}
			}
			names = filtered
		}
	} else if len(names) == 0 {
		contacts, err := s.people.List(r.Context())
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "directory unavailable"})
			return
		}
		for _, contact := range contacts {
			if contact.Active {
				names = append(names, contact.Username)
			}
		}
	}

	names, err := s.chatFilterUsernames(r.Context(), identity, names)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "company boundary unavailable"})
		return
	}
	names = append(names, identity.Username)
	names = uniquePresenceNames(names, 500)
	items, err := s.presence.snapshots(r.Context(), names)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "presence unavailable"})
		return
	}
	for _, view := range items {
		s.presence.reconcile(r.Context(), view)
	}
	writeJSON(w, http.StatusOK, map[string]any{"presence": items, "now": time.Now().UTC().Format(time.RFC3339Nano)})
}

func uniquePresenceNames(values []string, limit int) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = normalizeUsername(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
		if len(out) >= limit {
			break
		}
	}
	sort.Strings(out)
	return out
}

func (p *presenceService) update(ctx context.Context, identity requestauth.Identity, sessionID string, state presenceState, explicit bool) (presenceView, error) {
	username := normalizeUsername(identity.Username)
	before, err := p.snapshot(ctx, username)
	if err != nil {
		return presenceView{}, err
	}
	if state == presenceOffline {
		_, err = p.store.Delete(ctx, username, sessionID)
	} else {
		now := time.Now().UTC()
		_, err = p.store.Put(ctx, presenceSession{Username: username, SessionID: sessionID, Platform: firstString(identity.ClientPlatform, "unknown"), DeviceID: identity.DeviceID, State: state, UpdatedAt: now, ExpiresAt: now.Add(p.ttl)}, p.ttl)
	}
	if err != nil {
		return presenceView{}, err
	}
	after, err := p.snapshot(ctx, username)
	if err != nil {
		return presenceView{}, err
	}
	if before.State != after.State || explicit {
		p.publish(after)
	}
	return after, nil
}

func (p *presenceService) snapshot(ctx context.Context, username string) (presenceView, error) {
	username = normalizeUsername(username)
	now := time.Now().UTC()
	sessions, err := p.store.Sessions(ctx, username, now)
	if err != nil {
		return presenceView{}, err
	}
	state := presenceOffline
	var updated time.Time
	for _, session := range sessions {
		if session.UpdatedAt.After(updated) {
			updated = session.UpdatedAt
		}
		if session.State == presenceOnline {
			state = presenceOnline
		} else if state == presenceOffline && session.State == presenceAway {
			state = presenceAway
		}
	}
	lastSeen, _ := p.store.LastSeen(ctx, username)
	version, err := p.store.Version(ctx, username)
	if err != nil {
		return presenceView{}, err
	}
	view := presenceView{Username: username, State: state, Version: version, Devices: len(sessions)}
	if !updated.IsZero() {
		view.UpdatedAt = updated.Format(time.RFC3339Nano)
	}
	if !lastSeen.IsZero() {
		view.LastSeenAt = lastSeen.Format(time.RFC3339Nano)
	}
	return view, nil
}

func (p *presenceService) snapshots(ctx context.Context, usernames []string) ([]presenceView, error) {
	now := time.Now().UTC()
	if batch, ok := p.store.(presenceBatchStore); ok {
		sessionsByUser, lastSeenByUser, versionsByUser, err := batch.BatchSessions(ctx, usernames, now)
		if err != nil {
			return nil, err
		}
		out := make([]presenceView, 0, len(usernames))
		for _, username := range usernames {
			out = append(out, presenceViewFromSessions(username, sessionsByUser[username], lastSeenByUser[username], versionsByUser[username]))
		}
		return out, nil
	}
	out := make([]presenceView, 0, len(usernames))
	for _, username := range usernames {
		view, err := p.snapshot(ctx, username)
		if err != nil {
			return nil, err
		}
		out = append(out, view)
	}
	return out, nil
}

func presenceViewFromSessions(username string, sessions []presenceSession, lastSeen time.Time, version int64) presenceView {
	state := presenceOffline
	var updated time.Time
	for _, session := range sessions {
		if session.UpdatedAt.After(updated) {
			updated = session.UpdatedAt
		}
		if session.State == presenceOnline {
			state = presenceOnline
		} else if state == presenceOffline && session.State == presenceAway {
			state = presenceAway
		}
	}
	view := presenceView{Username: normalizeUsername(username), State: state, Version: version, Devices: len(sessions)}
	if !updated.IsZero() {
		view.UpdatedAt = updated.Format(time.RFC3339Nano)
	}
	if !lastSeen.IsZero() {
		view.LastSeenAt = lastSeen.Format(time.RFC3339Nano)
	}
	return view
}

func (p *presenceService) reconcile(ctx context.Context, view presenceView) {
	p.mu.Lock()
	previous, known := p.last[view.Username]
	if !known {
		p.last[view.Username] = view.State
	}
	p.mu.Unlock()
	if !known {
		return
	}
	if known && previous != view.State {
		version, err := p.store.BumpVersion(ctx, view.Username)
		if err != nil {
			log.Printf("[presence] version bump failed username=%s state=%s error=%v", view.Username, view.State, err)
			return
		}
		view.Version = version
		p.publish(view)
	}
}

func (p *presenceService) publish(view presenceView) {
	if p == nil || p.owner == nil {
		return
	}
	p.mu.Lock()
	if p.last[view.Username] == view.State {
		p.mu.Unlock()
		return
	}
	p.last[view.Username] = view.State
	p.mu.Unlock()
	go p.owner.postPresenceEvent(view)
}

func (s *Service) postPresenceEvent(view presenceView) {
	if strings.TrimSpace(s.config.EventsURL) == "" || strings.TrimSpace(s.config.InternalEventToken) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	recipients, err := s.presence.eventRecipients(ctx)
	if err != nil {
		log.Printf("[presence] list recipients failed: %v", err)
		return
	}

	if recipients, err = s.companyResolver().FilterAudienceForChat(ctx, view.Username, recipients); err != nil {
		log.Printf("[presence] company boundary unavailable, event dropped: %v", err)
		return
	}
	payload := map[string]any{"kind": "presence.changed", "username": view.Username, "state": view.State, "last_seen_at": view.LastSeenAt, "updated_at": view.UpdatedAt, "version": view.Version, "devices": view.Devices}
	s.postDesktopEvent(ctx, "presence.changed", recipients, payload)
}

func (p *presenceService) eventRecipients(ctx context.Context) ([]string, error) {
	now := time.Now()
	p.mu.Lock()
	if len(p.recipients) > 0 && now.Sub(p.recipientsAt) < 30*time.Second {
		cached := append([]string(nil), p.recipients...)
		p.mu.Unlock()
		return cached, nil
	}
	p.mu.Unlock()
	contacts, err := p.owner.people.List(ctx)
	if err != nil {
		p.mu.Lock()
		cached := append([]string(nil), p.recipients...)
		p.mu.Unlock()
		if len(cached) > 0 {
			return cached, nil
		}
		return nil, err
	}
	recipients := make([]string, 0, len(contacts))
	for _, contact := range contacts {
		if contact.Active {
			recipients = append(recipients, normalizeUsername(contact.Username))
		}
	}
	recipients = uniquePresenceNames(recipients, 2000)
	p.mu.Lock()
	p.recipients = append([]string(nil), recipients...)
	p.recipientsAt = now
	p.mu.Unlock()
	return recipients, nil
}

func (s *Service) postDesktopEvent(ctx context.Context, kind string, recipients []string, payload map[string]any) {
	body, _ := json.Marshal(map[string]any{"kind": kind, "recipients": recipients, "payload": payload})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(s.config.EventsURL, "/")+"/api/internal/desktop-events", strings.NewReader(string(body)))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.config.InternalEventToken)
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		log.Printf("[presence] event dispatch failed: %v", err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Printf("[presence] event dispatch rejected: HTTP %d", resp.StatusCode)
	}
}

type memoryPresenceStore struct {
	mu       sync.Mutex
	sessions map[string]presenceSession
	lastSeen map[string]time.Time
	versions map[string]int64
}

func newMemoryPresenceStore() *memoryPresenceStore {
	return &memoryPresenceStore{sessions: map[string]presenceSession{}, lastSeen: map[string]time.Time{}, versions: map[string]int64{}}
}

func presenceMemoryKey(username, sessionID string) string {
	return normalizeUsername(username) + "\x00" + sessionID
}

func (m *memoryPresenceStore) Put(_ context.Context, session presenceSession, _ time.Duration) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	session.Username = normalizeUsername(session.Username)
	m.sessions[presenceMemoryKey(session.Username, session.SessionID)] = session
	m.lastSeen[session.Username] = session.UpdatedAt
	m.versions[session.Username]++
	return m.versions[session.Username], nil
}
func (m *memoryPresenceStore) Delete(_ context.Context, username, sessionID string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	username = normalizeUsername(username)
	delete(m.sessions, presenceMemoryKey(username, sessionID))
	m.lastSeen[username] = time.Now().UTC()
	m.versions[username]++
	return m.versions[username], nil
}
func (m *memoryPresenceStore) Sessions(_ context.Context, username string, now time.Time) ([]presenceSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []presenceSession{}
	for key, session := range m.sessions {
		if !session.ExpiresAt.After(now) {
			delete(m.sessions, key)
			continue
		}
		if session.Username == normalizeUsername(username) {
			out = append(out, session)
		}
	}
	return out, nil
}
func (m *memoryPresenceStore) LastSeen(_ context.Context, username string) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastSeen[normalizeUsername(username)], nil
}
func (m *memoryPresenceStore) Version(_ context.Context, username string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.versions[normalizeUsername(username)], nil
}
func (m *memoryPresenceStore) BumpVersion(_ context.Context, username string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	username = normalizeUsername(username)
	m.versions[username]++
	return m.versions[username], nil
}
func (m *memoryPresenceStore) Usernames(_ context.Context) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.lastSeen))
	for username := range m.lastSeen {
		out = append(out, username)
	}
	return uniquePresenceNames(out, 5000), nil
}

type redisPresenceStore struct{ client *redisCacheClient }

func presenceEncoded(value string) string { return base64.RawURLEncoding.EncodeToString([]byte(value)) }
func presenceSessionKey(username, sessionID string) string {
	return presenceKeyPrefix + "session:" + presenceEncoded(normalizeUsername(username)) + ":" + presenceEncoded(sessionID)
}
func presenceSessionPattern(username string) string {
	return presenceKeyPrefix + "session:" + presenceEncoded(normalizeUsername(username)) + ":*"
}
func presenceLastSeenKey(username string) string {
	return presenceKeyPrefix + "last:" + presenceEncoded(normalizeUsername(username))
}
func presenceVersionKey(username string) string {
	return presenceKeyPrefix + "version:" + presenceEncoded(normalizeUsername(username))
}

func (r *redisPresenceStore) Put(ctx context.Context, session presenceSession, ttl time.Duration) (int64, error) {
	body, _ := json.Marshal(session)
	result, err := r.client.do(ctx, "EVAL", `
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
redis.call('SET', KEYS[2], ARGV[3])
return redis.call('INCR', KEYS[3])`, "3", presenceSessionKey(session.Username, session.SessionID), presenceLastSeenKey(session.Username), presenceVersionKey(session.Username), string(body), strconv.FormatInt(max(ttl.Milliseconds(), 1), 10), session.UpdatedAt.Format(time.RFC3339Nano))
	if err != nil {
		return 0, err
	}
	version, ok := result.(int64)
	if !ok {
		return 0, errors.New("invalid redis presence version")
	}
	return version, nil
}
func (r *redisPresenceStore) Delete(ctx context.Context, username, sessionID string) (int64, error) {
	result, err := r.client.do(ctx, "EVAL", `
redis.call('DEL', KEYS[1])
redis.call('SET', KEYS[2], ARGV[1])
return redis.call('INCR', KEYS[3])`, "3", presenceSessionKey(username, sessionID), presenceLastSeenKey(username), presenceVersionKey(username), time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return 0, err
	}
	version, ok := result.(int64)
	if !ok {
		return 0, errors.New("invalid redis presence version")
	}
	return version, nil
}
func (r *redisPresenceStore) Sessions(ctx context.Context, username string, now time.Time) ([]presenceSession, error) {
	keys, err := r.scan(ctx, presenceSessionPattern(username))
	if err != nil {
		return nil, err
	}
	out := make([]presenceSession, 0, len(keys))
	for _, key := range keys {
		raw, err := r.client.get(ctx, key)
		if err != nil || raw == "" {
			continue
		}
		var session presenceSession
		if json.Unmarshal([]byte(raw), &session) == nil && session.ExpiresAt.After(now) {
			out = append(out, session)
		}
	}
	return out, nil
}
func (r *redisPresenceStore) LastSeen(ctx context.Context, username string) (time.Time, error) {
	raw, err := r.client.get(ctx, presenceLastSeenKey(username))
	if err != nil {
		return time.Time{}, err
	}
	value, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, nil
	}
	return value, nil
}
func (r *redisPresenceStore) Version(ctx context.Context, username string) (int64, error) {
	raw, err := r.client.get(ctx, presenceVersionKey(username))
	if err != nil || raw == "" {
		return 0, err
	}
	version, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, nil
	}
	return version, nil
}
func (r *redisPresenceStore) BumpVersion(ctx context.Context, username string) (int64, error) {
	result, err := r.client.do(ctx, "INCR", presenceVersionKey(username))
	if err != nil {
		return 0, err
	}
	version, ok := result.(int64)
	if !ok {
		return 0, errors.New("invalid redis presence version")
	}
	return version, nil
}
func (r *redisPresenceStore) BatchSessions(ctx context.Context, usernames []string, now time.Time) (map[string][]presenceSession, map[string]time.Time, map[string]int64, error) {
	wanted := map[string]struct{}{}
	for _, username := range usernames {
		wanted[normalizeUsername(username)] = struct{}{}
	}
	sessionsByUser := map[string][]presenceSession{}
	keys, err := r.scan(ctx, presenceKeyPrefix+"session:*")
	if err != nil {
		return nil, nil, nil, err
	}
	if len(keys) > 0 {
		value, err := r.client.do(ctx, append([]string{"MGET"}, keys...)...)
		if err != nil {
			return nil, nil, nil, err
		}
		values, _ := value.([]any)
		for _, raw := range values {
			text, _ := raw.(string)
			var session presenceSession
			if json.Unmarshal([]byte(text), &session) != nil || !session.ExpiresAt.After(now) {
				continue
			}
			username := normalizeUsername(session.Username)
			if _, ok := wanted[username]; ok {
				sessionsByUser[username] = append(sessionsByUser[username], session)
			}
		}
	}
	lastSeenByUser := map[string]time.Time{}
	versionsByUser := map[string]int64{}
	if len(usernames) > 0 {
		args := []string{"MGET"}
		for _, username := range usernames {
			args = append(args, presenceLastSeenKey(username))
		}
		for _, username := range usernames {
			args = append(args, presenceVersionKey(username))
		}
		value, err := r.client.do(ctx, args...)
		if err != nil {
			return nil, nil, nil, err
		}
		values, _ := value.([]any)
		for index, raw := range values {
			text, _ := raw.(string)
			if index < len(usernames) {
				if parsed, err := time.Parse(time.RFC3339Nano, text); err == nil {
					lastSeenByUser[normalizeUsername(usernames[index])] = parsed
				}
				continue
			}
			versionIndex := index - len(usernames)
			if versionIndex < len(usernames) {
				parsed, _ := strconv.ParseInt(text, 10, 64)
				versionsByUser[normalizeUsername(usernames[versionIndex])] = parsed
			}
		}
	}
	return sessionsByUser, lastSeenByUser, versionsByUser, nil
}
func (r *redisPresenceStore) Usernames(ctx context.Context) ([]string, error) {
	keys, err := r.scan(ctx, presenceKeyPrefix+"last:*")
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(keys))
	prefix := presenceKeyPrefix + "last:"
	for _, key := range keys {
		encoded := strings.TrimPrefix(key, prefix)
		if encoded == key || encoded == "" {
			continue
		}
		decoded, err := base64.RawURLEncoding.DecodeString(encoded)
		if err == nil {
			out = append(out, string(decoded))
		}
	}
	return uniquePresenceNames(out, 5000), nil
}
func (r *redisPresenceStore) scan(ctx context.Context, pattern string) ([]string, error) {
	cursor := "0"
	out := []string{}
	for {
		value, err := r.client.do(ctx, "SCAN", cursor, "MATCH", pattern, "COUNT", "200")
		if err != nil {
			return nil, err
		}
		parts, ok := value.([]any)
		if !ok || len(parts) != 2 {
			return nil, errors.New("invalid redis scan response")
		}
		cursor, _ = parts[0].(string)
		values, _ := parts[1].([]any)
		for _, value := range values {
			if key, ok := value.(string); ok {
				out = append(out, key)
			}
		}
		if cursor == "" || cursor == "0" {
			break
		}
	}
	return out, nil
}
