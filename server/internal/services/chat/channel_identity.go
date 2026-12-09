package chat

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"
)

var (
	errDirectPeerUnavailable   = errors.New("该联系人不可用，不能发送消息")
	errDirectPeerInactive      = errors.New("该员工已离职，此会话仅供查看")
	errChannelScopeUnavailable = errors.New("该会话不在当前账号的可见范围内")
)

func (s *Service) resolveChannelPeers(
	ctx context.Context,
	summary ChannelSummary,
	currentUsername string,
	currentMattermostUserID string,
) (ChannelSummary, error) {
	contacts, err := s.contactsVisibleTo(ctx, currentUsername)
	if err != nil {
		return ChannelSummary{}, err
	}
	return resolveChannelPeerRecords(
		summary,
		contacts,
		currentUsername,
		currentMattermostUserID,
		s.config.MattermostBotUserID,
	), nil
}

func resolveChannelPeerRecords(
	summary ChannelSummary,
	contacts []ContactRecord,
	currentUsername string,
	currentMattermostUserID string,
	botMattermostUserID string,
) ChannelSummary {
	byUsername := make(map[string]ContactRecord, len(contacts))
	byMattermostID := make(map[string]ContactRecord, len(contacts))
	for _, contact := range contacts {
		if username := normalizeUsername(contact.Username); username != "" {
			byUsername[username] = contact
		}
		if id := strings.TrimSpace(contact.MattermostUserID); id != "" {
			byMattermostID[id] = contact
		}
	}

	currentUsername = normalizeUsername(currentUsername)
	currentMattermostUserID = strings.TrimSpace(currentMattermostUserID)
	botMattermostUserID = strings.TrimSpace(botMattermostUserID)
	channels := make([]ChannelRecord, 0, len(summary.Channels))
	totalUnread := 0
	totalMentions := 0
	for _, channel := range summary.Channels {
		if !isDirectChannelType(channel.Type) {
			channels = append(channels, channel)
			totalUnread += channel.Unread
			totalMentions += channel.MentionCount
			continue
		}

		peerIDs := directChannelUserIDs(channel.Name)
		if channel.IsBot || containsExactString(peerIDs, botMattermostUserID) {
			channel.IsBot = true
			channel.Name = "jclaw-assistant"
			channel.DisplayName = "JClaw"
			channel.Peer = &ChannelPeer{
				Username:    "jclaw-assistant",
				DisplayName: channel.DisplayName,
				Status:      "service",
				Active:      true,
			}
			channels = append(channels, channel)
			totalUnread += channel.Unread
			totalMentions += channel.MentionCount
			continue
		}

		contact, ok := directChannelContact(
			channel,
			peerIDs,
			byUsername,
			byMattermostID,
			currentUsername,
			currentMattermostUserID,
		)
		if !ok {

			continue
		}
		status := "active"
		if !contact.Active {
			status = "inactive"
			channel.Unread = 0
			channel.MentionCount = 0
		}
		channel.Name = contact.Username
		channel.DisplayName = firstString(contact.DisplayName, contact.Username)
		channel.Peer = &ChannelPeer{
			Username:    contact.Username,
			DisplayName: channel.DisplayName,
			Status:      status,
			Active:      contact.Active,
		}
		channels = append(channels, channel)
		totalUnread += channel.Unread
		totalMentions += channel.MentionCount
	}

	summary.Channels = channels
	summary.Count = len(channels)
	summary.TotalUnread = totalUnread
	summary.TotalMentions = totalMentions
	return summary
}

func directChannelContact(
	channel ChannelRecord,
	peerIDs []string,
	byUsername map[string]ContactRecord,
	byMattermostID map[string]ContactRecord,
	currentUsername string,
	currentMattermostUserID string,
) (ContactRecord, bool) {
	for _, id := range peerIDs {
		id = strings.TrimSpace(id)
		if id == "" || id == currentMattermostUserID {
			continue
		}
		if contact, ok := byMattermostID[id]; ok {
			return contact, true
		}
	}
	for _, username := range channel.Members {
		username = normalizeUsername(username)
		if username == "" || username == currentUsername {
			continue
		}
		if contact, ok := byUsername[username]; ok {
			return contact, true
		}
	}
	for _, username := range peerIDs {
		username = normalizeUsername(username)
		if username == "" || username == currentUsername {
			continue
		}
		if contact, ok := byUsername[username]; ok {
			return contact, true
		}
	}
	return ContactRecord{}, false
}

func containsExactString(values []string, expected string) bool {
	expected = strings.TrimSpace(expected)
	if expected == "" {
		return false
	}
	for _, value := range values {
		if strings.TrimSpace(value) == expected {
			return true
		}
	}
	return false
}

func (s *Service) ensureMattermostChannelWritable(
	ctx context.Context,
	channel mattermostChannel,
	currentUsername string,
	currentMattermostUserID string,
) error {
	if !isDirectChannelType(channel.Type) {
		return nil
	}
	summary, err := s.resolveChannelPeers(ctx, ChannelSummary{
		Channels: []ChannelRecord{channelRecordFromMattermost(channel)},
	}, currentUsername, currentMattermostUserID)
	if err != nil {
		return err
	}
	if len(summary.Channels) != 1 || summary.Channels[0].Peer == nil {
		return errDirectPeerUnavailable
	}
	if summary.Channels[0].Peer.Status == "inactive" {
		return errDirectPeerInactive
	}
	return nil
}

func (s *Service) ensureMattermostChannelAccessible(
	ctx context.Context,
	client mattermostUserClient,
	channel mattermostChannel,
	currentUsername string,
	currentMattermostUserID string,
) error {
	return s.ensureMattermostChannelAccessibleMemo(ctx, client, channel, currentUsername, currentMattermostUserID, nil)
}

func (s *Service) ensureMattermostChannelAccessibleMemo(
	ctx context.Context,
	client mattermostUserClient,
	channel mattermostChannel,
	currentUsername string,
	currentMattermostUserID string,
	memo *channelAccessMemo,
) error {

	if blocked, err := s.publicChannelBlockedForCompany(ctx, currentUsername, channel.Type, channel.TeamID); err != nil {
		return err
	} else if blocked {
		return errCrossCompany
	}
	if isDirectChannelType(channel.Type) {
		return s.ensureMattermostChannelWritable(ctx, channel, currentUsername, currentMattermostUserID)
	}
	if _, scoped := s.people.(ScopedContactDirectory); !scoped {
		return nil
	}
	users, err := memo.channelMembers(ctx, client, channel.ID)
	if err != nil {
		return err
	}
	selfFound := false
	for _, user := range users {
		username := normalizeUsername(user.Username)
		if strings.TrimSpace(user.ID) == strings.TrimSpace(currentMattermostUserID) || username == normalizeUsername(currentUsername) {
			selfFound = true
			continue
		}
		if user.IsBot || strings.TrimSpace(user.ID) == strings.TrimSpace(s.config.MattermostBotUserID) {
			continue
		}
		shared, err := memo.sharesScope(ctx, s, currentUsername, username)
		if err != nil {
			return err
		}
		if !shared {
			return errChannelScopeUnavailable
		}
	}
	if !selfFound {
		return errChannelScopeUnavailable
	}
	return nil
}

func (s *Service) ensureMattermostChannelIDAccessible(
	ctx context.Context,
	client mattermostUserClient,
	channelID string,
	currentUsername string,
	currentMattermostUserID string,
) error {
	if _, scoped := s.people.(ScopedContactDirectory); !scoped {

		restricted, err := s.companyRestricted(ctx, publicChannelViewer(ctx, currentUsername))
		if err != nil {
			return err
		}
		if !restricted {
			return nil
		}
		channel, err := client.channel(ctx, channelID)
		if err != nil {
			return err
		}
		if blocked, err := s.publicChannelBlockedForCompany(ctx, currentUsername, channel.Type, channel.TeamID); err != nil {
			return err
		} else if blocked {
			return errCrossCompany
		}
		return nil
	}
	channel, err := client.channel(ctx, channelID)
	if err != nil {
		return err
	}
	return s.ensureMattermostChannelAccessible(ctx, client, channel, currentUsername, currentMattermostUserID)
}

const channelAccessCheckConcurrency = 6

func (s *Service) filterMattermostChannelSummary(
	ctx context.Context,
	client mattermostUserClient,
	summary ChannelSummary,
	currentUsername string,
	currentMattermostUserID string,
	memo *channelAccessMemo,
) ChannelSummary {
	if _, scoped := s.people.(ScopedContactDirectory); !scoped {
		return summary
	}

	allowed := make([]bool, len(summary.Channels))
	sem := make(chan struct{}, channelAccessCheckConcurrency)
	var wg sync.WaitGroup
	for i, channel := range summary.Channels {
		if isDirectChannelType(channel.Type) {
			allowed[i] = true
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, channel ChannelRecord) {
			defer wg.Done()
			defer func() { <-sem }()
			mmChannel := mattermostChannel{ID: channel.ID, TeamID: channel.TeamID, Type: channel.Type}
			if err := s.ensureMattermostChannelAccessibleMemo(ctx, client, mmChannel, currentUsername, currentMattermostUserID, memo); err != nil {
				if !channelAccessDenied(err) {
					etagjson.MarkDegraded(ctx)
				}
				return
			}
			allowed[i] = true
		}(i, channel)
	}
	wg.Wait()
	channels := make([]ChannelRecord, 0, len(summary.Channels))
	totalUnread := 0
	totalMentions := 0
	for i, channel := range summary.Channels {
		if !allowed[i] {
			continue
		}
		channels = append(channels, channel)
		totalUnread += channel.Unread
		totalMentions += channel.MentionCount
	}
	summary.Channels = channels
	summary.Count = len(channels)
	summary.TotalUnread = totalUnread
	summary.TotalMentions = totalMentions
	return summary
}

func (s *Service) ensureLocalChannelWritable(ctx context.Context, currentUsername string, channelID string) error {
	summary, err := s.store.ListChannels(ctx, currentUsername)
	if err != nil {
		return err
	}
	for _, channel := range summary.Channels {
		if channel.ID != channelID {
			continue
		}
		if !isDirectChannelType(channel.Type) {
			if _, scoped := s.people.(ScopedContactDirectory); !scoped {
				return nil
			}
			members, err := s.store.ChannelMembers(ctx, channelID)
			if err != nil {
				return err
			}
			for _, member := range members {
				if normalizeUsername(member) == normalizeUsername(currentUsername) {
					continue
				}
				shared, err := s.contactSharesScope(ctx, currentUsername, member)
				if err != nil {
					return err
				}
				if !shared {
					return errChannelScopeUnavailable
				}
			}
			return nil
		}
		contacts, err := s.contactsVisibleTo(ctx, currentUsername)
		if err != nil {
			return err
		}
		resolved := resolveChannelPeerRecords(
			ChannelSummary{Channels: []ChannelRecord{channel}},
			contacts,
			currentUsername,
			"",
			s.config.MattermostBotUserID,
		)
		if len(resolved.Channels) != 1 || resolved.Channels[0].Peer == nil {
			return errDirectPeerUnavailable
		}
		if resolved.Channels[0].Peer.Status == "inactive" {
			return errDirectPeerInactive
		}
		return nil
	}
	return errDirectPeerUnavailable
}
