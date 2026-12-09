// Package server wires the HTTP API and the web UI.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jclaw-AI/jclaw/server/internal/assistant"
	"github.com/Jclaw-AI/jclaw/server/internal/auth"
	"github.com/Jclaw-AI/jclaw/server/internal/chat"
	"github.com/Jclaw-AI/jclaw/server/internal/config"
	"github.com/Jclaw-AI/jclaw/server/internal/kv"
	"github.com/Jclaw-AI/jclaw/server/internal/secret"
	"github.com/Jclaw-AI/jclaw/server/internal/users"
)

// Version is set at build time with -ldflags.
var Version = "dev"

// SessionCookie is the name of the login cookie.
const SessionCookie = "jclaw_session"

// CSRFHeader must be present on every state-changing API request. Browsers
// cannot add custom headers cross-origin without a CORS preflight, which this
// server never grants, so the header proves the request came from our UI.
const CSRFHeader = "X-JClaw-Request"

// Checker reports the health of one dependency.
type Checker interface {
	Name() string
	Check(ctx context.Context) error
}

// Server holds the dependencies of the HTTP handlers.
type Server struct {
	Cfg      config.Config
	DB       *pgxpool.Pool
	Users    *users.Store
	Sessions *auth.Sessions
	Limiter  kv.Limiter
	Checks   []Checker
	Log      *slog.Logger
	// Chat is the chat backend; nil disables the chat API.
	Chat chat.Backend
	// Box encrypts stored chat tokens. Required when Chat is set.
	Box *secret.Box
	// AI is the chat assistant; nil when chat is disabled.
	AI *assistant.Assistant
}

// Handler returns the root HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/health/live", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /api/instance", s.handleInstance)
	mux.HandleFunc("POST /api/setup", s.handleSetup)

	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)

	mux.Handle("GET /api/me", s.requireUser(s.handleMe))
	mux.Handle("PATCH /api/me", s.requireUser(s.handleUpdateMe))
	mux.Handle("POST /api/me/password", s.requireUser(s.handleChangePassword))

	mux.Handle("GET /api/admin/users", s.requireAdmin(s.handleListUsers))
	mux.Handle("POST /api/admin/users", s.requireAdmin(s.handleCreateUser))
	mux.Handle("PATCH /api/admin/users/{id}", s.requireAdmin(s.handleUpdateUser))
	mux.Handle("POST /api/admin/users/{id}/password", s.requireAdmin(s.handleResetPassword))

	s.registerChat(mux)
	s.registerAI(mux)
	s.registerAdminChat(mux)

	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint")
	})

	if s.Cfg.WebDir != "" {
		mux.Handle("/", spaHandler(s.Cfg.WebDir))
	}

	return s.recoverer(s.securityHeaders(s.csrf(mux)))
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
			default:
				if r.Header.Get(CSRFHeader) != "1" {
					writeError(w, http.StatusForbidden, "csrf", "missing "+CSRFHeader+" header")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				s.Log.Error("panic", "path", r.URL.Path, "panic", v)
				writeError(w, http.StatusInternalServerError, "internal", "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// clientIP returns the caller's IP, honouring the proxy header when trusted.
func (s *Server) clientIP(r *http.Request) string {
	if s.Cfg.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			return strings.TrimSpace(parts[len(parts)-1])
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// apiError is the JSON error body. Code is stable and used by the UI for
// translated messages; Message is English for logs and API users.
type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]apiError{"error": {Code: code, Message: msg}})
}

func (s *Server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	s.Log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	writeError(w, http.StatusInternalServerError, "internal", "internal error")
}

// decode reads a JSON body of at most 64 KiB into v, rejecting unknown fields.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body: "+err.Error())
		return false
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "bad_request", "body must contain a single JSON object")
		return false
	}
	return true
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		HttpOnly: true,
		Secure:   s.Cfg.SecureCookies(),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.Cfg.SecureCookies(),
		SameSite: http.SameSiteLaxMode,
	})
}
