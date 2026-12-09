package chat

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const defaultChatReadyCheckTimeout = 3 * time.Second

type RuntimeConfigError struct {
	Failures []string
}

func (e *RuntimeConfigError) Error() string {
	if e == nil || len(e.Failures) == 0 {
		return "chat runtime config invalid"
	}
	return "chat runtime config invalid: " + strings.Join(e.Failures, ", ")
}

func (c Config) ValidateRuntimeConfig() error {
	failures := c.RuntimeConfigFailures()
	if len(failures) == 0 {
		return nil
	}
	return &RuntimeConfigError{Failures: failures}
}

func (c Config) RuntimeConfigFailures() []string {
	failures := []string{}
	if c.MattermostEvents && (strings.TrimSpace(c.MattermostBotToken) == "" || strings.TrimSpace(c.MattermostBotUserID) == "") {
		failures = append(failures, "mattermost_events_bot_credentials_required")
	}
	if !isStrictRuntimeEnvironment(c.Environment) {
		return uniqueStrings(failures)
	}
	if strings.TrimSpace(c.SessionSecret) == "" {
		failures = append(failures, "session_secret_required")
	}
	if strings.TrimSpace(c.DatabaseURL) == "" {
		failures = append(failures, "database_url_required")
	}
	if strings.TrimSpace(c.MattermostAPIURL) == "" {
		failures = append(failures, "mattermost_api_url_required")
	} else if !isHTTPURL(c.MattermostAPIURL) {
		failures = append(failures, "mattermost_api_url_invalid")
	}
	if strings.TrimSpace(c.MattermostBotToken) == "" {
		failures = append(failures, "mattermost_bot_token_required")
	}
	if strings.TrimSpace(c.MattermostBotUserID) == "" {
		failures = append(failures, "mattermost_bot_user_id_required")
	}
	if strings.TrimSpace(c.MattermostTeamID) == "" {
		failures = append(failures, "mattermost_team_id_required")
	}
	if strings.TrimSpace(c.FileServiceURL) == "" || !isHTTPURL(c.FileServiceURL) {
		failures = append(failures, "file_service_url_invalid")
	}
	if strings.TrimSpace(c.FileServiceToken) == "" {
		failures = append(failures, "file_service_token_required")
	}
	failures = append(failures, c.vaultKeyConfigFailures()...)
	if strings.TrimSpace(c.AIBaseURL) == "" || !isHTTPURL(c.AIBaseURL) {
		failures = append(failures, "ai_base_url_invalid")
	}
	if strings.TrimSpace(c.AIModel) == "" {
		failures = append(failures, "ai_model_required")
	}
	if strings.TrimSpace(c.WorkerURL) == "" {
		failures = append(failures, "worker_url_required")
	} else if !isHTTPURL(c.WorkerURL) {
		failures = append(failures, "worker_url_invalid")
	}
	return uniqueStrings(failures)
}

func (c Config) vaultKeyConfigFailures() []string {
	if raw := strings.TrimSpace(c.VaultKey); raw != "" {
		if key, err := base64.StdEncoding.DecodeString(raw); err == nil && len(key) == 32 {
			return nil
		}
	}
	keyFile := strings.TrimSpace(c.VaultKeyFile)
	if keyFile == "" {
		return []string{"vault_key_required"}
	}
	key, err := os.ReadFile(keyFile)
	if err != nil {
		return []string{"vault_key_file_unreadable"}
	}
	if len(key) != 32 {
		return []string{"vault_key_file_invalid"}
	}
	return nil
}

func (s *Service) ReadinessFailures() []string {
	if s == nil {
		return []string{"service_uninitialized"}
	}
	failures := append([]string{}, s.config.RuntimeConfigFailures()...)
	if isStrictRuntimeEnvironment(s.config.Environment) {
		if s.db == nil {
			failures = append(failures, "database_uninitialized")
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), defaultChatReadyCheckTimeout)
			if err := s.db.PingContext(ctx); err != nil {
				failures = append(failures, "database_ping_failed")
			}
			cancel()
		}
		if s.store == nil {
			failures = append(failures, "chat_store_uninitialized")
		}
		if s.people == nil {
			failures = append(failures, "contact_directory_uninitialized")
		}
		if s.hub == nil {
			failures = append(failures, "websocket_hub_uninitialized")
		}
		if s.config.MattermostEvents && (s.mattermostEvents == nil || !s.mattermostEvents.connected.Load()) {
			failures = append(failures, "mattermost_event_stream_disconnected")
		}
	}
	return uniqueStrings(failures)
}

func (s *Service) handleReady(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	failures := s.ReadinessFailures()
	status := http.StatusOK
	if len(failures) > 0 {
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, map[string]any{
		"ok":          len(failures) == 0,
		"service":     "jclaw-chat",
		"mode":        "go-chat-owned",
		"environment": normalizeRuntimeEnvironment(s.config.Environment),
		"failures":    failures,
	})
}

func CheckReady(ctx context.Context, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, defaultChatReadyCheckTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ReadyURLFromAddr(addr), nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		if len(body) > 0 {
			return fmt.Errorf("ready check failed: status=%d body=%s", res.StatusCode, strings.TrimSpace(string(body)))
		}
		return fmt.Errorf("ready check failed: status=%d", res.StatusCode)
	}
	return nil
}

func ReadyURLFromAddr(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		addr = ":3464"
	}
	if strings.HasPrefix(addr, "http://") || strings.HasPrefix(addr, "https://") {
		return strings.TrimRight(addr, "/") + "/readyz"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		if strings.HasPrefix(addr, ":") {
			port = strings.TrimPrefix(addr, ":")
		} else {
			return "http://" + strings.TrimRight(addr, "/") + "/readyz"
		}
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/readyz"
}

func isStrictRuntimeEnvironment(value string) bool {
	switch normalizeRuntimeEnvironment(value) {
	case "prod", "production", "staging":
		return true
	default:
		return false
	}
}

func normalizeRuntimeEnvironment(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return "dev"
	}
	return value
}

func isHTTPURL(value string) bool {
	parsed, err := url.Parse(strings.TrimSpace(value))
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

func uniqueStrings(values []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}
