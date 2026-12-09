// Package users stores JClaw accounts. JClaw is the single source of truth
// for identities; the chat backend is synchronised from here.
package users

import (
	"context"
	"errors"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Roles.
const (
	RoleAdmin  = "admin"
	RoleMember = "member"
)

// Statuses.
const (
	StatusActive   = "active"
	StatusDisabled = "disabled"
)

// Errors returned by the store.
var (
	ErrNotFound        = errors.New("user not found")
	ErrUsernameTaken   = errors.New("username already taken")
	ErrEmailTaken      = errors.New("email already taken")
	ErrInvalidUsername = errors.New("username must be 3-22 characters: lowercase letters, digits, '.', '_' or '-', starting with a letter")
	ErrReservedName    = errors.New("username is reserved")
	ErrInvalidEmail    = errors.New("invalid email address")
	ErrInvalidName     = errors.New("display name must be at most 64 characters")
	ErrInvalidRole     = errors.New("invalid role")
	ErrInvalidStatus   = errors.New("invalid status")
	ErrInvalidLocale   = errors.New(`locale must be "ja" or "en"`)
	ErrLastAdmin       = errors.New("at least one active admin is required")
)

// usernamePattern follows the chat backend's username rules so every JClaw
// account can be mirrored there unchanged.
var usernamePattern = regexp.MustCompile(`^[a-z][a-z0-9._-]{2,21}$`)

var reserved = map[string]bool{
	"all": true, "channel": true, "here": true, "matterbot": true, "system": true,
	"admin": true, "root": true, "jclaw": true, "bot": true, "ai": true,
	"jclaw-system": true, "jclaw-ai": true, "surveybot": true, "feedbackbot": true,
}

// User is an account.
type User struct {
	ID          string    `json:"id"`
	Username    string    `json:"username"`
	DisplayName string    `json:"display_name"`
	Email       *string   `json:"email"`
	Role        string    `json:"role"`
	Status      string    `json:"status"`
	Locale      string    `json:"locale"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`

	PasswordHash string `json:"-"`
	// ChatUserID and ChatToken (encrypted) link the account to the chat backend.
	ChatUserID *string `json:"-"`
	ChatToken  *string `json:"-"`
}

// IsAdmin reports whether the user has the admin role.
func (u *User) IsAdmin() bool { return u.Role == RoleAdmin }

// NormalizeUsername lower-cases and trims a username.
func NormalizeUsername(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// ValidateUsername checks the username format.
func ValidateUsername(s string) error {
	if !usernamePattern.MatchString(s) {
		return ErrInvalidUsername
	}
	if reserved[s] {
		return ErrReservedName
	}
	return nil
}

// NormalizeEmail trims an email and returns nil for empty input.
func NormalizeEmail(s *string) (*string, error) {
	if s == nil {
		return nil, nil
	}
	v := strings.TrimSpace(*s)
	if v == "" {
		return nil, nil
	}
	addr, err := mail.ParseAddress(v)
	if err != nil || addr.Address != v || len(v) > 254 {
		return nil, ErrInvalidEmail
	}
	return &v, nil
}

// ValidateDisplayName checks the display name length.
func ValidateDisplayName(s string) error {
	if utf8.RuneCountInString(s) > 64 {
		return ErrInvalidName
	}
	return nil
}

// ValidateLocale checks the locale.
func ValidateLocale(s string) error {
	if s != "ja" && s != "en" {
		return ErrInvalidLocale
	}
	return nil
}

// Store is the PostgreSQL-backed user store.
type Store struct {
	DB *pgxpool.Pool
}

const columns = `id::text, username, display_name, email, role, status, locale, created_at, updated_at, password_hash, chat_user_id, chat_token`

func scan(row pgx.Row) (*User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &u.Status, &u.Locale, &u.CreatedAt, &u.UpdatedAt, &u.PasswordHash, &u.ChatUserID, &u.ChatToken)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &u, err
}

func mapUniqueErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		if strings.Contains(pgErr.ConstraintName, "email") {
			return ErrEmailTaken
		}
		return ErrUsernameTaken
	}
	return err
}

// Count returns the number of users.
func (s *Store) Count(ctx context.Context) (int, error) {
	var n int
	err := s.DB.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

// NewUser holds the fields for creating a user. Fields must be validated.
type NewUser struct {
	Username     string
	DisplayName  string
	Email        *string
	PasswordHash string
	Role         string
	Locale       string
}

// Create inserts a user.
func (s *Store) Create(ctx context.Context, q Querier, n NewUser) (*User, error) {
	if q == nil {
		q = s.DB
	}
	row := q.QueryRow(ctx,
		`INSERT INTO users (username, display_name, email, password_hash, role, locale)
		 VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+columns,
		n.Username, n.DisplayName, n.Email, n.PasswordHash, n.Role, n.Locale)
	u, err := scan(row)
	if err != nil {
		return nil, mapUniqueErr(err)
	}
	return u, nil
}

// Querier is satisfied by *pgxpool.Pool and pgx.Tx.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// ByID loads a user by ID.
func (s *Store) ByID(ctx context.Context, id string) (*User, error) {
	return scan(s.DB.QueryRow(ctx, `SELECT `+columns+` FROM users WHERE id::text = $1`, id))
}

// ByUsername loads a user by username (case-insensitive).
func (s *Store) ByUsername(ctx context.Context, username string) (*User, error) {
	return scan(s.DB.QueryRow(ctx, `SELECT `+columns+` FROM users WHERE lower(username) = lower($1)`, username))
}

// List returns all users ordered by username.
func (s *Store) List(ctx context.Context) ([]*User, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+columns+` FROM users ORDER BY lower(username)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*User
	for rows.Next() {
		u, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// Patch holds optional field changes. Nil means unchanged.
type Patch struct {
	DisplayName *string
	Email       **string
	Role        *string
	Status      *string
	Locale      *string
}

// Update applies a patch. It refuses to remove the last active admin.
func (s *Store) Update(ctx context.Context, id string, p Patch) (*User, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	cur, err := scan(tx.QueryRow(ctx, `SELECT `+columns+` FROM users WHERE id::text = $1 FOR UPDATE`, id))
	if err != nil {
		return nil, err
	}
	next := *cur
	if p.DisplayName != nil {
		next.DisplayName = *p.DisplayName
	}
	if p.Email != nil {
		next.Email = *p.Email
	}
	if p.Role != nil {
		if *p.Role != RoleAdmin && *p.Role != RoleMember {
			return nil, ErrInvalidRole
		}
		next.Role = *p.Role
	}
	if p.Status != nil {
		if *p.Status != StatusActive && *p.Status != StatusDisabled {
			return nil, ErrInvalidStatus
		}
		next.Status = *p.Status
	}
	if p.Locale != nil {
		next.Locale = *p.Locale
	}

	losingAdmin := cur.Role == RoleAdmin && cur.Status == StatusActive &&
		(next.Role != RoleAdmin || next.Status != StatusActive)
	if losingAdmin {
		var others int
		// Lock all admin rows so two concurrent demotions cannot both pass.
		if err := tx.QueryRow(ctx,
			`SELECT count(*) FROM (SELECT 1 FROM users WHERE role = 'admin' AND status = 'active' AND id::text <> $1 FOR UPDATE) a`,
			id).Scan(&others); err != nil {
			return nil, err
		}
		if others == 0 {
			return nil, ErrLastAdmin
		}
	}

	u, err := scan(tx.QueryRow(ctx,
		`UPDATE users SET display_name = $2, email = $3, role = $4, status = $5, locale = $6, updated_at = now()
		 WHERE id::text = $1 RETURNING `+columns,
		id, next.DisplayName, next.Email, next.Role, next.Status, next.Locale))
	if err != nil {
		return nil, mapUniqueErr(err)
	}
	return u, tx.Commit(ctx)
}

// SetPasswordHash replaces a user's password hash.
func (s *Store) SetPasswordHash(ctx context.Context, id, hash string) error {
	tag, err := s.DB.Exec(ctx, `UPDATE users SET password_hash = $2, updated_at = now() WHERE id::text = $1`, id, hash)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetChatIdentity stores the chat backend identity of a user.
func (s *Store) SetChatIdentity(ctx context.Context, id, chatUserID, sealedToken string) error {
	_, err := s.DB.Exec(ctx, `UPDATE users SET chat_user_id = $2, chat_token = $3 WHERE id::text = $1`, id, chatUserID, sealedToken)
	return err
}

// ByChatUserIDs returns the users linked to the given chat backend IDs.
func (s *Store) ByChatUserIDs(ctx context.Context, ids []string) (map[string]*User, error) {
	out := map[string]*User{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.DB.Query(ctx, `SELECT `+columns+` FROM users WHERE chat_user_id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		u, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out[*u.ChatUserID] = u
	}
	return out, rows.Err()
}
