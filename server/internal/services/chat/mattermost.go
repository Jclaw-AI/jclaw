package chat

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (s *Service) handleChannelBindings(w http.ResponseWriter, r *http.Request) {
	settings, err := s.loadChatSettings()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	channels := map[string]any{}
	if raw, ok := settings["channels"].(map[string]any); ok {
		for key, value := range raw {
			channels[key] = value
		}
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{"bindings": channels, "channels": channels})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	for _, key := range []string{"digest", "projects", "chat"} {
		if value, exists := body[key]; exists {
			channels[key] = strings.TrimSpace(fmt.Sprint(value))
		}
	}
	settings["channels"] = channels
	if err := s.saveChatSettings(settings); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "channels": channels})
}

func (s *Service) handleChannelCreate(w http.ResponseWriter, r *http.Request) {
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(stringFrom(body, "name"))
	displayName := strings.TrimSpace(stringFrom(body, "display_name"))
	if name == "" || displayName == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "name and display_name required"})
		return
	}

	identity, _ := s.sessionIdentity(r)
	teamID, err := s.channelCreateTeam(r.Context(), identity, stringFrom(body, "company_id"))
	if err != nil {
		if errors.Is(err, errCrossCompany) {
			writeCrossCompany(w, "只能在本公司建频道")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	var channel map[string]any
	err = s.mattermostJSON(r, http.MethodPost, "/channels", map[string]any{
		"team_id":      teamID,
		"name":         name,
		"display_name": displayName,
		"type":         firstString(stringFrom(body, "type"), "O"),
		"purpose":      stringFrom(body, "purpose"),
	}, &channel)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "channel": channel})
}

func (s *Service) handleChannelRename(w http.ResponseWriter, r *http.Request, channelID string) {
	channelID = strings.TrimSpace(channelID)
	if channelID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "channel id required"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	displayName := strings.TrimSpace(stringFrom(body, "display_name"))
	if displayName == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "display_name required"})
		return
	}

	storeErr := s.store.RenameChannel(r.Context(), channelID, displayName)
	payload := map[string]any{"display_name": displayName}
	if purpose := stringFrom(body, "purpose"); purpose != "" {
		payload["purpose"] = purpose
	}
	var channel map[string]any
	mmErr := s.mattermostJSON(r, http.MethodPut, "/channels/"+url.PathEscape(channelID)+"/patch", payload, &channel)
	if storeErr != nil && mmErr != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": storeErr.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": channelID, "display_name": displayName})
}

func (s *Service) mattermostJSON(r *http.Request, method string, apiPath string, payload any, out any) error {
	token := strings.TrimSpace(s.config.MattermostBotToken)
	if token == "" {
		return fmt.Errorf("MATTERMOST_BOT_TOKEN 未配置")
	}
	apiBase := normalizeChatMattermostAPIURL(s.config.MattermostAPIURL)
	if apiBase == "" {
		return fmt.Errorf("JCLAW_MM_API_URL 未配置")
	}
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(r.Context(), method, apiBase+apiPath, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := (&http.Client{Timeout: 12 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	resBody, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		msg := strings.TrimSpace(string(resBody))
		if msg == "" {
			msg = http.StatusText(res.StatusCode)
		}
		return fmt.Errorf("MM %d: %s", res.StatusCode, msg)
	}
	if out == nil || len(resBody) == 0 {
		return nil
	}
	return json.Unmarshal(resBody, out)
}

func (s *Service) loadChatSettings() (map[string]any, error) {
	if s.db != nil {
		var body string
		err := s.db.QueryRowContext(context.Background(), `SELECT value::text FROM settings WHERE key = 'channels'`).Scan(&body)
		if err == nil {
			channels := map[string]any{}
			if err := json.Unmarshal([]byte(body), &channels); err != nil {
				return nil, err
			}
			return map[string]any{"channels": channels}, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		return map[string]any{"channels": map[string]any{}}, nil
	}
	body, err := os.ReadFile(s.config.SettingsFile)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	var settings map[string]any
	if err := json.Unmarshal(body, &settings); err != nil {
		return nil, err
	}
	if settings == nil {
		settings = map[string]any{}
	}
	return settings, nil
}

func (s *Service) saveChatSettings(settings map[string]any) error {
	if s.db != nil {
		channels := map[string]any{}
		if raw, ok := settings["channels"].(map[string]any); ok {
			for key, value := range raw {
				channels[key] = value
			}
		}
		body, _ := json.Marshal(channels)
		_, err := s.db.ExecContext(context.Background(), `
INSERT INTO settings (key, value, updated_at)
VALUES ('channels', $1::jsonb, now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, string(body))
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.config.SettingsFile), 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return os.WriteFile(s.config.SettingsFile, body, 0o600)
}

func normalizeChatMattermostAPIURL(value string) string {
	value = strings.TrimRight(strings.TrimSpace(value), "/")
	if value == "" {
		return ""
	}
	if strings.HasSuffix(value, "/api/v4") {
		return value
	}
	return value + "/api/v4"
}
