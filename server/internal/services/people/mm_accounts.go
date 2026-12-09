package people

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func (s *Service) handleEmployeesSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if strings.TrimSpace(s.config.MattermostBotToken) != "" && strings.TrimSpace(s.config.MattermostAPIURL) != "" {
		s.handleMattermostEmployeesSync(w, r)
		return
	}
	employees, err := s.store.List(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	total := 0
	for username := range employees {
		if !strings.HasPrefix(username, "_") {
			total++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"added":   0,
		"updated": 0,
		"removed": 0,
		"total":   total,
		"dry_run": r.URL.Query().Get("dry") == "1",
		"source":  "go-people-local-store",
		"message": "Mattermost credentials not configured; returned local employee snapshot",
		"log":     []string{},
	})
}

func (s *Service) handleMattermostEmployeesSync(w http.ResponseWriter, r *http.Request) {
	dryRun := r.URL.Query().Get("dry") == "1" || r.URL.Query().Get("dry_run") == "1"
	users, err := s.fetchMattermostUsers(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	added := 0
	updated := 0
	preservedInactive := 0
	logs := make([]string, 0, len(users))
	for _, user := range users {
		username := normalizeUsername(stringFromAny(user["username"]))
		if username == "" || stringFromAny(user["delete_at"]) != "0" && stringFromAny(user["delete_at"]) != "" {
			continue
		}
		existing, found, err := s.store.GetForRoster(r.Context(), username)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}

		mmName := firstString(strings.TrimSpace(strings.Join([]string{stringFromAny(user["first_name"]), stringFromAny(user["last_name"])}, " ")), stringFromAny(user["nickname"]))
		patch := EmployeeRecord{
			"username":     username,
			"mm_username":  username,
			"mm_user_id":   stringFromAny(user["id"]),
			"email":        stringFromAny(user["email"]),
			"display_name": firstString(existing.stringValue("display_name"), mmName, username),
		}
		if !found {
			patch["active"] = true
		} else if !existing.boolValueDefault("active", true) {

			patch["active"] = false
			preservedInactive++
		} else {
			patch["active"] = true
		}
		if dryRun {
			if found {
				updated++
			} else {
				added++
			}
			continue
		}
		if found {
			record, _, err := s.store.Update(r.Context(), username, patch)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			updated++
			if !record.boolValueDefault("active", true) {
				deactivated, warning := s.deactivateMattermostUser(r.Context(), record)
				entry := "preserved inactive @" + username
				if deactivated {
					entry += " and deactivated MM"
				}
				if warning != "" {
					entry += ": " + warning
				}
				logs = append(logs, entry)
			} else {
				logs = append(logs, "updated @"+username)
			}
		} else {
			if _, err := s.store.Create(r.Context(), username, patch); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			added++
			logs = append(logs, "added @"+username)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"added":              added,
		"updated":            updated,
		"preserved_inactive": preservedInactive,
		"removed":            0,
		"total":              len(users),
		"dry_run":            dryRun,
		"source":             "mattermost",
		"log":                logs,
	})
}

func (s *Service) fetchMattermostUsers(ctx context.Context) ([]map[string]any, error) {
	base := normalizePeopleMattermostAPIURL(s.config.MattermostAPIURL)
	if base == "" {
		return nil, fmt.Errorf("JCLAW_MM_API_URL 未配置")
	}
	token := strings.TrimSpace(s.config.MattermostBotToken)
	if token == "" {
		return nil, fmt.Errorf("MATTERMOST_BOT_TOKEN 未配置")
	}
	users := []map[string]any{}
	client := &http.Client{Timeout: 15 * time.Second}
	for page := 0; page < 100; page++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/users?per_page=200&page=%d", base, page), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		body, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		_ = res.Body.Close()
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			return nil, fmt.Errorf("Mattermost users sync failed: HTTP %d %s", res.StatusCode, strings.TrimSpace(string(body)))
		}
		var pageUsers []map[string]any
		if err := json.Unmarshal(body, &pageUsers); err != nil {
			return nil, err
		}
		if len(pageUsers) == 0 {
			break
		}
		users = append(users, pageUsers...)
		if len(pageUsers) < 200 {
			break
		}
	}
	return users, nil
}

func normalizePeopleMattermostAPIURL(value string) string {
	value = strings.TrimRight(strings.TrimSpace(value), "/")
	if value == "" {
		return ""
	}
	if strings.HasSuffix(value, "/api/v4") {
		return value
	}
	return value + "/api/v4"
}

func (s *Service) handleAdminResetMMPassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var body map[string]any
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body)
	username := normalizeUsername(stringFromAny(body["username"]))
	password := firstString(stringFromAny(body["new_password"]), stringFromAny(body["password"]))
	if username == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "username required"})
		return
	}
	if len(password) < 8 || len(password) > 72 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "password must be 8-72 chars"})
		return
	}
	if _, ok := s.signedSessionIdentity(w, r); !ok {
		return
	}

	if err := s.resetMattermostPassword(r.Context(), username, password); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "username": username, "error": err.Error()})
		return
	}
	if _, found, err := s.store.Update(r.Context(), username, s.mattermostPasswordResetPatch(password)); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "username": username, "error": err.Error()})
		return
	} else if !found {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": username, "employee_updated": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": username, "employee_updated": true})
}

func (s *Service) handleMeResetMMPassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if !hasTrustedPeopleIdentity(r, s.config.SessionSecret) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return
	}
	var body map[string]any
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body)
	password := firstString(stringFromAny(body["new_password"]), stringFromAny(body["password"]))
	if len(password) < 8 || len(password) > 72 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "password must be 8-72 chars"})
		return
	}
	if err := s.resetMattermostPassword(r.Context(), identity.Username, password); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "username": identity.Username, "error": err.Error()})
		return
	}
	_, _, err := s.store.Update(r.Context(), identity.Username, s.mattermostPasswordResetPatch(password))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "username": identity.Username, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": identity.Username})
}

func (s *Service) resetMattermostPassword(ctx context.Context, username string, password string) error {
	username = normalizeUsername(username)
	if username == "" {
		return fmt.Errorf("username required")
	}
	if !validMattermostUsername(username) {
		return fmt.Errorf("username 只能 a-z 0-9 . _ -")
	}
	return s.resetMattermostPasswordViaAPI(ctx, username, password)
}

func (s *Service) resetMattermostPasswordViaAPI(ctx context.Context, username string, password string) error {
	base := normalizePeopleMattermostAPIURL(s.config.MattermostAPIURL)
	token := s.mattermostAdminToken()
	if base == "" || token == "" {
		return fmt.Errorf("Mattermost password reset requires JCLAW_MM_API_URL and JCLAW_PEOPLE_MATTERMOST_ADMIN_TOKEN (system_admin token)")
	}
	client := &http.Client{Timeout: 15 * time.Second}
	userURL := base + "/users/username/" + url.PathEscape(username)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, userURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	_ = res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("Mattermost user lookup failed: HTTP %d %s", res.StatusCode, strings.TrimSpace(string(body)))
	}
	var user struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &user); err != nil {
		return err
	}
	user.ID = strings.TrimSpace(user.ID)
	if user.ID == "" {
		return fmt.Errorf("Mattermost user lookup returned empty id for %s", username)
	}

	payload, err := json.Marshal(map[string]string{
		"new_password": password,
	})
	if err != nil {
		return err
	}
	passwordURL := base + "/users/" + url.PathEscape(user.ID) + "/password"
	req, err = http.NewRequestWithContext(ctx, http.MethodPut, passwordURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err = client.Do(req)
	if err != nil {
		return err
	}
	body, _ = io.ReadAll(io.LimitReader(res.Body, 1<<20))
	_ = res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("Mattermost password reset failed: HTTP %d %s", res.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func (s *Service) mattermostPasswordResetPatch(password string) EmployeeRecord {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	patch := EmployeeRecord{
		"mm_password_reset_at":   now,
		"session_invalidated_at": now,
	}
	if encrypted, err := s.encryptVaultValue(password); err == nil && strings.TrimSpace(encrypted) != "" {
		patch["mm_password_enc"] = encrypted
	}
	return patch
}

func validMattermostUsername(username string) bool {
	if username == "" {
		return false
	}
	for _, r := range username {
		if r >= 'a' && r <= 'z' {
			continue
		}
		if r >= '0' && r <= '9' {
			continue
		}
		if r == '.' || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func hasTrustedPeopleIdentity(r *http.Request, sessionSecret string) bool {
	if identity, ok := requestauth.FromRequest(requestauth.SanitizedRequest(r, sessionSecret), sessionSecret); ok && strings.TrimSpace(identity.Username) != "" {
		return true
	}
	if strings.TrimSpace(sessionSecret) == "" {
		for _, header := range []string{"X-JClaw-Username", "X-User-Username", "X-Username"} {
			if strings.TrimSpace(r.Header.Get(header)) != "" {
				return true
			}
		}
	}
	if strings.TrimSpace(sessionSecret) == "" {
		return false
	}
	_, err := r.Cookie(requestauth.SessionCookieName)
	return err == nil
}
