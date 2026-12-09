package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type ChatStore interface {
	ListChannels(ctx context.Context, username string) (ChannelSummary, error)
	EnsureDirect(ctx context.Context, username string, peer string) (ChannelRecord, error)
	EnsureGroup(ctx context.Context, username string, peers []string) (ChannelRecord, error)
	Messages(ctx context.Context, channelID string, sinceMillis int64, limit int) ([]MessageRecord, error)
	Send(ctx context.Context, message MessageRecord) (MessageRecord, error)
	MarkRead(ctx context.Context, username string, channelID string) error
	RenameChannel(ctx context.Context, channelID string, displayName string) error

	ChannelDisplayNames(ctx context.Context) (map[string]string, error)

	ChannelMembers(ctx context.Context, channelID string) ([]string, error)
	AddMembers(ctx context.Context, channelID string, usernames []string) ([]string, error)
	RemoveMembers(ctx context.Context, channelID string, usernames []string) ([]string, error)
	DisbandChannel(ctx context.Context, channelID string) error
	GroupSettings(ctx context.Context, channelID string) (GroupSettings, error)
	EnsureGroupOwner(ctx context.Context, channelID string, username string) (GroupSettings, error)
	UpdateGroupOwner(ctx context.Context, channelID string, username string) (GroupSettings, error)
	UpdateGroupAnnouncement(ctx context.Context, channelID string, announcement string) (GroupSettings, error)
	MarkGroupAnnouncementRead(ctx context.Context, channelID string, username string) (GroupSettings, error)
}

type GroupSettings struct {
	OwnerUsername         string   `json:"owner_username"`
	Announcement          string   `json:"announcement"`
	AnnouncementVersion   int64    `json:"announcement_version"`
	AnnouncementUpdatedAt int64    `json:"announcement_updated_at"`
	AnnouncementReadBy    []string `json:"announcement_read_by"`
}

type ChannelSummary struct {
	Channels      []ChannelRecord `json:"channels"`
	Count         int             `json:"count"`
	TotalUnread   int             `json:"total_unread"`
	TotalMentions int             `json:"total_mentions"`
}

type ChannelPeer struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Status      string `json:"status"`
	Active      bool   `json:"active"`
}

type ChannelRecord struct {
	ID           string         `json:"id"`
	Name         string         `json:"name,omitempty"`
	DisplayName  string         `json:"display_name"`
	Type         string         `json:"type"`
	Purpose      string         `json:"purpose,omitempty"`
	Header       string         `json:"header,omitempty"`
	Preview      string         `json:"preview,omitempty"`
	IsBot        bool           `json:"is_bot"`
	LastPostAt   int64          `json:"last_post_at"`
	Unread       int            `json:"unread"`
	MentionCount int            `json:"mention_count"`
	Peer         *ChannelPeer   `json:"peer,omitempty"`
	Members      []string       `json:"members,omitempty"`
	Props        map[string]any `json:"props,omitempty"`
	CreatedAt    time.Time      `json:"created_at,omitempty"`
	UpdatedAt    time.Time      `json:"updated_at,omitempty"`

	CrossCompanyReadOnly bool `json:"-"`

	TeamID string `json:"-"`
}

func (c ChannelRecord) MarshalJSON() ([]byte, error) {
	type channelRecordJSON struct {
		ID           string         `json:"id"`
		Name         string         `json:"name,omitempty"`
		DisplayName  string         `json:"display_name"`
		Type         string         `json:"type"`
		Purpose      string         `json:"purpose"`
		Header       string         `json:"header"`
		Preview      string         `json:"preview"`
		IsBot        bool           `json:"is_bot"`
		LastPostAt   int64          `json:"last_post_at"`
		Unread       int            `json:"unread"`
		MentionCount int            `json:"mention_count"`
		Peer         *ChannelPeer   `json:"peer,omitempty"`
		Members      []string       `json:"members,omitempty"`
		Props        map[string]any `json:"props,omitempty"`
		CreatedAt    time.Time      `json:"created_at,omitempty"`
		UpdatedAt    time.Time      `json:"updated_at,omitempty"`

		CrossCompanyReadOnly bool `json:"cross_company_read_only"`
	}
	return json.Marshal(channelRecordJSON{
		CrossCompanyReadOnly: c.CrossCompanyReadOnly,
		ID:                   c.ID,
		Name:                 c.Name,
		DisplayName:          c.DisplayName,
		Type:                 c.Type,
		Purpose:              c.Purpose,
		Header:               c.Header,
		Preview:              c.Preview,
		IsBot:                c.IsBot || boolFromAny(c.Props["is_bot"]),
		LastPostAt:           c.LastPostAt,
		Unread:               c.Unread,
		MentionCount:         c.MentionCount,
		Peer:                 c.Peer,
		Members:              c.Members,
		Props:                c.Props,
		CreatedAt:            c.CreatedAt,
		UpdatedAt:            c.UpdatedAt,
	})
}

type MessageRecord struct {
	ID        string         `json:"id"`
	ChannelID string         `json:"channel_id"`
	UserID    string         `json:"user_id"`
	Username  string         `json:"username,omitempty"`
	Message   string         `json:"message"`
	CreateAt  int64          `json:"create_at"`
	Type      string         `json:"type,omitempty"`
	RootID    string         `json:"root_id,omitempty"`
	Props     map[string]any `json:"props,omitempty"`
	FileIDs   []string       `json:"file_ids,omitempty"`
}

type FileChatStore struct {
	path string
	mu   sync.Mutex
}

type chatFileDB struct {
	Channels map[string]ChannelRecord    `json:"channels"`
	Messages map[string][]MessageRecord  `json:"messages"`
	Reads    map[string]map[string]int64 `json:"reads"`
}

func NewFileChatStore(path string) *FileChatStore {
	return &FileChatStore{path: path}
}

func (s *FileChatStore) ListChannels(_ context.Context, username string) (ChannelSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return ChannelSummary{}, err
	}
	username = normalizeUsername(username)
	channels := make([]ChannelRecord, 0, len(db.Channels))
	totalUnread := 0
	for _, channel := range db.Channels {
		if !channelHasMember(channel, username) {
			continue
		}
		channel = s.decorateChannel(db, channel, username)
		totalUnread += channel.Unread
		channels = append(channels, channel)
	}
	sort.Slice(channels, func(i, j int) bool { return channels[i].LastPostAt > channels[j].LastPostAt })
	return ChannelSummary{Channels: channels, Count: len(channels), TotalUnread: totalUnread, TotalMentions: 0}, nil
}

func (s *FileChatStore) EnsureDirect(_ context.Context, username string, peer string) (ChannelRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return ChannelRecord{}, err
	}
	username = normalizeUsername(username)
	peer = normalizeUsername(peer)
	if username == "" {
		return ChannelRecord{}, errors.New("no session")
	}
	if peer == "" {
		peer = "jclaw-assistant"
	}
	id := directChannelID(username, peer)
	channel, ok := db.Channels[id]
	if !ok {
		now := time.Now().UTC()
		channel = ChannelRecord{
			ID:          id,
			Name:        strings.ReplaceAll(id, ":", "__"),
			DisplayName: displayNameForDirect(username, peer),
			Type:        "D",
			Members:     []string{username, peer},
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		db.Channels[id] = channel
		if err := s.saveLocked(db); err != nil {
			return ChannelRecord{}, err
		}
	}
	return s.decorateChannel(db, channel, username), nil
}

func (s *FileChatStore) EnsureGroup(_ context.Context, username string, peers []string) (ChannelRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return ChannelRecord{}, err
	}
	username = normalizeUsername(username)
	members := uniqueUsernames(append([]string{username}, peers...))
	if username == "" {
		return ChannelRecord{}, errors.New("no session")
	}
	if len(members) < 3 {
		return ChannelRecord{}, errors.New("group requires at least 3 members")
	}
	id := groupChannelID(members)
	channel, ok := db.Channels[id]
	if !ok {
		now := time.Now().UTC()
		channel = ChannelRecord{
			ID:          id,
			Name:        strings.ReplaceAll(id, ":", "__"),
			DisplayName: groupDisplayName(username, members),
			Type:        "G",
			Members:     members,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		db.Channels[id] = channel
		if err := s.saveLocked(db); err != nil {
			return ChannelRecord{}, err
		}
	}
	return s.decorateChannel(db, channel, username), nil
}

func (s *FileChatStore) Messages(_ context.Context, channelID string, sinceMillis int64, limit int) ([]MessageRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	messages := db.Messages[channelID]
	out := make([]MessageRecord, 0, len(messages))
	for _, message := range messages {
		if sinceMillis > 0 && message.CreateAt <= sinceMillis {
			continue
		}
		out = append(out, message)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreateAt < out[j].CreateAt })
	if limit <= 0 {
		limit = 30
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

func (s *FileChatStore) Send(_ context.Context, message MessageRecord) (MessageRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return MessageRecord{}, err
	}
	message = normalizeMessage(message)
	channel, ok := db.Channels[message.ChannelID]
	if !ok {
		return MessageRecord{}, errors.New("channel not found")
	}
	db.Messages[message.ChannelID] = append(db.Messages[message.ChannelID], message)
	channel.Preview = truncate(message.Message, 80)
	channel.LastPostAt = message.CreateAt
	channel.UpdatedAt = time.Now().UTC()
	db.Channels[channel.ID] = channel
	if err := s.saveLocked(db); err != nil {
		return MessageRecord{}, err
	}
	return message, nil
}

func (s *FileChatStore) MarkRead(_ context.Context, username string, channelID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return err
	}
	username = normalizeUsername(username)
	if db.Reads[username] == nil {
		db.Reads[username] = map[string]int64{}
	}
	db.Reads[username][channelID] = time.Now().UnixMilli()
	return s.saveLocked(db)
}

func (s *FileChatStore) decorateChannel(db chatFileDB, channel ChannelRecord, username string) ChannelRecord {
	lastRead := int64(0)
	if db.Reads[username] != nil {
		lastRead = db.Reads[username][channel.ID]
	}
	unread := 0
	for _, message := range db.Messages[channel.ID] {
		if message.Username != username && message.CreateAt > lastRead {
			unread++
		}
	}
	channel.Unread = unread
	if len(db.Messages[channel.ID]) > 0 {
		last := db.Messages[channel.ID][len(db.Messages[channel.ID])-1]
		channel.Preview = truncate(last.Message, 80)
		channel.LastPostAt = last.CreateAt
	}
	return channel
}

func (s *FileChatStore) loadLocked() (chatFileDB, error) {
	db := chatFileDB{Channels: map[string]ChannelRecord{}, Messages: map[string][]MessageRecord{}, Reads: map[string]map[string]int64{}}
	if s.path == "" {
		return db, nil
	}
	body, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return db, nil
		}
		return db, err
	}
	if err := json.Unmarshal(body, &db); err != nil {
		return db, err
	}
	if db.Channels == nil {
		db.Channels = map[string]ChannelRecord{}
	}
	if db.Messages == nil {
		db.Messages = map[string][]MessageRecord{}
	}
	if db.Reads == nil {
		db.Reads = map[string]map[string]int64{}
	}
	return db, nil
}

func (s *FileChatStore) RenameChannel(_ context.Context, channelID string, displayName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return err
	}
	ch, ok := db.Channels[channelID]
	if !ok {

		ch = ChannelRecord{ID: channelID, Type: "group"}
	}
	ch.DisplayName = displayName
	db.Channels[channelID] = ch
	return s.saveLocked(db)
}

func (s *FileChatStore) ChannelDisplayNames(_ context.Context) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for id, ch := range db.Channels {
		if strings.TrimSpace(ch.DisplayName) != "" {
			out[id] = ch.DisplayName
		}
	}
	return out, nil
}

func (s *FileChatStore) ChannelMembers(_ context.Context, channelID string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	ch, ok := db.Channels[channelID]
	if !ok {
		return nil, nil
	}
	return append([]string(nil), ch.Members...), nil
}

func (s *FileChatStore) AddMembers(_ context.Context, channelID string, usernames []string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	ch, ok := db.Channels[channelID]
	if !ok {
		return nil, errors.New("channel not found")
	}
	if isDirectChannelType(ch.Type) {
		return nil, errors.New("direct message cannot manage members")
	}
	seen := map[string]struct{}{}
	for _, member := range ch.Members {
		if normalized := normalizeUsername(member); normalized != "" {
			seen[normalized] = struct{}{}
		}
	}
	added := []string{}
	for _, username := range uniqueUsernames(usernames) {
		if _, exists := seen[username]; exists {
			continue
		}
		ch.Members = append(ch.Members, username)
		seen[username] = struct{}{}
		added = append(added, username)
	}
	if len(added) == 0 {
		return added, nil
	}
	ch.UpdatedAt = time.Now().UTC()
	db.Channels[channelID] = ch
	if err := s.saveLocked(db); err != nil {
		return nil, err
	}
	return added, nil
}

func (s *FileChatStore) RemoveMembers(_ context.Context, channelID string, usernames []string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	ch, ok := db.Channels[channelID]
	if !ok {
		return nil, errors.New("channel not found")
	}
	if isDirectChannelType(ch.Type) {
		return nil, errors.New("direct message cannot manage members")
	}
	removeSet := map[string]struct{}{}
	for _, username := range uniqueUsernames(usernames) {
		removeSet[username] = struct{}{}
	}
	if len(removeSet) == 0 {
		return nil, nil
	}
	next := make([]string, 0, len(ch.Members))
	removed := []string{}
	for _, member := range ch.Members {
		normalized := normalizeUsername(member)
		if _, drop := removeSet[normalized]; drop {
			removed = append(removed, normalized)
			continue
		}
		next = append(next, member)
	}
	if len(next) == 0 {
		return nil, errors.New("群聊至少保留 1 位成员，解散请使用解散群")
	}
	ch.Members = next
	ch.UpdatedAt = time.Now().UTC()
	db.Channels[channelID] = ch
	if err := s.saveLocked(db); err != nil {
		return nil, err
	}
	return removed, nil
}

func (s *FileChatStore) DisbandChannel(_ context.Context, channelID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return err
	}
	ch, ok := db.Channels[channelID]
	if !ok {
		return errors.New("channel not found")
	}
	if isDirectChannelType(ch.Type) {
		return errors.New("direct message cannot be disbanded")
	}
	delete(db.Channels, channelID)
	delete(db.Messages, channelID)
	for username, reads := range db.Reads {
		delete(reads, channelID)
		db.Reads[username] = reads
	}
	return s.saveLocked(db)
}

func groupSettingsFromChannel(channel ChannelRecord) GroupSettings {
	settings := GroupSettings{}
	if channel.Props != nil {
		settings.OwnerUsername = normalizeUsername(stringFrom(channel.Props, "owner_username"))
		settings.Announcement = strings.TrimSpace(stringFrom(channel.Props, "announcement"))
		settings.AnnouncementVersion = int64FromAny(channel.Props["announcement_version"], 0)
		settings.AnnouncementUpdatedAt = int64FromAny(channel.Props["announcement_updated_at"], 0)
		settings.AnnouncementReadBy = uniqueUsernames(stringSliceFrom(channel.Props, "announcement_read_by"))
	}
	return settings
}

func (s *FileChatStore) GroupSettings(_ context.Context, channelID string) (GroupSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return GroupSettings{}, err
	}
	channel, ok := db.Channels[channelID]
	if !ok {
		return GroupSettings{}, nil
	}
	return groupSettingsFromChannel(channel), nil
}

func (s *FileChatStore) EnsureGroupOwner(_ context.Context, channelID string, username string) (GroupSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return GroupSettings{}, err
	}
	channel, ok := db.Channels[channelID]
	if !ok {
		channel = ChannelRecord{ID: channelID, Type: "group"}
	}
	if channel.Props == nil {
		channel.Props = map[string]any{}
	}
	settings := groupSettingsFromChannel(channel)
	if settings.OwnerUsername == "" {
		settings.OwnerUsername = normalizeUsername(username)
		channel.Props["owner_username"] = settings.OwnerUsername
		channel.UpdatedAt = time.Now().UTC()
		db.Channels[channelID] = channel
		if err := s.saveLocked(db); err != nil {
			return GroupSettings{}, err
		}
	}
	return settings, nil
}

func (s *FileChatStore) UpdateGroupAnnouncement(_ context.Context, channelID string, announcement string) (GroupSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return GroupSettings{}, err
	}
	channel, ok := db.Channels[channelID]
	if !ok {
		return GroupSettings{}, errors.New("channel not found")
	}
	if channel.Props == nil {
		channel.Props = map[string]any{}
	}
	channel.Props["announcement"] = strings.TrimSpace(announcement)
	nowMillis := time.Now().UTC().UnixMilli()
	if previous := groupSettingsFromChannel(channel).AnnouncementVersion; nowMillis <= previous {
		nowMillis = previous + 1
	}
	channel.Props["announcement_version"] = nowMillis
	channel.Props["announcement_updated_at"] = nowMillis
	owner := groupSettingsFromChannel(channel).OwnerUsername
	channel.Props["announcement_read_by"] = uniqueUsernames([]string{owner})
	channel.UpdatedAt = time.Now().UTC()
	db.Channels[channelID] = channel
	if err := s.saveLocked(db); err != nil {
		return GroupSettings{}, err
	}
	return groupSettingsFromChannel(channel), nil
}

func (s *FileChatStore) MarkGroupAnnouncementRead(_ context.Context, channelID string, username string) (GroupSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return GroupSettings{}, err
	}
	channel, ok := db.Channels[channelID]
	if !ok {
		return GroupSettings{}, errors.New("channel not found")
	}
	if channel.Props == nil {
		channel.Props = map[string]any{}
	}
	settings := groupSettingsFromChannel(channel)
	channel.Props["announcement_read_by"] = uniqueUsernames(append(settings.AnnouncementReadBy, username))
	db.Channels[channelID] = channel
	if err := s.saveLocked(db); err != nil {
		return GroupSettings{}, err
	}
	return groupSettingsFromChannel(channel), nil
}

func (s *FileChatStore) UpdateGroupOwner(_ context.Context, channelID string, username string) (GroupSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return GroupSettings{}, err
	}
	channel, ok := db.Channels[channelID]
	if !ok {
		return GroupSettings{}, errors.New("channel not found")
	}
	username = normalizeUsername(username)
	if username == "" || !channelHasMember(channel, username) {
		return GroupSettings{}, errors.New("新群主必须是群成员")
	}
	if channel.Props == nil {
		channel.Props = map[string]any{}
	}
	channel.Props["owner_username"] = username
	channel.UpdatedAt = time.Now().UTC()
	db.Channels[channelID] = channel
	if err := s.saveLocked(db); err != nil {
		return GroupSettings{}, err
	}
	return groupSettingsFromChannel(channel), nil
}

func (s *FileChatStore) saveLocked(db chatFileDB) error {
	if s.path == "" {
		return errors.New("chat file path is not configured")
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(db, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return os.WriteFile(s.path, body, 0o600)
}

type SQLChatStore struct {
	db *sql.DB
}

func NewSQLChatStore(db *sql.DB) *SQLChatStore {
	return &SQLChatStore{db: db}
}

func (s *SQLChatStore) ListChannels(ctx context.Context, username string) (ChannelSummary, error) {
	userID, err := s.userID(ctx, username)
	if err != nil {
		return ChannelSummary{}, err
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT c.id, c.display_name, c.type, c.purpose, COALESCE(c.metadata->>'preview', ''), COALESCE((c.metadata->>'last_post_at')::bigint, 0), m.unread_count, c.created_at, c.updated_at
FROM chat_channel_members m
JOIN chat_channels c ON c.id = m.channel_id
WHERE m.user_id = $1 AND m.left_at IS NULL
ORDER BY COALESCE((c.metadata->>'last_post_at')::bigint, 0) DESC, c.updated_at DESC`, userID)
	if err != nil {
		return ChannelSummary{}, err
	}
	defer rows.Close()
	channels := []ChannelRecord{}
	totalUnread := 0
	for rows.Next() {
		var channel ChannelRecord
		if err := rows.Scan(&channel.ID, &channel.DisplayName, &channel.Type, &channel.Purpose, &channel.Preview, &channel.LastPostAt, &channel.Unread, &channel.CreatedAt, &channel.UpdatedAt); err != nil {
			return ChannelSummary{}, err
		}
		channel.Name = strings.ReplaceAll(channel.ID, ":", "__")
		totalUnread += channel.Unread
		channels = append(channels, channel)
	}
	return ChannelSummary{Channels: channels, Count: len(channels), TotalUnread: totalUnread}, rows.Err()
}

func (s *SQLChatStore) EnsureDirect(ctx context.Context, username string, peer string) (ChannelRecord, error) {
	username = normalizeUsername(username)
	peer = normalizeUsername(peer)
	if peer == "" {
		peer = "jclaw-assistant"
	}
	if username == "" {
		return ChannelRecord{}, errors.New("no session")
	}
	id := directChannelID(username, peer)
	nowMillis := time.Now().UnixMilli()
	metadata, _ := json.Marshal(map[string]any{"last_post_at": nowMillis})
	_, err := s.db.ExecContext(ctx, `
INSERT INTO chat_channels (id, mattermost_channel_id, type, display_name, metadata)
VALUES ($1, $1, 'direct', $2, $3::jsonb)
ON CONFLICT (id) DO UPDATE SET updated_at = now()`, id, displayNameForDirect(username, peer), string(metadata))
	if err != nil {
		return ChannelRecord{}, err
	}
	for _, member := range []string{username, peer} {
		userID, err := s.ensureUser(ctx, member)
		if err != nil {
			return ChannelRecord{}, err
		}
		_, err = s.db.ExecContext(ctx, `
INSERT INTO chat_channel_members (channel_id, user_id, role)
VALUES ($1, $2, 'member')
ON CONFLICT (channel_id, user_id) DO UPDATE SET left_at = NULL`, id, userID)
		if err != nil {
			return ChannelRecord{}, err
		}
	}
	return ChannelRecord{ID: id, Name: strings.ReplaceAll(id, ":", "__"), DisplayName: displayNameForDirect(username, peer), Type: "D", Members: []string{username, peer}, LastPostAt: nowMillis}, nil
}

func (s *SQLChatStore) EnsureGroup(ctx context.Context, username string, peers []string) (ChannelRecord, error) {
	username = normalizeUsername(username)
	members := uniqueUsernames(append([]string{username}, peers...))
	if username == "" {
		return ChannelRecord{}, errors.New("no session")
	}
	if len(members) < 3 {
		return ChannelRecord{}, errors.New("group requires at least 3 members")
	}
	id := groupChannelID(members)
	nowMillis := time.Now().UnixMilli()
	metadata, _ := json.Marshal(map[string]any{"last_post_at": nowMillis})
	_, err := s.db.ExecContext(ctx, `
INSERT INTO chat_channels (id, mattermost_channel_id, type, display_name, metadata)
VALUES ($1, $1, 'group', $2, $3::jsonb)
ON CONFLICT (id) DO UPDATE SET updated_at = now()`, id, groupDisplayName(username, members), string(metadata))
	if err != nil {
		return ChannelRecord{}, err
	}
	for _, member := range members {
		userID, err := s.ensureUser(ctx, member)
		if err != nil {
			return ChannelRecord{}, err
		}
		role := "member"
		if member == username {
			role = "admin"
		}
		_, err = s.db.ExecContext(ctx, `
INSERT INTO chat_channel_members (channel_id, user_id, role)
VALUES ($1, $2, $3)
ON CONFLICT (channel_id, user_id) DO UPDATE SET left_at = NULL`, id, userID, role)
		if err != nil {
			return ChannelRecord{}, err
		}
	}
	return ChannelRecord{ID: id, Name: strings.ReplaceAll(id, ":", "__"), DisplayName: groupDisplayName(username, members), Type: "G", Members: members, LastPostAt: nowMillis}, nil
}

func (s *SQLChatStore) Messages(ctx context.Context, channelID string, sinceMillis int64, limit int) ([]MessageRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 30
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT COALESCE(m.legacy_post_id, m.id::text), m.channel_id, COALESCE(u.username, ''), m.message, EXTRACT(EPOCH FROM m.created_at) * 1000, m.message_type, COALESCE(m.metadata, '{}'::jsonb)::text
FROM chat_messages m
LEFT JOIN users u ON u.id = m.sender_user_id
WHERE m.channel_id = $1 AND m.deleted_at IS NULL AND (EXTRACT(EPOCH FROM m.created_at) * 1000) > $2
ORDER BY m.created_at DESC
LIMIT $3`, channelID, sinceMillis, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MessageRecord{}
	for rows.Next() {
		var message MessageRecord
		var createdFloat float64
		var metadata string
		if err := rows.Scan(&message.ID, &message.ChannelID, &message.Username, &message.Message, &createdFloat, &message.Type, &metadata); err != nil {
			return nil, err
		}
		message.UserID = message.Username
		message.CreateAt = int64(createdFloat)
		_ = json.Unmarshal([]byte(metadata), &message.Props)
		out = append(out, message)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreateAt < out[j].CreateAt })
	return out, rows.Err()
}

func (s *SQLChatStore) Send(ctx context.Context, message MessageRecord) (MessageRecord, error) {
	message = normalizeMessage(message)
	senderID, err := s.ensureUser(ctx, message.Username)
	if err != nil {
		return MessageRecord{}, err
	}
	props, _ := json.Marshal(message.Props)
	err = s.db.QueryRowContext(ctx, `
INSERT INTO chat_messages (legacy_post_id, channel_id, sender_user_id, message, message_type, metadata, created_at)
VALUES ($1, $2, $3, $4, $5, $6::jsonb, to_timestamp($7::double precision / 1000))
RETURNING COALESCE(legacy_post_id, id::text)`, message.ID, message.ChannelID, senderID, message.Message, firstString(message.Type, "text"), string(props), message.CreateAt).Scan(&message.ID)
	if err != nil {
		return MessageRecord{}, err
	}
	metadata, _ := json.Marshal(map[string]any{"preview": truncate(message.Message, 80), "last_post_at": message.CreateAt})
	_, _ = s.db.ExecContext(ctx, `UPDATE chat_channels SET metadata = metadata || $2::jsonb, updated_at = now() WHERE id = $1`, message.ChannelID, string(metadata))
	_, _ = s.db.ExecContext(ctx, `
UPDATE chat_channel_members
SET unread_count = CASE WHEN user_id = $2 THEN unread_count ELSE unread_count + 1 END
WHERE channel_id = $1`, message.ChannelID, senderID)
	return message, nil
}

func (s *SQLChatStore) MarkRead(ctx context.Context, username string, channelID string) error {
	userID, err := s.userID(ctx, username)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE chat_channel_members SET unread_count = 0, last_read_at = now() WHERE channel_id = $1 AND user_id = $2`, channelID, userID)
	return err
}

func (s *SQLChatStore) ChannelMemberUsernames(ctx context.Context, channelID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT COALESCE(u.username, '')
FROM chat_channel_members m
JOIN users u ON u.id = m.user_id
WHERE m.channel_id = $1 AND m.left_at IS NULL`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if name = strings.TrimSpace(name); name != "" {
			out = append(out, name)
		}
	}
	return out, rows.Err()
}

func (s *SQLChatStore) RenameChannel(ctx context.Context, channelID string, displayName string) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO chat_channels (id, type, display_name)
VALUES ($1, 'group', $2)
ON CONFLICT (id) DO UPDATE SET display_name = EXCLUDED.display_name, updated_at = CURRENT_TIMESTAMP`, channelID, displayName)
	return err
}

func (s *SQLChatStore) ChannelDisplayNames(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, display_name FROM chat_channels WHERE COALESCE(display_name, '') <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

func (s *SQLChatStore) ChannelMembers(ctx context.Context, channelID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT u.username
FROM chat_channel_members m
JOIN users u ON u.id = m.user_id
WHERE m.channel_id = $1 AND m.left_at IS NULL
ORDER BY lower(u.username)`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var uname string
		if err := rows.Scan(&uname); err != nil {
			return nil, err
		}
		if strings.TrimSpace(uname) != "" {
			out = append(out, uname)
		}
	}
	return out, rows.Err()
}

func (s *SQLChatStore) GroupSettings(ctx context.Context, channelID string) (GroupSettings, error) {
	var settings GroupSettings
	var readByJSON []byte
	err := s.db.QueryRowContext(ctx, `
SELECT COALESCE(metadata->>'owner_username', ''), COALESCE(metadata->>'announcement', ''),
       COALESCE((metadata->>'announcement_version')::bigint, 0),
       COALESCE((metadata->>'announcement_updated_at')::bigint, 0),
       COALESCE(metadata->'announcement_read_by', '[]'::jsonb)
FROM chat_channels WHERE id = $1`, channelID).Scan(&settings.OwnerUsername, &settings.Announcement, &settings.AnnouncementVersion, &settings.AnnouncementUpdatedAt, &readByJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return GroupSettings{}, nil
	}
	settings.OwnerUsername = normalizeUsername(settings.OwnerUsername)
	settings.Announcement = strings.TrimSpace(settings.Announcement)
	_ = json.Unmarshal(readByJSON, &settings.AnnouncementReadBy)
	settings.AnnouncementReadBy = uniqueUsernames(settings.AnnouncementReadBy)
	return settings, err
}

func (s *SQLChatStore) EnsureGroupOwner(ctx context.Context, channelID string, username string) (GroupSettings, error) {
	username = normalizeUsername(username)
	_, err := s.db.ExecContext(ctx, `
INSERT INTO chat_channels (id, type, display_name, metadata)
VALUES ($1, 'group', '', jsonb_build_object('owner_username', $2::text))
ON CONFLICT (id) DO UPDATE SET
  metadata = CASE
    WHEN COALESCE(chat_channels.metadata->>'owner_username', '') = ''
      THEN chat_channels.metadata || jsonb_build_object('owner_username', $2::text)
    ELSE chat_channels.metadata
  END,
  updated_at = CURRENT_TIMESTAMP`, channelID, username)
	if err != nil {
		return GroupSettings{}, err
	}
	return s.GroupSettings(ctx, channelID)
}

func (s *SQLChatStore) UpdateGroupAnnouncement(ctx context.Context, channelID string, announcement string) (GroupSettings, error) {
	nowMillis := time.Now().UTC().UnixMilli()
	_, err := s.db.ExecContext(ctx, `
UPDATE chat_channels
SET metadata = COALESCE(metadata, '{}'::jsonb) || jsonb_build_object(
  'announcement', $2::text,
  'announcement_version', GREATEST($3::bigint,COALESCE((metadata->>'announcement_version')::bigint,0)+1),
  'announcement_updated_at', $3::bigint,
  'announcement_read_by', jsonb_build_array(COALESCE(metadata->>'owner_username', ''))
), updated_at = CURRENT_TIMESTAMP
WHERE id = $1`, channelID, strings.TrimSpace(announcement), nowMillis)
	if err != nil {
		return GroupSettings{}, err
	}
	return s.GroupSettings(ctx, channelID)
}

func (s *SQLChatStore) MarkGroupAnnouncementRead(ctx context.Context, channelID string, username string) (GroupSettings, error) {
	username = normalizeUsername(username)
	_, err := s.db.ExecContext(ctx, `
UPDATE chat_channels
SET metadata = jsonb_set(COALESCE(metadata, '{}'::jsonb), '{announcement_read_by}',
  COALESCE(metadata->'announcement_read_by', '[]'::jsonb) || jsonb_build_array($2::text), true),
  updated_at = CURRENT_TIMESTAMP
WHERE id = $1`, channelID, username)
	if err != nil {
		return GroupSettings{}, err
	}
	return s.GroupSettings(ctx, channelID)
}

func (s *SQLChatStore) UpdateGroupOwner(ctx context.Context, channelID string, username string) (GroupSettings, error) {
	username = normalizeUsername(username)
	result, err := s.db.ExecContext(ctx, `
UPDATE chat_channels
SET metadata = jsonb_set(COALESCE(metadata, '{}'::jsonb), '{owner_username}', to_jsonb($2::text), true),
    updated_at = NOW()
WHERE id = $1`, channelID, username)
	if err != nil {
		return GroupSettings{}, err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return GroupSettings{}, errors.New("channel not found")
	}
	return s.GroupSettings(ctx, channelID)
}

func (s *SQLChatStore) AddMembers(ctx context.Context, channelID string, usernames []string) ([]string, error) {
	channelType, err := s.channelType(ctx, channelID)
	if err != nil {
		return nil, err
	}
	if isDirectChannelType(channelType) {
		return nil, errors.New("direct message cannot manage members")
	}
	added := []string{}
	for _, username := range uniqueUsernames(usernames) {
		userID, err := s.ensureUser(ctx, username)
		if err != nil {
			return nil, err
		}
		_, err = s.db.ExecContext(ctx, `
INSERT INTO chat_channel_members (channel_id, user_id, role)
VALUES ($1, $2, 'member')
ON CONFLICT (channel_id, user_id)
DO UPDATE SET
  left_at = NULL,
  joined_at = CASE WHEN chat_channel_members.left_at IS NULL THEN chat_channel_members.joined_at ELSE now() END`, channelID, userID)
		if err != nil {
			return nil, err
		}
		added = append(added, username)
	}
	if len(added) > 0 {
		_, _ = s.db.ExecContext(ctx, `UPDATE chat_channels SET updated_at = now() WHERE id = $1`, channelID)
	}
	return added, nil
}

func (s *SQLChatStore) RemoveMembers(ctx context.Context, channelID string, usernames []string) ([]string, error) {
	channelType, err := s.channelType(ctx, channelID)
	if err != nil {
		return nil, err
	}
	if isDirectChannelType(channelType) {
		return nil, errors.New("direct message cannot manage members")
	}
	removeSet := map[string]struct{}{}
	for _, username := range uniqueUsernames(usernames) {
		removeSet[username] = struct{}{}
	}
	if len(removeSet) == 0 {
		return nil, nil
	}
	current, err := s.ChannelMembers(ctx, channelID)
	if err != nil {
		return nil, err
	}
	remaining := 0
	for _, username := range current {
		if _, drop := removeSet[normalizeUsername(username)]; !drop {
			remaining++
		}
	}
	if remaining == 0 {
		return nil, errors.New("群聊至少保留 1 位成员，解散请使用解散群")
	}
	removed := []string{}
	for username := range removeSet {
		userID, err := s.userID(ctx, username)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		res, err := s.db.ExecContext(ctx, `
UPDATE chat_channel_members
SET left_at = now()
WHERE channel_id = $1 AND user_id = $2 AND left_at IS NULL`, channelID, userID)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			removed = append(removed, username)
		}
	}
	if len(removed) > 0 {
		_, _ = s.db.ExecContext(ctx, `UPDATE chat_channels SET updated_at = now() WHERE id = $1`, channelID)
	}
	sort.Strings(removed)
	return removed, nil
}

func (s *SQLChatStore) DisbandChannel(ctx context.Context, channelID string) error {
	channelType, err := s.channelType(ctx, channelID)
	if err != nil {
		return err
	}
	if isDirectChannelType(channelType) {
		return errors.New("direct message cannot be disbanded")
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM chat_channels WHERE id = $1`, channelID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("channel not found")
	}
	return nil
}

func (s *SQLChatStore) channelType(ctx context.Context, channelID string) (string, error) {
	channelID = strings.TrimSpace(channelID)
	if channelID == "" {
		return "", errors.New("channel id required")
	}
	var channelType string
	err := s.db.QueryRowContext(ctx, `SELECT type FROM chat_channels WHERE id = $1`, channelID).Scan(&channelType)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("channel not found")
	}
	return channelType, err
}

func (s *SQLChatStore) ensureUser(ctx context.Context, username string) (string, error) {
	username = normalizeUsername(username)
	var id string
	err := s.db.QueryRowContext(ctx, `
INSERT INTO users (username, display_name, status, source)
VALUES ($1, $1, 'active', 'chat')
ON CONFLICT (username) DO UPDATE SET updated_at = now()
RETURNING id`, username).Scan(&id)
	return id, err
}

func (s *SQLChatStore) userID(ctx context.Context, username string) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT id::text FROM users WHERE lower(username) = lower($1)`, normalizeUsername(username)).Scan(&id)
	return id, err
}

func normalizeMessage(message MessageRecord) MessageRecord {
	message.ChannelID = strings.TrimSpace(message.ChannelID)
	message.Username = normalizeUsername(firstString(message.Username, message.UserID))
	message.UserID = message.Username
	message.Message = strings.TrimSpace(message.Message)
	if message.ID == "" {
		message.ID = "msg-" + strings.ReplaceAll(time.Now().UTC().Format("20060102-150405.000000000"), ".", "-")
	}
	if message.CreateAt == 0 {
		message.CreateAt = time.Now().UnixMilli()
	}
	if message.Props == nil {
		message.Props = map[string]any{}
	}
	if message.Type == "" {
		message.Type = "text"
	}
	return message
}

func directChannelID(a string, b string) string {
	values := []string{normalizeUsername(a), normalizeUsername(b)}
	sort.Strings(values)
	return "dm:" + values[0] + ":" + values[1]
}

func groupChannelID(members []string) string {
	values := uniqueUsernames(members)
	sort.Strings(values)
	return "group:" + strings.Join(values, ":")
}

func groupDisplayName(username string, members []string) string {
	names := []string{}
	for _, member := range uniqueUsernames(members) {
		if member == normalizeUsername(username) {
			continue
		}
		names = append(names, member)
	}
	sort.Strings(names)
	return strings.Join(names, "、")
}

func displayNameForDirect(username string, peer string) string {
	if peer == "jclaw-assistant" {
		return "JClaw 助手"
	}
	if peer == username {
		return username
	}
	return peer
}

func channelHasMember(channel ChannelRecord, username string) bool {
	for _, member := range channel.Members {
		if normalizeUsername(member) == username {
			return true
		}
	}
	return false
}

func isDirectChannelType(channelType string) bool {
	switch strings.ToUpper(strings.TrimSpace(channelType)) {
	case "D", "DIRECT":
		return true
	default:
		return false
	}
}

func uniqueUsernames(values []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = normalizeUsername(strings.TrimPrefix(value, "@"))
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

func normalizeUsername(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func truncate(value string, max int) string {
	value = strings.TrimSpace(value)
	if len(value) <= max {
		return value
	}
	return value[:max]
}

func firstString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
