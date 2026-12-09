package chat

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/httpserve"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

const (
	chatAttachmentsMax  = 9
	chatMediaCache      = "private, max-age=86400, immutable"
	fileInfoConcurrency = 4
)

type mattermostUserClient struct {
	apiBase string
	token   string
	client  *http.Client
}

type mattermostChannel struct {
	ID            string `json:"id"`
	TeamID        string `json:"team_id"`
	Name          string `json:"name"`
	DisplayName   string `json:"display_name"`
	Type          string `json:"type"`
	Purpose       string `json:"purpose"`
	Header        string `json:"header"`
	LastPostAt    int64  `json:"last_post_at"`
	TotalMsgCount int64  `json:"total_msg_count"`
	CreateAt      int64  `json:"create_at"`
	UpdateAt      int64  `json:"update_at"`
}

type mattermostChannelMember struct {
	ChannelID    string `json:"channel_id"`
	MsgCount     int64  `json:"msg_count"`
	MentionCount int    `json:"mention_count"`
}

type mattermostPost struct {
	ID        string         `json:"id"`
	ChannelID string         `json:"channel_id"`
	UserID    string         `json:"user_id"`
	Message   string         `json:"message"`
	CreateAt  int64          `json:"create_at"`
	UpdateAt  int64          `json:"update_at"`
	EditAt    int64          `json:"edit_at"`
	DeleteAt  int64          `json:"delete_at"`
	Type      string         `json:"type"`
	RootID    string         `json:"root_id"`
	Props     map[string]any `json:"props"`
	FileIDs   []string       `json:"file_ids"`
}

type mattermostUserProfile struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	IsBot       bool   `json:"is_bot"`
}

type mattermostChannelMemberRecord struct {
	UserID string `json:"user_id"`
}

type mattermostPostsResponse struct {
	Order []string                  `json:"order"`
	Posts map[string]mattermostPost `json:"posts"`
}

type mattermostFileInfo struct {
	ID              string `json:"id"`
	PostID          string `json:"post_id"`
	Name            string `json:"name"`
	MimeType        string `json:"mime_type"`
	Size            int64  `json:"size"`
	Width           int    `json:"width"`
	Height          int    `json:"height"`
	Extension       string `json:"extension"`
	HasPreviewImage bool   `json:"has_preview_image"`
}

type chatAttachmentMeta struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	MimeType        string `json:"mime_type"`
	Size            int64  `json:"size"`
	Width           int    `json:"width,omitempty"`
	Height          int    `json:"height,omitempty"`
	Extension       string `json:"extension,omitempty"`
	HasPreviewImage bool   `json:"has_preview_image,omitempty"`
	Kind            string `json:"kind"`
	URL             string `json:"url"`
	DownloadURL     string `json:"download_url"`
	ThumbnailURL    string `json:"thumbnail_url,omitempty"`
	PreviewURL      string `json:"preview_url,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	ETag            string `json:"etag,omitempty"`
	CacheKey        string `json:"cache_key,omitempty"`
}

func (s *Service) mattermostEnabled() bool {
	return normalizeChatMattermostAPIURL(s.config.MattermostAPIURL) != ""
}

func (s *Service) mattermostClientForRequest(r *http.Request) (mattermostUserClient, requestauth.Identity, map[string]any, bool) {
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		return mattermostUserClient{}, requestauth.Identity{}, map[string]any{"error": "no session", "need_relogin": true}, false
	}
	tokenResult := s.userMattermostToken(r, identity)
	if tokenResult["error"] != nil {
		return mattermostUserClient{}, identity, tokenResult, false
	}
	token := strings.TrimSpace(fmt.Sprint(tokenResult["token"]))
	if token == "" {
		return mattermostUserClient{}, identity, map[string]any{"error": "session 已过期，请重新登录", "need_relogin": true}, false
	}
	return mattermostUserClient{
		apiBase: normalizeChatMattermostAPIURL(s.config.MattermostAPIURL),
		token:   token,
		client:  &http.Client{Timeout: 20 * time.Second},
	}, identity, nil, true
}

func (s *Service) userMattermostToken(r *http.Request, identity requestauth.Identity) map[string]any {
	if cookie, err := r.Cookie("MMAUTHTOKEN"); err == nil && strings.TrimSpace(cookie.Value) != "" {
		return map[string]any{"token": strings.TrimSpace(cookie.Value)}
	}
	enc := strings.TrimSpace(identity.MattermostTokenEnc)
	if enc == "" {
		return map[string]any{"error": "session 已过期，请重新登录", "need_relogin": true}
	}
	token, err := s.decryptVaultValue(enc)
	if err != nil || strings.TrimSpace(token) == "" {
		return map[string]any{"error": "session 已过期，请重新登录", "need_relogin": true}
	}
	return map[string]any{"token": strings.TrimSpace(token)}
}

func (s *Service) decryptVaultValue(ciphertext string) (string, error) {
	key, err := s.vaultKey()
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < 12+gcm.Overhead()+1 {
		return "", errors.New("ciphertext too short")
	}
	iv := raw[:12]
	tag := raw[12 : 12+gcm.Overhead()]
	encrypted := raw[12+gcm.Overhead():]
	combined := append(append([]byte{}, encrypted...), tag...)
	plain, err := gcm.Open(nil, iv, combined, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func (s *Service) vaultKey() ([]byte, error) {
	if raw := strings.TrimSpace(s.config.VaultKey); raw != "" {
		if key, err := base64.StdEncoding.DecodeString(raw); err == nil && len(key) == 32 {
			return key, nil
		}
	}
	keyFile := strings.TrimSpace(s.config.VaultKeyFile)
	if keyFile == "" {
		return nil, errors.New("vault key file is not configured")
	}
	key, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("vault key must be 32 bytes")
	}
	return key, nil
}

func (c mattermostUserClient) doJSON(ctx context.Context, method string, apiPath string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.apiBase+apiPath, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	resBody, _ := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		msg := extractMattermostClientError(res.StatusCode, string(resBody))
		if res.StatusCode == http.StatusUnauthorized {
			msg = "MM session 已过期，请重新登录"
		}
		return mattermostHTTPError{Status: res.StatusCode, Message: msg}
	}
	if out == nil || len(bytes.TrimSpace(resBody)) == 0 {
		return nil
	}
	return json.Unmarshal(resBody, out)
}

func (c mattermostUserClient) doRaw(ctx context.Context, method string, apiPath string, headers map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.apiBase+apiPath, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	for key, value := range headers {
		if strings.TrimSpace(value) != "" {
			req.Header.Set(key, value)
		}
	}
	res, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		defer res.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(res.Body, 2<<20))
		return nil, mattermostHTTPError{Status: res.StatusCode, Message: extractMattermostClientError(res.StatusCode, string(body))}
	}
	return res, nil
}

type mattermostHTTPError struct {
	Status  int
	Message string
}

func (e mattermostHTTPError) Error() string {
	return e.Message
}

func extractMattermostClientError(status int, text string) string {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return fmt.Sprintf("MM %d", status)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err == nil {
		for _, key := range []string{"message", "error", "id"} {
			if value := strings.TrimSpace(fmt.Sprint(parsed[key])); value != "" && value != "<nil>" {
				return value
			}
		}
	}
	if len(raw) > 200 {
		return raw[:200]
	}
	return raw
}

func mattermostErrorPayload(err error) map[string]any {
	if err == nil {
		return nil
	}
	payload := map[string]any{"error": err.Error()}
	var mmErr mattermostHTTPError
	if errors.As(err, &mmErr) && mmErr.Status == http.StatusUnauthorized {
		payload["need_relogin"] = true
	}
	return payload
}

func mattermostErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimSpace(err.Error())
}

func (c mattermostUserClient) channelsSummary(ctx context.Context, botUserID string) (ChannelSummary, error) {
	var teams []map[string]any
	if err := c.doJSON(ctx, http.MethodGet, "/users/me/teams", nil, &teams); err != nil {
		return ChannelSummary{}, err
	}
	channels := []ChannelRecord{}

	seen := map[string]struct{}{}
	totalUnread := 0
	totalMentions := 0
	for _, team := range teams {
		teamID := strings.TrimSpace(fmt.Sprint(team["id"]))
		if teamID == "" {
			continue
		}
		var mmChannels []mattermostChannel
		if err := c.doJSON(ctx, http.MethodGet, "/users/me/teams/"+url.PathEscape(teamID)+"/channels", nil, &mmChannels); err != nil {
			return ChannelSummary{}, err
		}
		memberByChannel := map[string]mattermostChannelMember{}
		var members []mattermostChannelMember
		if err := c.doJSON(ctx, http.MethodGet, "/users/me/teams/"+url.PathEscape(teamID)+"/channels/members", nil, &members); err == nil {
			for _, member := range members {
				memberByChannel[member.ChannelID] = member
			}
		} else {
			etagjson.MarkDegraded(ctx)
		}
		botUserIDs := c.botUserIDsForDirectChannels(ctx, mmChannels)
		for _, channel := range mmChannels {
			if _, dup := seen[channel.ID]; dup {
				continue
			}
			member := memberByChannel[channel.ID]
			unread := int(channel.TotalMsgCount - member.MsgCount)
			if unread < 0 {
				unread = 0
			}
			record := ChannelRecord{
				ID:           channel.ID,
				TeamID:       firstString(strings.TrimSpace(channel.TeamID), teamID),
				Name:         channel.Name,
				DisplayName:  channel.DisplayName,
				Type:         channel.Type,
				Purpose:      channel.Purpose,
				Header:       channel.Header,
				Preview:      truncate(firstString(channel.Purpose, channel.Header), 80),
				LastPostAt:   channel.LastPostAt,
				Unread:       unread,
				MentionCount: member.MentionCount,
			}
			if channel.CreateAt > 0 {
				record.CreatedAt = time.UnixMilli(channel.CreateAt).UTC()
			}
			if channel.UpdateAt > 0 {
				record.UpdatedAt = time.UnixMilli(channel.UpdateAt).UTC()
			}
			if channel.Type == "D" {
				if channelNameHasDirectUserID(channel.Name, botUserID) {
					record.IsBot = true
					record.Props = map[string]any{"is_bot": true}
				} else if channelNameHasAnyDirectUserID(channel.Name, botUserIDs) {
					continue
				}
			}
			seen[channel.ID] = struct{}{}
			totalUnread += unread
			totalMentions += member.MentionCount
			channels = append(channels, record)
		}
	}
	sort.Slice(channels, func(i, j int) bool { return channels[i].LastPostAt > channels[j].LastPostAt })
	return ChannelSummary{Channels: channels, Count: len(channels), TotalUnread: totalUnread, TotalMentions: totalMentions}, nil
}

func (c mattermostUserClient) botUserIDsForDirectChannels(ctx context.Context, channels []mattermostChannel) map[string]struct{} {
	ids := []string{}
	for _, channel := range channels {
		if channel.Type != "D" {
			continue
		}
		ids = append(ids, directChannelUserIDs(channel.Name)...)
	}
	users, err := c.usersByIDs(ctx, ids)
	if err != nil {
		etagjson.MarkDegraded(ctx)
		return nil
	}
	bots := map[string]struct{}{}
	for _, user := range users {
		if !user.IsBot {
			continue
		}
		if id := strings.TrimSpace(user.ID); id != "" {
			bots[id] = struct{}{}
		}
	}
	return bots
}

func directChannelUserIDs(channelName string) []string {
	parts := strings.Split(strings.TrimSpace(channelName), "__")
	ids := make([]string, 0, len(parts))
	for _, part := range parts {
		if id := strings.TrimSpace(part); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func channelNameHasDirectUserID(channelName string, userID string) bool {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false
	}
	for _, id := range directChannelUserIDs(channelName) {
		if id == userID {
			return true
		}
	}
	return false
}

func channelNameHasAnyDirectUserID(channelName string, userIDs map[string]struct{}) bool {
	if len(userIDs) == 0 {
		return false
	}
	for _, id := range directChannelUserIDs(channelName) {
		if _, ok := userIDs[id]; ok {
			return true
		}
	}
	return false
}

func (c mattermostUserClient) directChannel(ctx context.Context, userID string, peerID string) (ChannelRecord, error) {
	var channel mattermostChannel
	if err := c.doJSON(ctx, http.MethodPost, "/channels/direct", []string{userID, peerID}, &channel); err != nil {
		return ChannelRecord{}, err
	}
	return channelRecordFromMattermost(channel), nil
}

func (c mattermostUserClient) existingDirectChannel(ctx context.Context, teamID string, userID string, peerID string) (ChannelRecord, error) {
	teamID = strings.TrimSpace(teamID)
	userID = strings.TrimSpace(userID)
	peerID = strings.TrimSpace(peerID)
	if teamID == "" || userID == "" || peerID == "" || userID == peerID {
		return ChannelRecord{}, errors.New("existing direct channel requires team and two distinct users")
	}
	var channels []mattermostChannel
	path := "/users/me/teams/" + url.PathEscape(teamID) + "/channels"
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &channels); err != nil {
		return ChannelRecord{}, err
	}
	want := map[string]bool{userID: true, peerID: true}
	for _, channel := range channels {
		ids := directChannelUserIDs(channel.Name)
		if channel.Type != "D" || len(ids) != 2 || !want[ids[0]] || !want[ids[1]] || ids[0] == ids[1] {
			continue
		}
		var members []mattermostChannelMember
		memberPath := "/users/me/teams/" + url.PathEscape(teamID) + "/channels/members"
		if err := c.doJSON(ctx, http.MethodGet, memberPath, nil, &members); err != nil {
			return ChannelRecord{}, err
		}
		for _, member := range members {
			if member.ChannelID != channel.ID {
				continue
			}
			unread := int(channel.TotalMsgCount - member.MsgCount)
			if unread < 0 {
				unread = 0
			}
			record := channelRecordFromMattermost(channel)
			record.Unread = unread
			record.MentionCount = member.MentionCount
			return record, nil
		}
		return ChannelRecord{}, errors.New("direct channel membership does not exist")
	}
	return ChannelRecord{}, errors.New("direct channel does not exist")
}

func (c mattermostUserClient) groupChannel(ctx context.Context, userIDs []string) (ChannelRecord, error) {
	var channel mattermostChannel
	if err := c.doJSON(ctx, http.MethodPost, "/channels/group", userIDs, &channel); err != nil {
		return ChannelRecord{}, err
	}
	return channelRecordFromMattermost(channel), nil
}

func (c mattermostUserClient) privateChannel(ctx context.Context, teamID string, name string, displayName string) (ChannelRecord, error) {
	var channel mattermostChannel
	if err := c.doJSON(ctx, http.MethodPost, "/channels", map[string]any{
		"team_id":      teamID,
		"name":         name,
		"display_name": displayName,
		"type":         "P",
		"purpose":      "",
	}, &channel); err != nil {
		return ChannelRecord{}, err
	}
	return channelRecordFromMattermost(channel), nil
}

func (c mattermostUserClient) convertGroupToPrivateChannel(ctx context.Context, channelID string, teamID string, name string, displayName string) (ChannelRecord, error) {
	var channel mattermostChannel
	if err := c.doJSON(ctx, http.MethodPost, "/channels/"+url.PathEscape(channelID)+"/convert_to_channel", map[string]any{
		"channel_id":   channelID,
		"team_id":      teamID,
		"name":         name,
		"display_name": displayName,
	}, &channel); err != nil {
		return ChannelRecord{}, err
	}
	return channelRecordFromMattermost(channel), nil
}

func (c mattermostUserClient) addChannelMember(ctx context.Context, channelID string, userID string) error {
	return c.doJSON(ctx, http.MethodPost, "/channels/"+url.PathEscape(channelID)+"/members", map[string]any{"user_id": userID}, nil)
}

func (c mattermostUserClient) removeChannelMember(ctx context.Context, channelID string, userID string) error {
	return c.doJSON(ctx, http.MethodDelete, "/channels/"+url.PathEscape(channelID)+"/members/"+url.PathEscape(userID), nil, nil)
}

func (c mattermostUserClient) archiveChannel(ctx context.Context, channelID string) error {
	return c.doJSON(ctx, http.MethodDelete, "/channels/"+url.PathEscape(channelID), nil, nil)
}

func (c mattermostUserClient) channel(ctx context.Context, channelID string) (mattermostChannel, error) {
	var channel mattermostChannel
	err := c.doJSON(ctx, http.MethodGet, "/channels/"+url.PathEscape(channelID), nil, &channel)
	return channel, err
}

func (c mattermostUserClient) usersByIDs(ctx context.Context, ids []string) ([]mattermostUserProfile, error) {
	seen := map[string]struct{}{}
	unique := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	const batchSize = 200
	users := make([]mattermostUserProfile, 0, len(unique))
	for start := 0; start < len(unique); start += batchSize {
		end := min(start+batchSize, len(unique))
		var batch []mattermostUserProfile
		if err := c.doJSON(ctx, http.MethodPost, "/users/ids", unique[start:end], &batch); err != nil {
			return nil, err
		}
		users = append(users, batch...)
	}
	return users, nil
}

func (c mattermostUserClient) channelMembers(ctx context.Context, channelID string) ([]mattermostUserProfile, error) {
	channelID = strings.TrimSpace(channelID)
	if channelID == "" {
		return nil, fmt.Errorf("channel id required")
	}
	const perPage = 200
	userIDs := make([]string, 0, perPage)
	for page := 0; ; page++ {
		var members []mattermostChannelMemberRecord
		path := fmt.Sprintf(
			"/channels/%s/members?page=%d&per_page=%d",
			url.PathEscape(channelID),
			page,
			perPage,
		)
		if err := c.doJSON(ctx, http.MethodGet, path, nil, &members); err != nil {
			return nil, err
		}
		for _, member := range members {
			if id := strings.TrimSpace(member.UserID); id != "" {
				userIDs = append(userIDs, id)
			}
		}
		if len(members) < perPage {
			break
		}
	}
	return c.usersByIDs(ctx, userIDs)
}

func (c mattermostUserClient) messages(ctx context.Context, channelID string, sinceMillis int64, beforePostID string) ([]map[string]any, error) {
	apiPath := "/channels/" + url.PathEscape(channelID) + "/posts?per_page=30"
	if sinceMillis > 0 {
		apiPath = "/channels/" + url.PathEscape(channelID) + "/posts?since=" + url.QueryEscape(fmt.Sprint(sinceMillis))
	} else if strings.TrimSpace(beforePostID) != "" {
		apiPath = "/channels/" + url.PathEscape(channelID) + "/posts?before=" + url.QueryEscape(strings.TrimSpace(beforePostID)) + "&per_page=30"
	}
	var data mattermostPostsResponse
	if err := c.doJSON(ctx, http.MethodGet, apiPath, nil, &data); err != nil {
		return nil, err
	}
	posts := make([]mattermostPost, 0, len(data.Order))
	for _, id := range data.Order {
		if post, ok := data.Posts[id]; ok {
			posts = append(posts, post)
		}
	}
	return c.formatPosts(ctx, posts), nil
}

func (c mattermostUserClient) formatPosts(ctx context.Context, posts []mattermostPost) []map[string]any {
	sort.Slice(posts, func(i, j int) bool { return posts[i].CreateAt < posts[j].CreateAt })
	seen := map[string]struct{}{}
	fileIDs := make([]string, 0)
	userIDs := make([]string, 0, len(posts))
	seenUsers := map[string]struct{}{}
	for _, post := range posts {
		if post.UserID != "" {
			if _, ok := seenUsers[post.UserID]; !ok {
				seenUsers[post.UserID] = struct{}{}
				userIDs = append(userIDs, post.UserID)
			}
		}
		for _, fileID := range post.FileIDs {
			fileID = strings.TrimSpace(fileID)
			if fileID == "" {
				continue
			}
			if _, ok := seen[fileID]; ok {
				continue
			}
			seen[fileID] = struct{}{}
			fileIDs = append(fileIDs, fileID)
		}
	}
	infoMap := c.fileInfos(ctx, fileIDs)
	userByID := map[string]mattermostUserProfile{}
	if users, err := c.usersByIDs(ctx, userIDs); err == nil {
		for _, user := range users {
			if id := strings.TrimSpace(user.ID); id != "" {
				userByID[id] = user
			}
		}
	}
	out := make([]map[string]any, 0, len(posts))
	for _, post := range posts {
		jclawFiles, attachmentOrder := chatFileServiceProps(post.Props)
		attachments := buildOrderedMattermostAttachments(post.FileIDs, infoMap, jclawFiles, attachmentOrder)
		item := map[string]any{
			"id":         post.ID,
			"channel_id": post.ChannelID,
			"user_id":    post.UserID,
			"message":    sanitizeChatDisplayMessage(post.Message),
			"create_at":  post.CreateAt,

			"update_at":   post.UpdateAt,
			"edit_at":     post.EditAt,
			"delete_at":   post.DeleteAt,
			"type":        post.Type,
			"root_id":     post.RootID,
			"props":       post.Props,
			"file_ids":    post.FileIDs,
			"attachments": attachments,
		}
		if clientMessageID := strings.TrimSpace(anyString(post.Props["jclaw_client_msg_id"])); clientMessageID != "" {
			item["client_msg_id"] = clientMessageID
		}
		if user, ok := userByID[post.UserID]; ok {
			item["username"] = strings.TrimSpace(user.Username)
			item["display_name"] = firstString(user.DisplayName, user.Username)
		}
		if taskCard := legacyTaskCardFromMattermostPost(post); taskCard != nil {
			item["jclaw_task_card"] = taskCard
		}
		out = append(out, item)
	}
	return out
}

func (c mattermostUserClient) fileInfos(ctx context.Context, fileIDs []string) map[string]mattermostFileInfo {
	infoMap := make(map[string]mattermostFileInfo, len(fileIDs))
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, fileInfoConcurrency)
	for _, fileID := range fileIDs {
		fileID := strings.TrimSpace(fileID)
		if fileID == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				return
			}
			var info mattermostFileInfo
			if err := c.doJSON(ctx, http.MethodGet, "/files/"+url.PathEscape(fileID)+"/info", nil, &info); err != nil {
				return
			}
			mu.Lock()
			infoMap[fileID] = info
			mu.Unlock()
		}()
	}
	wg.Wait()
	return infoMap
}

func (c mattermostUserClient) send(ctx context.Context, channelID string, message string, rootID string, legacyFileIDs []string, props map[string]any) (mattermostPost, error) {
	return c.sendWithPendingPostID(ctx, channelID, message, rootID, legacyFileIDs, props, "")
}

func (c mattermostUserClient) recentPostByClientMessageID(
	ctx context.Context,
	channelID string,
	clientMessageID string,
	userID string,
) (mattermostPost, bool, error) {
	channelID = strings.TrimSpace(channelID)
	clientMessageID = strings.TrimSpace(clientMessageID)
	if channelID == "" || clientMessageID == "" {
		return mattermostPost{}, false, nil
	}
	apiPath := "/channels/" + url.PathEscape(channelID) + "/posts?per_page=30"
	var data mattermostPostsResponse
	if err := c.doJSON(ctx, http.MethodGet, apiPath, nil, &data); err != nil {
		return mattermostPost{}, false, err
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return mattermostPost{}, false, nil
	}
	for _, id := range data.Order {
		post, ok := data.Posts[id]
		if !ok {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(post.UserID), userID) {
			continue
		}
		if strings.TrimSpace(anyString(post.Props["jclaw_client_msg_id"])) == clientMessageID {
			return post, true, nil
		}
	}
	return mattermostPost{}, false, nil
}

func (c mattermostUserClient) sendWithPendingPostID(ctx context.Context, channelID string, message string, rootID string, legacyFileIDs []string, props map[string]any, pendingPostID string) (mattermostPost, error) {
	payload := map[string]any{
		"channel_id": channelID,
		"message":    message,
	}
	if rootID != "" {
		payload["root_id"] = rootID
	}
	if len(legacyFileIDs) > 0 {
		payload["file_ids"] = legacyFileIDs
	}
	if len(props) > 0 {
		payload["props"] = props
	}
	if pendingPostID = strings.TrimSpace(pendingPostID); pendingPostID != "" {
		payload["pending_post_id"] = pendingPostID
	}
	var post mattermostPost
	err := c.doJSON(ctx, http.MethodPost, "/posts", payload, &post)
	return post, err
}

func (c mattermostUserClient) markRead(ctx context.Context, channelID string) error {
	return c.doJSON(ctx, http.MethodPost, "/channels/members/me/view", map[string]any{"channel_id": channelID}, nil)
}

func (c mattermostUserClient) verifyMembership(ctx context.Context, channelID string, userID string) error {
	var member map[string]any
	return c.doJSON(ctx, http.MethodGet, "/channels/"+url.PathEscape(channelID)+"/members/"+url.PathEscape(userID), nil, &member)
}

func (s *Service) handleMattermostFile(w http.ResponseWriter, r *http.Request, fileID string) {
	client, identity, _, ok := s.mattermostClientForRequest(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	fileID = strings.Trim(strings.TrimSpace(fileID), "/")
	if fileID == "" {
		http.NotFound(w, r)
		return
	}
	disposition := "inline"
	if strings.TrimSpace(r.URL.Query().Get("download")) != "" {
		disposition = "attachment"
	}
	filenameHint := decodeChatFilename(r.URL.Query().Get("filename"), "attachment.bin")
	etag := `"` + fileID + `"`
	if isFileServiceAttachmentID(fileID) {
		channelID := strings.TrimSpace(r.URL.Query().Get("channel_id"))
		if channelID == "" {
			http.Error(w, "channel_id required", http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(identity.UID) == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if err := client.verifyMembership(r.Context(), channelID, identity.UID); err != nil || s.ensureMattermostChannelIDAccessible(r.Context(), client, channelID, identity.Username, identity.UID) != nil {
			http.Error(w, "file not found", http.StatusNotFound)
			return
		}
		if strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
			w.Header().Set("ETag", etag)
			w.Header().Set("Cache-Control", chatMediaCache)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		presigned, err := s.getFileServicePresignedDownload(r.Context(), fileID, identity.Username, "project", channelID, disposition == "attachment")
		if err != nil {
			http.Error(w, "file not found", http.StatusNotFound)
			return
		}
		download, _ := presigned["download"].(map[string]any)
		downloadURL := strings.TrimSpace(fmt.Sprint(download["url"]))
		if downloadURL == "" {
			http.Error(w, "file proxy failed", http.StatusBadGateway)
			return
		}
		file, _ := presigned["file"].(map[string]any)
		res, err := fetchProxyURL(r.Context(), downloadURL, r.Header.Get("Range"))
		if err != nil {
			http.Error(w, "file proxy failed", http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		name := firstString(anyString(file["filename"]), filenameHint, fileID)
		contentType := firstString(anyString(file["mime_type"]), res.Header.Get("Content-Type"), "application/octet-stream")
		writeProxyResponse(w, res, contentType, disposition, name, etag)
		return
	}
	if _, err := s.authorizeLegacyMattermostFile(r.Context(), client, identity, fileID); err != nil {
		http.Error(w, "file not found", http.StatusNotFound)
		return
	}
	if strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", chatMediaCache)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	res, err := client.doRaw(r.Context(), http.MethodGet, "/files/"+url.PathEscape(fileID), map[string]string{"Range": r.Header.Get("Range")})
	if err != nil {
		var mmErr mattermostHTTPError
		if errors.As(err, &mmErr) {
			status := http.StatusBadGateway
			if mmErr.Status == http.StatusUnauthorized {
				status = http.StatusUnauthorized
			} else if mmErr.Status == http.StatusNotFound {
				status = http.StatusNotFound
			}
			http.Error(w, http.StatusText(status), status)
			return
		}
		http.Error(w, "file proxy failed", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	writeProxyResponse(w, res, firstString(res.Header.Get("Content-Type"), "application/octet-stream"), disposition, filenameHint, etag)
}

func (s *Service) handleMattermostFileVariant(w http.ResponseWriter, r *http.Request, fileID string, variant string) {
	fileID = strings.Trim(strings.TrimSpace(fileID), "/")
	if variant != "thumbnail" && variant != "preview" {
		http.NotFound(w, r)
		return
	}
	if isFileServiceAttachmentID(fileID) {
		client, identity, _, ok := s.mattermostClientForRequest(r)
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		channelID := strings.TrimSpace(r.URL.Query().Get("channel_id"))
		if channelID == "" {
			http.Error(w, "channel_id required", http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(identity.UID) == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if err := client.verifyMembership(r.Context(), channelID, identity.UID); err != nil || s.ensureMattermostChannelIDAccessible(r.Context(), client, channelID, identity.Username, identity.UID) != nil {
			http.Error(w, "thumbnail not found", http.StatusNotFound)
			return
		}
		etag := `"` + fileID + "-" + variant + `"`
		if strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
			w.Header().Set("ETag", etag)
			w.Header().Set("Cache-Control", chatMediaCache)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		presigned, err := s.getFileServicePresignedDownloadVariant(r.Context(), fileID, identity.Username, "project", channelID, false, variant)
		if err != nil {
			http.Error(w, "thumbnail not found", http.StatusNotFound)
			return
		}
		download, _ := presigned["download"].(map[string]any)
		downloadURL := strings.TrimSpace(fmt.Sprint(download["url"]))
		if downloadURL == "" {
			http.Error(w, "thumbnail proxy failed", http.StatusBadGateway)
			return
		}
		res, err := fetchProxyURL(r.Context(), downloadURL, "")
		if err != nil {
			http.Error(w, "thumbnail proxy failed", http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", chatMediaCache)
		writeProxyResponse(w, res, firstString(res.Header.Get("Content-Type"), "image/jpeg"), "inline", fileID+"-"+variant+".jpg", etag)
		return
	}
	client, identity, _, ok := s.mattermostClientForRequest(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	etag := `"` + fileID + "-" + variant + `"`
	if _, err := s.authorizeLegacyMattermostFile(r.Context(), client, identity, fileID); err != nil {
		http.Error(w, "thumbnail not found", http.StatusNotFound)
		return
	}
	if strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", chatMediaCache)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	res, err := client.doRaw(r.Context(), http.MethodGet, "/files/"+url.PathEscape(fileID)+"/"+variant, nil)
	if err != nil {
		var mmErr mattermostHTTPError
		if errors.As(err, &mmErr) && mmErr.Status == http.StatusNotFound {
			http.Error(w, "thumbnail not found", http.StatusNotFound)
			return
		}
		http.Error(w, "thumbnail proxy failed", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", chatMediaCache)
	writeProxyResponse(w, res, firstString(res.Header.Get("Content-Type"), "image/jpeg"), "inline", fileID, etag)
}

func (s *Service) authorizeLegacyMattermostFile(ctx context.Context, client mattermostUserClient, identity requestauth.Identity, fileID string) (mattermostFileInfo, error) {
	var info mattermostFileInfo
	if strings.TrimSpace(identity.UID) == "" {
		return info, errChannelScopeUnavailable
	}
	if err := client.doJSON(ctx, http.MethodGet, "/files/"+url.PathEscape(strings.TrimSpace(fileID))+"/info", nil, &info); err != nil {
		return info, err
	}
	if strings.TrimSpace(info.PostID) == "" {
		return info, errChannelScopeUnavailable
	}
	var post mattermostPost
	if err := client.doJSON(ctx, http.MethodGet, "/posts/"+url.PathEscape(info.PostID), nil, &post); err != nil {
		return info, err
	}
	if strings.TrimSpace(post.ChannelID) == "" || client.verifyMembership(ctx, post.ChannelID, identity.UID) != nil {
		return info, errChannelScopeUnavailable
	}
	if err := s.ensureMattermostChannelIDAccessible(ctx, client, post.ChannelID, identity.Username, identity.UID); err != nil {
		return info, err
	}
	return info, nil
}

func fetchProxyURL(ctx context.Context, rawURL string, rangeHeader string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(rangeHeader) != "" {
		req.Header.Set("Range", rangeHeader)
	}
	res, err := (&http.Client{Timeout: 2 * time.Minute}).Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		defer res.Body.Close()
		_, _ = io.Copy(io.Discard, res.Body)
		return nil, fmt.Errorf("upstream status %d", res.StatusCode)
	}
	return res, nil
}

func writeProxyResponse(w http.ResponseWriter, res *http.Response, contentType string, disposition string, filename string, etag string) {
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	if disposition == "" {
		disposition = "inline"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", httpserve.ContentDisposition(disposition, filename))
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", chatMediaCache)
	if contentRange := strings.TrimSpace(res.Header.Get("Content-Range")); contentRange != "" {
		w.Header().Set("Content-Range", contentRange)
	}
	if contentLength := strings.TrimSpace(res.Header.Get("Content-Length")); contentLength != "" {
		w.Header().Set("Content-Length", contentLength)
	}
	status := res.StatusCode
	if status < 200 || status >= 300 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = io.Copy(w, res.Body)
}

func channelRecordFromMattermost(channel mattermostChannel) ChannelRecord {
	record := ChannelRecord{
		ID:          channel.ID,
		TeamID:      strings.TrimSpace(channel.TeamID),
		Name:        channel.Name,
		DisplayName: channel.DisplayName,
		Type:        channel.Type,
		Purpose:     channel.Purpose,
		Header:      channel.Header,
		LastPostAt:  channel.LastPostAt,
	}
	if channel.CreateAt > 0 {
		record.CreatedAt = time.UnixMilli(channel.CreateAt).UTC()
	}
	if channel.UpdateAt > 0 {
		record.UpdatedAt = time.UnixMilli(channel.UpdateAt).UTC()
	}
	return record
}

func (s *Service) fileServiceConfigured() bool {
	return strings.TrimSpace(s.config.FileServiceURL) != "" && strings.TrimSpace(s.config.FileServiceToken) != ""
}

func chatUploadPutTimeout(size int64) time.Duration {
	timeout := 5 * time.Minute
	if bySize := time.Duration(size/(2<<20)) * time.Second; bySize > timeout {
		timeout = bySize
	}
	return timeout
}

func (s *Service) uploadChatFileToFileService(ctx context.Context, payload io.ReadSeeker, size int64, sha256Hex string, filename string, contentType string, owner string, channelID string) (map[string]any, error) {
	if !s.fileServiceConfigured() {
		return nil, errors.New("file-service 未配置，聊天附件暂不可上传")
	}
	base := strings.TrimRight(strings.TrimSpace(s.config.FileServiceURL), "/")
	actor := normalizeUsername(owner)
	createBody := map[string]any{
		"filename":      filename,
		"mime_type":     contentType,
		"size_bytes":    size,
		"owner":         actor,
		"scope_type":    "project",
		"scope_value":   channelID,
		"source_module": "chat-attachment",
		"source_ref":    "channel:" + channelID,
	}
	var created map[string]any
	if err := s.fileServiceJSON(ctx, http.MethodPost, base+"/v1/files/presign-upload", actor, "", "", createBody, &created); err != nil {
		return nil, err
	}
	fileID := strings.TrimSpace(fmt.Sprint(created["file_id"]))
	upload, _ := created["upload"].(map[string]any)
	uploadURL := strings.TrimSpace(fmt.Sprint(upload["url"]))
	if fileID == "" || uploadURL == "" {
		return nil, errors.New("file-service returned incomplete upload contract")
	}
	if _, err := payload.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	putReq, err := http.NewRequestWithContext(ctx, strings.TrimSpace(firstString(fmt.Sprint(upload["method"]), http.MethodPut)), uploadURL, payload)
	if err != nil {
		return nil, err
	}

	putReq.ContentLength = size
	putReq.Header.Set("Content-Type", contentType)
	if rawHeaders, ok := upload["headers"].(map[string]any); ok {
		for key, value := range rawHeaders {
			if strings.TrimSpace(key) != "" && strings.TrimSpace(fmt.Sprint(value)) != "" {
				putReq.Header.Set(key, fmt.Sprint(value))
			}
		}
	}
	putRes, err := (&http.Client{Timeout: chatUploadPutTimeout(size)}).Do(putReq)
	if err != nil {
		return nil, err
	}
	defer putRes.Body.Close()
	_, _ = io.Copy(io.Discard, putRes.Body)
	if putRes.StatusCode < 200 || putRes.StatusCode >= 300 {
		return nil, fmt.Errorf("file-service object upload failed: %d", putRes.StatusCode)
	}
	var committed map[string]any
	if err := s.fileServiceJSON(ctx, http.MethodPost, base+"/v1/files/"+url.PathEscape(fileID)+"/commit", actor, "", "", map[string]any{
		"sha256":     sha256Hex,
		"size_bytes": size,
		"etag":       strings.Trim(putRes.Header.Get("ETag"), `"`),
	}, &committed); err != nil {
		return nil, err
	}
	meta := map[string]any{
		"file_id":       firstString(fmt.Sprint(committed["file_id"]), fileID),
		"filename":      filename,
		"mime_type":     contentType,
		"size_bytes":    size,
		"scope_type":    "project",
		"scope_value":   channelID,
		"source_module": "chat-attachment",
		"source_ref":    "channel:" + channelID,
		"channel_id":    channelID,
	}
	return meta, nil
}

func (s *Service) getFileServiceMetadata(ctx context.Context, fileID string, actor string, scopeType string, scopeValue string) (map[string]any, error) {
	base := strings.TrimRight(strings.TrimSpace(s.config.FileServiceURL), "/")
	var out map[string]any
	err := s.fileServiceJSON(ctx, http.MethodGet, base+"/v1/files/"+url.PathEscape(fileID), actor, scopeType, scopeValue, nil, &out)
	return out, err
}

func (s *Service) getFileServicePresignedDownload(ctx context.Context, fileID string, actor string, scopeType string, scopeValue string, download bool) (map[string]any, error) {
	return s.getFileServicePresignedDownloadVariant(ctx, fileID, actor, scopeType, scopeValue, download, "")
}

func (s *Service) getFileServicePresignedDownloadVariant(ctx context.Context, fileID string, actor string, scopeType string, scopeValue string, download bool, variant string) (map[string]any, error) {
	base := strings.TrimRight(strings.TrimSpace(s.config.FileServiceURL), "/")
	apiURL := base + "/v1/files/" + url.PathEscape(fileID) + "/presign-download"
	query := url.Values{}
	if download {
		query.Set("download", "1")
	}
	if strings.TrimSpace(variant) != "" {
		query.Set("variant", strings.TrimSpace(variant))
	}
	if len(query) > 0 {
		apiURL += "?" + query.Encode()
	}
	var out map[string]any
	err := s.fileServiceJSON(ctx, http.MethodGet, apiURL, actor, scopeType, scopeValue, nil, &out)
	return out, err
}

type fileServiceHTTPError struct {
	Status int
	Msg    string
}

func (e fileServiceHTTPError) Error() string { return e.Msg }

func (s *Service) fileServiceJSON(ctx context.Context, method string, apiURL string, actor string, scopeType string, scopeValue string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, apiURL, body)
	if err != nil {
		return err
	}
	req.Header.Set("X-JClaw-Service-Token", strings.TrimSpace(s.config.FileServiceToken))
	req.Header.Set("X-JClaw-Actor", normalizeUsername(actor))
	if scopeType != "" {
		req.Header.Set("X-JClaw-Scope-Type", strings.ToLower(strings.TrimSpace(scopeType)))
	}
	if scopeValue != "" {
		req.Header.Set("X-JClaw-Scope-Value", strings.ToLower(strings.TrimSpace(scopeValue)))
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	resBody, _ := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		msg := strings.TrimSpace(string(resBody))
		var parsed map[string]any
		if err := json.Unmarshal(resBody, &parsed); err == nil && strings.TrimSpace(fmt.Sprint(parsed["error"])) != "" {
			msg = fmt.Sprint(parsed["error"])
		}
		if msg == "" {
			msg = fmt.Sprintf("file-service %d", res.StatusCode)
		}
		return fileServiceHTTPError{Status: res.StatusCode, Msg: msg}
	}
	if out == nil || len(bytes.TrimSpace(resBody)) == 0 {
		return nil
	}
	return json.Unmarshal(resBody, out)
}

func buildOrderedMattermostAttachments(legacyFileIDs []string, infoMap map[string]mattermostFileInfo, jclawFiles []map[string]any, order []string) []chatAttachmentMeta {
	legacyMetas := map[string]chatAttachmentMeta{}
	for _, fileID := range legacyFileIDs {
		fileID = strings.TrimSpace(fileID)
		if fileID == "" {
			continue
		}
		info := infoMap[fileID]
		meta := chatAttachmentMetaFromMap(map[string]any{
			"id":                firstString(info.ID, fileID),
			"name":              info.Name,
			"mime_type":         info.MimeType,
			"size":              info.Size,
			"width":             info.Width,
			"height":            info.Height,
			"extension":         info.Extension,
			"has_preview_image": info.HasPreviewImage,
		})
		legacyMetas[fileID] = meta
	}
	jclawMetas := map[string]chatAttachmentMeta{}
	for _, file := range jclawFiles {
		meta := chatAttachmentMetaFromMap(file)
		if meta.ID != "" {
			jclawMetas[meta.ID] = meta
		}
	}
	var attachments []chatAttachmentMeta
	seen := map[string]struct{}{}
	for _, fileID := range order {
		fileID = strings.TrimSpace(fileID)
		if fileID == "" {
			continue
		}
		var meta chatAttachmentMeta
		var ok bool
		if meta, ok = jclawMetas[fileID]; !ok {
			meta, ok = legacyMetas[fileID]
		}
		if !ok {
			continue
		}
		attachments = append(attachments, meta)
		seen[fileID] = struct{}{}
	}
	for fileID, meta := range jclawMetas {
		if _, ok := seen[fileID]; !ok {
			attachments = append(attachments, meta)
			seen[fileID] = struct{}{}
		}
	}
	for fileID, meta := range legacyMetas {
		if _, ok := seen[fileID]; !ok {
			attachments = append(attachments, meta)
		}
	}
	return attachments
}

func chatAttachmentMetaFromMap(file map[string]any) chatAttachmentMeta {
	id := strings.TrimSpace(firstString(anyString(file["file_id"]), anyString(file["id"])))
	if id == "" {
		return chatAttachmentMeta{}
	}
	name := normalizeChatAttachmentDisplayName(firstString(anyString(file["name"]), anyString(file["filename"]), "未命名文件"))
	mimeType := strings.ToLower(firstString(anyString(file["mime_type"]), anyString(file["mimeType"]), "application/octet-stream"))
	kind := classifyChatAttachmentKind(mimeType)
	inlineQuery := chatAttachmentQuery(id, name, anyString(firstNonNilAny(file["channel_id"], file["channelId"], file["scope_value"])), false)
	downloadQuery := chatAttachmentQuery(id, name, anyString(firstNonNilAny(file["channel_id"], file["channelId"], file["scope_value"])), true)
	baseURL := "/api/chat/files/" + url.PathEscape(id)
	hasPreview := boolFromAny(file["has_preview_image"])
	prefersDirectPreview := isFileServiceAttachmentID(id)
	thumbnail := ""
	if prefersDirectPreview && (kind == "image" || kind == "video") {
		hasPreview = true
		thumbnail = baseURL + "/thumbnail" + inlineQuery
	} else if !prefersDirectPreview && (kind == "image" || hasPreview) {
		thumbnail = baseURL + "/preview"
	}
	return chatAttachmentMeta{
		ID:              id,
		Name:            name,
		MimeType:        mimeType,
		Size:            int64FromAny(file["size"], int64FromAny(file["file_size"], int64FromAny(file["size_bytes"], 0))),
		Width:           int(int64FromAny(file["width"], 0)),
		Height:          int(int64FromAny(file["height"], 0)),
		Extension:       strings.ToLower(firstString(anyString(file["extension"]), filepath.Ext(name))),
		HasPreviewImage: hasPreview,
		Kind:            kind,
		URL:             baseURL + inlineQuery,
		DownloadURL:     baseURL + downloadQuery,
		ThumbnailURL:    thumbnail,
		PreviewURL:      thumbnail,
		SHA256:          anyString(file["sha256"]),
		ETag:            strings.Trim(anyString(file["etag"]), `"`),
		CacheKey:        anyString(file["cache_key"]),
	}
}

func normalizeChatAttachmentDisplayName(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "未命名文件"
	}
	if decoded, err := url.PathUnescape(value); err == nil && strings.TrimSpace(decoded) != "" && decoded != value {
		return decoded
	}
	recovered := restoreUnderscoreEscapedFilename(value)
	if recovered != "" {
		return recovered
	}
	return value
}

func restoreUnderscoreEscapedFilename(value string) string {
	var b strings.Builder
	replaced := 0
	for i := 0; i < len(value); {
		if value[i] == '_' && i+2 < len(value) && isHexByte(value[i+1]) && isHexByte(value[i+2]) {
			b.WriteByte('%')
			b.WriteByte(value[i+1])
			b.WriteByte(value[i+2])
			i += 3
			replaced++
			continue
		}
		b.WriteByte(value[i])
		i++
	}
	if replaced < 2 {
		return ""
	}
	decoded, err := url.PathUnescape(b.String())
	if err != nil || strings.TrimSpace(decoded) == "" || decoded == value {
		return ""
	}
	return decoded
}

func isHexByte(value byte) bool {
	return value >= '0' && value <= '9' || value >= 'a' && value <= 'f' || value >= 'A' && value <= 'F'
}

func chatFileServiceProps(props map[string]any) ([]map[string]any, []string) {
	if props == nil {
		return nil, nil
	}
	var files []map[string]any
	if rawFiles, ok := props["jclaw_files"].([]any); ok {
		for _, raw := range rawFiles {
			if file, ok := raw.(map[string]any); ok {
				files = append(files, file)
			}
		}
	} else if rawFiles, ok := props["jclaw_files"].([]map[string]any); ok {
		files = rawFiles
	}
	var order []string
	if rawOrder, ok := props["jclaw_attachment_order"].([]any); ok {
		for _, item := range rawOrder {
			if value := strings.TrimSpace(fmt.Sprint(item)); value != "" {
				order = append(order, value)
			}
		}
	}
	return files, order
}

func classifyChatAttachmentKind(mimeType string) string {
	mimeType = strings.ToLower(strings.TrimSpace(mimeType))
	switch {
	case strings.HasPrefix(mimeType, "image/"):
		return "image"
	case strings.HasPrefix(mimeType, "video/"):
		return "video"
	case strings.HasPrefix(mimeType, "audio/"):
		return "audio"
	default:
		return "file"
	}
}

func isFileServiceAttachmentID(fileID string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(fileID)), "fil_")
}

func chatAttachmentQuery(fileID string, filename string, channelID string, download bool) string {
	query := url.Values{}
	if download {
		query.Set("download", "1")
	}
	if strings.TrimSpace(filename) != "" {
		query.Set("filename", filename)
	}
	if isFileServiceAttachmentID(fileID) && strings.TrimSpace(channelID) != "" {
		query.Set("channel_id", channelID)
	}
	if len(query) == 0 {
		return ""
	}
	return "?" + query.Encode()
}

func sanitizeChatDisplayMessage(message string) string {
	return strings.TrimSpace(message)
}

func isChatUploadMimeAllowed(mimeType string) bool {
	return strings.TrimSpace(mimeType) != ""
}

func extensionFromContentType(contentType string) string {
	if exts, _ := mime.ExtensionsByType(contentType); len(exts) > 0 {
		return exts[0]
	}
	return ".bin"
}

func chatDefaultVaultKeyFile(harnessDir string) string {
	if strings.TrimSpace(harnessDir) == "" {
		return ""
	}
	return filepath.Join(harnessDir, "data", ".vault-key.bin")
}

func firstNonNilAny(values ...any) any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func boolFromAny(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return strings.EqualFold(strings.TrimSpace(typed), "true")
	default:
		return false
	}
}

func int64FromAny(value any, fallback int64) int64 {
	switch typed := value.(type) {
	case int:
		return int64(typed)
	case int64:
		return typed
	case int32:
		return int64(typed)
	case float64:
		if typed == float64(int64(typed)) {
			return int64(typed)
		}
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return parsed
		}
	case string:
		var parsed int64
		if _, err := fmt.Sscanf(strings.TrimSpace(typed), "%d", &parsed); err == nil {
			return parsed
		}
	}
	return fallback
}
