package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

const defaultReadyCheckTimeout = 3 * time.Second

type RuntimeConfigError struct {
	Failures []string
}

func (e *RuntimeConfigError) Error() string {
	if e == nil || len(e.Failures) == 0 {
		return "auth runtime config invalid"
	}
	return "auth runtime config invalid: " + strings.Join(e.Failures, ", ")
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
	var failures []string
	if strings.TrimSpace(c.SessionSecret) == "" {
		failures = append(failures, "session_secret_required")
	}
	if strings.TrimSpace(c.MattermostAPIURL) == "" {
		failures = append(failures, "mattermost_api_url_required")
	}
	if strings.TrimSpace(c.DatabaseURL) == "" {
		failures = append(failures, "database_url_required")
	}
	if strings.TrimSpace(c.EmployeesFile) != "" {
		if err := validateReadableRegularFile(c.EmployeesFile); err != nil {
			failures = append(failures, "employees_file_unreadable")
		}
	}
	failures = append(failures, c.vaultConfigFailures()...)
	return failures
}

func (c Config) vaultConfigFailures() []string {
	key := strings.TrimSpace(c.VaultKey)
	if key != "" {
		decoded, err := base64.StdEncoding.DecodeString(key)
		if err != nil || len(decoded) != vaultKeyBytes {
			return []string{"vault_key_invalid"}
		}
		return nil
	}
	keyFile := strings.TrimSpace(c.VaultKeyFile)
	if keyFile == "" {
		return []string{"vault_key_required"}
	}
	keyBytes, err := os.ReadFile(keyFile)
	if err != nil {
		return []string{"vault_key_file_unreadable"}
	}
	if len(keyBytes) != vaultKeyBytes {
		return []string{"vault_key_file_wrong_size"}
	}
	return nil
}

func (s *Service) ReadinessFailures() []string {
	if s == nil {
		return []string{"service_uninitialized"}
	}
	failures := append([]string{}, s.config.RuntimeConfigFailures()...)
	if isStrictRuntimeEnvironment(s.config.Environment) {
		if s.session == nil {
			failures = append(failures, "session_manager_uninitialized")
		}
		if s.vault == nil {
			failures = append(failures, "vault_uninitialized")
		}
		if strings.TrimSpace(s.config.DatabaseURL) != "" && s.db == nil {
			failures = append(failures, "database_uninitialized")
		}
		if s.identity == nil {
			failures = append(failures, "identity_repository_uninitialized")
		}
		if s.mattermost == nil {
			failures = append(failures, "mattermost_client_uninitialized")
		}
	}
	return dedupeStrings(failures)
}

func CheckReady(ctx context.Context, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, defaultReadyCheckTimeout)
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
		addr = ":3463"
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

func validateReadableRegularFile(path string) error {
	stat, err := os.Stat(path)
	if err != nil {
		return err
	}
	if stat.IsDir() {
		return errors.New("path is a directory")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	return file.Close()
}

func dedupeStrings(values []string) []string {
	if len(values) < 2 {
		return values
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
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
