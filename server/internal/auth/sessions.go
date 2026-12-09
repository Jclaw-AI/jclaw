package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNoSession is returned when a token is unknown or expired.
var ErrNoSession = errors.New("no session")

// Sessions stores login sessions in PostgreSQL. Only a SHA-256 hash of each
// token is stored, so a database leak does not expose usable cookies.
type Sessions struct {
	DB  *pgxpool.Pool
	TTL time.Duration
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// Create starts a new session and returns the opaque token for the cookie.
func (s *Sessions) Create(ctx context.Context, userID, userAgent, ip string) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	expires := time.Now().Add(s.TTL)
	if len(userAgent) > 512 {
		userAgent = userAgent[:512]
	}
	_, err := s.DB.Exec(ctx,
		`INSERT INTO sessions (token_hash, user_id, expires_at, user_agent, ip) VALUES ($1, $2, $3, $4, $5)`,
		hashToken(token), userID, expires, userAgent, ip)
	if err != nil {
		return "", time.Time{}, err
	}
	return token, expires, nil
}

// UserID resolves a token to its user ID and refreshes last_seen_at.
func (s *Sessions) UserID(ctx context.Context, token string) (string, error) {
	if token == "" {
		return "", ErrNoSession
	}
	var userID string
	err := s.DB.QueryRow(ctx,
		`UPDATE sessions SET last_seen_at = now()
		 WHERE token_hash = $1 AND expires_at > now()
		 RETURNING user_id::text`, hashToken(token)).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNoSession
	}
	return userID, err
}

// Delete ends one session.
func (s *Sessions) Delete(ctx context.Context, token string) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, hashToken(token))
	return err
}

// DeleteForUser ends every session of a user, optionally keeping one token.
func (s *Sessions) DeleteForUser(ctx context.Context, userID, keepToken string) error {
	keep := []byte{}
	if keepToken != "" {
		keep = hashToken(keepToken)
	}
	_, err := s.DB.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1 AND token_hash <> $2`, userID, keep)
	return err
}

// PurgeExpired removes expired sessions.
func (s *Sessions) PurgeExpired(ctx context.Context) (int64, error) {
	tag, err := s.DB.Exec(ctx, `DELETE FROM sessions WHERE expires_at <= now()`)
	return tag.RowsAffected(), err
}
