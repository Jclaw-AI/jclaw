package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Jclaw-AI/jclaw/server/internal/assistant"
	"github.com/Jclaw-AI/jclaw/server/internal/llm"
)

func (s *Server) registerAI(mux *http.ServeMux) {
	mux.Handle("GET /api/admin/ai", s.requireAdmin(s.handleGetAI))
	mux.Handle("PUT /api/admin/ai", s.requireAdmin(s.handlePutAI))
	mux.Handle("POST /api/admin/ai/test", s.requireAdmin(s.handleTestAI))
}

type aiSettingsOut struct {
	Enabled      bool   `json:"enabled"`
	Protocol     string `json:"protocol"`
	BaseURL      string `json:"base_url"`
	Model        string `json:"model"`
	SystemPrompt string `json:"system_prompt"`
	HasAPIKey    bool   `json:"has_api_key"`
	Source       string `json:"source"`
}

func (s *Server) chatAvailable(w http.ResponseWriter) bool {
	if s.Chat == nil {
		writeError(w, http.StatusServiceUnavailable, "chat_disabled", "chat backend is not configured")
		return false
	}
	return true
}

func (s *Server) aiAvailable(w http.ResponseWriter) bool {
	if s.AI == nil {
		writeError(w, http.StatusServiceUnavailable, "chat_disabled", "chat backend is not configured")
		return false
	}
	return true
}

func (s *Server) handleGetAI(w http.ResponseWriter, r *http.Request) {
	if !s.aiAvailable(w) {
		return
	}
	st, src, err := s.AI.Settings(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": aiSettingsOut{
		Enabled: st.Enabled, Protocol: st.Protocol, BaseURL: st.BaseURL, Model: st.Model,
		SystemPrompt: st.SystemPrompt, HasAPIKey: st.APIKey != "", Source: src,
	}})
}

type aiSettingsIn struct {
	Enabled      bool    `json:"enabled"`
	Protocol     string  `json:"protocol"`
	BaseURL      string  `json:"base_url"`
	Model        string  `json:"model"`
	SystemPrompt string  `json:"system_prompt"`
	APIKey       *string `json:"api_key"` // nil keeps the stored key, "" clears it
}

// validate normalizes the input and returns an error code.
func (in *aiSettingsIn) validate() string {
	in.Protocol = strings.TrimSpace(in.Protocol)
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	in.Model = strings.TrimSpace(in.Model)
	if in.Protocol != llm.OpenAI && in.Protocol != llm.Anthropic {
		return "invalid_protocol"
	}
	u, err := url.Parse(in.BaseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "invalid_base_url"
	}
	if len(in.Model) > 200 || (in.Enabled && in.Model == "") {
		return "invalid_model"
	}
	if utf8.RuneCountInString(in.SystemPrompt) > 4000 {
		return "invalid_system_prompt"
	}
	if in.APIKey != nil && len(*in.APIKey) > 500 {
		return "invalid_api_key"
	}
	return ""
}

func (s *Server) handlePutAI(w http.ResponseWriter, r *http.Request) {
	if !s.aiAvailable(w) {
		return
	}
	var in aiSettingsIn
	if !decode(w, r, &in) {
		return
	}
	if code := in.validate(); code != "" {
		writeError(w, http.StatusBadRequest, code, "invalid AI settings")
		return
	}
	cur, _, err := s.AI.Settings(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	next := assistant.Settings{
		Enabled: in.Enabled, Protocol: in.Protocol, BaseURL: in.BaseURL, Model: in.Model,
		SystemPrompt: strings.TrimSpace(in.SystemPrompt), APIKey: cur.APIKey,
	}
	if in.APIKey != nil {
		next.APIKey = strings.TrimSpace(*in.APIKey)
	}
	if next.Enabled && next.APIKey == "" {
		writeError(w, http.StatusBadRequest, "missing_api_key", "an API key is required to enable the assistant")
		return
	}
	if err := s.AI.SaveSettings(r.Context(), next); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("AI settings updated", "by", currentUser(r).Username, "protocol", next.Protocol, "base_url", next.BaseURL, "model", next.Model, "enabled", next.Enabled)
	s.handleGetAI(w, r)
}

// handleTestAI sends a tiny prompt with the given (unsaved) settings, so
// admins can check the connection before saving.
func (s *Server) handleTestAI(w http.ResponseWriter, r *http.Request) {
	if !s.aiAvailable(w) {
		return
	}
	var in aiSettingsIn
	if !decode(w, r, &in) {
		return
	}
	in.Enabled = true
	if code := in.validate(); code != "" {
		writeError(w, http.StatusBadRequest, code, "invalid AI settings")
		return
	}
	if ok, _ := s.Limiter.Allow(r.Context(), "ai-test:"+currentUser(r).ID, 20, time.Hour); !ok {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many attempts")
		return
	}
	key := ""
	if in.APIKey != nil {
		key = strings.TrimSpace(*in.APIKey)
	}
	if key == "" {
		cur, _, err := s.AI.Settings(r.Context())
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		key = cur.APIKey
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	reply, err := s.AI.LLM.Stream(ctx, llm.Config{
		Protocol: in.Protocol, BaseURL: in.BaseURL, APIKey: key, Model: in.Model, MaxTokens: 32,
	}, "", []llm.Message{{Role: "user", Content: "Reply with the single word: OK"}}, nil)
	if err != nil {
		msg := err.Error()
		var pe *llm.Error
		if errors.As(err, &pe) {
			msg = pe.Error()
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": msg})
		return
	}
	if r := []rune(reply); len(r) > 200 {
		reply = string(r[:200])
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "reply": reply})
}
