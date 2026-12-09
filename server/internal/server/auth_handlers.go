package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/auth"
	"github.com/Jclaw-AI/jclaw/server/internal/users"
)

type ctxKey int

const (
	userKey ctxKey = iota
	tokenKey
)

// currentUser returns the authenticated user set by requireUser.
func currentUser(r *http.Request) *users.User {
	u, _ := r.Context().Value(userKey).(*users.User)
	return u
}

func currentToken(r *http.Request) string {
	t, _ := r.Context().Value(tokenKey).(string)
	return t
}

// authenticate resolves the session cookie to an active user.
func (s *Server) authenticate(r *http.Request) (*users.User, string, error) {
	c, err := r.Cookie(SessionCookie)
	if err != nil {
		return nil, "", auth.ErrNoSession
	}
	id, err := s.Sessions.UserID(r.Context(), c.Value)
	if err != nil {
		return nil, "", err
	}
	u, err := s.Users.ByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, users.ErrNotFound) {
			return nil, "", auth.ErrNoSession
		}
		return nil, "", err
	}
	if u.Status != users.StatusActive {
		return nil, "", auth.ErrNoSession
	}
	return u, c.Value, nil
}

func (s *Server) requireUser(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, token, err := s.authenticate(r)
		if errors.Is(err, auth.ErrNoSession) {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "login required")
			return
		}
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		ctx := context.WithValue(r.Context(), userKey, u)
		ctx = context.WithValue(ctx, tokenKey, token)
		h(w, r.WithContext(ctx))
	})
}

func (s *Server) requireAdmin(h http.HandlerFunc) http.Handler {
	return s.requireUser(func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).IsAdmin() {
			writeError(w, http.StatusForbidden, "forbidden", "admin role required")
			return
		}
		h(w, r)
	})
}

// --- instance & setup ---

type instanceInfo struct {
	Version            string `json:"version"`
	NeedsSetup         bool   `json:"needs_setup"`
	SetupTokenRequired bool   `json:"setup_token_required"`
	DefaultLocale      string `json:"default_locale"`
	MinPasswordLength  int    `json:"min_password_length"`
}

func (s *Server) handleInstance(w http.ResponseWriter, r *http.Request) {
	n, err := s.Users.Count(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, instanceInfo{
		Version:            Version,
		NeedsSetup:         n == 0,
		SetupTokenRequired: s.Cfg.SetupToken != "",
		DefaultLocale:      s.Cfg.DefaultLocale,
		MinPasswordLength:  auth.MinPasswordLength,
	})
}

type accountInput struct {
	Username    string  `json:"username"`
	DisplayName string  `json:"display_name"`
	Email       *string `json:"email"`
	Password    string  `json:"password"`
	Locale      string  `json:"locale"`
	Role        string  `json:"role"`
	SetupToken  string  `json:"setup_token"`
}

// validateAccount normalises and validates fields for a new account and
// writes an error response when something is wrong.
func (s *Server) validateAccount(w http.ResponseWriter, in *accountInput) (users.NewUser, bool) {
	in.Username = users.NormalizeUsername(in.Username)
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	if in.Locale == "" {
		in.Locale = s.Cfg.DefaultLocale
	}
	if err := users.ValidateUsername(in.Username); err != nil {
		code := "invalid_username"
		if errors.Is(err, users.ErrReservedName) {
			code = "reserved_username"
		}
		writeError(w, http.StatusBadRequest, code, err.Error())
		return users.NewUser{}, false
	}
	if err := users.ValidateDisplayName(in.DisplayName); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_display_name", err.Error())
		return users.NewUser{}, false
	}
	email, err := users.NormalizeEmail(in.Email)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_email", err.Error())
		return users.NewUser{}, false
	}
	if err := users.ValidateLocale(in.Locale); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_locale", err.Error())
		return users.NewUser{}, false
	}
	if err := auth.ValidatePassword(in.Password); err != nil {
		writeError(w, http.StatusBadRequest, "weak_password", err.Error())
		return users.NewUser{}, false
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "hash failed")
		return users.NewUser{}, false
	}
	return users.NewUser{
		Username:     in.Username,
		DisplayName:  in.DisplayName,
		Email:        email,
		PasswordHash: hash,
		Role:         users.RoleMember,
		Locale:       in.Locale,
	}, true
}

func writeUserConflict(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, users.ErrUsernameTaken):
		writeError(w, http.StatusConflict, "username_taken", err.Error())
	case errors.Is(err, users.ErrEmailTaken):
		writeError(w, http.StatusConflict, "email_taken", err.Error())
	default:
		return false
	}
	return true
}

// handleSetup creates the first admin account. It only works while the
// instance has no users, and requires JCLAW_SETUP_TOKEN when configured.
func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	if ok, _ := s.Limiter.Allow(r.Context(), "setup:"+s.clientIP(r), 10, 15*time.Minute); !ok {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many attempts")
		return
	}
	var in accountInput
	if !decode(w, r, &in) {
		return
	}
	if s.Cfg.SetupToken != "" &&
		subtle.ConstantTimeCompare([]byte(in.SetupToken), []byte(s.Cfg.SetupToken)) != 1 {
		writeError(w, http.StatusForbidden, "invalid_setup_token", "setup token does not match")
		return
	}
	nu, ok := s.validateAccount(w, &in)
	if !ok {
		return
	}
	nu.Role = users.RoleAdmin

	ctx := r.Context()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// Serialise concurrent setup attempts.
	if _, err := tx.Exec(ctx, "LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		s.internalError(w, r, err)
		return
	}
	var n int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM users").Scan(&n); err != nil {
		s.internalError(w, r, err)
		return
	}
	if n > 0 {
		writeError(w, http.StatusConflict, "already_setup", "instance is already set up")
		return
	}
	u, err := s.Users.Create(ctx, tx, nu)
	if err != nil {
		if !writeUserConflict(w, err) {
			s.internalError(w, r, err)
		}
		return
	}
	if err := tx.Commit(ctx); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("instance set up", "admin", u.Username)
	s.startSession(w, r, u, http.StatusCreated)
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, u *users.User, status int) {
	token, expires, err := s.Sessions.Create(r.Context(), u.ID, r.UserAgent(), s.clientIP(r))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.setSessionCookie(w, token, expires)
	writeJSON(w, status, map[string]any{"user": u})
}

// --- login ---

type loginInput struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var in loginInput
	if !decode(w, r, &in) {
		return
	}
	username := users.NormalizeUsername(in.Username)
	ip := s.clientIP(r)
	ctx := r.Context()

	okIP, _ := s.Limiter.Allow(ctx, "login-ip:"+ip, 50, 15*time.Minute)
	okUser, _ := s.Limiter.Allow(ctx, "login-user:"+username, 10, 15*time.Minute)
	if !okIP || !okUser {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many login attempts, try again later")
		return
	}

	u, err := s.Users.ByUsername(ctx, username)
	if errors.Is(err, users.ErrNotFound) {
		auth.BurnPasswordCheck(in.Password)
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	match, err := auth.VerifyPassword(u.PasswordHash, in.Password)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !match {
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
		return
	}
	if u.Status != users.StatusActive {
		writeError(w, http.StatusForbidden, "account_disabled", "account is disabled")
		return
	}
	_ = s.Limiter.Reset(ctx, "login-user:"+username)
	s.startSession(w, r, u, http.StatusOK)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(SessionCookie); err == nil {
		if err := s.Sessions.Delete(r.Context(), c.Value); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	s.clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

// --- me ---

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"user": currentUser(r)})
}

type updateMeInput struct {
	DisplayName *string `json:"display_name"`
	Email       *string `json:"email"`
	Locale      *string `json:"locale"`
}

func (s *Server) handleUpdateMe(w http.ResponseWriter, r *http.Request) {
	var in updateMeInput
	if !decode(w, r, &in) {
		return
	}
	var p users.Patch
	if in.DisplayName != nil {
		v := strings.TrimSpace(*in.DisplayName)
		if err := users.ValidateDisplayName(v); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_display_name", err.Error())
			return
		}
		p.DisplayName = &v
	}
	if in.Email != nil {
		e, err := users.NormalizeEmail(in.Email)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_email", err.Error())
			return
		}
		p.Email = &e
	}
	if in.Locale != nil {
		if err := users.ValidateLocale(*in.Locale); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_locale", err.Error())
			return
		}
		p.Locale = in.Locale
	}
	u, err := s.Users.Update(r.Context(), currentUser(r).ID, p)
	if err != nil {
		if !writeUserConflict(w, err) {
			s.internalError(w, r, err)
		}
		return
	}
	if in.DisplayName != nil {
		s.syncChatProfile(r.Context(), u)
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": u})
}

type changePasswordInput struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var in changePasswordInput
	if !decode(w, r, &in) {
		return
	}
	u := currentUser(r)
	ctx := r.Context()
	if ok, _ := s.Limiter.Allow(ctx, "pwchange:"+u.ID, 10, 15*time.Minute); !ok {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many attempts")
		return
	}
	match, err := auth.VerifyPassword(u.PasswordHash, in.CurrentPassword)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !match {
		writeError(w, http.StatusBadRequest, "wrong_password", "current password is wrong")
		return
	}
	if err := auth.ValidatePassword(in.NewPassword); err != nil {
		writeError(w, http.StatusBadRequest, "weak_password", err.Error())
		return
	}
	hash, err := auth.HashPassword(in.NewPassword)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if err := s.Users.SetPasswordHash(ctx, u.ID, hash); err != nil {
		s.internalError(w, r, err)
		return
	}
	// Sign out other devices, keep this one.
	if err := s.Sessions.DeleteForUser(ctx, u.ID, currentToken(r)); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
