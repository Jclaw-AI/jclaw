package chat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const chatServiceVersion = "0.1.0"

func (s *Service) handleSync(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/sync/"), "/")
	switch path {
	case "pull":
		s.handleSyncPull(w, r)
	case "push":
		s.handleSyncPush(w, r)
	case "clear":
		s.handleSyncClear(w, r)
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
	}
}

func (s *Service) handleSyncPull(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	userID := strings.TrimSpace(r.URL.Query().Get("userId"))
	if userID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"data": nil})
		return
	}
	path := s.syncPath(userID)
	info, err := os.Stat(path)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"data": nil})
		return
	}
	if s.syncExpired(info.ModTime()) {
		_ = os.Remove(path)
		writeJSON(w, http.StatusOK, map[string]any{"data": nil})
		return
	}
	body, err := os.ReadFile(path)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"data": nil})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": string(body)})
}

func (s *Service) handleSyncPush(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	userID := strings.TrimSpace(stringFrom(body, "userId"))
	data := stringFrom(body, "data")
	if userID == "" || data == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing"})
		return
	}
	if err := os.MkdirAll(s.config.SyncDir, 0o700); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if err := os.WriteFile(s.syncPath(userID), []byte(data), 0o600); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleSyncClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var body map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		body = map[string]any{}
	}
	userID := strings.TrimSpace(stringFrom(body, "userId"))
	if userID != "" {
		_ = os.Remove(s.syncPath(userID))
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handlePing(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pong":    true,
		"ts":      time.Now().UnixMilli(),
		"model":   firstNonEmpty(os.Getenv("JCLAW_CHAT_MODEL"), "go-chat"),
		"version": chatServiceVersion,
	})
}

func (s *Service) syncPath(userID string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(userID)))
	return filepath.Join(s.config.SyncDir, hex.EncodeToString(sum[:])[:16]+".sync")
}

func (s *Service) syncExpired(modTime time.Time) bool {
	ttl := s.config.SyncTTL
	if ttl <= 0 {
		ttl = 72 * time.Hour
	}
	return time.Since(modTime) > ttl
}

func syncTTLFromEnv() time.Duration {
	raw := firstEnv("JCLAW_CHAT_SYNC_TTL_HOURS", "SYNC_CACHE_TTL_HOURS")
	if strings.TrimSpace(raw) == "" {
		return 72 * time.Hour
	}
	hours, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || hours <= 0 {
		return 72 * time.Hour
	}
	return time.Duration(hours) * time.Hour
}
