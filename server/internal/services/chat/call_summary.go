package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const legacyCallHistoryTimeout = 1200 * time.Millisecond

type chatCallSummaryTask struct {
	ID          string `json:"id"`
	Destination string `json:"destination"`
	Assignee    string `json:"assignee,omitempty"`
	PlanDate    string `json:"plan_date,omitempty"`
	Status      string `json:"status,omitempty"`
}

type chatCallSummaryItem struct {
	ID             string               `json:"id"`
	Content        string               `json:"content"`
	Evidence       string               `json:"evidence,omitempty"`
	MentionedOwner string               `json:"mentioned_owner,omitempty"`
	MentionedDate  string               `json:"mentioned_date,omitempty"`
	Task           *chatCallSummaryTask `json:"task"`
	ordinal        int
}

type chatCallSummarySection struct {
	Type  string                `json:"type"`
	Items []chatCallSummaryItem `json:"items"`
}

type chatCallSummary struct {
	CallSessionID  string                   `json:"call_session_id"`
	SchemaVersion  int                      `json:"schema_version"`
	SummaryVersion int                      `json:"summary_version"`
	Overview       string                   `json:"overview"`
	Sections       []chatCallSummarySection `json:"sections"`
}

type callSummaryRef struct {
	CallSessionID  string
	SummaryVersion int
	ChannelID      string
}

func (s *Service) enrichCallSummaryMessages(ctx context.Context, posts []map[string]any, request *http.Request) {
	if !s.config.CallSummaryEnabled || s.db == nil || len(posts) == 0 {
		return
	}
	postIDs := callSummaryPostIDs(posts)
	refs := callSummaryRefsFromPosts(posts)
	postChannelIDs := callSummaryPostChannelIDs(posts)
	postRefs := map[string]callSummaryRef{}
	if loadedPostRefs, err := loadCallSummaryRefsByPostIDs(ctx, s.db, postIDs); err == nil {
		postRefs = loadedPostRefs
		for _, ref := range loadedPostRefs {
			refs = append(refs, ref)
		}
	} else {
		log.Printf("jclaw-chat call summary refs load failed: post_count=%d err=%v", len(postIDs), err)
	}
	if loadedPostRefs, err := s.loadCallSummaryRefsFromCallHistory(ctx, request, postIDs, postRefs, postChannelIDs); err == nil {
		for postID, ref := range loadedPostRefs {
			postRefs[postID] = ref
			refs = append(refs, ref)
		}
	} else {
		log.Printf("jclaw-chat call history summary refs fallback failed: post_count=%d err=%v", len(postIDs), err)
	}
	refs = uniqueCallSummaryRefs(refs)
	summaries := map[callSummaryRef]chatCallSummary{}
	summaries, err := loadChatCallSummaries(ctx, s.db, refs)
	if err != nil {
		log.Printf("jclaw-chat call summary load failed: ref_count=%d err=%v", len(refs), err)
		return
	}
	if s.backfillLegacyCallSummaryMessages(ctx, posts, postRefs, summaries) {
		refs = callSummaryRefsFromPosts(posts)
		for _, ref := range postRefs {
			refs = append(refs, ref)
		}
		refs = uniqueCallSummaryRefs(refs)
		summaries, err = loadChatCallSummaries(ctx, s.db, refs)
		if err != nil {
			log.Printf("jclaw-chat call summary reload failed after legacy backfill: ref_count=%d err=%v", len(refs), err)
			return
		}
	}
	if len(summaries) == 0 {
		return
	}
	attachCallSummaries(posts, summaries, postRefs)
}

func attachCallSummaries(posts []map[string]any, summaries map[callSummaryRef]chatCallSummary, postRefs map[string]callSummaryRef) {
	for _, post := range posts {
		ref := callSummaryRefFromPost(post)
		if summary, ok := summaries[ref]; ok {
			post["jclaw_call_summary"] = summary
			continue
		}
		postID := strings.TrimSpace(anyString(post["id"]))
		if postID == "" || postRefs == nil {
			continue
		}
		ref, ok := postRefs[postID]
		if !ok {
			continue
		}
		postChannelID := strings.TrimSpace(anyString(post["channel_id"]))
		if postChannelID != "" && ref.ChannelID != "" && postChannelID != ref.ChannelID {
			continue
		}
		if summary, ok := summaries[ref]; ok {
			post["jclaw_call_summary"] = summary
		}
	}
}

func callSummaryRefsFromPosts(posts []map[string]any) []callSummaryRef {
	seen := map[callSummaryRef]struct{}{}
	out := make([]callSummaryRef, 0)
	for _, post := range posts {
		ref := callSummaryRefFromPost(post)
		if ref.CallSessionID == "" || ref.SummaryVersion <= 0 || ref.ChannelID == "" {
			continue
		}
		if _, exists := seen[ref]; exists {
			continue
		}
		seen[ref] = struct{}{}
		out = append(out, ref)
	}
	return out
}

func uniqueCallSummaryRefs(refs []callSummaryRef) []callSummaryRef {
	seen := map[callSummaryRef]struct{}{}
	out := make([]callSummaryRef, 0, len(refs))
	for _, ref := range refs {
		if ref.CallSessionID == "" || ref.SummaryVersion <= 0 || ref.ChannelID == "" {
			continue
		}
		if _, exists := seen[ref]; exists {
			continue
		}
		seen[ref] = struct{}{}
		out = append(out, ref)
	}
	return out
}

func callSummaryRefFromPost(post map[string]any) callSummaryRef {
	props, _ := post["props"].(map[string]any)
	if props == nil {
		return callSummaryRef{}
	}
	raw, _ := props["jclaw_call_summary"].(map[string]any)
	if raw == nil {
		return callSummaryRef{}
	}
	ref := strings.TrimSpace(anyString(raw["call_session_id"]))
	version, _ := strconv.Atoi(strings.TrimSpace(anyString(raw["summary_version"])))
	return callSummaryRef{
		CallSessionID:  ref,
		SummaryVersion: version,
		ChannelID:      strings.TrimSpace(anyString(post["channel_id"])),
	}
}

func callSummaryPostIDs(posts []map[string]any) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(posts))
	for _, post := range posts {
		if !looksLikeCallSummaryPost(post) {
			continue
		}
		id := strings.TrimSpace(anyString(post["id"]))
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func callSummaryPostChannelIDs(posts []map[string]any) map[string]string {
	out := map[string]string{}
	for _, post := range posts {
		if !looksLikeCallSummaryPost(post) {
			continue
		}
		id := strings.TrimSpace(anyString(post["id"]))
		channelID := strings.TrimSpace(anyString(post["channel_id"]))
		if id == "" || channelID == "" {
			continue
		}
		out[id] = channelID
	}
	return out
}

func looksLikeCallSummaryPost(post map[string]any) bool {
	message := strings.TrimSpace(anyString(post["message"]))
	return strings.Contains(message, "通话纪要") || strings.Contains(message, "【通话概要】")
}

func loadCallSummaryRefsByPostIDs(ctx context.Context, db *sql.DB, postIDs []string) (map[string]callSummaryRef, error) {
	if db == nil || len(postIDs) == 0 {
		return map[string]callSummaryRef{}, nil
	}
	placeholders := make([]string, len(postIDs))
	args := make([]any, len(postIDs))
	for i, postID := range postIDs {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		args[i] = postID
	}
	rows, err := db.QueryContext(ctx, `
SELECT metadata->>'summary_post_id',
       id::text,
       channel_id,
       COALESCE(NULLIF(metadata->>'summary_version', '')::integer, 0)
FROM call_sessions
WHERE metadata->>'summary_post_id' IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[string]callSummaryRef{}
	for rows.Next() {
		var postID string
		var ref callSummaryRef
		if err := rows.Scan(&postID, &ref.CallSessionID, &ref.ChannelID, &ref.SummaryVersion); err != nil {
			return nil, err
		}
		postID = strings.TrimSpace(postID)
		if !validCallSummaryPostRef(postID, ref) {
			continue
		}
		out[postID] = ref
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func validCallSummaryPostRef(postID string, ref callSummaryRef) bool {

	return strings.TrimSpace(postID) != "" &&
		ref.CallSessionID != "" &&
		ref.ChannelID != "" &&
		ref.SummaryVersion >= 0
}

type legacyCallHistorySession struct {
	ID                string   `json:"id"`
	RoomName          string   `json:"roomName"`
	ChannelID         string   `json:"channelId"`
	ChannelType       string   `json:"channelType"`
	RootPostID        string   `json:"rootPostId"`
	InitiatorUserID   string   `json:"initiatorUserId"`
	InitiatorUsername string   `json:"initiatorUsername"`
	InvitedUsernames  []string `json:"invitedUsernames"`
	JoinedUsernames   []string `json:"joinedUsernames"`
	StartedAt         string   `json:"startedAt"`
	EndedAt           string   `json:"endedAt"`
	DurationSeconds   *int     `json:"durationSeconds"`
	Status            string   `json:"status"`
	RecordingFileID   string   `json:"recordingFileId"`
	RecordingStatus   string   `json:"recordingStatus"`
	RecordingBytes    *int64   `json:"recordingBytes"`
	Transcript        string   `json:"transcript"`
	Summary           string   `json:"summary"`
	SummaryPostID     string   `json:"summaryPostId"`
	SummaryVersion    int      `json:"summaryVersion"`
}

func (s *Service) loadCallSummaryRefsFromCallHistory(ctx context.Context, request *http.Request, postIDs []string, existing map[string]callSummaryRef, postChannelIDs map[string]string) (map[string]callSummaryRef, error) {
	if s.db == nil || request == nil || len(postIDs) == 0 || strings.TrimSpace(s.config.CallURL) == "" {
		return map[string]callSummaryRef{}, nil
	}
	missing := missingCallSummaryPostIDSet(postIDs, existing)
	if len(missing) == 0 {
		return map[string]callSummaryRef{}, nil
	}
	sessions := make([]legacyCallHistorySession, 0)
	channelIDs := missingCallSummaryChannelIDs(missing, postChannelIDs)
	historyCtx, cancelHistory := context.WithTimeout(ctx, legacyCallHistoryTimeout)
	defer cancelHistory()
	if strings.TrimSpace(s.config.CallsBridgeToken) != "" && len(channelIDs) > 0 {
		for _, channelID := range channelIDs {
			loaded, err := s.fetchLegacyCallHistorySessions(historyCtx, request, channelID)
			if err != nil {
				continue
			}
			sessions = append(sessions, loaded...)
		}
	}
	if len(sessions) == 0 {
		loaded, err := s.fetchLegacyCallHistorySessions(historyCtx, request, "")
		if err != nil {
			return nil, err
		}
		sessions = loaded
	}
	out := map[string]callSummaryRef{}
	for _, session := range sessions {
		postID := strings.TrimSpace(session.SummaryPostID)
		if _, ok := missing[postID]; !ok {
			continue
		}
		ref, err := s.ensureLegacyCallSessionForSummary(ctx, session)
		if err != nil || ref.CallSessionID == "" {
			continue
		}
		out[postID] = ref
	}
	return out, nil
}

func (s *Service) fetchLegacyCallHistorySessions(ctx context.Context, request *http.Request, channelID string) ([]legacyCallHistorySession, error) {
	fetchCtx, cancel := context.WithTimeout(ctx, legacyCallHistoryTimeout)
	defer cancel()
	endpoint, err := callHistoryEndpoint(s.config.CallURL, channelID)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "jclaw-chat-call-summary-backfill/1.0")
	s.addCallHistoryFallbackAuthHeaders(req, request)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("call history status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var payload struct {
		Sessions []legacyCallHistorySession `json:"sessions"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	return payload.Sessions, nil
}

func (s *Service) addCallHistoryFallbackAuthHeaders(req *http.Request, source *http.Request) {
	if req == nil || source == nil {
		return
	}
	for _, header := range []string{"Cookie", "Authorization"} {
		if value := strings.TrimSpace(source.Header.Get(header)); value != "" {
			req.Header.Set(header, value)
		}
	}
	token := strings.TrimSpace(s.config.CallsBridgeToken)
	if token == "" {
		return
	}
	req.Header.Set("X-Calls-Bridge-Token", token)
	if identity, ok := s.sessionIdentity(source); ok {
		if username := strings.TrimSpace(identity.Username); username != "" {
			req.Header.Set("X-JClaw-Username", username)
		}
		if userID := strings.TrimSpace(identity.UID); userID != "" {
			req.Header.Set("X-JClaw-User-ID", userID)
		}
	}
}

func missingCallSummaryPostIDSet(postIDs []string, existing map[string]callSummaryRef) map[string]struct{} {
	missing := map[string]struct{}{}
	for _, postID := range postIDs {
		postID = strings.TrimSpace(postID)
		if postID == "" {
			continue
		}
		if existing != nil {
			if ref, ok := existing[postID]; ok && ref.CallSessionID != "" && ref.ChannelID != "" {
				continue
			}
		}
		missing[postID] = struct{}{}
	}
	return missing
}

func missingCallSummaryChannelIDs(missing map[string]struct{}, postChannelIDs map[string]string) []string {
	if len(missing) == 0 || len(postChannelIDs) == 0 {
		return nil
	}
	seen := map[string]struct{}{}
	out := make([]string, 0)
	for postID := range missing {
		channelID := strings.TrimSpace(postChannelIDs[postID])
		if channelID == "" {
			continue
		}
		if _, ok := seen[channelID]; ok {
			continue
		}
		seen[channelID] = struct{}{}
		out = append(out, channelID)
	}
	sort.Strings(out)
	return out
}

func callHistoryEndpoint(base string, channelID string) (string, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		return "", fmt.Errorf("call service URL is empty")
	}
	parsed, err := url.Parse(strings.TrimRight(base, "/") + "/api/calls/history")
	if err != nil {
		return "", err
	}
	q := parsed.Query()
	q.Set("limit", "200")
	if channelID = strings.TrimSpace(channelID); channelID != "" {
		q.Set("channelId", channelID)
	}
	parsed.RawQuery = q.Encode()
	return parsed.String(), nil
}

func (s *Service) ensureLegacyCallSessionForSummary(ctx context.Context, session legacyCallHistorySession) (callSummaryRef, error) {
	id := strings.TrimSpace(session.ID)
	if _, err := uuid.Parse(id); err != nil {
		return callSummaryRef{}, err
	}
	channelID := strings.TrimSpace(session.ChannelID)
	if channelID == "" {
		return callSummaryRef{}, nil
	}
	metadata, err := json.Marshal(legacyCallHistoryMetadata(session))
	if err != nil {
		return callSummaryRef{}, err
	}
	var ref callSummaryRef
	err = s.db.QueryRowContext(ctx, `
INSERT INTO call_sessions (
  id, legacy_call_id, room_name, channel_id, status, started_at, ended_at, metadata
) VALUES (
  $1::uuid, $1::text, $2, $3, $4, NULLIF($5, '')::timestamptz, NULLIF($6, '')::timestamptz, $7::jsonb
)
ON CONFLICT (id) DO UPDATE SET
  legacy_call_id = COALESCE(call_sessions.legacy_call_id, EXCLUDED.legacy_call_id),
  room_name = COALESCE(NULLIF(EXCLUDED.room_name, ''), call_sessions.room_name),
  channel_id = COALESCE(NULLIF(EXCLUDED.channel_id, ''), call_sessions.channel_id),
  status = EXCLUDED.status,
  started_at = COALESCE(call_sessions.started_at, EXCLUDED.started_at),
  ended_at = COALESCE(EXCLUDED.ended_at, call_sessions.ended_at),
  metadata = call_sessions.metadata || EXCLUDED.metadata,
  updated_at = now()
RETURNING id::text,
          channel_id,
          COALESCE(NULLIF(metadata->>'summary_version', '')::integer, 0)`,
		id,
		firstString(strings.TrimSpace(session.RoomName), "jclaw-"+channelID+"-"+strings.ReplaceAll(id, "-", "")),
		channelID,
		legacyCallSessionStatus(session.Status),
		strings.TrimSpace(session.StartedAt),
		strings.TrimSpace(session.EndedAt),
		string(metadata),
	).Scan(&ref.CallSessionID, &ref.ChannelID, &ref.SummaryVersion)
	if err != nil {
		return callSummaryRef{}, err
	}
	return ref, nil
}

func legacyCallHistoryMetadata(session legacyCallHistorySession) map[string]any {
	return map[string]any{
		"channel_type":       session.ChannelType,
		"root_post_id":       session.RootPostID,
		"initiator_user_id":  session.InitiatorUserID,
		"initiator_username": session.InitiatorUsername,
		"invited_usernames":  session.InvitedUsernames,
		"joined_usernames":   session.JoinedUsernames,
		"duration_seconds":   session.DurationSeconds,
		"history_status":     session.Status,
		"recording_file_id":  session.RecordingFileID,
		"recording_status":   session.RecordingStatus,
		"recording_bytes":    session.RecordingBytes,
		"transcript":         session.Transcript,
		"summary":            session.Summary,
		"summary_post_id":    session.SummaryPostID,
	}
}

func legacyCallSessionStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ringing", "answered", "missed", "declined", "ended", "failed":
		return strings.ToLower(strings.TrimSpace(status))
	case "completed", "ready":
		return "ended"
	default:
		return "ended"
	}
}

func loadChatCallSummaries(ctx context.Context, db *sql.DB, refs []callSummaryRef) (map[callSummaryRef]chatCallSummary, error) {
	if db == nil || len(refs) == 0 {
		return map[callSummaryRef]chatCallSummary{}, nil
	}
	ids := make([]string, 0, len(refs))
	seenIDs := map[string]struct{}{}
	for _, ref := range refs {
		if _, exists := seenIDs[ref.CallSessionID]; exists {
			continue
		}
		seenIDs[ref.CallSessionID] = struct{}{}
		ids = append(ids, ref.CallSessionID)
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, ref := range ids {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		args[i] = ref
	}
	rows, err := db.QueryContext(ctx, `
	SELECT cs.id::text,
	       cs.channel_id,
	       COALESCE(NULLIF(cs.metadata->>'summary_schema_version', '')::integer, 1),
       COALESCE(NULLIF(cs.metadata->>'summary_version', '')::integer, 0),
       COALESCE(cs.metadata->'summary_structured'->>'overview', ''),
       COALESCE(csi.id::text, ''),
       COALESCE(csi.section, ''),
       COALESCE(csi.ordinal, 0),
       COALESCE(csi.content, ''),
       COALESCE(csi.evidence_text, ''),
       COALESCE(csi.mentioned_owner, ''),
       COALESCE(csi.mentioned_date::text, ''),
       COALESCE(link.task_legacy_id, ''),
       COALESCE(link.destination, ''),
       COALESCE(task.status, ''),
       COALESCE(assignee.username, ''),
       COALESCE(task.metadata->>'plan_date', '')
FROM call_sessions cs
LEFT JOIN call_summary_items csi
       ON csi.call_session_id = cs.id
      AND csi.active = true
      AND csi.summary_version = COALESCE(NULLIF(cs.metadata->>'summary_version', '')::integer, 0)
LEFT JOIN call_summary_task_links link
       ON link.summary_item_id = csi.id
LEFT JOIN tasks task
       ON task.legacy_id = link.task_legacy_id
LEFT JOIN users assignee
       ON assignee.id = task.assignee_user_id
WHERE `+sqlref.UUIDInList("cs.id", placeholders)+`
ORDER BY cs.id, csi.summary_version, csi.section, csi.ordinal`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	loadedRows := make([]chatCallSummaryRow, 0)
	for rows.Next() {
		var row chatCallSummaryRow
		if err := rows.Scan(
			&row.CallSessionID, &row.ChannelID, &row.SchemaVersion, &row.SummaryVersion, &row.Overview,
			&row.Item.ID, &row.Section, &row.Item.ordinal, &row.Item.Content, &row.Item.Evidence,
			&row.Item.MentionedOwner, &row.Item.MentionedDate,
			&row.TaskID, &row.Destination, &row.TaskStatus, &row.Assignee, &row.PlanDate,
		); err != nil {
			return nil, err
		}
		loadedRows = append(loadedRows, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return assembleChatCallSummaries(loadedRows), nil
}

type chatCallSummaryRow struct {
	CallSessionID  string
	ChannelID      string
	SchemaVersion  int
	SummaryVersion int
	Overview       string
	Item           chatCallSummaryItem
	Section        string
	TaskID         string
	Destination    string
	TaskStatus     string
	Assignee       string
	PlanDate       string
}

func assembleChatCallSummaries(rows []chatCallSummaryRow) map[callSummaryRef]chatCallSummary {
	type sectionItems map[string][]chatCallSummaryItem
	bySection := map[callSummaryRef]sectionItems{}
	summaries := map[callSummaryRef]chatCallSummary{}
	for _, row := range rows {
		ref := callSummaryRef{CallSessionID: row.CallSessionID, SummaryVersion: row.SummaryVersion, ChannelID: row.ChannelID}
		summary := chatCallSummary{
			CallSessionID: row.CallSessionID, SchemaVersion: row.SchemaVersion,
			SummaryVersion: row.SummaryVersion, Overview: row.Overview,
		}
		if existing, ok := summaries[ref]; ok {
			summary = existing
		}
		summaries[ref] = summary
		if row.Item.ID == "" || row.Section == "" {
			continue
		}
		if row.TaskID != "" {
			row.Item.Task = &chatCallSummaryTask{
				ID: row.TaskID, Destination: row.Destination, Assignee: row.Assignee,
				PlanDate: row.PlanDate, Status: row.TaskStatus,
			}
		}
		if bySection[ref] == nil {
			bySection[ref] = sectionItems{}
		}
		bySection[ref][row.Section] = append(bySection[ref][row.Section], row.Item)
	}

	sectionOrder := []string{"topic", "decision", "done", "todo", "next_action"}
	for ref, summary := range summaries {
		sections := make([]chatCallSummarySection, 0, len(sectionOrder))
		for _, section := range sectionOrder {
			items := bySection[ref][section]
			if items == nil {
				items = []chatCallSummaryItem{}
			}
			sort.Slice(items, func(i, j int) bool { return items[i].ordinal < items[j].ordinal })
			sections = append(sections, chatCallSummarySection{Type: section, Items: items})
		}
		summary.Sections = sections
		summaries[ref] = summary
	}
	return summaries
}

type legacyCallSummaryItem struct {
	Content        string `json:"content"`
	Evidence       string `json:"evidence,omitempty"`
	MentionedOwner string `json:"mentioned_owner,omitempty"`
	MentionedDate  string `json:"mentioned_date,omitempty"`
}

type legacyCallSummary struct {
	Overview    string                  `json:"overview"`
	Topics      []legacyCallSummaryItem `json:"topics"`
	Decisions   []legacyCallSummaryItem `json:"decisions"`
	Done        []legacyCallSummaryItem `json:"done"`
	Todos       []legacyCallSummaryItem `json:"todos"`
	NextActions []legacyCallSummaryItem `json:"next_actions"`
}

type legacyCallSummarySection struct {
	Name  string
	Items []legacyCallSummaryItem
}

const legacyStructuredSummarySchemaVersion = 2

var legacyMarkdownOrderedListPrefix = regexp.MustCompile(`^\s*\d+[.)、]\s*`)

func (s *Service) backfillLegacyCallSummaryMessages(ctx context.Context, posts []map[string]any, postRefs map[string]callSummaryRef, summaries map[callSummaryRef]chatCallSummary) bool {
	if s.db == nil || len(posts) == 0 || len(postRefs) == 0 {
		return false
	}
	changed := false
	for _, post := range posts {
		postID := strings.TrimSpace(anyString(post["id"]))
		if postID == "" {
			continue
		}
		ref, ok := postRefs[postID]
		if !ok || ref.CallSessionID == "" || ref.ChannelID == "" {
			continue
		}
		postChannelID := strings.TrimSpace(anyString(post["channel_id"]))
		if postChannelID != "" && ref.ChannelID != "" && postChannelID != ref.ChannelID {
			continue
		}
		if summaryHasItems(summaries[ref]) {
			continue
		}
		parsed, ok := parseLegacyCallSummaryMarkdown(anyString(post["message"]))
		if !ok || legacyCallSummaryItemCount(parsed) == 0 {
			continue
		}
		nextVersion, channelID, err := s.persistLegacyCallSummary(ctx, ref.CallSessionID, parsed)
		if err != nil || nextVersion <= 0 {
			if err != nil {
				log.Printf("jclaw-chat legacy call summary backfill failed: post_id=%s call_session_id=%s err=%v", postID, ref.CallSessionID, err)
			}
			continue
		}
		postRefs[postID] = callSummaryRef{
			CallSessionID:  ref.CallSessionID,
			SummaryVersion: nextVersion,
			ChannelID:      firstString(channelID, ref.ChannelID),
		}
		changed = true
	}
	return changed
}

func summaryHasItems(summary chatCallSummary) bool {
	for _, section := range summary.Sections {
		if len(section.Items) > 0 {
			return true
		}
	}
	return false
}

func (s *Service) persistLegacyCallSummary(ctx context.Context, callSessionID string, summary legacyCallSummary) (int, string, error) {
	callSessionID = strings.TrimSpace(callSessionID)
	if callSessionID == "" {
		return 0, "", nil
	}
	encoded, err := json.Marshal(summary)
	if err != nil {
		return 0, "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, "", err
	}
	defer tx.Rollback()

	var channelID string
	var currentVersion int
	var hasItems bool
	if err := tx.QueryRowContext(ctx, `
SELECT channel_id,
       COALESCE(NULLIF(metadata->>'summary_version', '')::integer, 0),
       EXISTS (
         SELECT 1 FROM call_summary_items csi
         WHERE csi.call_session_id = call_sessions.id
           AND csi.active = true
           AND csi.summary_version = COALESCE(NULLIF(call_sessions.metadata->>'summary_version', '')::integer, 0)
       )
FROM call_sessions
WHERE id = $1::uuid
FOR UPDATE`, callSessionID).Scan(&channelID, &currentVersion, &hasItems); err != nil {
		return 0, "", err
	}
	if hasItems && currentVersion > 0 {
		return currentVersion, channelID, tx.Commit()
	}

	nextVersion := currentVersion + 1
	if nextVersion <= 0 {
		nextVersion = 1
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE call_summary_items
SET active = false
WHERE call_session_id = $1::uuid AND active = true`, callSessionID); err != nil {
		return 0, "", err
	}
	for _, section := range legacyCallSummarySections(summary) {
		for ordinal, item := range section.Items {
			if _, err := tx.ExecContext(ctx, `
INSERT INTO call_summary_items (
  call_session_id, summary_version, section, ordinal, content,
  evidence_text, mentioned_owner, mentioned_date, active
) VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, NULLIF($8, '')::date, true)`,
				callSessionID, nextVersion, section.Name, ordinal, item.Content,
				item.Evidence, item.MentionedOwner, item.MentionedDate,
			); err != nil {
				return 0, "", err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE call_sessions
	SET metadata = metadata || jsonb_build_object(
	      'summary_schema_version', $2::integer,
	      'summary_version', $3::integer,
	      'summary_structured', $4::jsonb
	    ),
    updated_at = now()
WHERE id = $1::uuid`, callSessionID, legacyStructuredSummarySchemaVersion, nextVersion, string(encoded)); err != nil {
		return 0, "", err
	}
	if err := tx.Commit(); err != nil {
		return 0, "", err
	}
	return nextVersion, channelID, nil
}

func parseLegacyCallSummaryMarkdown(markdown string) (legacyCallSummary, bool) {
	markdown = strings.TrimSpace(strings.ReplaceAll(markdown, "\r\n", "\n"))
	if markdown == "" {
		return legacyCallSummary{}, false
	}
	var summary legacyCallSummary
	current := ""
	for _, line := range strings.Split(markdown, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if line == "---" || strings.Contains(line, "转写全文") {
			break
		}
		if section, rest, ok := splitLegacyCallSummaryHeading(line); ok {
			current = section
			line = rest
			if line == "" {
				continue
			}
		}
		if current == "" {
			continue
		}
		switch current {
		case "overview":
			if isEmptyLegacyCallSummaryItem(line) {
				continue
			}
			if summary.Overview == "" {
				summary.Overview = truncateLegacyCallSummaryText(line, 1200)
			} else {
				summary.Overview = truncateLegacyCallSummaryText(summary.Overview+"\n"+line, 1200)
			}
		case "topic":
			if item, ok := legacyMarkdownSummaryItem(line); ok {
				summary.Topics = appendLegacyCallSummaryItem(summary.Topics, item)
			}
		case "decision":
			if item, ok := legacyMarkdownSummaryItem(line); ok {
				summary.Decisions = appendLegacyCallSummaryItem(summary.Decisions, item)
			}
		case "done":
			if item, ok := legacyMarkdownSummaryItem(line); ok {
				summary.Done = appendLegacyCallSummaryItem(summary.Done, item)
			}
		case "todo":
			if item, ok := legacyMarkdownSummaryItem(line); ok {
				summary.Todos = appendLegacyCallSummaryItem(summary.Todos, item)
			}
		case "next_action":
			if item, ok := legacyMarkdownSummaryItem(line); ok {
				summary.NextActions = appendLegacyCallSummaryItem(summary.NextActions, item)
			}
		}
	}
	summary.Overview = truncateLegacyCallSummaryText(summary.Overview, 1200)
	return summary, summary.Overview != "" || legacyCallSummaryItemCount(summary) > 0
}

func splitLegacyCallSummaryHeading(line string) (string, string, bool) {
	headings := []struct {
		title   string
		section string
	}{
		{title: "【通话概要】", section: "overview"},
		{title: "【讨论议题】", section: "topic"},
		{title: "【关键决定】", section: "decision"},
		{title: "【已完成事项】", section: "done"},
		{title: "【待办事项】", section: "todo"},
		{title: "【下次行动】", section: "next_action"},
	}
	trimmed := strings.TrimSpace(strings.Trim(line, "*# "))
	for _, heading := range headings {
		if strings.HasPrefix(trimmed, heading.title) {
			return heading.section, strings.TrimSpace(strings.TrimPrefix(trimmed, heading.title)), true
		}
	}
	return "", "", false
}

func legacyMarkdownSummaryItem(line string) (legacyCallSummaryItem, bool) {
	content := strings.TrimSpace(line)
	content = strings.TrimPrefix(content, "-")
	content = strings.TrimPrefix(content, "*")
	content = strings.TrimPrefix(content, "•")
	content = strings.TrimPrefix(content, "·")
	content = legacyMarkdownOrderedListPrefix.ReplaceAllString(content, "")
	content = strings.TrimSpace(strings.Trim(content, "*"))
	if isEmptyLegacyCallSummaryItem(content) {
		return legacyCallSummaryItem{}, false
	}
	return legacyCallSummaryItem{Content: truncateLegacyCallSummaryText(content, 500)}, true
}

func appendLegacyCallSummaryItem(items []legacyCallSummaryItem, item legacyCallSummaryItem) []legacyCallSummaryItem {
	if item.Content == "" || len(items) >= 20 {
		return items
	}
	key := strings.ToLower(strings.Join(strings.Fields(item.Content), ""))
	for _, existing := range items {
		if strings.ToLower(strings.Join(strings.Fields(existing.Content), "")) == key {
			return items
		}
	}
	return append(items, item)
}

func isEmptyLegacyCallSummaryItem(value string) bool {
	value = strings.ToLower(strings.TrimSpace(strings.Trim(value, "。.!！?？")))
	switch value {
	case "", "无", "无明确", "未明确", "暂无", "没有", "none", "n/a", "na", "无有效内容":
		return true
	default:
		return false
	}
}

func truncateLegacyCallSummaryText(value string, maxRunes int) string {
	value = strings.TrimSpace(value)
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) > maxRunes {
		value = string(runes[:maxRunes])
	}
	return strings.TrimSpace(value)
}

func legacyCallSummaryItemCount(summary legacyCallSummary) int {
	return len(summary.Topics) + len(summary.Decisions) + len(summary.Todos) + len(summary.NextActions)
}

func legacyCallSummarySections(summary legacyCallSummary) []legacyCallSummarySection {
	return []legacyCallSummarySection{
		{Name: "topic", Items: summary.Topics},
		{Name: "decision", Items: summary.Decisions},
		{Name: "todo", Items: summary.Todos},
		{Name: "next_action", Items: summary.NextActions},
	}
}
