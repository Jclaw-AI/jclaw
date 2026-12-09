package call

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

const callRecordSchemaVersion = 1

type callRecordPayload struct {
	CallSessionID        string   `json:"call_session_id"`
	ChannelID            string   `json:"channel_id"`
	Status               string   `json:"status"`
	InitiatorUsername    string   `json:"initiator_username"`
	InitiatorDisplayName string   `json:"initiator_display_name"`
	TargetUsernames      []string `json:"target_usernames"`
	ParticipantUsernames []string `json:"participant_usernames"`
	AnsweredUsernames    []string `json:"answered_usernames"`
	StartedAt            string   `json:"started_at,omitempty"`
	AnsweredAt           string   `json:"answered_at,omitempty"`
	EndedAt              string   `json:"ended_at,omitempty"`
	DurationSeconds      int      `json:"duration_seconds"`
	DurationMS           int64    `json:"duration_ms,omitempty"`
	Reason               string   `json:"reason,omitempty"`
	RecordingStatus      string   `json:"recording_status,omitempty"`
	RecordingDetail      string   `json:"recording_status_detail,omitempty"`
	SchemaVersion        int      `json:"schema_version"`
}

func (s *Service) ensureCallRecord(ctx context.Context, invite CallInvite) string {
	if strings.TrimSpace(invite.CallSessionID) == "" || strings.TrimSpace(invite.ChannelID) == "" {
		return ""
	}
	if s.db == nil {
		log.Printf("[jclaw-call] create call record skipped session=%s: database not configured", invite.CallSessionID)
		return ""
	}

	localLock := s.callRecordLock(invite.CallSessionID)
	localLock.Lock()
	defer localLock.Unlock()

	if existing := s.callRecordPostID(ctx, invite.CallSessionID); existing != "" {
		return existing
	}
	conn, release, err := s.lockCallRecord(ctx, invite.CallSessionID)
	if err != nil {
		log.Printf("[jclaw-call] lock call record session=%s: %v", invite.CallSessionID, err)
		return ""
	}
	defer release()

	if existing := callRecordPostIDFrom(ctx, conn, invite.CallSessionID); existing != "" {
		return existing
	}
	payload := callRecordFromInvite(invite, "")
	if answered := callRecordAnsweredUsernamesFrom(ctx, conn, invite.CallSessionID, invite.Caller); len(answered) > 0 {
		payload.AnsweredUsernames = answered
		if payload.Status == "cancelled" || payload.Status == "interrupted" {
			payload.Status = "completed"
		}
	}
	postID, err := s.createCallRecordPost(ctx, invite.ChannelID, payload)
	if err != nil {
		log.Printf("[jclaw-call] create call record session=%s: %v", invite.CallSessionID, err)
		return ""
	}
	if postID != "" {
		persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := setCallRecordPostIDOn(persistCtx, conn, invite.CallSessionID, postID); err != nil {

			log.Printf("[jclaw-call] persist call record session=%s post=%s: %v", invite.CallSessionID, postID, err)
		}
	}
	return postID
}

func (s *Service) callRecordLock(callSessionID string) *sync.Mutex {
	var hash uint32 = 2166136261
	for i := 0; i < len(callSessionID); i++ {
		hash ^= uint32(callSessionID[i])
		hash *= 16777619
	}
	return &s.callRecordMu[hash%uint32(len(s.callRecordMu))]
}

func (s *Service) lockCallRecord(ctx context.Context, callSessionID string) (*sql.Conn, func(), error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, nil, err
	}
	lockKey := "jclaw-call-record:" + strings.TrimSpace(callSessionID)
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		conn.Close()
		return nil, nil, err
	}
	release := func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.ExecContext(unlockCtx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, lockKey); err != nil {
			log.Printf("[jclaw-call] unlock call record session=%s: %v", callSessionID, err)
		}
		_ = conn.Close()
	}
	return conn, release, nil
}

func (s *Service) updateCallRecord(ctx context.Context, invite CallInvite, reason string) {
	postID := s.callRecordPostID(ctx, invite.CallSessionID)
	if postID == "" {
		postID = s.ensureCallRecord(ctx, invite)
	}
	if postID == "" {
		return
	}
	payload := callRecordFromInvite(invite, reason)
	if history, found, err := s.store.GetHistory(ctx, invite.CallSessionID); err == nil && found {
		mergeCallRecordHistory(&payload, history)
	}
	if answered := s.callRecordAnsweredUsernames(ctx, invite.CallSessionID, invite.Caller); len(answered) > 0 {
		payload.AnsweredUsernames = answered
		if payload.Status == "cancelled" || payload.Status == "interrupted" {
			payload.Status = "completed"
		}
	}
	if _, err := s.patchOrReplaceCallRecordPost(ctx, invite.CallSessionID, invite.ChannelID, postID, payload); err != nil {
		log.Printf("[jclaw-call] update call record session=%s post=%s: %v", invite.CallSessionID, postID, err)
	}
}

func (s *Service) updateCallRecordFromHistory(ctx context.Context, history CallHistorySession) bool {
	postID := s.callRecordPostIDForHistory(ctx, history.ID, history.RoomName, history.RootPostID)
	if postID == "" {
		return false
	}
	payload := callRecordPayload{
		CallSessionID: history.ID, ChannelID: history.ChannelID, Status: callRecordStatus(history.Status, history.JoinedUsernames, history.EndedAt),
		InitiatorUsername: history.InitiatorUsername, InitiatorDisplayName: history.InitiatorUsername,
		TargetUsernames:      withoutUsername(history.InvitedUsernames, history.InitiatorUsername),
		ParticipantUsernames: uniqueUsernames(history.InvitedUsernames), AnsweredUsernames: uniqueUsernames(history.JoinedUsernames),
		StartedAt: history.StartedAt, EndedAt: history.EndedAt, SchemaVersion: callRecordSchemaVersion,
	}
	mergeCallRecordHistory(&payload, history)
	if answered := s.callRecordAnsweredUsernames(ctx, history.ID, history.InitiatorUsername); len(answered) > 0 {
		payload.AnsweredUsernames = answered
		if payload.Status == "cancelled" || payload.Status == "interrupted" {
			payload.Status = "completed"
		}
	}
	if _, err := s.patchOrReplaceCallRecordPost(ctx, history.ID, history.ChannelID, postID, payload); err != nil {
		log.Printf("[jclaw-call] attach summary to call record session=%s post=%s: %v", history.ID, postID, err)
		return false
	}
	return true
}

func (s *Service) callRecordPostIDForHistory(ctx context.Context, callSessionID, roomName, rootPostID string) string {
	if postID := s.callRecordPostID(ctx, callSessionID); postID != "" {
		return postID
	}

	if postID := strings.TrimSpace(rootPostID); isMattermostID(postID) {
		s.setCallRecordPostID(ctx, callSessionID, postID)
		return postID
	}
	if s.db == nil || strings.TrimSpace(roomName) == "" {
		return ""
	}
	var postID string
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(metadata->>'call_record_post_id','') FROM call_sessions WHERE room_name=$1 ORDER BY created_at DESC LIMIT 1`, roomName).Scan(&postID)
	return strings.TrimSpace(postID)
}

func callRecordFromInvite(invite CallInvite, reason string) callRecordPayload {

	duration := 0
	if !invite.AnsweredAt.IsZero() && !invite.EndedAt.IsZero() {
		duration = max(0, int(invite.EndedAt.Sub(invite.AnsweredAt).Seconds()))
	}
	var durationMS int64
	if !invite.AnsweredAt.IsZero() && !invite.EndedAt.IsZero() {
		durationMS = max(0, invite.EndedAt.Sub(invite.AnsweredAt).Milliseconds())
	}

	answered := []string{}
	status := callRecordStatus(invite.Status, answered, timeString(invite.EndedAt))
	if !invite.AnsweredAt.IsZero() && (status == "cancelled" || status == "interrupted") {
		status = "completed"
	}
	return callRecordPayload{
		CallSessionID: invite.CallSessionID, ChannelID: invite.ChannelID, Status: status,
		InitiatorUsername: invite.Caller, InitiatorDisplayName: firstString(invite.CallerDisplay, invite.Caller),
		TargetUsernames: withoutUsername(invite.Participants, invite.Caller), ParticipantUsernames: uniqueUsernames(invite.Participants),
		AnsweredUsernames: answered, StartedAt: timeString(invite.StartedAt), AnsweredAt: timeString(invite.AnsweredAt),
		EndedAt: timeString(invite.EndedAt), DurationSeconds: duration, DurationMS: durationMS, Reason: strings.TrimSpace(reason), SchemaVersion: callRecordSchemaVersion,
	}
}

func mergeCallRecordHistory(payload *callRecordPayload, history CallHistorySession) {
	joined := withoutUsername(uniqueUsernames(history.JoinedUsernames), history.InitiatorUsername)
	if len(joined) > 0 {
		payload.AnsweredUsernames = joined
	}
	payload.Status = callRecordStatus(history.Status, payload.AnsweredUsernames, history.EndedAt)
	if len(payload.ParticipantUsernames) == 0 {
		payload.ParticipantUsernames = uniqueUsernames(history.InvitedUsernames)
	}
	if history.StartedAt != "" {
		payload.StartedAt = history.StartedAt
	}
	if history.EndedAt != "" {
		payload.EndedAt = history.EndedAt
	}
	if history.AnsweredAt != "" {
		payload.AnsweredAt = history.AnsweredAt

		if payload.Status == "cancelled" || payload.Status == "interrupted" {
			payload.Status = "completed"
		}
	}
	if history.DurationSeconds != nil {
		payload.DurationSeconds = max(0, *history.DurationSeconds)
	}
	if history.DurationMS != nil {
		payload.DurationMS = max(0, *history.DurationMS)
	}
	payload.RecordingStatus = history.RecordingStatus
	payload.RecordingDetail = history.RecordingStatusDetail
}

func callRecordStatus(status string, joined []string, endedAt string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ringing":
		return "ringing"
	case "answered":
		return "connected"
	case "missed":
		return "missed"
	case "declined":
		return "declined"
	case "failed":
		return "interrupted"
	case "completed", "ready":
		return "completed"
	case "ended":
		if len(joined) > 0 {
			return "completed"
		}
		if endedAt != "" {
			return "cancelled"
		}
	}
	return "interrupted"
}

func withoutUsername(values []string, username string) []string {
	wanted := normalizeUsername(username)
	out := make([]string, 0, len(values))
	for _, value := range uniqueUsernames(values) {
		if normalizeUsername(value) != wanted {
			out = append(out, value)
		}
	}
	return out
}

func timeString(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339Nano)
}

func (s *Service) callRecordPostID(ctx context.Context, callSessionID string) string {
	if s.db == nil || strings.TrimSpace(callSessionID) == "" {
		return ""
	}
	return callRecordPostIDFrom(ctx, s.db, callSessionID)
}

type callRecordDB interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func callRecordPostIDFrom(ctx context.Context, db callRecordDB, callSessionID string) string {
	var postID string
	_ = db.QueryRowContext(ctx, `SELECT COALESCE(metadata->>'call_record_post_id','') FROM call_sessions WHERE `+callRefWhere+` LIMIT 1`, callSessionID).Scan(&postID)
	return strings.TrimSpace(postID)
}

func (s *Service) setCallRecordPostID(ctx context.Context, callSessionID, postID string) {
	if s.db == nil || postID == "" {
		return
	}
	if err := setCallRecordPostIDOn(ctx, s.db, callSessionID, postID); err != nil {
		log.Printf("[jclaw-call] persist call record session=%s post=%s: %v", callSessionID, postID, err)
	}
}

func setCallRecordPostIDOn(ctx context.Context, db callRecordDB, callSessionID, postID string) error {
	result, err := db.ExecContext(ctx, `UPDATE call_sessions SET metadata=metadata || jsonb_build_object('call_record_post_id',$2::text), updated_at=now() WHERE `+callRefWhere, callSessionID, postID)
	if err != nil {
		return err
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		return fmt.Errorf("call session not found")
	}
	return nil
}

func (s *Service) callRecordAnsweredUsernames(ctx context.Context, callSessionID, caller string) []string {
	if s.db == nil || strings.TrimSpace(callSessionID) == "" {
		return nil
	}
	return callRecordAnsweredUsernamesFrom(ctx, s.db, callSessionID, caller)
}

func callRecordAnsweredUsernamesFrom(ctx context.Context, db callRecordDB, callSessionID, caller string) []string {
	rows, err := db.QueryContext(ctx, `
SELECT COALESCE(u.username, '')
FROM call_participants cp
JOIN call_sessions cs ON cs.id = cp.call_session_id
JOIN users u ON u.id = cp.user_id
WHERE `+callRefWhereCS+`
  AND cp.status IN ('joined', 'left')
ORDER BY COALESCE(cp.joined_at, cs.started_at), lower(u.username)`, callSessionID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	answered := []string{}
	for rows.Next() {
		var username string
		if rows.Scan(&username) == nil && normalizeUsername(username) != normalizeUsername(caller) {
			answered = append(answered, username)
		}
	}
	return uniqueUsernames(answered)
}

func callRecordProps(payload callRecordPayload) map[string]any {
	raw, _ := json.Marshal(payload)
	value := map[string]any{}
	_ = json.Unmarshal(raw, &value)
	return map[string]any{"jclaw_assistant": true, "jclaw_call_record": value}
}

func callRecordMessage(payload callRecordPayload) string {
	return fmt.Sprintf("JClaw 通话助手 · %s发起了语音通话", firstString(payload.InitiatorDisplayName, payload.InitiatorUsername))
}

func (s *Service) createCallRecordPost(ctx context.Context, channelID string, payload callRecordPayload) (string, error) {
	if !isMattermostID(channelID) {
		return "", fmt.Errorf("call record channel is not a Mattermost channel")
	}
	return s.postMattermostMessage(ctx, channelID, "", callRecordMessage(payload), callRecordProps(payload), callRecordPendingPostID(payload.CallSessionID))
}

func callRecordPendingPostID(callSessionID string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(callSessionID)))

	return hex.EncodeToString(sum[:13])
}

func (s *Service) patchCallRecordPost(ctx context.Context, postID string, payload callRecordPayload) error {
	apiBase := normalizeMattermostAPIURL(s.config.MattermostAPIURL)
	token := strings.TrimSpace(s.config.MattermostBotToken)
	if apiBase == "" || token == "" || !isMattermostID(postID) {
		return fmt.Errorf("mattermost call record patch not configured")
	}
	return mattermostCallJSON(ctx, apiBase, token, http.MethodPut, "/posts/"+postID, map[string]any{
		"id": postID, "message": callRecordMessage(payload), "props": callRecordProps(payload),
	}, nil)
}

func (s *Service) patchOrReplaceCallRecordPost(ctx context.Context, callSessionID, channelID, postID string, payload callRecordPayload) (string, error) {
	err := s.patchCallRecordPost(ctx, postID, payload)
	if err == nil {
		return postID, nil
	}
	if !mattermostCallForbidden(err) {
		return "", err
	}
	replacementID, createErr := s.createCallRecordPost(ctx, channelID, payload)
	if createErr != nil {
		return "", fmt.Errorf("replace forbidden call record post: patch: %v; create: %w", err, createErr)
	}
	s.setCallRecordPostID(ctx, callSessionID, replacementID)
	log.Printf("[jclaw-call] replaced non-bot call record session=%s old_post=%s new_post=%s", callSessionID, postID, replacementID)
	return replacementID, nil
}
