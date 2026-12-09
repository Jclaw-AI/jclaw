// Package kv wraps Valkey for rate limiting.
package kv

import (
	"context"
	"sync"
	"time"

	"github.com/valkey-io/valkey-go"
)

// Limiter counts attempts per key in a fixed window.
type Limiter interface {
	// Allow records one attempt and reports whether it is within limit.
	Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, error)
	// Reset forgets the attempts for a key.
	Reset(ctx context.Context, key string) error
}

// Valkey is a Limiter backed by a Valkey server.
type Valkey struct {
	Client valkey.Client
}

// NewValkey connects to a Valkey URL such as "redis://:password@valkey:6379/0".
func NewValkey(url string) (*Valkey, error) {
	opt, err := valkey.ParseURL(url)
	if err != nil {
		return nil, err
	}
	opt.DisableCache = true
	c, err := valkey.NewClient(opt)
	if err != nil {
		return nil, err
	}
	return &Valkey{Client: c}, nil
}

// Ping checks the connection.
func (v *Valkey) Ping(ctx context.Context) error {
	return v.Client.Do(ctx, v.Client.B().Ping().Build()).Error()
}

// Allow implements Limiter.
func (v *Valkey) Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, error) {
	key = "jclaw:rl:" + key
	n, err := v.Client.Do(ctx, v.Client.B().Incr().Key(key).Build()).AsInt64()
	if err != nil {
		return true, err // fail open: the DB-backed password check still applies
	}
	if n == 1 {
		v.Client.Do(ctx, v.Client.B().Pexpire().Key(key).Milliseconds(window.Milliseconds()).Build())
	}
	return n <= int64(limit), nil
}

// Reset implements Limiter.
func (v *Valkey) Reset(ctx context.Context, key string) error {
	return v.Client.Do(ctx, v.Client.B().Del().Key("jclaw:rl:"+key).Build()).Error()
}

// Close closes the client.
func (v *Valkey) Close() { v.Client.Close() }

// Memory is an in-process Limiter for tests and single-binary use.
type Memory struct {
	mu      sync.Mutex
	entries map[string]memEntry
	now     func() time.Time
}

type memEntry struct {
	count   int
	resetAt time.Time
}

// NewMemory returns an empty in-memory limiter.
func NewMemory() *Memory {
	return &Memory{entries: map[string]memEntry{}, now: time.Now}
}

// Allow implements Limiter.
func (m *Memory) Allow(_ context.Context, key string, limit int, window time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	e := m.entries[key]
	if now.After(e.resetAt) {
		e = memEntry{resetAt: now.Add(window)}
	}
	e.count++
	m.entries[key] = e
	return e.count <= limit, nil
}

// Reset implements Limiter.
func (m *Memory) Reset(_ context.Context, key string) error {
	m.mu.Lock()
	delete(m.entries, key)
	m.mu.Unlock()
	return nil
}
