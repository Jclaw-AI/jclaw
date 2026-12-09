package people

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxAvatarBytes = 3 * 1024 * 1024

var avatarMimeExt = map[string]string{
	"image/png":  "png",
	"image/jpeg": "jpg",
	"image/jpg":  "jpg",
	"image/webp": "webp",
}

func (s *Service) handleMyAvatars(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed", "users": map[string]any{}})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session", "users": map[string]any{}})
		return
	}
	employees, err := s.visibleEmployees(r.Context(), identity)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "users": map[string]any{}})
		return
	}
	users := map[string]any{}
	for username, record := range employees {
		username = avatarSafeUsername(username)
		if username == "" || strings.HasPrefix(username, "_") || !record.boolValueDefault("active", true) {
			continue
		}
		ext := avatarExt(record.stringValue("avatar_ext"))
		if ext != "" && record["avatar_updated_at"] != nil && avatarFileExists(s.config.AvatarDir, username, ext) {
			users[username] = record["avatar_updated_at"]
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (s *Service) handleMyAvatar(w http.ResponseWriter, r *http.Request) {
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "no session"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.handleMyAvatarGet(w, r, identity.Username)
	case http.MethodPost:
		s.handleMyAvatarPost(w, r, identity.Username)
	case http.MethodDelete:
		s.handleMyAvatarDelete(w, r, identity.Username)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleMyAvatarGet(w http.ResponseWriter, r *http.Request, currentUsername string) {
	target := avatarSafeUsername(firstString(r.URL.Query().Get("user"), currentUsername))
	identity, ok := s.sessionIdentity(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return
	}
	employees, err := s.visibleEmployees(r.Context(), identity)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	record, found := employees[target]
	ext := avatarExt(record.stringValue("avatar_ext"))
	if !found || ext == "" {
		http.Error(w, "no avatar", http.StatusNotFound)
		return
	}
	body, err := os.ReadFile(filepath.Join(s.config.AvatarDir, target+"."+ext))
	if err != nil {
		http.Error(w, "no avatar", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", avatarContentType(ext))
	w.Header().Set("Content-Length", stringFromAny(len(body)))
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func (s *Service) handleMyAvatarPost(w http.ResponseWriter, r *http.Request, username string) {
	var body map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON"})
		return
	}
	ext := avatarMimeExt[strings.ToLower(strings.TrimSpace(stringFromAny(body["mime"])))]
	if ext == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "仅支持 PNG / JPEG / WebP 图片"})
		return
	}
	raw := strings.TrimSpace(stringFromAny(body["base64"]))
	if comma := strings.Index(raw, ","); strings.HasPrefix(raw, "data:") && comma >= 0 {
		raw = raw[comma+1:]
	}
	image, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || len(image) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "图片数据无效"})
		return
	}
	if len(image) > maxAvatarBytes {
		writeJSON(w, http.StatusOK, map[string]any{"error": "图片过大（≤3MB）"})
		return
	}
	version, failure := s.storeOwnAvatar(r.Context(), username, ext, image)
	if failure != nil {
		writeJSON(w, failure.status, map[string]any{"error": failure.message})
		return
	}
	username = avatarSafeUsername(username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": version, "url": "/api/me/avatar?user=" + username + "&v=" + stringFromAny(version)})
}

type avatarStoreFailure struct {
	status  int
	missing bool
	message string
}

func (s *Service) storeOwnAvatar(ctx context.Context, username string, ext string, image []byte) (int64, *avatarStoreFailure) {
	username = avatarSafeUsername(username)
	if username == "" {
		return 0, &avatarStoreFailure{status: http.StatusOK, message: "用户名无效"}
	}
	if _, found, err := s.store.Get(ctx, username); err != nil {
		return 0, &avatarStoreFailure{status: http.StatusInternalServerError, message: err.Error()}
	} else if !found {
		return 0, &avatarStoreFailure{status: http.StatusOK, missing: true, message: "employee not found; sync MM first"}
	}
	if err := os.MkdirAll(s.config.AvatarDir, 0o700); err != nil {
		return 0, &avatarStoreFailure{status: http.StatusInternalServerError, message: err.Error()}
	}
	for _, oldExt := range []string{"png", "jpg", "webp"} {
		if oldExt != ext {
			_ = os.Remove(filepath.Join(s.config.AvatarDir, username+"."+oldExt))
		}
	}
	if err := os.WriteFile(filepath.Join(s.config.AvatarDir, username+"."+ext), image, 0o600); err != nil {
		return 0, &avatarStoreFailure{status: http.StatusInternalServerError, message: err.Error()}
	}
	version := time.Now().UnixMilli()
	if _, _, err := s.store.Update(ctx, username, EmployeeRecord{"avatar_ext": ext, "avatar_updated_at": version}); err != nil {
		return 0, &avatarStoreFailure{status: http.StatusInternalServerError, message: err.Error()}
	}
	return version, nil
}

func (s *Service) handleMyAvatarDelete(w http.ResponseWriter, r *http.Request, username string) {
	username = avatarSafeUsername(username)
	for _, ext := range []string{"png", "jpg", "webp"} {
		_ = os.Remove(filepath.Join(s.config.AvatarDir, username+"."+ext))
	}
	if username != "" {
		_, _, _ = s.store.Update(r.Context(), username, EmployeeRecord{"avatar_ext": "", "avatar_updated_at": nil})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func avatarSafeUsername(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var b strings.Builder
	for _, ch := range value {
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '_' || ch == '-' {
			b.WriteRune(ch)
		}
	}
	return b.String()
}

func avatarExt(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	switch value {
	case "png", "jpg", "webp":
		return value
	default:
		return ""
	}
}

func avatarFileExists(dir string, username string, ext string) bool {
	if dir == "" || username == "" || ext == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, username+"."+ext))
	return err == nil && !info.IsDir()
}

func avatarContentType(ext string) string {
	switch ext {
	case "png":
		return "image/png"
	case "webp":
		return "image/webp"
	default:
		return "image/jpeg"
	}
}
