package admin

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const defaultAdminReadyCheckTimeout = 3 * time.Second

type RuntimeConfigError struct {
	Failures []string
}

func (e *RuntimeConfigError) Error() string {
	if e == nil || len(e.Failures) == 0 {
		return "admin runtime config invalid"
	}
	return "admin runtime config invalid: " + strings.Join(e.Failures, ", ")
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
	if strings.TrimSpace(c.Addr) == "" {
		failures = append(failures, "addr_required")
	}
	if strings.TrimSpace(c.SessionSecret) == "" {
		failures = append(failures, "session_secret_required")
	}
	if strings.TrimSpace(c.DatabaseURL) == "" {
		failures = append(failures, "database_url_required")
	} else if !isDatabaseURL(c.DatabaseURL) {
		failures = append(failures, "database_url_invalid")
	}
	if strings.TrimSpace(c.LogsDir) == "" {
		failures = append(failures, "logs_dir_required")
	} else if err := validateReadableDirectory(c.LogsDir); err != nil {
		failures = append(failures, "logs_dir_unreadable")
	}
	return uniqueStrings(failures)
}

func (s *Service) ReadinessFailures() []string {
	if s == nil {
		return []string{"service_uninitialized"}
	}
	failures := append([]string{}, s.config.RuntimeConfigFailures()...)
	if isStrictRuntimeEnvironment(s.config.Environment) {
		if s.store == nil {
			failures = append(failures, "admin_store_uninitialized")
		}
		if s.db == nil {
			failures = append(failures, "database_uninitialized")
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), defaultAdminReadyCheckTimeout)
			if err := s.db.PingContext(ctx); err != nil {
				failures = append(failures, "database_ping_failed")
			}
			cancel()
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
		"service":     "jclaw-admin",
		"environment": normalizeRuntimeEnvironment(s.config.Environment),
		"storage":     s.storageMode(),
		"failures":    failures,
	})
}

func (s *Service) storageMode() string {
	if s != nil && s.db != nil {
		return "database"
	}
	return "file"
}

func CheckReady(ctx context.Context, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, defaultAdminReadyCheckTimeout)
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
		addr = ":3467"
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
	return strings.ToLower(strings.TrimSpace(value))
}

func isDatabaseURL(value string) bool {
	u, err := url.Parse(strings.TrimSpace(value))
	return err == nil && u.Scheme != "" && u.Host != ""
}

func validateReadableDirectory(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", path)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	_ = entries
	return nil
}
