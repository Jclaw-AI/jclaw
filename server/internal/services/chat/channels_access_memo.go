package chat

import (
	"context"
	"sync"
)

type channelAccessMemo struct {
	mu      sync.Mutex
	members map[string][]mattermostUserProfile
	scope   map[string]bool
}

func newChannelAccessMemo() *channelAccessMemo {
	return &channelAccessMemo{members: map[string][]mattermostUserProfile{}, scope: map[string]bool{}}
}

func (m *channelAccessMemo) channelMembers(ctx context.Context, client mattermostUserClient, channelID string) ([]mattermostUserProfile, error) {
	if m == nil {
		return client.channelMembers(ctx, channelID)
	}
	m.mu.Lock()
	cached, ok := m.members[channelID]
	m.mu.Unlock()
	if ok {
		return cached, nil
	}
	users, err := client.channelMembers(ctx, channelID)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.members[channelID] = users
	m.mu.Unlock()
	return users, nil
}

func (m *channelAccessMemo) sharesScope(ctx context.Context, s *Service, viewerUsername string, username string) (bool, error) {
	if m == nil {
		return s.contactSharesScope(ctx, viewerUsername, username)
	}
	m.mu.Lock()
	shared, ok := m.scope[username]
	m.mu.Unlock()
	if ok {
		return shared, nil
	}
	shared, err := s.contactSharesScope(ctx, viewerUsername, username)
	if err != nil {
		return false, err
	}
	m.mu.Lock()
	m.scope[username] = shared
	m.mu.Unlock()
	return shared, nil
}
