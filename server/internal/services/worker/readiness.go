package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const defaultWorkerReadyCheckTimeout = 3 * time.Second

type RuntimeConfigError struct {
	Failures []string
}

func (e *RuntimeConfigError) Error() string {
	if e == nil || len(e.Failures) == 0 {
		return "worker runtime config invalid"
	}
	return "worker runtime config invalid: " + strings.Join(e.Failures, ", ")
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
	if strings.TrimSpace(c.DatabaseURL) == "" {
		failures = append(failures, "database_url_required")
	}
	if strings.TrimSpace(c.TaskActionSecret) == "" {
		failures = append(failures, "task_action_secret_required")
	}
	if strings.TrimSpace(c.PushDispatchToken) == "" {
		failures = append(failures, "push_dispatch_token_required")
	}
	if strings.TrimSpace(c.MattermostAPIURL) == "" {
		failures = append(failures, "mattermost_api_url_required")
	} else if !isHTTPURL(c.MattermostAPIURL) {
		failures = append(failures, "mattermost_api_url_invalid")
	}
	if strings.TrimSpace(c.MattermostBotToken) == "" {
		failures = append(failures, "mattermost_bot_token_required")
	}
	if strings.TrimSpace(c.ResourceURL) == "" || !isHTTPURL(c.ResourceURL) {
		failures = append(failures, "resource_url_invalid")
	}
	if strings.TrimSpace(c.PeopleURL) == "" || !isHTTPURL(c.PeopleURL) {
		failures = append(failures, "people_url_invalid")
	}
	if c.TaskVoiceEnabled || c.VoiceEscalateEnabled {
		if _, _, ok := parseVoiceQuietWindow(c.VoiceQuietStart, c.VoiceQuietEnd); !ok {
			failures = append(failures, "voice_quiet_hours_invalid")
		}
	}
	failures = append(failures, c.vapidConfigFailures()...)

	if c.apnsConfigured() {
		failures = append(failures, c.apnsConfigFailures()...)
	}
	if strings.TrimSpace(c.FCMServiceJSON) != "" || strings.TrimSpace(c.FCMServiceJSONPath) != "" {
		failures = append(failures, c.fcmConfigFailures()...)
	}
	return uniqueStrings(failures)
}

func (c Config) vapidConfigFailures() []string {
	publicKey := strings.TrimSpace(c.VAPIDPublicKey)
	privateKey := strings.TrimSpace(c.VAPIDPrivateKey)
	if publicKey != "" || privateKey != "" {
		failures := []string{}
		if publicKey == "" {
			failures = append(failures, "vapid_public_key_required")
		}
		if privateKey == "" {
			failures = append(failures, "vapid_private_key_required")
		}
		return failures
	}
	keyFile := strings.TrimSpace(c.VAPIDKeysFile)
	if keyFile == "" {
		return []string{"vapid_keys_file_required"}
	}
	body, err := os.ReadFile(keyFile)
	if os.IsNotExist(err) {

		return nil
	}
	if err != nil {
		return []string{"vapid_keys_file_unreadable"}
	}
	var keys vapidKeyPair
	if err := json.Unmarshal(body, &keys); err != nil {
		return []string{"vapid_keys_file_invalid"}
	}
	if strings.TrimSpace(keys.PublicKey) == "" || strings.TrimSpace(keys.PrivateKey) == "" {
		return []string{"vapid_keys_file_incomplete"}
	}
	return nil
}

func (c Config) apnsConfigFailures() []string {
	failures := []string{}
	if strings.TrimSpace(c.APNSKeyID) == "" {
		failures = append(failures, "apns_key_id_required")
	}
	if strings.TrimSpace(c.APNSTeamID) == "" {
		failures = append(failures, "apns_team_id_required")
	}
	if strings.TrimSpace(c.APNSVoIPTopic) == "" {
		failures = append(failures, "apns_voip_topic_required")
	}
	keyPath := strings.TrimSpace(c.APNSKeyPath)
	if keyPath == "" {
		failures = append(failures, "apns_key_path_required")
		return failures
	}
	body, err := os.ReadFile(keyPath)
	if err != nil {
		return append(failures, "apns_key_unreadable")
	}
	if _, err := parseECDSAPrivateKey(body); err != nil {
		return append(failures, "apns_key_invalid")
	}
	return failures
}

func (c Config) fcmConfigFailures() []string {
	if strings.TrimSpace(c.FCMServiceJSON) == "" && strings.TrimSpace(c.FCMServiceJSONPath) == "" {
		return []string{"fcm_service_account_required"}
	}
	account, err := (&Service{config: c}).fcmServiceAccount()
	if err != nil {
		return []string{"fcm_service_account_invalid"}
	}
	if strings.TrimSpace(c.FCMProjectID) == "" && strings.TrimSpace(account.ProjectID) == "" {
		return []string{"fcm_project_id_required"}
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
			ctx, cancel := context.WithTimeout(context.Background(), defaultWorkerReadyCheckTimeout)
			if err := s.db.PingContext(ctx); err != nil {
				failures = append(failures, "database_ping_failed")
			}
			cancel()
		}
		if s.push == nil {
			failures = append(failures, "push_store_uninitialized")
		}
		if s.tasks == nil {
			failures = append(failures, "task_store_uninitialized")
		}
		if s.remind == nil {
			failures = append(failures, "reminder_store_uninitialized")
		}
		if s.prefs == nil {
			failures = append(failures, "notification_preference_store_uninitialized")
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
		"service":     "jclaw-worker",
		"mode":        "go-worker-owned",
		"environment": normalizeRuntimeEnvironment(s.config.Environment),
		"failures":    failures,
	})
}

func CheckReady(ctx context.Context, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, defaultWorkerReadyCheckTimeout)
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
		addr = ":3461"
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

func (c Config) apnsConfigured() bool {
	return strings.TrimSpace(c.APNSKeyID) != "" || strings.TrimSpace(c.APNSTeamID) != "" ||
		strings.TrimSpace(c.APNSVoIPTopic) != "" || strings.TrimSpace(c.APNSKeyPath) != ""
}
