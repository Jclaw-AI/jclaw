package chat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	chatSearchDefaultLimit              = 20
	chatSearchMaxLimit                  = 50
	chatSearchPageSize                  = 100
	chatSearchMaxScanPages              = 5
	chatAttachmentSearchMaxChannels     = 30
	chatAttachmentSearchPagesPerChannel = 5
)

type chatSearchCursor struct {
	Page   int    `json:"p"`
	Offset int    `json:"o"`
	Mode   string `json:"m,omitempty"`
	Before string `json:"b,omitempty"`
}

const (
	chatSearchModeKeyword    = ""
	chatSearchModeDateWindow = "d"
	chatSearchModeWalk       = "w"

	chatSearchWalkMaxPages = 10

	chatSearchMattermostResultCap = 100
)

var chatSearchTimeZone = time.FixedZone("JST", 9*60*60)

const (
	chatSearchDaySplitMaxDays = 31

	chatSearchDaySplitMinQueries = 8
)

func chatSearchDayZone(from, to int64) *time.Location {
	const dayMillis = int64(24 * time.Hour / time.Millisecond)
	const quarterMillis = int64(15 * time.Minute / time.Millisecond)
	if from <= 0 || from%quarterMillis != 0 {
		return chatSearchTimeZone
	}
	offset := ((-from)%dayMillis + dayMillis) % dayMillis
	if offset > int64(14*time.Hour/time.Millisecond) {
		offset -= dayMillis
	}
	if offset == int64(9*time.Hour/time.Millisecond) {
		return chatSearchTimeZone
	}
	if to > 0 {
		aligned := false
		for _, slack := range []int64{1, 1000} {
			if ((to+slack+offset)%dayMillis+dayMillis)%dayMillis == 0 {
				aligned = true
				break
			}
		}
		if !aligned {
			return chatSearchTimeZone
		}
	}
	seconds := int(offset / 1000)
	sign := "+"
	abs := seconds
	if abs < 0 {
		sign, abs = "-", -abs
	}
	return time.FixedZone(fmt.Sprintf("UTC%s%02d:%02d", sign, abs/3600, abs%3600/60), seconds)
}

func chatSearchZoneOffsetSeconds(zone *time.Location) int {
	_, offset := time.Now().In(zone).Zone()
	return offset
}

func chatSearchWindowDays(from, to int64, zone *time.Location, maxDays int) []string {
	if from <= 0 || to <= 0 || to < from {
		return nil
	}
	first := time.UnixMilli(from).In(zone)
	last := time.UnixMilli(to).In(zone)
	firstDay := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, zone)
	days := make([]string, 0, 4)
	for day := time.Date(last.Year(), last.Month(), last.Day(), 0, 0, 0, 0, zone); !day.Before(firstDay); day = day.AddDate(0, 0, -1) {
		if len(days) >= maxDays {
			return nil
		}
		days = append(days, day.Format("2006-01-02"))
	}
	return days
}

type chatSearchHit struct {
	PostID      string               `json:"post_id"`
	ChannelID   string               `json:"channel_id"`
	UserID      string               `json:"user_id"`
	Username    string               `json:"username,omitempty"`
	DisplayName string               `json:"display_name,omitempty"`
	Message     string               `json:"message"`
	CreateAt    int64                `json:"create_at"`
	RootID      string               `json:"root_id,omitempty"`
	Type        string               `json:"type,omitempty"`
	Attachments []chatAttachmentMeta `json:"attachments,omitempty"`
	MatchSource string               `json:"match_source,omitempty"`
}

func (s *Service) handleChatSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if !s.mattermostEnabled() {
		writeJSON(w, http.StatusOK, map[string]any{"error": "聊天记录搜索需要 Mattermost"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	query := strings.TrimSpace(stringFrom(body, "query"))
	from := int64FromAny(body["from"], 0)
	to := int64FromAny(body["to"], 0)
	sender := strings.TrimSpace(firstString(stringFrom(body, "sender"), stringFrom(body, "sender_username"), stringFrom(body, "sender_user_id")))
	mediaType := normalizeChatSearchMediaType(stringFrom(body, "type"))
	if query == "" && from <= 0 && to <= 0 && sender == "" && mediaType == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "query or filter required"})
		return
	}
	if len([]rune(query)) > 120 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "query too long"})
		return
	}
	limit := int(int64FromAny(body["limit"], chatSearchDefaultLimit))
	if limit < 1 {
		limit = chatSearchDefaultLimit
	}
	if limit > chatSearchMaxLimit {
		limit = chatSearchMaxLimit
	}
	cursor, err := decodeChatSearchCursor(stringFrom(body, "cursor"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": "invalid cursor"})
		return
	}
	client, identity, errPayload, ok := s.mattermostClientForRequest(r)
	if !ok {
		writeJSON(w, http.StatusOK, errPayload)
		return
	}
	channelID := strings.TrimSpace(stringFrom(body, "channel_id"))
	channelName := ""
	if channelID != "" {
		if err := s.ensureMattermostChannelIDAccessible(r.Context(), client, channelID, identity.Username, identity.UID); err != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": err.Error()})
			return
		}

		if channel, err := client.channel(r.Context(), channelID); err == nil {
			channelName = strings.TrimSpace(channel.Name)
		}
	}
	items, next, err := client.searchChatPosts(r.Context(), chatSearchFilter{
		Query:       query,
		TeamID:      s.mattermostTeamFor(r.Context(), identity.Username),
		ChannelID:   channelID,
		ChannelName: channelName,
		Sender:      sender,
		From:        from,
		To:          to,
		MediaType:   mediaType,
		Limit:       limit,
		Cursor:      cursor,
	})
	if err != nil {
		writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
		return
	}
	if _, scoped := s.people.(ScopedContactDirectory); scoped {
		access := map[string]bool{}
		checked := map[string]bool{}
		filtered := make([]chatSearchHit, 0, len(items))
		for _, item := range items {
			channel := strings.TrimSpace(item.ChannelID)
			if !checked[channel] {
				checked[channel] = true
				access[channel] = channel != "" && s.ensureMattermostChannelIDAccessible(r.Context(), client, channel, identity.Username, identity.UID) == nil
			}
			if access[channel] {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	nextCursor := ""
	if next != nil {
		nextCursor = encodeChatSearchCursor(*next)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":       items,
		"next_cursor": nextCursor,
		"has_more":    nextCursor != "",
	})
}

func (s *Service) handleMessagesAround(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	channelID := strings.TrimSpace(r.URL.Query().Get("channel_id"))
	postID := strings.TrimSpace(r.URL.Query().Get("post_id"))
	if channelID == "" || postID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "channel_id and post_id required"})
		return
	}
	if !s.mattermostEnabled() {
		writeJSON(w, http.StatusOK, map[string]any{"error": "消息定位需要 Mattermost"})
		return
	}
	before := boundedAroundCount(r.URL.Query().Get("before"))
	after := boundedAroundCount(r.URL.Query().Get("after"))
	client, identity, errPayload, ok := s.mattermostClientForRequest(r)
	if !ok {
		writeJSON(w, http.StatusOK, errPayload)
		return
	}
	if err := s.ensureMattermostChannelIDAccessible(r.Context(), client, channelID, identity.Username, identity.UID); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": err.Error()})
		return
	}
	posts, hasOlder, hasNewer, err := client.messagesAround(r.Context(), channelID, postID, before, after)
	if err != nil {
		writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
		return
	}
	s.enrichCallSummaryMessages(r.Context(), posts, r)
	writeJSON(w, http.StatusOK, map[string]any{
		"posts":     posts,
		"target_id": postID,
		"has_older": hasOlder,
		"has_newer": hasNewer,
		"now":       time.Now().UnixMilli(),
	})
}

func boundedAroundCount(raw string) int {
	count := int(int64FromAny(raw, 20))
	if count < 1 {
		return 20
	}
	if count > 50 {
		return 50
	}
	return count
}

type chatSearchFilter struct {
	Query       string
	TeamID      string
	ChannelID   string
	ChannelName string
	Sender      string
	From        int64
	To          int64
	MediaType   string
	Limit       int
	Cursor      chatSearchCursor
}

func (f chatSearchFilter) hasDateWindow() bool {
	return f.From > 0 || f.To > 0
}

func (f chatSearchFilter) wantsAttachmentKind() bool {
	return f.MediaType != "" && f.MediaType != "link"
}

func (c mattermostUserClient) searchChatPosts(ctx context.Context, filter chatSearchFilter) ([]chatSearchHit, *chatSearchCursor, error) {
	switch filter.Cursor.Mode {
	case chatSearchModeWalk:
		return c.walkChannelPosts(ctx, filter, filter.Cursor)
	case chatSearchModeDateWindow:
		return c.searchDateWindowPosts(ctx, filter, filter.Cursor)
	}

	if filter.Query == "" || (filter.wantsAttachmentKind() && filter.hasDateWindow()) {
		return c.searchDateWindowPosts(ctx, filter, chatSearchCursor{Mode: chatSearchModeDateWindow})
	}
	if filter.wantsAttachmentKind() {
		return c.searchChatAttachmentPosts(ctx, filter)
	}

	cursor := filter.Cursor
	items := make([]chatSearchHit, 0, filter.Limit)
	for scanned := 0; scanned < chatSearchMaxScanPages; scanned++ {
		page, err := c.searchPosts(ctx, filter.TeamID, mattermostSearchTerms(filter, true), filter.searchZoneOffset(), cursor.Page, chatSearchPageSize)
		if err != nil {
			return nil, nil, err
		}
		users, err := c.searchPageUsers(ctx, page)
		if err != nil {
			return nil, nil, err
		}
		start := cursor.Offset
		if start < 0 || start > len(page.Order) {
			return nil, nil, fmt.Errorf("invalid search cursor")
		}
		for index := start; index < len(page.Order); index++ {
			post, exists := page.Posts[page.Order[index]]
			if !exists || !matchesChatSearchFilter(post, users[post.UserID], filter) {
				continue
			}
			user := users[post.UserID]
			if filter.MediaType == "link" && !containsChatLink(post.Message) {
				continue
			}
			items = append(items, newChatSearchHit(post, user, nil, "message"))
			if len(items) >= filter.Limit {
				next := chatSearchCursor{Page: cursor.Page, Offset: index + 1}
				if next.Offset >= len(page.Order) {
					if len(page.Order) < chatSearchPageSize {
						return items, nil, nil
					}
					next.Page++
					next.Offset = 0
				}
				return items, &next, nil
			}
		}
		if len(page.Order) < chatSearchPageSize {
			if cursor.Page == 0 && filter.Cursor.Page == 0 && filter.Cursor.Offset == 0 && filter.MediaType == "" && len(items) == 0 && containsNonASCII(filter.Query) {

				if filter.hasDateWindow() {
					return c.searchDateWindowPosts(ctx, filter, chatSearchCursor{Mode: chatSearchModeDateWindow})
				}
				fallback, _, fallbackErr := c.searchChatMessagePosts(ctx, filter)
				if fallbackErr != nil {
					return nil, nil, fallbackErr
				}
				items = mergeChatSearchHits(items, fallback, filter.Limit)
			}
			if cursor.Page == 0 && filter.Cursor.Page == 0 && filter.Cursor.Offset == 0 && filter.MediaType == "" && isLikelyAttachmentFilenameQuery(filter.Query) && len(items) < filter.Limit {
				attachments, _, attachmentErr := c.searchChatAttachmentPosts(ctx, filter)
				if attachmentErr != nil {
					return nil, nil, attachmentErr
				}
				items = mergeChatSearchHits(items, attachments, filter.Limit)
			}
			return items, nil, nil
		}
		cursor.Page++
		cursor.Offset = 0
	}
	return items, &cursor, nil
}

func (c mattermostUserClient) searchChatMessagePosts(ctx context.Context, filter chatSearchFilter) ([]chatSearchHit, *chatSearchCursor, error) {
	items := make([]chatSearchHit, 0, filter.Limit)
	query := strings.ToLower(strings.TrimSpace(filter.Query))
	channels, err := c.chatAttachmentSearchChannels(ctx, filter)
	if err != nil {
		return nil, nil, err
	}
	for _, channelID := range channels {
		for pageNumber := 0; pageNumber < chatAttachmentSearchPagesPerChannel; pageNumber++ {
			page, pageErr := c.channelPostsSearchPage(ctx, channelID, pageNumber)
			if pageErr != nil {
				return nil, nil, pageErr
			}
			users, userErr := c.searchPageUsers(ctx, page)
			if userErr != nil {
				return nil, nil, userErr
			}
			for _, postID := range page.Order {
				post, exists := page.Posts[postID]
				if !exists || !matchesChatSearchFilter(post, users[post.UserID], filter) {
					continue
				}
				if query != "" && !strings.Contains(strings.ToLower(post.Message), query) {
					continue
				}
				items = append(items, newChatSearchHit(post, users[post.UserID], nil, "message"))
				if len(items) >= filter.Limit {
					sort.SliceStable(items, func(i, j int) bool { return items[i].CreateAt > items[j].CreateAt })
					return items, nil, nil
				}
			}
			if len(page.Order) < chatSearchPageSize {
				break
			}
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].CreateAt > items[j].CreateAt })
	return items, nil, nil
}

func (c mattermostUserClient) searchChatAttachmentPosts(ctx context.Context, filter chatSearchFilter) ([]chatSearchHit, *chatSearchCursor, error) {
	items := make([]chatSearchHit, 0, filter.Limit)
	query := strings.ToLower(strings.TrimSpace(filter.Query))
	channels, err := c.chatAttachmentSearchChannels(ctx, filter)
	if err != nil {
		return nil, nil, err
	}
	for _, channelID := range channels {
		for pageNumber := 0; pageNumber < chatAttachmentSearchPagesPerChannel; pageNumber++ {
			page, pageErr := c.channelPostsSearchPage(ctx, channelID, pageNumber)
			if pageErr != nil {
				return nil, nil, pageErr
			}
			users, userErr := c.searchPageUsers(ctx, page)
			if userErr != nil {
				return nil, nil, userErr
			}
			legacyIDs := make([]string, 0)
			for _, post := range page.Posts {
				legacyIDs = append(legacyIDs, post.FileIDs...)
			}
			fileInfo := c.fileInfos(ctx, legacyIDs)
			for _, postID := range page.Order {
				post, exists := page.Posts[postID]
				if !exists || !matchesChatSearchFilter(post, users[post.UserID], filter) {
					continue
				}
				jclawFiles, order := chatFileServiceProps(post.Props)
				attachments := buildOrderedMattermostAttachments(post.FileIDs, fileInfo, jclawFiles, order)
				matched := make([]chatAttachmentMeta, 0, len(attachments))
				for _, attachment := range attachments {
					if filter.MediaType != "" && attachment.Kind != filter.MediaType {
						continue
					}
					if query != "" && !strings.Contains(strings.ToLower(attachment.Name), query) {
						continue
					}
					matched = append(matched, attachment)
				}
				if len(matched) == 0 {
					continue
				}
				items = append(items, newChatSearchHit(post, users[post.UserID], matched, "attachment"))
				if len(items) >= filter.Limit {
					return items, nil, nil
				}
			}
			if len(page.Order) < chatSearchPageSize {
				break
			}
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].CreateAt > items[j].CreateAt })
	return items, nil, nil
}

func (c mattermostUserClient) chatAttachmentSearchChannels(ctx context.Context, filter chatSearchFilter) ([]string, error) {
	if filter.ChannelID != "" {
		return []string{filter.ChannelID}, nil
	}
	var channels []mattermostChannel
	path := "/users/me/teams/" + url.PathEscape(filter.TeamID) + "/channels"
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &channels); err != nil {
		return nil, err
	}
	sort.SliceStable(channels, func(i, j int) bool { return channels[i].LastPostAt > channels[j].LastPostAt })
	if len(channels) > chatAttachmentSearchMaxChannels {
		channels = channels[:chatAttachmentSearchMaxChannels]
	}
	ids := make([]string, 0, len(channels))
	for _, channel := range channels {
		if id := strings.TrimSpace(channel.ID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (c mattermostUserClient) channelPostsSearchPage(ctx context.Context, channelID string, page int) (mattermostPostsResponse, error) {
	query := url.Values{"page": {fmt.Sprint(page)}, "per_page": {fmt.Sprint(chatSearchPageSize)}}
	var result mattermostPostsResponse
	err := c.doJSON(ctx, http.MethodGet, "/channels/"+url.PathEscape(channelID)+"/posts?"+query.Encode(), nil, &result)
	return result, err
}

func isLikelyAttachmentFilenameQuery(query string) bool {
	for _, r := range query {
		if r > 127 {
			return false
		}
	}
	return strings.TrimSpace(query) != ""
}

func containsNonASCII(value string) bool {
	for _, r := range value {
		if r > 127 {
			return true
		}
	}
	return false
}

func newChatSearchHit(post mattermostPost, user mattermostUserProfile, attachments []chatAttachmentMeta, source string) chatSearchHit {
	return chatSearchHit{
		PostID: post.ID, ChannelID: post.ChannelID, UserID: post.UserID,
		Username: strings.TrimSpace(user.Username), DisplayName: firstString(user.DisplayName, user.Username),
		Message: sanitizeChatDisplayMessage(post.Message), CreateAt: post.CreateAt,
		RootID: post.RootID, Type: post.Type, Attachments: attachments, MatchSource: source,
	}
}

func mergeChatSearchHits(primary, attachments []chatSearchHit, limit int) []chatSearchHit {
	seen := make(map[string]struct{}, len(primary)+len(attachments))
	out := make([]chatSearchHit, 0, len(primary)+len(attachments))
	for _, hit := range append(primary, attachments...) {
		if _, ok := seen[hit.PostID]; ok {
			continue
		}
		seen[hit.PostID] = struct{}{}
		out = append(out, hit)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreateAt > out[j].CreateAt })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func normalizeChatSearchMediaType(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "image", "video", "audio", "file", "link":
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return ""
	}
}

func containsChatLink(message string) bool {
	lower := strings.ToLower(message)
	return strings.Contains(lower, "http://") || strings.Contains(lower, "https://") || strings.Contains(lower, "www.")
}

func (c mattermostUserClient) searchPosts(ctx context.Context, teamID string, query string, offsetSeconds int, page int, perPage int) (mattermostPostsResponse, error) {
	teamID = strings.TrimSpace(teamID)
	if teamID == "" {
		return mattermostPostsResponse{}, fmt.Errorf("Mattermost team id not configured")
	}
	var result mattermostPostsResponse
	err := c.doJSON(ctx, http.MethodPost, "/teams/"+url.PathEscape(teamID)+"/posts/search", map[string]any{
		"terms":            query,
		"is_or_search":     false,
		"time_zone_offset": offsetSeconds,
		"page":             page,
		"per_page":         perPage,
	}, &result)
	return result, err
}

func mattermostSearchTerms(filter chatSearchFilter, includeQuery bool) string {
	return mattermostSearchTermsForDay(filter, includeQuery, "")
}

func mattermostSearchTermsForDay(filter chatSearchFilter, includeQuery bool, day string) string {
	parts := make([]string, 0, 5)
	if includeQuery && strings.TrimSpace(filter.Query) != "" {
		parts = append(parts, strings.TrimSpace(filter.Query))
	}
	if name := strings.TrimSpace(filter.ChannelName); name != "" && !strings.ContainsAny(name, " \t\n\"") {
		parts = append(parts, "in:"+name)
	}
	if sender := strings.TrimSpace(filter.Sender); sender != "" && !looksLikeMattermostID(sender) && !strings.ContainsAny(sender, " \t\n\"") {
		parts = append(parts, "from:"+sender)
	}
	if day != "" {
		parts = append(parts, "on:"+day)
		return strings.Join(parts, " ")
	}
	if filter.From > 0 || filter.To > 0 {
		zone := chatSearchDayZone(filter.From, filter.To)
		fromDay := ""
		toDay := ""
		if filter.From > 0 {
			fromDay = time.UnixMilli(filter.From).In(zone).Format("2006-01-02")
		}
		if filter.To > 0 {
			toDay = time.UnixMilli(filter.To).In(zone).Format("2006-01-02")
		}
		switch {
		case fromDay != "" && fromDay == toDay:
			parts = append(parts, "on:"+fromDay)
		default:
			if fromDay != "" {
				parts = append(parts, "after:"+time.UnixMilli(filter.From).In(zone).AddDate(0, 0, -1).Format("2006-01-02"))
			}
			if toDay != "" {
				parts = append(parts, "before:"+time.UnixMilli(filter.To).In(zone).AddDate(0, 0, 1).Format("2006-01-02"))
			}
		}
	}
	return strings.Join(parts, " ")
}

func (f chatSearchFilter) searchZoneOffset() int {
	return chatSearchZoneOffsetSeconds(chatSearchDayZone(f.From, f.To))
}

func isPlainCursorToken(value string) bool {
	if value == "" || len(value) > 64 {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func looksLikeMattermostID(value string) bool {
	if len(value) != 26 {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func (c mattermostUserClient) searchDateWindowPosts(ctx context.Context, filter chatSearchFilter, cursor chatSearchCursor) ([]chatSearchHit, *chatSearchCursor, error) {
	if filter.TeamID == "" {
		return nil, nil, fmt.Errorf("Mattermost team id not configured")
	}
	zone := chatSearchDayZone(filter.From, filter.To)
	if filter.ChannelID == "" {

		if days := chatSearchWindowDays(filter.From, filter.To, zone, chatSearchDaySplitMaxDays); len(days) > 1 {
			return c.searchDateWindowByDay(ctx, filter, cursor, days, chatSearchZoneOffsetSeconds(zone))
		}
	}
	terms := mattermostSearchTerms(filter, false)
	if strings.TrimSpace(terms) == "" {
		return []chatSearchHit{}, nil, nil
	}
	page, err := c.searchPosts(ctx, filter.TeamID, terms, chatSearchZoneOffsetSeconds(zone), 0, chatSearchPageSize)
	if err != nil {
		return nil, nil, err
	}
	users, err := c.searchPageUsers(ctx, page)
	if err != nil {
		return nil, nil, err
	}
	fileInfo := c.searchPageFileInfos(ctx, page, filter)
	start := cursor.Offset
	if start < 0 || start > len(page.Order) {
		return nil, nil, fmt.Errorf("invalid search cursor")
	}
	items := make([]chatSearchHit, 0, filter.Limit)
	oldestID := ""
	for index := start; index < len(page.Order); index++ {
		post, exists := page.Posts[page.Order[index]]
		if !exists {
			continue
		}
		oldestID = post.ID
		hit, ok := dateWindowHit(post, users[post.UserID], fileInfo, filter)
		if !ok {
			continue
		}
		items = append(items, hit)
		if len(items) >= filter.Limit {
			if index+1 < len(page.Order) {
				return items, &chatSearchCursor{Mode: chatSearchModeDateWindow, Offset: index + 1}, nil
			}
			break
		}
	}

	if len(page.Order) >= chatSearchMattermostResultCap && filter.ChannelID != "" && oldestID != "" {
		if len(items) >= filter.Limit {
			return items, &chatSearchCursor{Mode: chatSearchModeWalk, Before: oldestID}, nil
		}
		more, next, err := c.walkChannelPosts(ctx, filter, chatSearchCursor{Mode: chatSearchModeWalk, Before: oldestID})
		if err != nil {
			return nil, nil, err
		}
		items = mergeChatSearchHits(items, more, filter.Limit)
		return items, next, nil
	}
	return items, nil, nil
}

func (c mattermostUserClient) searchDateWindowByDay(ctx context.Context, filter chatSearchFilter, cursor chatSearchCursor, days []string, offsetSeconds int) ([]chatSearchHit, *chatSearchCursor, error) {
	dayIndex := cursor.Page
	if dayIndex < 0 || dayIndex >= len(days) {
		return nil, nil, fmt.Errorf("invalid search cursor")
	}
	start := cursor.Offset
	items := make([]chatSearchHit, 0, filter.Limit)
	for queried := 0; dayIndex < len(days); dayIndex, queried = dayIndex+1, queried+1 {
		if queried >= chatSearchDaySplitMinQueries && len(items) > 0 {
			return items, &chatSearchCursor{Mode: chatSearchModeDateWindow, Page: dayIndex}, nil
		}
		page, err := c.searchPosts(ctx, filter.TeamID, mattermostSearchTermsForDay(filter, false, days[dayIndex]), offsetSeconds, 0, chatSearchPageSize)
		if err != nil {
			return nil, nil, err
		}
		if start < 0 || start > len(page.Order) {
			return nil, nil, fmt.Errorf("invalid search cursor")
		}
		users, err := c.searchPageUsers(ctx, page)
		if err != nil {
			return nil, nil, err
		}
		fileInfo := c.searchPageFileInfos(ctx, page, filter)
		for index := start; index < len(page.Order); index++ {
			post, exists := page.Posts[page.Order[index]]
			if !exists {
				continue
			}
			hit, ok := dateWindowHit(post, users[post.UserID], fileInfo, filter)
			if !ok {
				continue
			}
			items = append(items, hit)
			if len(items) >= filter.Limit {
				switch {
				case index+1 < len(page.Order):
					return items, &chatSearchCursor{Mode: chatSearchModeDateWindow, Page: dayIndex, Offset: index + 1}, nil
				case dayIndex+1 < len(days):
					return items, &chatSearchCursor{Mode: chatSearchModeDateWindow, Page: dayIndex + 1}, nil
				default:
					return items, nil, nil
				}
			}
		}
		start = 0
	}
	return items, nil, nil
}

func (c mattermostUserClient) walkChannelPosts(ctx context.Context, filter chatSearchFilter, cursor chatSearchCursor) ([]chatSearchHit, *chatSearchCursor, error) {
	if filter.ChannelID == "" || cursor.Before == "" {
		return nil, nil, fmt.Errorf("invalid search cursor")
	}
	items := make([]chatSearchHit, 0, filter.Limit)
	before := cursor.Before
	for pages := 0; pages < chatSearchWalkMaxPages; pages++ {
		page, err := c.channelPostsPage(ctx, filter.ChannelID, "before", before, chatSearchPageSize)
		if err != nil {
			return nil, nil, err
		}
		if len(page.Order) == 0 {
			return items, nil, nil
		}
		users, err := c.searchPageUsers(ctx, page)
		if err != nil {
			return nil, nil, err
		}
		fileInfo := c.searchPageFileInfos(ctx, page, filter)
		for index, postID := range page.Order {
			post, exists := page.Posts[postID]
			if !exists {
				continue
			}
			before = post.ID
			if filter.From > 0 && post.CreateAt < filter.From {
				return items, nil, nil
			}
			hit, ok := dateWindowHit(post, users[post.UserID], fileInfo, filter)
			if !ok {
				continue
			}
			items = append(items, hit)
			if len(items) >= filter.Limit {
				if index+1 < len(page.Order) || len(page.Order) >= chatSearchPageSize {
					return items, &chatSearchCursor{Mode: chatSearchModeWalk, Before: post.ID}, nil
				}
				return items, nil, nil
			}
		}
		if len(page.Order) < chatSearchPageSize {
			return items, nil, nil
		}
	}
	return items, &chatSearchCursor{Mode: chatSearchModeWalk, Before: before}, nil
}

func (c mattermostUserClient) searchPageFileInfos(ctx context.Context, page mattermostPostsResponse, filter chatSearchFilter) map[string]mattermostFileInfo {
	if !filter.wantsAttachmentKind() {
		return nil
	}
	legacyIDs := make([]string, 0)
	for _, post := range page.Posts {
		legacyIDs = append(legacyIDs, post.FileIDs...)
	}
	if len(legacyIDs) == 0 {
		return map[string]mattermostFileInfo{}
	}
	return c.fileInfos(ctx, legacyIDs)
}

func dateWindowHit(post mattermostPost, user mattermostUserProfile, fileInfo map[string]mattermostFileInfo, filter chatSearchFilter) (chatSearchHit, bool) {
	if !matchesChatSearchFilter(post, user, filter) {
		return chatSearchHit{}, false
	}
	query := strings.ToLower(strings.TrimSpace(filter.Query))
	jclawFiles, order := chatFileServiceProps(post.Props)
	attachments := buildOrderedMattermostAttachments(post.FileIDs, fileInfo, jclawFiles, order)
	if filter.wantsAttachmentKind() {
		matched := make([]chatAttachmentMeta, 0, len(attachments))
		for _, attachment := range attachments {
			if attachment.Kind != filter.MediaType {
				continue
			}
			if query != "" && !strings.Contains(strings.ToLower(attachment.Name), query) {
				continue
			}
			matched = append(matched, attachment)
		}
		if len(matched) == 0 {
			return chatSearchHit{}, false
		}
		return newChatSearchHit(post, user, matched, "attachment"), true
	}
	if filter.MediaType == "link" && !containsChatLink(post.Message) {
		return chatSearchHit{}, false
	}
	if query != "" {
		haystack := strings.ToLower(post.Message)
		for _, attachment := range attachments {
			haystack += " " + strings.ToLower(attachment.Name)
		}
		if !strings.Contains(haystack, query) {
			return chatSearchHit{}, false
		}
	}
	return newChatSearchHit(post, user, nil, "message"), true
}

func (c mattermostUserClient) searchPageUsers(ctx context.Context, page mattermostPostsResponse) (map[string]mattermostUserProfile, error) {
	ids := make([]string, 0, len(page.Posts))
	for _, post := range page.Posts {
		ids = append(ids, post.UserID)
	}
	profiles, err := c.usersByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	users := make(map[string]mattermostUserProfile, len(profiles))
	for _, profile := range profiles {
		users[profile.ID] = profile
	}
	return users, nil
}

func matchesChatSearchFilter(post mattermostPost, user mattermostUserProfile, filter chatSearchFilter) bool {
	postType := strings.ToLower(strings.TrimSpace(post.Type))
	if post.ID == "" || post.DeleteAt > 0 || strings.HasPrefix(postType, "system_") {
		return false
	}
	if filter.ChannelID != "" && post.ChannelID != filter.ChannelID {
		return false
	}
	if filter.From > 0 && post.CreateAt < filter.From {
		return false
	}
	if filter.To > 0 && post.CreateAt > filter.To {
		return false
	}
	if filter.Sender != "" {
		want := strings.ToLower(filter.Sender)
		if strings.ToLower(post.UserID) != want && strings.ToLower(user.Username) != want {
			return false
		}
	}
	return true
}

func (c mattermostUserClient) messagesAround(ctx context.Context, channelID string, postID string, before int, after int) ([]map[string]any, bool, bool, error) {
	var target mattermostPost
	if err := c.doJSON(ctx, http.MethodGet, "/posts/"+url.PathEscape(postID), nil, &target); err != nil {
		return nil, false, false, err
	}
	if strings.TrimSpace(target.ChannelID) != channelID || target.DeleteAt > 0 {
		return nil, false, false, mattermostHTTPError{Status: http.StatusNotFound, Message: "message not found"}
	}
	older, err := c.channelPostsPage(ctx, channelID, "before", postID, before)
	if err != nil {
		return nil, false, false, err
	}
	newer, err := c.channelPostsPage(ctx, channelID, "after", postID, after)
	if err != nil {
		return nil, false, false, err
	}
	byID := map[string]mattermostPost{target.ID: target}
	for _, page := range []mattermostPostsResponse{older, newer} {
		for _, id := range page.Order {
			if post, ok := page.Posts[id]; ok && post.DeleteAt == 0 {
				byID[post.ID] = post
			}
		}
	}
	posts := make([]mattermostPost, 0, len(byID))
	for _, post := range byID {
		posts = append(posts, post)
	}
	sort.Slice(posts, func(i, j int) bool { return posts[i].CreateAt < posts[j].CreateAt })
	return c.formatPosts(ctx, posts), len(older.Order) >= before, len(newer.Order) >= after, nil
}

func (c mattermostUserClient) channelPostsPage(ctx context.Context, channelID string, direction string, postID string, limit int) (mattermostPostsResponse, error) {
	query := url.Values{"per_page": {fmt.Sprint(limit)}, direction: {postID}}
	var page mattermostPostsResponse
	err := c.doJSON(ctx, http.MethodGet, "/channels/"+url.PathEscape(channelID)+"/posts?"+query.Encode(), nil, &page)
	return page, err
}

func decodeChatSearchCursor(raw string) (chatSearchCursor, error) {
	if strings.TrimSpace(raw) == "" {
		return chatSearchCursor{}, nil
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return chatSearchCursor{}, err
	}
	var cursor chatSearchCursor
	if err := json.Unmarshal(data, &cursor); err != nil {
		return chatSearchCursor{}, err
	}
	if cursor.Page < 0 || cursor.Page > 10000 || cursor.Offset < 0 || cursor.Offset >= chatSearchPageSize {
		return chatSearchCursor{}, fmt.Errorf("cursor out of range")
	}
	switch cursor.Mode {
	case chatSearchModeKeyword, chatSearchModeDateWindow:
		if cursor.Before != "" {
			return chatSearchCursor{}, fmt.Errorf("cursor out of range")
		}
	case chatSearchModeWalk:
		if !isPlainCursorToken(cursor.Before) {
			return chatSearchCursor{}, fmt.Errorf("cursor out of range")
		}
	default:
		return chatSearchCursor{}, fmt.Errorf("cursor out of range")
	}
	return cursor, nil
}

func encodeChatSearchCursor(cursor chatSearchCursor) string {
	data, _ := json.Marshal(cursor)
	return base64.RawURLEncoding.EncodeToString(data)
}
