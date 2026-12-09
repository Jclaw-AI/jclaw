package main

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/registry"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/server"
)

const defaultCoreReadyCheckTimeout = 3 * time.Second

type RuntimeConfig struct {
	Environment         string
	Addr                string
	DataDir             string
	RegistryStoreMode   string
	FrontendDir         string
	FrontendBasePath    string
	VueFrontendDir      string
	VueFrontendBasePath string
	LegacyRoutesConfig  string
	AppsConfig          string
	SessionSecret       string
	SessionTTL          time.Duration
	DatabaseDriver      string
	DatabaseURL         string

	AppRegisterPorts string
}

type RuntimeConfigError struct {
	Failures []string
}

func (e *RuntimeConfigError) Error() string {
	if e == nil || len(e.Failures) == 0 {
		return "core runtime config invalid"
	}
	return "core runtime config invalid: " + strings.Join(e.Failures, ", ")
}

func ConfigFromEnv() RuntimeConfig {
	return RuntimeConfig{
		Environment:         firstNonEmpty(firstEnv("JCLAW_ENV", "APP_ENV", "ENVIRONMENT"), "development"),
		Addr:                env("JCLAW_CORE_ADDR", ":4100"),
		DataDir:             env("JCLAW_CORE_DATA_DIR", "data"),
		RegistryStoreMode:   env("JCLAW_CORE_REGISTRY_STORE", "file"),
		FrontendDir:         resolveFrontendDir(),
		FrontendBasePath:    env("JCLAW_CORE_FRONTEND_BASE_PATH", ""),
		VueFrontendDir:      strings.TrimSpace(env("JCLAW_CORE_VUE_FRONTEND_DIR", "")),
		VueFrontendBasePath: env("JCLAW_CORE_VUE_FRONTEND_BASE_PATH", "/vue-next"),
		LegacyRoutesConfig:  resolveExistingOptionalFile("JCLAW_CORE_LEGACY_ROUTES_CONFIG", filepath.Join("config", "cutover-routes.json")),
		AppsConfig:          resolveExistingOptionalFile("JCLAW_CORE_APPS_CONFIG", filepath.Join("config", "apps.json")),
		SessionSecret:       firstEnv("JCLAW_CORE_SESSION_SECRET", "JCLAW_AUTH_SESSION_SECRET", "DASHBOARD_SESSION_SECRET"),
		SessionTTL:          sessionTTLFromEnv(),
		DatabaseDriver:      firstNonEmpty(firstEnv("JCLAW_DATABASE_DRIVER"), "pgx"),
		DatabaseURL:         firstEnv("JCLAW_DATABASE_URL", "DATABASE_URL"),
		AppRegisterPorts:    env(server.AppRegisterPortsEnv, server.DefaultAppRegisterPorts),
	}
}

func sessionTTLFromEnv() time.Duration {
	raw := firstEnv("JCLAW_CORE_SESSION_TTL_HOURS", "JCLAW_AUTH_SESSION_TTL_HOURS", "DASHBOARD_SESSION_TTL_HOURS")
	if strings.TrimSpace(raw) == "" {
		return 12 * time.Hour
	}
	hours, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || hours <= 0 {
		return 12 * time.Hour
	}
	return time.Duration(hours) * time.Hour
}

func (c RuntimeConfig) ValidateRuntimeConfig() error {
	failures := c.RuntimeConfigFailures()
	if len(failures) == 0 {
		return nil
	}
	return &RuntimeConfigError{Failures: failures}
}

func (c RuntimeConfig) RuntimeConfigFailures() []string {
	if !isStrictRuntimeEnvironment(c.Environment) {
		return nil
	}
	failures := []string{}
	if strings.TrimSpace(c.Addr) == "" || ReadyURLFromAddr(c.Addr) == "" {
		failures = append(failures, "core_addr_invalid")
	}
	mode := normalizeRegistryStoreMode(c.RegistryStoreMode)
	switch mode {
	case "postgres", "database", "sql":
		if strings.TrimSpace(c.DatabaseURL) == "" {
			failures = append(failures, "database_url_required")
		} else if !isDatabaseURL(c.DatabaseURL) {
			failures = append(failures, "database_url_invalid")
		}
		if strings.TrimSpace(c.SessionSecret) == "" {
			failures = append(failures, "session_secret_required")
		}
	case "", "file", "json":
		if strings.TrimSpace(c.DataDir) == "" {
			failures = append(failures, "data_dir_required")
		} else if err := validateWritableDirectory(c.DataDir); err != nil {
			failures = append(failures, "data_dir_unwritable")
		}
	default:
		failures = append(failures, "registry_store_mode_invalid")
	}
	if strings.TrimSpace(c.FrontendDir) != "" && validateReadableDirectory(c.FrontendDir) != nil {
		failures = append(failures, "frontend_dir_unreadable")
	}
	if strings.TrimSpace(c.VueFrontendDir) == "" {
		failures = append(failures, "vue_frontend_dir_required")
	} else if err := validateReadableDirectory(c.VueFrontendDir); err != nil {
		failures = append(failures, "vue_frontend_dir_unreadable")
	}
	if strings.TrimSpace(c.LegacyRoutesConfig) != "" {
		if err := validateReadableFile(c.LegacyRoutesConfig); err != nil {
			failures = append(failures, "legacy_routes_config_unreadable")
		}
	}
	if strings.TrimSpace(c.AppsConfig) != "" {
		if err := validateReadableFile(c.AppsConfig); err != nil {
			failures = append(failures, "apps_config_unreadable")
		}
	}
	return uniqueStrings(failures)
}

type coreReadiness struct {
	config     RuntimeConfig
	store      registry.AppStore
	registryDB *sql.DB
	authzDB    *sql.DB
}

func (r coreReadiness) Failures() []string {
	failures := append([]string{}, r.config.RuntimeConfigFailures()...)
	if isStrictRuntimeEnvironment(r.config.Environment) {
		if r.store == nil {
			failures = append(failures, "registry_store_uninitialized")
		}
		if normalizeRegistryStoreMode(r.config.RegistryStoreMode) == "postgres" ||
			normalizeRegistryStoreMode(r.config.RegistryStoreMode) == "database" ||
			normalizeRegistryStoreMode(r.config.RegistryStoreMode) == "sql" {
			if r.registryDB == nil {
				failures = append(failures, "database_uninitialized")
			} else {
				ctx, cancel := context.WithTimeout(context.Background(), defaultCoreReadyCheckTimeout)
				if err := r.registryDB.PingContext(ctx); err != nil {
					failures = append(failures, "database_ping_failed")
				}
				cancel()
			}
			if strings.TrimSpace(r.config.SessionSecret) != "" {
				if r.authzDB == nil {
					failures = append(failures, "authz_database_uninitialized")
				} else {
					ctx, cancel := context.WithTimeout(context.Background(), defaultCoreReadyCheckTimeout)
					if err := r.authzDB.PingContext(ctx); err != nil {
						failures = append(failures, "authz_database_ping_failed")
					}
					cancel()
				}
			}
		}
	}
	return uniqueStrings(failures)
}

func CheckReady(ctx context.Context, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, defaultCoreReadyCheckTimeout)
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
		addr = ":4100"
	}
	if strings.HasPrefix(addr, "http://") || strings.HasPrefix(addr, "https://") {
		return strings.TrimRight(addr, "/") + "/readyz"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		if strings.HasPrefix(addr, ":") {
			port = strings.TrimPrefix(addr, ":")
		} else {
			if strings.Contains(addr, "://") {
				return ""
			}
			return "http://" + strings.TrimRight(addr, "/") + "/readyz"
		}
	}
	if port == "" {
		return ""
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/readyz"
}

func resolveExistingOptionalFile(envKey string, fallback string) string {
	if value := strings.TrimSpace(env(envKey, "")); value != "" {
		return value
	}
	if fallback == "" {
		return ""
	}
	if _, err := os.Stat(fallback); err == nil {
		return fallback
	}
	return ""
}

func normalizeRegistryStoreMode(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return "file"
	}
	return value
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

func isDatabaseURL(value string) bool {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Scheme == "" {
		return false
	}
	switch parsed.Scheme {
	case "postgres", "postgresql":
		return parsed.Host != ""
	default:
		return false
	}
}

func validateReadableDirectory(path string) error {
	info, err := os.Stat(strings.TrimSpace(path))
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", path)
	}
	return nil
}

func validateReadableFile(path string) error {
	info, err := os.Stat(strings.TrimSpace(path))
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s is a directory", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	return file.Close()
}

func validateWritableDirectory(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("path required")
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return err
	}
	probe, err := os.CreateTemp(path, ".jclaw-core-ready-*")
	if err != nil {
		return err
	}
	name := probe.Name()
	closeErr := probe.Close()
	removeErr := os.Remove(name)
	if closeErr != nil {
		return closeErr
	}
	return removeErr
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

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
