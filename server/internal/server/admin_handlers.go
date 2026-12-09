package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/auth"
	"github.com/Jclaw-AI/jclaw/server/internal/chat"
	"github.com/Jclaw-AI/jclaw/server/internal/users"
)

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	list, err := s.Users.List(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if list == nil {
		list = []*users.User{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": list})
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var in accountInput
	if !decode(w, r, &in) {
		return
	}
	if in.SetupToken != "" {
		writeError(w, http.StatusBadRequest, "bad_request", "setup_token is not allowed here")
		return
	}
	nu, ok := s.validateAccount(w, &in)
	if !ok {
		return
	}
	switch in.Role {
	case "", users.RoleMember:
	case users.RoleAdmin:
		nu.Role = users.RoleAdmin
	default:
		writeError(w, http.StatusBadRequest, "invalid_role", users.ErrInvalidRole.Error())
		return
	}
	u, err := s.Users.Create(r.Context(), nil, nu)
	if err != nil {
		if !writeUserConflict(w, err) {
			s.internalError(w, r, err)
		}
		return
	}
	s.Log.Info("user created", "by", currentUser(r).Username, "user", u.Username, "role", u.Role)
	writeJSON(w, http.StatusCreated, map[string]any{"user": u})
}

type updateUserInput struct {
	DisplayName *string `json:"display_name"`
	Email       *string `json:"email"`
	Role        *string `json:"role"`
	Status      *string `json:"status"`
	Locale      *string `json:"locale"`
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	var in updateUserInput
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
	p.Role, p.Status = in.Role, in.Status

	id := r.PathValue("id")
	u, err := s.Users.Update(r.Context(), id, p)
	switch {
	case errors.Is(err, users.ErrNotFound):
		writeError(w, http.StatusNotFound, "user_not_found", err.Error())
		return
	case errors.Is(err, users.ErrLastAdmin):
		writeError(w, http.StatusConflict, "last_admin", err.Error())
		return
	case errors.Is(err, users.ErrInvalidRole):
		writeError(w, http.StatusBadRequest, "invalid_role", err.Error())
		return
	case errors.Is(err, users.ErrInvalidStatus):
		writeError(w, http.StatusBadRequest, "invalid_status", err.Error())
		return
	case err != nil:
		if !writeUserConflict(w, err) {
			s.internalError(w, r, err)
		}
		return
	}
	if u.Status == users.StatusDisabled {
		if err := s.Sessions.DeleteForUser(r.Context(), u.ID, ""); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	if in.DisplayName != nil || in.Status != nil {
		s.syncChatProfile(r.Context(), u)
	}
	s.Log.Info("user updated", "by", currentUser(r).Username, "user", u.Username)
	writeJSON(w, http.StatusOK, map[string]any{"user": u})
}

type resetPasswordInput struct {
	Password string `json:"password"`
}

func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	var in resetPasswordInput
	if !decode(w, r, &in) {
		return
	}
	if err := auth.ValidatePassword(in.Password); err != nil {
		writeError(w, http.StatusBadRequest, "weak_password", err.Error())
		return
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	id := r.PathValue("id")
	if err := s.Users.SetPasswordHash(r.Context(), id, hash); err != nil {
		if errors.Is(err, users.ErrNotFound) {
			writeError(w, http.StatusNotFound, "user_not_found", err.Error())
			return
		}
		s.internalError(w, r, err)
		return
	}
	if err := s.Sessions.DeleteForUser(r.Context(), id, ""); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("password reset", "by", currentUser(r).Username, "user_id", id)
	w.WriteHeader(http.StatusNoContent)
}

// --- channels ---

func (s *Server) registerAdminChat(mux *http.ServeMux) {
	mux.Handle("GET /api/admin/channels", s.requireAdmin(s.handleAdminChannels))
	mux.Handle("POST /api/admin/channels/{id}/archive", s.requireAdmin(s.handleArchiveChannel))
}

func (s *Server) handleAdminChannels(w http.ResponseWriter, r *http.Request) {
	if !s.chatAvailable(w) {
		return
	}
	list, err := s.Chat.AllChannels(r.Context())
	if err != nil {
		s.chatError(w, r, err)
		return
	}
	if list == nil {
		list = []chat.AdminChannel{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": list})
}

func (s *Server) handleArchiveChannel(w http.ResponseWriter, r *http.Request) {
	if !s.chatAvailable(w) {
		return
	}
	if err := s.Chat.ArchiveChannel(r.Context(), r.PathValue("id")); err != nil {
		s.chatError(w, r, err)
		return
	}
	s.Log.Info("channel archived", "by", currentUser(r).Username, "channel", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}
