package call

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultCallReadyCheckTimeout       = 3 * time.Second
	mattermostBotReadyCheckTimeout     = 2 * time.Second
	mattermostBotReadyResponseMaxBytes = 64 << 10
)

type RuntimeConfigError struct {
	Failures []string
}

func (e *RuntimeConfigError) Error() string {
	if e == nil || len(e.Failures) == 0 {
		return "call runtime config invalid"
	}
	return "call runtime config invalid: " + strings.Join(e.Failures, ", ")
}

func (c Config) ValidateRuntimeConfig() error {
	failures := c.RuntimeConfigFailures()
	if len(failures) == 0 {
		return nil
	}
	return &RuntimeConfigError{Failures: failures}
}

func (c Config) RuntimeConfigFailures() []string {
	if !isStrictRuntimeEnvironment(c.Environment) {
		return nil
	}
	failures := []string{}
	if strings.TrimSpace(c.SessionSecret) == "" {
		failures = append(failures, "session_secret_required")
	}
	if strings.TrimSpace(c.CallsBridgeToken) == "" {
		failures = append(failures, "calls_bridge_token_required")
	}
	if strings.TrimSpace(c.DatabaseURL) == "" {
		failures = append(failures, "database_url_required")
	}
	if strings.TrimSpace(c.LiveKitAPIURL) == "" || !isHTTPURL(c.LiveKitAPIURL) {
		failures = append(failures, "livekit_api_url_invalid")
	}
	if strings.TrimSpace(c.LiveKitAPIKey) == "" {
		failures = append(failures, "livekit_api_key_required")
	}
	if strings.TrimSpace(c.LiveKitAPISecret) == "" {
		failures = append(failures, "livekit_api_secret_required")
	}
	if strings.TrimSpace(c.LiveKitSignalURL) == "" || !isWebSocketURL(c.LiveKitSignalURL) {
		failures = append(failures, "livekit_signal_url_invalid")
	}
	if strings.TrimSpace(c.LiveKitRecordingsDir) == "" {
		failures = append(failures, "livekit_recordings_dir_required")
	} else if err := validateWritableDirectory(c.LiveKitRecordingsDir); err != nil {
		failures = append(failures, "livekit_recordings_dir_unwritable")
	}

	if strings.TrimSpace(c.DatabaseURL) == "" {
		if strings.TrimSpace(c.CallsRecordingStateFile) == "" {
			failures = append(failures, "call_recording_state_file_required")
		} else if err := validateWritableParent(c.CallsRecordingStateFile); err != nil {
			failures = append(failures, "call_recording_state_file_unwritable")
		}
	}
	if strings.TrimSpace(c.FileServiceURL) == "" || !isHTTPURL(c.FileServiceURL) {
		failures = append(failures, "file_service_url_invalid")
	}
	if strings.TrimSpace(c.FileServiceToken) == "" {
		failures = append(failures, "file_service_token_required")
	}
	if strings.TrimSpace(c.WorkerURL) == "" {
		failures = append(failures, "worker_url_required")
	} else if !isHTTPURL(c.WorkerURL) {
		failures = append(failures, "worker_url_invalid")
	}
	if strings.TrimSpace(c.PushDispatchToken) == "" {
		failures = append(failures, "push_dispatch_token_required")
	}
	if strings.TrimSpace(c.EventsURL) == "" || !isHTTPURL(c.EventsURL) {
		failures = append(failures, "activity_url_invalid")
	}
	if strings.TrimSpace(c.InternalEventToken) == "" {
		failures = append(failures, "internal_event_token_required")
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
	failures = append(failures, c.vaultKeyConfigFailures()...)
	if base := strings.TrimSpace(c.LiveKitEgressTemplateBaseURL); base != "" && !isHTTPURL(base) {
		failures = append(failures, "livekit_egress_template_base_url_invalid")
	}
	failures = append(failures, c.asrConfigFailures()...)
	return uniqueStrings(failures)
}

func (c Config) asrConfigFailures() []string {
	failures := []string{}
	if base := strings.TrimSpace(c.ASRBaseURL); base != "" && !isHTTPURL(base) {
		failures = append(failures, "asr_base_url_invalid")
	}
	if base := strings.TrimSpace(c.PublicBaseURL); base != "" && !isHTTPURL(base) {
		failures = append(failures, "public_base_url_invalid")
	}
	return failures
}

func (c Config) vaultKeyConfigFailures() []string {
	if raw := strings.TrimSpace(c.VaultKey); raw != "" {
		if key, err := base64.StdEncoding.DecodeString(raw); err == nil && len(key) == 32 {
			return nil
		}
		return []string{"vault_key_invalid"}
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
			ctx, cancel := context.WithTimeout(context.Background(), defaultCallReadyCheckTimeout)
			if err := s.db.PingContext(ctx); err != nil {
				failures = append(failures, "database_ping_failed")
			}
			cancel()
		}
		if s.store == nil {
			failures = append(failures, "call_store_uninitialized")
		}
		if s.realtime == nil {
			failures = append(failures, "realtime_hub_uninitialized")
		}
		if failure := s.mattermostBotReadinessFailure(); failure != "" {
			failures = append(failures, failure)
		}
	}
	return uniqueStrings(failures)
}

func (s *Service) mattermostBotReadinessFailure() string {
	apiBase := normalizeMattermostAPIURL(s.config.MattermostAPIURL)
	token := strings.TrimSpace(s.config.MattermostBotToken)
	botUserID := strings.TrimSpace(s.config.MattermostBotUserID)
	if apiBase == "" || token == "" || botUserID == "" {
		return ""
	}

	ctx, cancel := context.WithTimeout(context.Background(), mattermostBotReadyCheckTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/users/me", nil)
	if err != nil {
		return "mattermost_bot_probe_failed"
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: mattermostBotReadyCheckTimeout, Transport: s.httpTransport}
	res, err := client.Do(req)
	if err != nil {
		return "mattermost_api_unreachable"
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return "mattermost_bot_token_rejected"
	}
	if res.StatusCode < http.StatusOK || res.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, mattermostBotReadyResponseMaxBytes))
		return "mattermost_bot_probe_failed"
	}
	var currentUser struct {
		ID string `json:"id"`
	}
	decoder := json.NewDecoder(io.LimitReader(res.Body, mattermostBotReadyResponseMaxBytes))
	if err := decoder.Decode(&currentUser); err != nil || strings.TrimSpace(currentUser.ID) == "" {
		return "mattermost_bot_response_invalid"
	}
	if strings.TrimSpace(currentUser.ID) != botUserID {
		return "mattermost_bot_identity_mismatch"
	}
	return ""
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
		"service":     "jclaw-call",
		"mode":        "go-call-owned",
		"environment": normalizeRuntimeEnvironment(s.config.Environment),
		"failures":    failures,
	})
}

func CheckReady(ctx context.Context, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, defaultCallReadyCheckTimeout)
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
		addr = ":3460"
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

func isWebSocketURL(value string) bool {
	parsed, err := url.Parse(strings.TrimSpace(value))
	return err == nil && (parsed.Scheme == "ws" || parsed.Scheme == "wss") && parsed.Host != ""
}

func validateWritableDirectory(path string) error {
	stat, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !stat.IsDir() {
		return errors.New("path is not a directory")
	}
	return validateWritablePath(path)
}

func validateWritableParent(path string) error {
	parent := filepath.Dir(path)
	if parent == "." || parent == "" {
		parent = "."
	}
	return validateWritableDirectory(parent)
}

func validateWritablePath(path string) error {
	probe, err := os.CreateTemp(path, ".jclaw-ready-*")
	if err != nil {
		return err
	}
	name := probe.Name()
	if err := probe.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	return os.Remove(name)
}
