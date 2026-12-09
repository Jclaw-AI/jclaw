package chat

import (
	"context"
	"sync"
	"time"
)

type contactsCache struct {
	mu   sync.Mutex
	at   time.Time
	list []ContactRecord
}

func (s *Service) contactsCached(ctx context.Context) ([]ContactRecord, error) {
	s.contactsMemo.mu.Lock()
	if time.Since(s.contactsMemo.at) < 30*time.Second && s.contactsMemo.list != nil {
		out := s.contactsMemo.list
		s.contactsMemo.mu.Unlock()
		return out, nil
	}
	s.contactsMemo.mu.Unlock()

	list, err := s.people.List(ctx)
	if err != nil {
		return nil, err
	}
	s.contactsMemo.mu.Lock()
	s.contactsMemo.list = list
	s.contactsMemo.at = time.Now()
	s.contactsMemo.mu.Unlock()
	return list, nil
}

func (s *Service) contactsVisibleTo(ctx context.Context, viewerUsername string) ([]ContactRecord, error) {
	if scoped, ok := s.people.(ScopedContactDirectory); ok {
		return scoped.ListVisibleTo(ctx, viewerUsername)
	}
	return s.people.List(ctx)
}

type InactiveContactDirectory interface {
	ListVisibleToIncludingInactive(ctx context.Context, viewerUsername string) ([]ContactRecord, error)
}

func (s *Service) contactsVisibleToIncludingInactive(ctx context.Context, viewerUsername string) ([]ContactRecord, error) {
	if dir, ok := s.people.(InactiveContactDirectory); ok {
		return dir.ListVisibleToIncludingInactive(ctx, viewerUsername)
	}
	return s.contactsVisibleTo(ctx, viewerUsername)
}

func (s *Service) contactVisibleTo(ctx context.Context, viewerUsername string, username string) (ContactRecord, bool, error) {
	if scoped, ok := s.people.(ScopedContactDirectory); ok {
		return scoped.GetVisibleTo(ctx, viewerUsername, username)
	}
	return s.people.Get(ctx, username)
}

func (s *Service) contactSharesScope(ctx context.Context, viewerUsername string, username string) (bool, error) {
	if scoped, ok := s.people.(ChannelScopeDirectory); ok {
		return scoped.SharesScope(ctx, viewerUsername, username)
	}
	_, found, err := s.contactVisibleTo(ctx, viewerUsername, username)
	return found, err
}
