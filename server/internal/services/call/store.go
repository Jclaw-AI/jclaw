package call

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type CallStore interface {
	Create(ctx context.Context, invite CallInvite) (CallInvite, error)
	PendingFor(ctx context.Context, username string) ([]CallInvite, error)
	ParticipantStatus(ctx context.Context, callSessionID string, username string) (string, bool, error)
	Mark(ctx context.Context, callSessionID string, username string, status string) (CallInvite, bool, error)
	RequestJoin(ctx context.Context, callSessionID string, username string) (CallInvite, bool, error)
	DecideJoin(ctx context.Context, callSessionID string, actor string, username string, approved bool) (CallInvite, bool, error)

	End(ctx context.Context, callSessionID string, username string) (CallInvite, bool, error)

	FinalizeRoomEnded(ctx context.Context, callSessionID string, endedAt time.Time) (CallInvite, bool, error)

	SweepExpired(ctx context.Context, now time.Time) ([]CallInvite, error)

	ListAnsweredBefore(ctx context.Context, cutoff time.Time, limit int) ([]CallInvite, error)
	UpsertHistory(ctx context.Context, session CallHistorySession) (CallHistorySession, error)
	ListHistory(ctx context.Context, channelID string, limit int, offset int) ([]CallHistorySession, int, error)

	ListUserHistory(ctx context.Context, username string, limit int) ([]CallHistorySession, int, error)
	GetHistory(ctx context.Context, callSessionID string) (CallHistorySession, bool, error)
}

var ErrCallBusy = errors.New("call already active for participant or channel")

const staleAnsweredCallMaxAge = 6 * time.Hour

type CallInvite struct {
	CallSessionID string    `json:"call_session_id"`
	Room          string    `json:"room"`
	ChannelID     string    `json:"channel_id"`
	Caller        string    `json:"caller"`
	CallerDisplay string    `json:"caller_display"`
	Participants  []string  `json:"participants"`
	Status        string    `json:"status"`
	StartedAt     time.Time `json:"started_at"`
	ExpiresAt     time.Time `json:"expires_at"`
	AnsweredAt    time.Time `json:"answered_at,omitempty"`
	EndedAt       time.Time `json:"ended_at,omitempty"`

	NonBlockingCaller bool `json:"-"`

	SkipBusyCallees  bool     `json:"-"`
	BusyParticipants []string `json:"-"`
}

type CallHistorySession struct {
	ID                    string   `json:"id"`
	RoomName              string   `json:"roomName"`
	ChannelID             string   `json:"channelId"`
	ChannelType           string   `json:"channelType"`
	RootPostID            string   `json:"rootPostId"`
	InitiatorUserID       string   `json:"initiatorUserId"`
	InitiatorUsername     string   `json:"initiatorUsername"`
	InvitedUsernames      []string `json:"invitedUsernames"`
	JoinedUsernames       []string `json:"joinedUsernames"`
	StartedAt             string   `json:"startedAt,omitempty"`
	AnsweredAt            string   `json:"answeredAt,omitempty"`
	EndedAt               string   `json:"endedAt,omitempty"`
	DurationSeconds       *int     `json:"durationSeconds"`
	DurationMS            *int64   `json:"durationMs,omitempty"`
	Status                string   `json:"status"`
	RecordingFileID       string   `json:"recordingFileId"`
	RecordingStatus       string   `json:"recordingStatus"`
	RecordingStatusDetail string   `json:"recordingStatusDetail,omitempty"`
	RecordingError        string   `json:"recordingError,omitempty"`
	RecordingBytes        *int64   `json:"recordingBytes"`
	Transcript            string   `json:"transcript,omitempty"`
	TranscriptStatus      string   `json:"transcriptStatus,omitempty"`
	TranscriptSource      string   `json:"transcriptSource,omitempty"`
	TranscriptError       string   `json:"transcriptError,omitempty"`
	SummaryPostID         string   `json:"summaryPostId"`
	SummaryPostStatus     string   `json:"summaryPostStatus,omitempty"`
	SummaryPostError      string   `json:"summaryPostError,omitempty"`
	CreatedAt             string   `json:"createdAt,omitempty"`
	UpdatedAt             string   `json:"updatedAt,omitempty"`
}

const callHistoryAnsweredColumns = `cs.answered_at,
       COALESCE((SELECT json_agg(u.username ORDER BY cp.joined_at, lower(u.username))::text
                 FROM call_participants cp JOIN users u ON u.id = cp.user_id
                 WHERE cp.call_session_id = cs.id AND cp.joined_at IS NOT NULL
                   AND cp.status IN ('joined', 'left')
                   AND cp.user_id IS DISTINCT FROM cs.caller_user_id), '[]')`

type MemoryCallStore struct {
	mu      sync.Mutex
	calls   map[string]CallInvite
	state   map[string]map[string]string
	history map[string]CallHistorySession
}

func NewMemoryCallStore() *MemoryCallStore {
	return &MemoryCallStore{calls: map[string]CallInvite{}, state: map[string]map[string]string{}, history: map[string]CallHistorySession{}}
}

func (s *MemoryCallStore) Create(_ context.Context, invite CallInvite) (CallInvite, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	s.cleanupStaleAnsweredLocked(now)
	if invite.CallSessionID == "" {
		invite.CallSessionID = newUUID()
	}
	if invite.StartedAt.IsZero() {
		invite.StartedAt = now
	}
	if invite.ExpiresAt.IsZero() {
		invite.ExpiresAt = now.Add(90 * time.Second)
	}
	invite.Status = firstString(invite.Status, "ringing")
	invite.Caller = normalizeUsername(invite.Caller)
	invite.Participants = uniqueUsernames(append([]string{invite.Caller}, invite.Participants...))
	occupants := callOccupancyUsernames(invite)
	for id, existing := range s.calls {
		if existing.Status != "ringing" && existing.Status != "answered" {
			continue
		}
		if strings.TrimSpace(invite.ChannelID) != "" &&
			strings.EqualFold(strings.TrimSpace(existing.ChannelID), strings.TrimSpace(invite.ChannelID)) {
			return CallInvite{}, ErrCallBusy
		}
		for _, username := range occupants {
			if callParticipantOccupiesLine(s.state[id][username]) {
				if !invite.SkipBusyCallees || username == invite.Caller {
					return CallInvite{}, ErrCallBusy
				}
				invite.BusyParticipants = uniqueUsernames(append(invite.BusyParticipants, username))
			}
		}
	}
	if err := dropBusyCallees(&invite); err != nil {
		return CallInvite{}, err
	}
	s.calls[invite.CallSessionID] = invite
	s.state[invite.CallSessionID] = map[string]string{}
	for _, participant := range invite.Participants {
		if participant == invite.Caller {
			s.state[invite.CallSessionID][participant] = "joined"
		} else {
			s.state[invite.CallSessionID][participant] = "ringing"
		}
	}
	return invite, nil
}

func (s *MemoryCallStore) SweepExpired(_ context.Context, now time.Time) ([]CallInvite, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupStaleAnsweredLocked(now)
	var expired []CallInvite
	for id, invite := range s.calls {
		if invite.Status != "ringing" || invite.ExpiresAt.IsZero() || !invite.ExpiresAt.Before(now) {
			continue
		}
		invite.Status = "missed"
		if invite.EndedAt.IsZero() {
			invite.EndedAt = now
		}
		s.calls[id] = invite
		expired = append(expired, invite)
	}
	return expired, nil
}

func (s *MemoryCallStore) ListAnsweredBefore(_ context.Context, cutoff time.Time, limit int) ([]CallInvite, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []CallInvite
	for _, invite := range s.calls {
		if invite.Status != "answered" || !strings.HasPrefix(invite.Room, "jclaw-") {
			continue
		}
		answeredAt := invite.AnsweredAt
		if answeredAt.IsZero() {
			answeredAt = invite.StartedAt
		}
		if answeredAt.IsZero() || !answeredAt.Before(cutoff) {
			continue
		}
		out = append(out, invite)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CallSessionID < out[j].CallSessionID })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *MemoryCallStore) cleanupStaleAnsweredLocked(now time.Time) {
	now = normalizeSweepNow(now)
	cutoff := staleAnsweredCallCutoff(now)
	for id, invite := range s.calls {
		if invite.Status != "answered" {
			continue
		}
		lastActivity := invite.AnsweredAt
		if lastActivity.IsZero() {
			lastActivity = invite.StartedAt
		}
		if lastActivity.IsZero() || !lastActivity.Before(cutoff) {
			continue
		}
		invite.Status = "ended"
		if invite.EndedAt.IsZero() {
			invite.EndedAt = now
		}
		s.calls[id] = invite
		for username, status := range s.state[id] {
			if status == "joined" {
				s.state[id][username] = "left"
			}
		}
	}
}

func (s *MemoryCallStore) PendingFor(_ context.Context, username string) ([]CallInvite, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	username = normalizeUsername(username)
	now := time.Now().UTC()
	s.cleanupStaleAnsweredLocked(now)
	out := []CallInvite{}
	for id, invite := range s.calls {
		if invite.Status != "ringing" && invite.Status != "answered" {
			continue
		}
		if invite.Status == "ringing" && invite.ExpiresAt.Before(now) {
			continue
		}
		if s.state[id][username] == "ringing" || s.state[id][username] == "invited" {
			out = append(out, invite)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out, nil
}

func (s *MemoryCallStore) ParticipantStatus(_ context.Context, callSessionID string, username string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	participants, found := s.state[strings.TrimSpace(callSessionID)]
	if !found {
		return "", false, nil
	}
	status, found := participants[normalizeUsername(username)]
	return status, found, nil
}

func (s *MemoryCallStore) Mark(_ context.Context, callSessionID string, username string, status string) (CallInvite, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	invite, ok := s.calls[callSessionID]
	if !ok {
		return CallInvite{}, false, nil
	}
	username = normalizeUsername(username)
	if _, ok := s.state[callSessionID][username]; !ok {
		return CallInvite{}, false, errors.New("not a call participant")
	}
	currentStatus := s.state[callSessionID][username]
	if status == "joined" {
		if (currentStatus != "ringing" && currentStatus != "invited" && currentStatus != "joined" && currentStatus != "left") ||
			(invite.Status != "ringing" && invite.Status != "answered") {
			return CallInvite{}, false, nil
		}
	} else {
		if (currentStatus != "ringing" && currentStatus != "invited") ||
			(invite.Status != "ringing" && invite.Status != "answered") {
			return CallInvite{}, false, nil
		}
	}
	s.state[callSessionID][username] = status
	now := time.Now().UTC()
	switch status {
	case "joined":
		invite.Status = "answered"
		if invite.AnsweredAt.IsZero() {
			invite.AnsweredAt = now
		}
	case "declined", "missed":
		if !s.hasActiveCalleeLocked(callSessionID, invite.Caller) {
			invite.Status = status
			invite.EndedAt = now
		}
	}
	s.calls[callSessionID] = invite
	return invite, true, nil
}

func (s *MemoryCallStore) RequestJoin(_ context.Context, callSessionID string, username string) (CallInvite, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	invite, ok := s.calls[callSessionID]
	if !ok || (invite.Status != "ringing" && invite.Status != "answered") {
		return CallInvite{}, false, nil
	}
	username = normalizeUsername(username)
	if username == "" {
		return CallInvite{}, false, errors.New("username required")
	}
	current := s.state[callSessionID][username]
	if current != "" && current != "requested" && current != "declined" && current != "missed" {
		return invite, false, nil
	}
	s.state[callSessionID][username] = "requested"
	invite.Participants = uniqueUsernames(append(invite.Participants, username))
	s.calls[callSessionID] = invite
	return invite, true, nil
}

func (s *MemoryCallStore) DecideJoin(_ context.Context, callSessionID string, actor string, username string, approved bool) (CallInvite, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	invite, ok := s.calls[callSessionID]
	if !ok || (invite.Status != "ringing" && invite.Status != "answered") || normalizeUsername(actor) != normalizeUsername(invite.Caller) {
		return CallInvite{}, false, nil
	}
	username = normalizeUsername(username)
	if s.state[callSessionID][username] != "requested" {
		return CallInvite{}, false, nil
	}
	if approved {
		s.state[callSessionID][username] = "invited"
	} else {
		s.state[callSessionID][username] = "declined"
	}
	return invite, true, nil
}

func (s *MemoryCallStore) hasActiveCalleeLocked(callSessionID string, caller string) bool {
	for username, status := range s.state[callSessionID] {
		if normalizeUsername(username) == normalizeUsername(caller) {
			continue
		}
		if status == "joined" || status == "ringing" || status == "invited" {
			return true
		}
	}
	return false
}

func (s *MemoryCallStore) End(_ context.Context, callSessionID string, username string) (CallInvite, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	invite, ok := s.calls[callSessionID]
	if !ok {
		return CallInvite{}, false, nil
	}
	username = normalizeUsername(username)
	if _, participant := s.state[callSessionID][username]; !participant {
		return CallInvite{}, false, errors.New("not a call participant")
	}
	if invite.Status != "ringing" && invite.Status != "answered" {
		return CallInvite{}, false, nil
	}
	now := time.Now().UTC()
	currentStatus := s.state[callSessionID][username]
	if invite.Status == "answered" {
		if currentStatus != "joined" {
			return CallInvite{}, false, nil
		}
		s.state[callSessionID][username] = "left"
		remainingJoined := 0
		for _, status := range s.state[callSessionID] {
			if status == "joined" {
				remainingJoined++
			}
		}
		if remainingJoined >= 2 {
			s.calls[callSessionID] = invite
			return invite, true, nil
		}
	}
	invite.Status = "ended"
	invite.EndedAt = now
	s.calls[callSessionID] = invite
	return invite, true, nil
}

func (s *MemoryCallStore) FinalizeRoomEnded(_ context.Context, callSessionID string, endedAt time.Time) (CallInvite, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	invite, ok := s.calls[callSessionID]
	if !ok || (invite.Status != "ringing" && invite.Status != "answered") {
		return CallInvite{}, false, nil
	}
	if endedAt.IsZero() {
		endedAt = time.Now().UTC()
	}
	invite.Status = "ended"
	invite.EndedAt = endedAt.UTC()
	for username, status := range s.state[callSessionID] {
		if status == "joined" {
			s.state[callSessionID][username] = "left"
		}
	}
	s.calls[callSessionID] = invite
	return invite, true, nil
}

func (s *MemoryCallStore) UpsertHistory(_ context.Context, session CallHistorySession) (CallHistorySession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session = normalizeCallHistorySession(session)
	if session.ID == "" {
		return CallHistorySession{}, errors.New("call history id required")
	}
	existing := s.history[session.ID]
	merged := mergeCallHistory(existing, session)
	s.history[session.ID] = merged
	return merged, nil
}

func (s *MemoryCallStore) ListHistory(_ context.Context, channelID string, limit int, offset int) ([]CallHistorySession, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows := []CallHistorySession{}
	for _, session := range s.history {
		if channelID != "" && session.ChannelID != channelID {
			continue
		}
		rows = append(rows, session)
	}
	for _, invite := range s.calls {
		if _, ok := s.history[invite.CallSessionID]; ok {
			continue
		}
		if channelID != "" && invite.ChannelID != channelID {
			continue
		}
		rows = append(rows, callHistoryFromInvite(invite, s.state[invite.CallSessionID]))
	}
	for i := range rows {
		rows[i] = projectUnansweredCallHistory(rows[i])
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].StartedAt > rows[j].StartedAt })
	total := len(rows)
	if offset >= len(rows) {
		return []CallHistorySession{}, total, nil
	}
	rows = rows[offset:]
	if len(rows) > limit {
		rows = rows[:limit]
	}
	return rows, total, nil
}

func (s *MemoryCallStore) ListUserHistory(_ context.Context, username string, limit int) ([]CallHistorySession, int, error) {
	username = normalizeUsername(username)
	if username == "" {
		return []CallHistorySession{}, 0, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	involves := func(sess CallHistorySession) bool {
		if normalizeUsername(sess.InitiatorUsername) == username {
			return true
		}
		for _, u := range sess.InvitedUsernames {
			if normalizeUsername(u) == username {
				return true
			}
		}
		for _, u := range sess.JoinedUsernames {
			if normalizeUsername(u) == username {
				return true
			}
		}
		return false
	}
	rows := []CallHistorySession{}
	for _, session := range s.history {
		if involves(session) {
			rows = append(rows, session)
		}
	}
	for _, invite := range s.calls {
		if _, ok := s.history[invite.CallSessionID]; ok {
			continue
		}
		sess := callHistoryFromInvite(invite, s.state[invite.CallSessionID])
		if involves(sess) {
			rows = append(rows, sess)
		}
	}
	for i := range rows {
		rows[i] = projectUnansweredCallHistory(rows[i])
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].StartedAt > rows[j].StartedAt })
	total := len(rows)
	if len(rows) > limit {
		rows = rows[:limit]
	}
	return rows, total, nil
}

func (s *MemoryCallStore) GetHistory(_ context.Context, callSessionID string) (CallHistorySession, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if session, ok := s.history[callSessionID]; ok {
		return projectUnansweredCallHistory(session), true, nil
	}
	invite, ok := s.calls[callSessionID]
	if !ok {
		return CallHistorySession{}, false, nil
	}
	return projectUnansweredCallHistory(callHistoryFromInvite(invite, s.state[callSessionID])), true, nil
}

type SQLCallStore struct {
	db *sql.DB
}

func NewSQLCallStore(db *sql.DB) *SQLCallStore {
	return &SQLCallStore{db: db}
}

func (s *SQLCallStore) Create(ctx context.Context, invite CallInvite) (CallInvite, error) {
	now := time.Now().UTC()
	legacyCallID := strings.TrimSpace(invite.CallSessionID)
	dbCallID := legacyCallID
	if dbCallID == "" || !isUUIDLike(dbCallID) {
		dbCallID = newUUID()
	}
	if legacyCallID != "" && !isUUIDLike(legacyCallID) {
		var existingID string
		if err := s.db.QueryRowContext(ctx, `SELECT id::text FROM call_sessions WHERE legacy_call_id = $1::text`, legacyCallID).Scan(&existingID); err == nil {
			dbCallID = existingID
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return CallInvite{}, err
		}
	}
	if legacyCallID == "" {
		legacyCallID = dbCallID
	}
	invite.CallSessionID = dbCallID
	if invite.StartedAt.IsZero() {
		invite.StartedAt = now
	}
	if invite.ExpiresAt.IsZero() {
		invite.ExpiresAt = now.Add(90 * time.Second)
	}
	invite.Status = firstString(invite.Status, "ringing")
	invite.Caller = normalizeUsername(invite.Caller)
	invite.Participants = uniqueUsernames(append([]string{invite.Caller}, invite.Participants...))
	occupants := callOccupancyUsernames(invite)
	participantIDs := map[string]string{}
	for _, participant := range invite.Participants {
		userID, err := s.ensureUser(ctx, participant)
		if err != nil {
			return CallInvite{}, err
		}
		participantIDs[participant] = userID
	}
	callerID := participantIDs[invite.Caller]
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CallInvite{}, err
	}
	defer tx.Rollback()
	lockUsernames := append([]string{}, occupants...)
	sort.Strings(lockUsernames)
	for _, username := range lockUsernames {
		if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1::text))`, "jclaw-call-user:"+username); err != nil {
			return CallInvite{}, err
		}
	}
	if strings.TrimSpace(invite.ChannelID) != "" {
		if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1::text))`, invite.ChannelID); err != nil {
			return CallInvite{}, err
		}
		if err = s.cleanupStaleAnsweredForChannel(ctx, tx, invite.ChannelID, now); err != nil {
			return CallInvite{}, err
		}
		var activeID string
		err = tx.QueryRowContext(ctx, `SELECT id::text FROM call_sessions WHERE channel_id = $1::text AND status IN ('ringing', 'answered') LIMIT 1`, invite.ChannelID).Scan(&activeID)
		if err == nil {
			return CallInvite{}, ErrCallBusy
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return CallInvite{}, err
		}
	}
	for _, username := range occupants {
		var activeID string
		err = tx.QueryRowContext(ctx, `
SELECT cs.id::text
FROM call_sessions cs
JOIN call_participants cp ON cp.call_session_id = cs.id
JOIN users u ON u.id = cp.user_id
WHERE lower(u.username) = lower($1::text)
  AND cp.status IN ('joined', 'ringing', 'invited')
  AND (
    cs.status = 'ringing'
    OR (
      cs.status = 'answered'
      AND COALESCE(cs.updated_at, cs.answered_at, cs.started_at, cs.created_at) >= $2::timestamptz
    )
  )
LIMIT 1`, username, staleAnsweredCallCutoff(now)).Scan(&activeID)
		if err == nil {
			if !invite.SkipBusyCallees || username == invite.Caller {
				return CallInvite{}, ErrCallBusy
			}
			invite.BusyParticipants = uniqueUsernames(append(invite.BusyParticipants, username))
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return CallInvite{}, err
		}
	}
	if err = dropBusyCallees(&invite); err != nil {
		return CallInvite{}, err
	}
	metadata, _ := json.Marshal(map[string]any{
		"caller":         invite.Caller,
		"caller_display": invite.CallerDisplay,
		"participants":   invite.Participants,
		"expires_at":     invite.ExpiresAt.Format(time.RFC3339),
	})
	result, err := tx.ExecContext(ctx, `
		INSERT INTO call_sessions (id, legacy_call_id, room_name, channel_id, caller_user_id, status, started_at, metadata)
		VALUES ($1::uuid, $2::text, $3::text, $4::text, $5::uuid, $6::text, $7::timestamptz, $8::jsonb)
		ON CONFLICT (id) DO NOTHING`,
		dbCallID, legacyCallID, invite.Room, invite.ChannelID, callerID, invite.Status, invite.StartedAt, string(metadata))
	if err != nil {
		return CallInvite{}, err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return CallInvite{}, ErrCallBusy
	}
	for _, participant := range invite.Participants {
		userID := participantIDs[participant]
		status := "ringing"
		if participant == invite.Caller {
			status = "joined"
		}
		_, err = tx.ExecContext(ctx, `
	INSERT INTO call_participants (call_session_id, user_id, role, status, joined_at, metadata)
	VALUES ($1::uuid, $2::uuid, $3::text, $4::text, CASE WHEN $4::text = 'joined' THEN now() ELSE NULL END, '{}'::jsonb)
	ON CONFLICT (call_session_id, user_id) DO UPDATE SET
	  status = EXCLUDED.status,
	  joined_at = COALESCE(call_participants.joined_at, EXCLUDED.joined_at)`,
			dbCallID, userID, participantRole(participant, invite.Caller), status)
		if err != nil {
			return CallInvite{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return CallInvite{}, err
	}
	return invite, nil
}

func (s *SQLCallStore) PendingFor(ctx context.Context, username string) ([]CallInvite, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT
  cs.id::text,
  cs.room_name,
  cs.channel_id,
  COALESCE(caller.username, ''),
  COALESCE(cs.metadata->>'caller_display', caller.username, ''),
  COALESCE(cs.status, ''),
  COALESCE(cs.started_at, cs.created_at),
  COALESCE(cs.metadata->>'expires_at', '')
FROM call_participants cp
JOIN users u ON u.id = cp.user_id
JOIN call_sessions cs ON cs.id = cp.call_session_id
LEFT JOIN users caller ON caller.id = cs.caller_user_id
WHERE lower(u.username) = lower($1)
  AND cp.status IN ('invited', 'ringing')
  AND cs.status IN ('ringing', 'answered')
ORDER BY cs.created_at DESC`, username)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CallInvite{}
	for rows.Next() {
		var invite CallInvite
		var expiresAt string
		if err := rows.Scan(&invite.CallSessionID, &invite.Room, &invite.ChannelID, &invite.Caller, &invite.CallerDisplay, &invite.Status, &invite.StartedAt, &expiresAt); err != nil {
			return nil, err
		}
		if parsed, err := time.Parse(time.RFC3339, expiresAt); err == nil {
			invite.ExpiresAt = parsed
		} else {
			invite.ExpiresAt = invite.StartedAt.Add(90 * time.Second)
		}
		if invite.Status == "answered" || invite.ExpiresAt.After(time.Now().UTC()) {
			out = append(out, invite)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		participants, err := s.callParticipants(ctx, out[i].CallSessionID)
		if err != nil {
			return nil, err
		}
		out[i].Participants = participants
	}
	return out, nil
}

func (s *SQLCallStore) ParticipantStatus(ctx context.Context, callSessionID string, username string) (string, bool, error) {
	dbCallID, found, err := s.resolveCallSessionDBID(ctx, callSessionID)
	if err != nil || !found {
		return "", false, err
	}
	var status string
	err = s.db.QueryRowContext(ctx, `
SELECT cp.status
FROM call_participants cp
JOIN users u ON u.id = cp.user_id
WHERE cp.call_session_id = $1::uuid AND lower(u.username) = lower($2)
LIMIT 1`, dbCallID, normalizeUsername(username)).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return status, err == nil, err
}

func (s *SQLCallStore) Mark(ctx context.Context, callSessionID string, username string, status string) (CallInvite, bool, error) {
	dbCallID, found, err := s.resolveCallSessionDBID(ctx, callSessionID)
	if err != nil {
		return CallInvite{}, false, err
	}
	if !found {
		return CallInvite{}, false, nil
	}
	userID, err := s.userID(ctx, username)
	if errors.Is(err, sql.ErrNoRows) {
		return CallInvite{}, false, nil
	}
	if err != nil {
		return CallInvite{}, false, err
	}
	result, err := s.db.ExecContext(ctx, `
	UPDATE call_participants
	SET status = $3::text,
	    joined_at = CASE WHEN $3::text = 'joined' THEN COALESCE(joined_at, now()) ELSE joined_at END,
	    left_at = CASE
	      WHEN $3::text = 'joined' THEN NULL
	      WHEN $3::text IN ('declined', 'missed', 'left') THEN COALESCE(left_at, now())
	      ELSE left_at
	    END
	WHERE call_session_id = $1::uuid
	  AND user_id = $2::uuid
	  AND EXISTS (
	    SELECT 1 FROM call_sessions
	    WHERE id = $1::uuid AND status IN ('ringing', 'answered')
	  )
	  AND (
	    ($3::text = 'joined' AND status IN ('ringing', 'invited', 'joined', 'left'))
	    OR ($3::text <> 'joined' AND status IN ('ringing', 'invited'))
	  )`, dbCallID, userID, status)
	if err != nil {
		return CallInvite{}, false, err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return CallInvite{}, false, nil
	}
	callStatus := map[string]string{"joined": "answered", "declined": "declined", "missed": "missed"}[status]
	switch callStatus {
	case "answered":
		_, _ = s.db.ExecContext(ctx, `UPDATE call_sessions SET status = 'answered', answered_at = COALESCE(answered_at, now()), updated_at = now() WHERE id = $1::uuid AND status IN ('ringing', 'answered')`, dbCallID)
	case "declined", "missed":
		_, _ = s.db.ExecContext(ctx, `
UPDATE call_sessions
SET status = $2::text,
    ended_at = COALESCE(ended_at, now()),
    updated_at = now()
WHERE id = $1::uuid
  AND status IN ('ringing', 'answered')
  AND NOT EXISTS (
    SELECT 1 FROM call_participants cp
    WHERE cp.call_session_id = $1::uuid
      AND cp.role <> 'caller'
      AND cp.status = 'joined'
  )
  AND NOT EXISTS (
    SELECT 1 FROM call_participants cp
    WHERE cp.call_session_id = $1::uuid
      AND cp.role <> 'caller'
      AND cp.status IN ('ringing', 'invited')
  )`, dbCallID, callStatus)
	}
	return s.get(ctx, dbCallID)
}

func (s *SQLCallStore) RequestJoin(ctx context.Context, callSessionID string, username string) (CallInvite, bool, error) {
	dbCallID, found, err := s.resolveCallSessionDBID(ctx, callSessionID)
	if err != nil || !found {
		return CallInvite{}, false, err
	}
	userID, err := s.ensureUser(ctx, normalizeUsername(username))
	if err != nil {
		return CallInvite{}, false, err
	}
	result, err := s.db.ExecContext(ctx, `
INSERT INTO call_participants (call_session_id, user_id, role, status, metadata)
SELECT $1::uuid, $2::uuid, 'callee', 'requested', '{}'::jsonb
WHERE EXISTS (SELECT 1 FROM call_sessions WHERE id = $1::uuid AND status IN ('ringing', 'answered'))
ON CONFLICT (call_session_id, user_id) DO UPDATE SET
  status = 'requested',
  left_at = NULL
WHERE call_participants.status IN ('requested', 'declined', 'missed')`, dbCallID, userID)
	if err != nil {
		return CallInvite{}, false, err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return CallInvite{}, false, nil
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE call_sessions SET updated_at = now() WHERE id = $1::uuid`, dbCallID)
	return s.get(ctx, dbCallID)
}

func (s *SQLCallStore) DecideJoin(ctx context.Context, callSessionID string, actor string, username string, approved bool) (CallInvite, bool, error) {
	dbCallID, found, err := s.resolveCallSessionDBID(ctx, callSessionID)
	if err != nil || !found {
		return CallInvite{}, false, err
	}
	requesterID, err := s.userID(ctx, normalizeUsername(username))
	if errors.Is(err, sql.ErrNoRows) {
		return CallInvite{}, false, nil
	}
	if err != nil {
		return CallInvite{}, false, err
	}
	nextStatus := "declined"
	if approved {
		nextStatus = "invited"
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE call_participants cp
SET status = $4::text,
    left_at = CASE WHEN $4::text = 'declined' THEN COALESCE(left_at, now()) ELSE NULL END
FROM call_sessions cs
JOIN users caller ON caller.id = cs.caller_user_id
WHERE cp.call_session_id = $1::uuid
  AND cp.user_id = $2::uuid
  AND cp.status = 'requested'
  AND cs.id = cp.call_session_id
  AND cs.status IN ('ringing', 'answered')
  AND lower(caller.username) = lower($3::text)`, dbCallID, requesterID, normalizeUsername(actor), nextStatus)
	if err != nil {
		return CallInvite{}, false, err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return CallInvite{}, false, nil
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE call_sessions SET updated_at = now() WHERE id = $1::uuid`, dbCallID)
	return s.get(ctx, dbCallID)
}

func (s *SQLCallStore) SweepExpired(ctx context.Context, now time.Time) ([]CallInvite, error) {
	now = normalizeSweepNow(now)
	if err := s.cleanupStaleAnswered(ctx, now); err != nil {
		return nil, err
	}

	rows, err := s.db.QueryContext(ctx, `
	UPDATE call_sessions
	SET status = 'missed',
	    ended_at = COALESCE(ended_at, now()),
	    updated_at = now()
	WHERE status = 'ringing'
	  AND COALESCE(started_at, created_at) < now() - interval '90 seconds'
	RETURNING id::text`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if scanErr := rows.Scan(&id); scanErr != nil {
			rows.Close()
			return nil, scanErr
		}
		ids = append(ids, id)
	}
	rowsErr := rows.Err()
	rows.Close()
	if rowsErr != nil {
		return nil, rowsErr
	}
	out := make([]CallInvite, 0, len(ids))
	for _, id := range ids {
		invite, found, getErr := s.get(ctx, id)
		if getErr != nil || !found {
			continue
		}
		out = append(out, invite)
	}
	return out, nil
}

func (s *SQLCallStore) ListAnsweredBefore(ctx context.Context, cutoff time.Time, limit int) ([]CallInvite, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT cs.id::text, cs.room_name, COALESCE(cs.channel_id, ''),
  COALESCE((SELECT string_agg(lower(u.username), ',' ORDER BY lower(u.username))
            FROM call_participants cp JOIN users u ON u.id = cp.user_id
            WHERE cp.call_session_id = cs.id), '')
FROM call_sessions cs
WHERE cs.status = 'answered'
  AND cs.room_name LIKE 'jclaw-%'
  AND COALESCE(cs.answered_at, cs.started_at, cs.created_at) < $1::timestamptz
ORDER BY COALESCE(cs.answered_at, cs.started_at, cs.created_at)
LIMIT $2`, cutoff.UTC(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CallInvite
	for rows.Next() {
		invite := CallInvite{Status: "answered"}
		var participants string
		if err := rows.Scan(&invite.CallSessionID, &invite.Room, &invite.ChannelID, &participants); err != nil {
			return nil, err
		}
		invite.Participants = uniqueUsernames(strings.Split(participants, ","))
		out = append(out, invite)
	}
	return out, rows.Err()
}

func (s *SQLCallStore) cleanupStaleAnswered(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `
WITH stale AS (
	UPDATE call_sessions
	SET status = 'ended',
	    ended_at = COALESCE(ended_at, $1::timestamptz),
	    updated_at = $1::timestamptz
	WHERE status = 'answered'
	  AND COALESCE(updated_at, answered_at, started_at, created_at) < $2::timestamptz
	RETURNING id
)
UPDATE call_participants cp
SET status = 'left',
    left_at = COALESCE(left_at, $1::timestamptz)
FROM stale
WHERE cp.call_session_id = stale.id
  AND cp.status = 'joined'`, now, staleAnsweredCallCutoff(now))
	return err
}

func (s *SQLCallStore) cleanupStaleAnsweredForChannel(ctx context.Context, tx *sql.Tx, channelID string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `
WITH stale AS (
	UPDATE call_sessions
	SET status = 'ended',
	    ended_at = COALESCE(ended_at, $2::timestamptz),
	    updated_at = $2::timestamptz
	WHERE channel_id = $1::text
	  AND status = 'answered'
	  AND COALESCE(updated_at, answered_at, started_at, created_at) < $3::timestamptz
	RETURNING id
)
UPDATE call_participants cp
SET status = 'left',
    left_at = COALESCE(left_at, $2::timestamptz)
FROM stale
WHERE cp.call_session_id = stale.id
  AND cp.status = 'joined'`, channelID, now, staleAnsweredCallCutoff(now))
	return err
}

func normalizeSweepNow(now time.Time) time.Time {
	if now.IsZero() {
		return time.Now().UTC()
	}
	return now.UTC()
}

func staleAnsweredCallCutoff(now time.Time) time.Time {
	return normalizeSweepNow(now).Add(-staleAnsweredCallMaxAge)
}

func (s *SQLCallStore) End(ctx context.Context, callSessionID string, username string) (CallInvite, bool, error) {
	dbCallID, found, err := s.resolveCallSessionDBID(ctx, callSessionID)
	if err != nil {
		return CallInvite{}, false, err
	}
	if !found {
		return CallInvite{}, false, nil
	}
	userID, err := s.userID(ctx, normalizeUsername(username))
	if errors.Is(err, sql.ErrNoRows) {
		return CallInvite{}, false, nil
	}
	if err != nil {
		return CallInvite{}, false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CallInvite{}, false, err
	}
	defer tx.Rollback()

	var sessionStatus, participantStatus string
	err = tx.QueryRowContext(ctx, `
SELECT cs.status, cp.status
FROM call_sessions cs
JOIN call_participants cp ON cp.call_session_id = cs.id
WHERE cs.id = $1::uuid
  AND cp.user_id = $2::uuid
FOR UPDATE OF cs, cp`, dbCallID, userID).Scan(&sessionStatus, &participantStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return CallInvite{}, false, nil
	}
	if err != nil {
		return CallInvite{}, false, err
	}
	if sessionStatus != "ringing" && sessionStatus != "answered" {
		return CallInvite{}, false, nil
	}

	affected := int64(1)
	if sessionStatus == "answered" && participantStatus == "joined" {
		result, err := tx.ExecContext(ctx, `
UPDATE call_participants
SET status = 'left',
    left_at = COALESCE(left_at, now())
WHERE call_session_id = $1::uuid
  AND user_id = $2::uuid
  AND status = 'joined'`, dbCallID, userID)
		if err != nil {
			return CallInvite{}, false, err
		}
		affected, _ = result.RowsAffected()
		if affected == 0 {
			return CallInvite{}, false, nil
		}

		var remainingJoined int
		if err := tx.QueryRowContext(ctx, `
SELECT count(*)
FROM call_participants
WHERE call_session_id = $1::uuid
  AND status = 'joined'`, dbCallID).Scan(&remainingJoined); err != nil {
			return CallInvite{}, false, err
		}
		if remainingJoined >= 2 {
			if err := tx.Commit(); err != nil {
				return CallInvite{}, false, err
			}
			return s.get(ctx, dbCallID)
		}
	} else if sessionStatus == "answered" {
		return CallInvite{}, false, nil
	}

	result, err := tx.ExecContext(ctx, `
UPDATE call_sessions
SET status = 'ended',
    ended_at = COALESCE(ended_at, now()),
    updated_at = now()
WHERE id = $1::uuid
  AND status IN ('ringing', 'answered')`, dbCallID)
	if err != nil {
		return CallInvite{}, false, err
	}
	affected, _ = result.RowsAffected()
	if affected == 0 {
		return CallInvite{}, false, nil
	}
	if err := tx.Commit(); err != nil {
		return CallInvite{}, false, err
	}
	return s.get(ctx, dbCallID)
}

func (s *SQLCallStore) FinalizeRoomEnded(ctx context.Context, callSessionID string, endedAt time.Time) (CallInvite, bool, error) {
	dbCallID, found, err := s.resolveCallSessionDBID(ctx, callSessionID)
	if err != nil || !found {
		return CallInvite{}, false, err
	}
	if endedAt.IsZero() {
		endedAt = time.Now().UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CallInvite{}, false, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `
UPDATE call_sessions
SET status = 'ended',
    ended_at = COALESCE(ended_at, $2::timestamptz),
    updated_at = $2::timestamptz
WHERE id = $1::uuid
  AND status IN ('ringing', 'answered')`, dbCallID, endedAt.UTC())
	if err != nil {
		return CallInvite{}, false, err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return CallInvite{}, false, nil
	}

	if _, err := tx.ExecContext(ctx, `
UPDATE call_participants
SET status = 'left',
    left_at = COALESCE(left_at, $2::timestamptz)
WHERE call_session_id = $1::uuid
  AND status = 'joined'`, dbCallID, endedAt.UTC()); err != nil {
		return CallInvite{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return CallInvite{}, false, err
	}
	return s.get(ctx, dbCallID)
}

func (s *SQLCallStore) UpsertHistory(ctx context.Context, session CallHistorySession) (CallHistorySession, error) {
	session = normalizeCallHistorySession(session)
	if session.ID == "" {
		return CallHistorySession{}, errors.New("call history id required")
	}
	dbID := session.ID
	if !isUUIDLike(dbID) {
		dbID = newUUID()
	}
	var callerID any
	if session.InitiatorUsername != "" {
		id, err := s.ensureUser(ctx, session.InitiatorUsername)
		if err != nil {
			return CallHistorySession{}, err
		}
		callerID = id
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CallHistorySession{}, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1::text))`, session.ID); err != nil {
		return CallHistorySession{}, err
	}
	existing, scanErr := scanCallHistorySession(tx.QueryRowContext(ctx, `
SELECT COALESCE(cs.legacy_call_id, cs.id::text), cs.room_name, cs.channel_id, COALESCE(caller.username, ''), cs.status,
       cs.started_at, cs.ended_at, cs.metadata::text, cs.created_at, cs.updated_at,
       `+callHistoryAnsweredColumns+`
FROM call_sessions cs
LEFT JOIN users caller ON caller.id = cs.caller_user_id
WHERE `+callRefWhereCS+`
LIMIT 1
FOR UPDATE OF cs`, session.ID))
	if scanErr == nil {
		session = mergeCallHistory(existing, session)
	} else if !errors.Is(scanErr, sql.ErrNoRows) {
		return CallHistorySession{}, scanErr
	}
	metadata, _ := json.Marshal(callHistoryMetadata(session))
	_, err = tx.ExecContext(ctx, `
INSERT INTO call_sessions (id, legacy_call_id, room_name, channel_id, caller_user_id, status, started_at, ended_at, metadata)
VALUES ($1, $2, $3, $4, $5, $6, nullif($7, '')::timestamptz, nullif($8, '')::timestamptz, $9::jsonb)
ON CONFLICT (legacy_call_id) DO UPDATE SET
  room_name = COALESCE(NULLIF(EXCLUDED.room_name, ''), call_sessions.room_name),
  channel_id = COALESCE(NULLIF(EXCLUDED.channel_id, ''), call_sessions.channel_id),
  caller_user_id = COALESCE(EXCLUDED.caller_user_id, call_sessions.caller_user_id),
  status = CASE
    WHEN call_sessions.status IN ('ringing', 'answered')
      AND EXCLUDED.status = 'ended'
      AND COALESCE(EXCLUDED.metadata->>'history_status', '') IN ('completed', 'ready')
    THEN call_sessions.status
    ELSE EXCLUDED.status
  END,
  started_at = COALESCE(call_sessions.started_at, EXCLUDED.started_at),
  ended_at = CASE
    WHEN call_sessions.status IN ('ringing', 'answered')
      AND EXCLUDED.status = 'ended'
      AND COALESCE(EXCLUDED.metadata->>'history_status', '') IN ('completed', 'ready')
    THEN call_sessions.ended_at
    ELSE COALESCE(EXCLUDED.ended_at, call_sessions.ended_at)
  END,
  metadata = call_sessions.metadata || EXCLUDED.metadata,
  updated_at = now()`,
		dbID, session.ID, session.RoomName, session.ChannelID, callerID, sqlCallStatus(session.Status), session.StartedAt, session.EndedAt, string(metadata))
	if err != nil {
		return CallHistorySession{}, err
	}
	if err := tx.Commit(); err != nil {
		return CallHistorySession{}, err
	}
	found, ok, err := s.GetHistory(ctx, session.ID)
	if err != nil || !ok {
		return session, err
	}
	return found, nil
}

func (s *SQLCallStore) ListHistory(ctx context.Context, channelID string, limit int, offset int) ([]CallHistorySession, int, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	where := ""
	args := []any{}
	if strings.TrimSpace(channelID) != "" {
		where = "WHERE cs.channel_id = $1"
		args = append(args, channelID)
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM call_sessions cs `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	limitPos := len(args) - 1
	offsetPos := len(args)
	rows, err := s.db.QueryContext(ctx, `
SELECT COALESCE(cs.legacy_call_id, cs.id::text), cs.room_name, cs.channel_id, COALESCE(caller.username, ''), cs.status,
       cs.started_at, cs.ended_at, cs.metadata::text, cs.created_at, cs.updated_at,
       `+callHistoryAnsweredColumns+`
FROM call_sessions cs
LEFT JOIN users caller ON caller.id = cs.caller_user_id
`+where+`
ORDER BY COALESCE(cs.started_at, cs.created_at) DESC
LIMIT $`+strconv.Itoa(limitPos)+` OFFSET $`+strconv.Itoa(offsetPos), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []CallHistorySession{}
	for rows.Next() {
		session, err := scanCallHistoryView(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, session)
	}
	return out, total, rows.Err()
}

func (s *SQLCallStore) ListUserHistory(ctx context.Context, username string, limit int) ([]CallHistorySession, int, error) {
	username = normalizeUsername(username)
	if username == "" {
		return []CallHistorySession{}, 0, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	const filter = `
WHERE lower(COALESCE(caller.username, '')) = lower($1)
   OR cs.id IN (
        SELECT cp.call_session_id FROM call_participants cp
        JOIN users u ON u.id = cp.user_id
        WHERE lower(u.username) = lower($1)
   )`
	var total int
	if err := s.db.QueryRowContext(ctx, `
SELECT count(*) FROM call_sessions cs
LEFT JOIN users caller ON caller.id = cs.caller_user_id`+filter, username).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT COALESCE(cs.legacy_call_id, cs.id::text), cs.room_name, cs.channel_id, COALESCE(caller.username, ''), cs.status,
       cs.started_at, cs.ended_at, cs.metadata::text, cs.created_at, cs.updated_at,
       `+callHistoryAnsweredColumns+`
FROM call_sessions cs
LEFT JOIN users caller ON caller.id = cs.caller_user_id`+filter+`
ORDER BY COALESCE(cs.started_at, cs.created_at) DESC
LIMIT $2`, username, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []CallHistorySession{}
	for rows.Next() {
		session, err := scanCallHistoryView(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, session)
	}
	return out, total, rows.Err()
}

func (s *SQLCallStore) GetHistory(ctx context.Context, callSessionID string) (CallHistorySession, bool, error) {
	session, err := scanCallHistoryView(s.db.QueryRowContext(ctx, `
SELECT COALESCE(cs.legacy_call_id, cs.id::text), cs.room_name, cs.channel_id, COALESCE(caller.username, ''), cs.status,
       cs.started_at, cs.ended_at, cs.metadata::text, cs.created_at, cs.updated_at,
       `+callHistoryAnsweredColumns+`
FROM call_sessions cs
LEFT JOIN users caller ON caller.id = cs.caller_user_id
WHERE `+callRefWhereCS+`
LIMIT 1`, callSessionID))
	if errors.Is(err, sql.ErrNoRows) {
		return CallHistorySession{}, false, nil
	}
	return session, err == nil, err
}

func (s *SQLCallStore) get(ctx context.Context, callSessionID string) (CallInvite, bool, error) {
	dbCallID, found, err := s.resolveCallSessionDBID(ctx, callSessionID)
	if err != nil {
		return CallInvite{}, false, err
	}
	if !found {
		return CallInvite{}, false, nil
	}
	var invite CallInvite
	var expiresAt string
	var answeredAt sql.NullTime
	var endedAt sql.NullTime
	err = s.db.QueryRowContext(ctx, `
	SELECT cs.id::text, cs.room_name, cs.channel_id, COALESCE(caller.username, ''), COALESCE(cs.metadata->>'caller_display', caller.username, ''), cs.status, COALESCE(cs.started_at, cs.created_at), COALESCE(cs.metadata->>'expires_at', ''), cs.answered_at, cs.ended_at
	FROM call_sessions cs
	LEFT JOIN users caller ON caller.id = cs.caller_user_id
	WHERE cs.id = $1::uuid`, dbCallID).Scan(&invite.CallSessionID, &invite.Room, &invite.ChannelID, &invite.Caller, &invite.CallerDisplay, &invite.Status, &invite.StartedAt, &expiresAt, &answeredAt, &endedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return CallInvite{}, false, nil
	}
	if err != nil {
		return CallInvite{}, false, err
	}
	if answeredAt.Valid {
		invite.AnsweredAt = answeredAt.Time
	}
	if endedAt.Valid {
		invite.EndedAt = endedAt.Time
	}
	if parsed, err := time.Parse(time.RFC3339, expiresAt); err == nil {
		invite.ExpiresAt = parsed
	} else {
		invite.ExpiresAt = invite.StartedAt.Add(90 * time.Second)
	}

	participants, err := s.callParticipants(ctx, dbCallID)
	if err != nil {
		return CallInvite{}, false, err
	}
	invite.Participants = participants
	return invite, true, nil
}

func (s *SQLCallStore) callParticipants(ctx context.Context, dbCallID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT COALESCE(u.username, '')
FROM call_participants cp
JOIN users u ON u.id = cp.user_id
WHERE cp.call_session_id = $1::uuid
ORDER BY CASE WHEN cp.role = 'caller' THEN 0 ELSE 1 END, lower(u.username)`, dbCallID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var username string
		if err := rows.Scan(&username); err != nil {
			return nil, err
		}
		username = normalizeUsername(username)
		if username != "" {
			out = append(out, username)
		}
	}
	return uniqueUsernames(out), rows.Err()
}

func (s *SQLCallStore) resolveCallSessionDBID(ctx context.Context, callSessionID string) (string, bool, error) {
	callSessionID = strings.TrimSpace(callSessionID)
	if callSessionID == "" {
		return "", false, nil
	}
	var id string
	var err error
	if isUUIDLike(callSessionID) {
		err = s.db.QueryRowContext(ctx, `SELECT id::text FROM call_sessions WHERE id = $1::uuid OR legacy_call_id = $2::text LIMIT 1`, callSessionID, callSessionID).Scan(&id)
	} else {
		err = s.db.QueryRowContext(ctx, `SELECT id::text FROM call_sessions WHERE legacy_call_id = $1::text LIMIT 1`, callSessionID).Scan(&id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		if isUUIDLike(callSessionID) {
			return callSessionID, true, nil
		}
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return id, true, nil
}

func (s *SQLCallStore) ensureUser(ctx context.Context, username string) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `
INSERT INTO users (username, display_name, status, source)
VALUES ($1, $1, 'active', 'call')
ON CONFLICT (username) DO UPDATE SET updated_at = now()
RETURNING id`, username).Scan(&id)
	return id, err
}

func (s *SQLCallStore) userID(ctx context.Context, username string) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT id::text FROM users WHERE lower(username) = lower($1)`, username).Scan(&id)
	return id, err
}

func participantRole(username string, caller string) string {
	if username == caller {
		return "caller"
	}
	return "callee"
}

func normalizeCallHistorySession(session CallHistorySession) CallHistorySession {
	session.ID = strings.TrimSpace(session.ID)
	session.RoomName = strings.TrimSpace(session.RoomName)
	session.ChannelID = strings.TrimSpace(session.ChannelID)
	session.ChannelType = strings.TrimSpace(session.ChannelType)
	session.RootPostID = strings.TrimSpace(session.RootPostID)
	session.InitiatorUserID = strings.TrimSpace(session.InitiatorUserID)
	session.InitiatorUsername = normalizeUsername(session.InitiatorUsername)
	session.InvitedUsernames = uniqueUsernames(session.InvitedUsernames)
	session.JoinedUsernames = uniqueUsernames(session.JoinedUsernames)
	session.Status = firstString(strings.TrimSpace(session.Status), "completed")
	session.RecordingFileID = strings.TrimSpace(session.RecordingFileID)
	session.RecordingStatus = strings.TrimSpace(session.RecordingStatus)
	session.RecordingStatusDetail = strings.TrimSpace(session.RecordingStatusDetail)
	session.RecordingError = strings.TrimSpace(session.RecordingError)
	session.TranscriptStatus = strings.TrimSpace(session.TranscriptStatus)
	session.TranscriptSource = strings.TrimSpace(session.TranscriptSource)
	session.TranscriptError = strings.TrimSpace(session.TranscriptError)
	session.SummaryPostID = strings.TrimSpace(session.SummaryPostID)
	session.SummaryPostStatus = strings.TrimSpace(session.SummaryPostStatus)
	session.SummaryPostError = strings.TrimSpace(session.SummaryPostError)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if session.CreatedAt == "" {
		session.CreatedAt = now
	}
	session.UpdatedAt = now
	return session
}

func mergeCallHistory(existing CallHistorySession, incoming CallHistorySession) CallHistorySession {
	if existing.ID == "" {
		return incoming
	}
	merged := existing
	if incoming.RoomName != "" {
		merged.RoomName = incoming.RoomName
	}
	if incoming.ChannelID != "" {
		merged.ChannelID = incoming.ChannelID
	}
	if incoming.ChannelType != "" {
		merged.ChannelType = incoming.ChannelType
	}
	if incoming.RootPostID != "" {
		merged.RootPostID = incoming.RootPostID
	}
	if incoming.InitiatorUserID != "" {
		merged.InitiatorUserID = incoming.InitiatorUserID
	}
	if incoming.InitiatorUsername != "" {
		merged.InitiatorUsername = incoming.InitiatorUsername
	}
	if len(incoming.InvitedUsernames) > 0 {
		merged.InvitedUsernames = incoming.InvitedUsernames
	}
	if len(incoming.JoinedUsernames) > 0 {
		merged.JoinedUsernames = incoming.JoinedUsernames
	}
	if incoming.StartedAt != "" && merged.StartedAt == "" {
		merged.StartedAt = incoming.StartedAt
	}
	artifactMustNotEndActiveCall := callStatusActive(existing.Status) && callArtifactCompletionStatus(incoming.Status)
	if incoming.EndedAt != "" && !artifactMustNotEndActiveCall {
		merged.EndedAt = incoming.EndedAt
	}
	if incoming.DurationSeconds != nil && merged.DurationSeconds == nil && !artifactMustNotEndActiveCall {
		merged.DurationSeconds = incoming.DurationSeconds
	}
	if incoming.Status != "" && !artifactMustNotEndActiveCall {
		merged.Status = incoming.Status
	}
	if incoming.RecordingFileID != "" {
		merged.RecordingFileID = incoming.RecordingFileID
	}
	if incoming.RecordingStatus != "" && callArtifactStatusTransitionAllowed(merged.RecordingStatus, incoming.RecordingStatus) {
		merged.RecordingStatus = incoming.RecordingStatus
		if strings.EqualFold(incoming.RecordingStatus, "ready") {
			merged.RecordingStatusDetail = incoming.RecordingStatusDetail
			merged.RecordingError = incoming.RecordingError
		} else {
			if incoming.RecordingStatusDetail != "" {
				merged.RecordingStatusDetail = incoming.RecordingStatusDetail
			}
			if incoming.RecordingError != "" {
				merged.RecordingError = incoming.RecordingError
			}
		}
	}
	if incoming.RecordingBytes != nil {
		merged.RecordingBytes = incoming.RecordingBytes
	}
	if incoming.Transcript != "" {
		merged.Transcript = incoming.Transcript
	}
	if incoming.TranscriptStatus != "" && callArtifactStatusTransitionAllowed(merged.TranscriptStatus, incoming.TranscriptStatus) {
		merged.TranscriptStatus = incoming.TranscriptStatus
		merged.TranscriptError = incoming.TranscriptError
	}
	if incoming.TranscriptSource != "" {
		merged.TranscriptSource = incoming.TranscriptSource
	}
	if incoming.SummaryPostID != "" {
		merged.SummaryPostID = incoming.SummaryPostID
	}
	if incoming.SummaryPostStatus != "" && callArtifactStatusTransitionAllowed(merged.SummaryPostStatus, incoming.SummaryPostStatus) {
		merged.SummaryPostStatus = incoming.SummaryPostStatus
		merged.SummaryPostError = incoming.SummaryPostError
	}
	merged.UpdatedAt = incoming.UpdatedAt
	return merged
}

func callStatusActive(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ringing", "answered":
		return true
	default:
		return false
	}
}

func callArtifactCompletionStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "ready":
		return true
	default:
		return false
	}
}

func callArtifactStatusTransitionAllowed(from, to string) bool {
	from = strings.ToLower(strings.TrimSpace(from))
	to = strings.ToLower(strings.TrimSpace(to))
	if to == "" {
		return false
	}
	if from == "ready" && to != "ready" {
		return false
	}
	return true
}

func callHistoryFromInvite(invite CallInvite, state map[string]string) CallHistorySession {
	joined := []string{}
	for username, status := range state {
		if status == "joined" {
			joined = append(joined, username)
		}
	}
	sort.Strings(joined)
	session := CallHistorySession{
		ID:                invite.CallSessionID,
		RoomName:          invite.Room,
		ChannelID:         invite.ChannelID,
		InitiatorUsername: invite.Caller,
		InvitedUsernames:  invite.Participants,
		JoinedUsernames:   joined,
		Status:            invite.Status,
		CreatedAt:         invite.StartedAt.UTC().Format(time.RFC3339Nano),
		UpdatedAt:         time.Now().UTC().Format(time.RFC3339Nano),
	}
	if !invite.StartedAt.IsZero() {
		session.StartedAt = invite.StartedAt.UTC().Format(time.RFC3339Nano)
	}
	if !invite.EndedAt.IsZero() {
		session.EndedAt = invite.EndedAt.UTC().Format(time.RFC3339Nano)
		if !invite.AnsweredAt.IsZero() && !invite.EndedAt.Before(invite.AnsweredAt) {
			setAnsweredCallDuration(&session, invite.EndedAt.Sub(invite.AnsweredAt))
		} else if invite.AnsweredAt.IsZero() {
			zero := 0
			session.DurationSeconds = &zero
		}
	}
	if !invite.AnsweredAt.IsZero() {
		session.AnsweredAt = invite.AnsweredAt.UTC().Format(time.RFC3339Nano)
	}
	return session
}

func setAnsweredCallDuration(session *CallHistorySession, talk time.Duration) {
	ms := max(0, talk.Milliseconds())
	seconds := int(ms / 1000)
	session.DurationSeconds = &seconds
	session.DurationMS = &ms
}

func callHistoryMetadata(session CallHistorySession) map[string]any {
	metadata := map[string]any{
		"channel_type":            session.ChannelType,
		"root_post_id":            session.RootPostID,
		"initiator_user_id":       session.InitiatorUserID,
		"initiator_username":      session.InitiatorUsername,
		"invited_usernames":       session.InvitedUsernames,
		"joined_usernames":        session.JoinedUsernames,
		"duration_seconds":        session.DurationSeconds,
		"history_status":          session.Status,
		"recording_file_id":       session.RecordingFileID,
		"recording_status":        session.RecordingStatus,
		"recording_status_detail": session.RecordingStatusDetail,
		"recording_error":         session.RecordingError,
		"recording_bytes":         session.RecordingBytes,
		"transcript":              session.Transcript,
		"transcript_status":       session.TranscriptStatus,
		"transcript_source":       session.TranscriptSource,
		"transcript_error":        session.TranscriptError,
		"summary_post_id":         session.SummaryPostID,
		"summary_post_status":     session.SummaryPostStatus,
		"summary_post_error":      session.SummaryPostError,
	}
	return metadata
}

func sqlCallStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ringing", "answered", "missed", "declined", "ended", "failed":
		return strings.ToLower(strings.TrimSpace(status))
	case "completed", "ready":
		return "ended"
	default:
		return "ended"
	}
}

func isMattermostID(value string) bool {
	value = strings.TrimSpace(value)
	if len(value) != 26 {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'z') {
			return false
		}
	}
	return true
}

func isUUIDLike(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) != 36 {
		return false
	}
	for i, r := range value {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if r != '-' {
				return false
			}
			continue
		}
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

type callHistoryScanner interface {
	Scan(dest ...any) error
}

func scanCallHistoryView(row callHistoryScanner) (CallHistorySession, error) {
	session, err := scanCallHistorySession(row)
	if err != nil {
		return session, err
	}
	return projectUnansweredCallHistory(session), nil
}

func projectUnansweredCallHistory(session CallHistorySession) CallHistorySession {
	if !callStatusTerminal(session.Status) {
		return session
	}
	switch strings.ToLower(strings.TrimSpace(session.Status)) {
	case "completed", "ready":
		return session
	}
	if strings.TrimSpace(session.AnsweredAt) != "" || len(withoutUsername(session.JoinedUsernames, session.InitiatorUsername)) > 0 {
		return session
	}
	if session.RecordingFileID != "" || strings.TrimSpace(session.Transcript) != "" {
		return session
	}
	zero := 0
	zeroMS := int64(0)
	session.DurationSeconds = &zero
	session.DurationMS = &zeroMS
	if session.RecordingStatus == "" {
		session.RecordingStatus = recordingStatusSkipped
		session.RecordingStatusDetail = recordingDetailCallNotAnswered
	}
	return session
}

func scanCallHistorySession(row callHistoryScanner) (CallHistorySession, error) {
	var session CallHistorySession
	var callerUsername string
	var status string
	var startedAt sql.NullTime
	var endedAt sql.NullTime
	var createdAt time.Time
	var updatedAt time.Time
	var metadataRaw string
	var answeredAt sql.NullTime
	var participantsJoinedRaw string
	if err := row.Scan(&session.ID, &session.RoomName, &session.ChannelID, &callerUsername, &status, &startedAt, &endedAt, &metadataRaw, &createdAt, &updatedAt, &answeredAt, &participantsJoinedRaw); err != nil {
		return CallHistorySession{}, err
	}
	metadata := map[string]any{}
	_ = json.Unmarshal([]byte(metadataRaw), &metadata)
	session.ChannelType = stringFromMetadata(metadata, "channel_type")
	session.RootPostID = stringFromMetadata(metadata, "root_post_id")
	session.InitiatorUserID = stringFromMetadata(metadata, "initiator_user_id")
	session.InitiatorUsername = firstString(stringFromMetadata(metadata, "initiator_username"), callerUsername)
	session.InvitedUsernames = stringSliceFromMetadata(metadata["invited_usernames"])
	if len(session.InvitedUsernames) == 0 {
		session.InvitedUsernames = stringSliceFromMetadata(metadata["participants"])
	}
	session.JoinedUsernames = stringSliceFromMetadata(metadata["joined_usernames"])
	var participantsJoined []string
	_ = json.Unmarshal([]byte(participantsJoinedRaw), &participantsJoined)
	if len(participantsJoined) > 0 {
		session.JoinedUsernames = uniqueUsernames(append(session.JoinedUsernames, participantsJoined...))
	}

	session.Status = firstString(status, stringFromMetadata(metadata, "history_status"))
	if startedAt.Valid {
		session.StartedAt = startedAt.Time.UTC().Format(time.RFC3339Nano)
	}
	if endedAt.Valid {
		session.EndedAt = endedAt.Time.UTC().Format(time.RFC3339Nano)
	}
	if duration := intPtrFromMetadata(metadata["duration_seconds"]); duration != nil {
		session.DurationSeconds = duration
	}
	if answeredAt.Valid {
		session.AnsweredAt = answeredAt.Time.UTC().Format(time.RFC3339Nano)

		if endedAt.Valid && !endedAt.Time.Before(answeredAt.Time) {
			setAnsweredCallDuration(&session, endedAt.Time.Sub(answeredAt.Time))
		}
	}
	session.RecordingFileID = stringFromMetadata(metadata, "recording_file_id")
	session.RecordingStatus = stringFromMetadata(metadata, "recording_status")
	session.RecordingStatusDetail = stringFromMetadata(metadata, "recording_status_detail")
	session.RecordingError = stringFromMetadata(metadata, "recording_error")
	session.RecordingBytes = int64PtrFromMetadata(metadata["recording_bytes"])
	session.Transcript = stringFromMetadata(metadata, "transcript")
	session.TranscriptStatus = stringFromMetadata(metadata, "transcript_status")
	session.TranscriptSource = stringFromMetadata(metadata, "transcript_source")
	session.TranscriptError = stringFromMetadata(metadata, "transcript_error")
	session.SummaryPostID = stringFromMetadata(metadata, "summary_post_id")
	session.SummaryPostStatus = stringFromMetadata(metadata, "summary_post_status")
	session.SummaryPostError = stringFromMetadata(metadata, "summary_post_error")
	session.CreatedAt = createdAt.UTC().Format(time.RFC3339Nano)
	session.UpdatedAt = updatedAt.UTC().Format(time.RFC3339Nano)
	return session, nil
}

func stringFromMetadata(metadata map[string]any, key string) string {
	value := metadata[key]
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return strings.TrimSpace(text)
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

func stringSliceFromMetadata(value any) []string {
	out := []string{}
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			if text := strings.TrimSpace(fmt.Sprint(item)); text != "" {
				out = append(out, text)
			}
		}
	case []string:
		out = append(out, typed...)
	}
	return uniqueUsernames(out)
}

func intPtrFromMetadata(value any) *int {
	if value == nil {
		return nil
	}
	switch typed := value.(type) {
	case float64:
		out := int(typed)
		return &out
	case int:
		out := typed
		return &out
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			out := int(parsed)
			return &out
		}
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(typed)); err == nil {
			return &parsed
		}
	}
	return nil
}

func int64PtrFromMetadata(value any) *int64 {
	if value == nil {
		return nil
	}
	switch typed := value.(type) {
	case float64:
		out := int64(typed)
		return &out
	case int64:
		out := typed
		return &out
	case int:
		out := int64(typed)
		return &out
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return &parsed
		}
	case string:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64); err == nil {
			return &parsed
		}
	}
	return nil
}

func uniqueUsernames(values []string) []string {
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
	}
	return out
}

func dropBusyCallees(invite *CallInvite) error {
	if len(invite.BusyParticipants) == 0 {
		return nil
	}
	invite.Participants = excludeUsernames(invite.Participants, invite.BusyParticipants)
	if len(excludeUsernames(invite.Participants, []string{invite.Caller})) == 0 {
		return ErrCallBusy
	}
	return nil
}

func excludeUsernames(usernames []string, drop []string) []string {
	skip := map[string]bool{}
	for _, item := range drop {
		skip[normalizeUsername(item)] = true
	}
	out := make([]string, 0, len(usernames))
	for _, item := range uniqueUsernames(usernames) {
		if !skip[item] {
			out = append(out, item)
		}
	}
	return out
}

func callOccupancyUsernames(invite CallInvite) []string {
	participants := uniqueUsernames(invite.Participants)
	if !invite.NonBlockingCaller {
		return participants
	}
	caller := normalizeUsername(invite.Caller)
	out := make([]string, 0, len(participants))
	for _, participant := range participants {
		if participant != caller {
			out = append(out, participant)
		}
	}
	return out
}

func callParticipantOccupiesLine(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "joined", "ringing", "invited":
		return true
	default:
		return false
	}
}
