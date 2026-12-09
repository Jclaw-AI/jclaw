package ai

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const defaultReadyCheckTimeout = 3 * time.Second

type RuntimeConfigError struct {
	Failures []string
}

func (e *RuntimeConfigError) Error() string {
	if e == nil || len(e.Failures) == 0 {
		return "ai runtime config invalid"
	}
	return "ai runtime config invalid: " + strings.Join(e.Failures, ", ")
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

	adapter := New(c)
	defer adapter.Close()
	return runtimeConfigFailures(c, adapter)
}

func runtimeConfigFailures(c Config, adapter *Adapter) []string {
	failures := []string{}
	if strings.TrimSpace(c.Addr) == "" {
		failures = append(failures, "addr_required")
	}
	upstream := adapter.ResolveUpstream()
	if strings.TrimSpace(upstream.Base) == "" {
		failures = append(failures, "upstream_base_required")
	} else if !isHTTPURL(upstream.Base) {
		failures = append(failures, "upstream_base_invalid")
	}
	if strings.TrimSpace(upstream.Key) == "" {
		failures = append(failures, "upstream_key_required")
	}
	if strings.TrimSpace(upstream.Model) == "" {
		failures = append(failures, "default_model_required")
	}
	return uniqueStrings(failures)
}

func (a *Adapter) ReadinessFailures() []string {
	if a == nil {
		return []string{"adapter_uninitialized"}
	}
	if !isStrictRuntimeEnvironment(a.config.Environment) {
		return nil
	}
	return runtimeConfigFailures(a.config, a)
}

func (a *Adapter) handleReady(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	failures := a.ReadinessFailures()
	status := http.StatusOK
	if len(failures) > 0 {
		status = http.StatusServiceUnavailable
	}
	route := a.ResolveRoute()
	upstream := route.Primary
	writeJSON(w, status, map[string]any{
		"ok":                  len(failures) == 0,
		"service":             "jclaw-ai",
		"environment":         normalizeRuntimeEnvironment(a.config.Environment),
		"mode":                upstream.Mode,
		"upstream_source":     upstream.Source,
		"fallback_configured": route.Fallback != nil,
		"request_timeout_ms":  route.Timeout.Milliseconds(),
		"retry_count":         route.RetryCount,
		"failures":            failures,
	})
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
		addr = ":3457"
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
