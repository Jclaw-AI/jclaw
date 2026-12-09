package resource

import (
	"context"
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

const defaultResourceReadyCheckTimeout = 3 * time.Second

type RuntimeConfigError struct {
	Failures []string
}

func (e *RuntimeConfigError) Error() string {
	if e == nil || len(e.Failures) == 0 {
		return "resource runtime config invalid"
	}
	return "resource runtime config invalid: " + strings.Join(e.Failures, ", ")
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
	} else if !isDatabaseURL(c.DatabaseURL) {
		failures = append(failures, "database_url_invalid")
	}
	if strings.TrimSpace(c.FileServiceToken) == "" {
		failures = append(failures, "file_service_token_required")
	}
	if strings.TrimSpace(c.ResourceCredentialKey) == "" {
		failures = append(failures, "resource_credential_key_required")
	} else if _, err := resourceCredentialKeyBytes(c.ResourceCredentialKey); err != nil {
		failures = append(failures, "resource_credential_key_invalid")
	}
	if strings.TrimSpace(c.FileS3Endpoint) == "" || !isHTTPURL(c.FileS3Endpoint) {
		failures = append(failures, "file_s3_endpoint_invalid")
	}
	if strings.TrimSpace(c.FileS3Region) == "" {
		failures = append(failures, "file_s3_region_required")
	}
	if strings.TrimSpace(c.FileS3Bucket) == "" {
		failures = append(failures, "file_s3_bucket_required")
	}
	if strings.TrimSpace(c.FileS3AccessKeyID) == "" {
		failures = append(failures, "file_s3_access_key_id_required")
	}
	if strings.TrimSpace(c.FileS3SecretAccessKey) == "" {
		failures = append(failures, "file_s3_secret_access_key_required")
	}
	if _, ok := validateFileServiceObjectPrefix(c.FileS3ObjectPrefix); !ok {
		failures = append(failures, "file_s3_object_prefix_invalid")
	}
	if provider := strings.TrimSpace(c.FileStorageProvider); provider != "" && !fileServiceStorageProviderPattern.MatchString(provider) {
		failures = append(failures, "file_storage_provider_invalid")
	}
	if strings.TrimSpace(c.LibraryDir) == "" {
		failures = append(failures, "library_dir_required")
	} else if err := validateWritableDirectory(c.LibraryDir); err != nil {
		failures = append(failures, "library_dir_unwritable")
	}
	if strings.TrimSpace(c.FileDatabaseURL) != "" {
		if !isDatabaseURL(c.FileDatabaseURL) {
			failures = append(failures, "file_database_url_invalid")
		}
	} else if strings.TrimSpace(c.FileRecordsFile) == "" {
		failures = append(failures, "file_records_file_required")
	} else if err := validateWritableFileOrParent(c.FileRecordsFile); err != nil {
		failures = append(failures, "file_records_file_unwritable")
	}
	return uniqueStrings(failures)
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
			ctx, cancel := context.WithTimeout(context.Background(), defaultResourceReadyCheckTimeout)
			if err := s.db.PingContext(ctx); err != nil {
				failures = append(failures, "database_ping_failed")
			}
			cancel()
		}
		if s.store == nil {
			failures = append(failures, "resource_store_uninitialized")
		}
		if s.docs == nil {
			failures = append(failures, "system_doc_store_uninitialized")
		}
		if s.files == nil {
			failures = append(failures, "file_service_store_uninitialized")
		}
		if s.signer == nil {
			failures = append(failures, "file_service_signer_uninitialized")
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
		"service":     "jclaw-resource",
		"mode":        "go-resource-owned",
		"environment": normalizeRuntimeEnvironment(s.config.Environment),
		"failures":    failures,
	})
}

func CheckReady(ctx context.Context, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, defaultResourceReadyCheckTimeout)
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
		addr = ":3462"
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

func validateWritableDirectory(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("path required")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", path)
	}
	return validateWritableParent(filepath.Join(path, ".jclaw-resource-ready-check"))
}

func validateWritableFileOrParent(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("path required")
	}
	if info, err := os.Stat(path); err == nil {
		if info.IsDir() {
			return fmt.Errorf("%s is a directory", path)
		}
		file, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			return err
		}
		return file.Close()
	} else if !os.IsNotExist(err) {
		return err
	}
	return validateWritableParent(path)
}

func validateWritableParent(path string) error {
	parent := filepath.Dir(strings.TrimSpace(path))
	if parent == "." || parent == "" {
		parent = "."
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	probe, err := os.CreateTemp(parent, ".jclaw-ready-*")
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
