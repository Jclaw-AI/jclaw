// Package config loads JClaw server settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds every runtime setting. All values come from the environment
// so the same image works for docker compose, Kubernetes or a bare binary.
type Config struct {
	// ListenAddr is the HTTP listen address, e.g. ":8080".
	ListenAddr string
	// PublicURL is the externally visible base URL, e.g. "https://chat.example.com".
	PublicURL *url.URL
	// DatabaseURL is the PostgreSQL connection string for JClaw's own database.
	DatabaseURL string
	// ValkeyURL is the Valkey (Redis protocol) URL used for rate limiting.
	ValkeyURL string
	// MattermostURL is the internal URL of the Mattermost server (chat backend).
	MattermostURL string
	// WebDir is the directory with the built web UI. Empty disables static serving.
	WebDir string
	// SetupToken, when set, must be presented to create the first admin.
	SetupToken string
	// SessionTTL is how long a login session stays valid.
	SessionTTL time.Duration
	// DefaultLocale is the UI language for new users ("ja" or "en").
	DefaultLocale string
	// TrustProxy makes the server take the client IP from the last
	// X-Forwarded-For entry. Enable only behind a reverse proxy (Caddy).
	TrustProxy bool
	// SecretKey encrypts stored credentials (chat backend tokens).
	SecretKey string
	// MaxUploadMB limits attachment size.
	MaxUploadMB int64
	// AI holds the provider defaults from the environment. Settings saved
	// in the admin console take precedence.
	AI AIEnv
}

// SecureCookies reports whether cookies should carry the Secure flag.
func (c Config) SecureCookies() bool {
	return c.PublicURL != nil && c.PublicURL.Scheme == "https"
}

// FromEnv reads the configuration from environment variables.
func FromEnv() (Config, error) {
	return load(os.Getenv)
}

// FromEnvFunc reads the configuration through a custom lookup (for tests).
func FromEnvFunc(getenv func(string) string) (Config, error) {
	return load(getenv)
}

func load(getenv func(string) string) (Config, error) {
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}

	cfg := Config{
		ListenAddr:    get("JCLAW_LISTEN_ADDR", ":8080"),
		DatabaseURL:   get("JCLAW_DATABASE_URL", ""),
		ValkeyURL:     get("JCLAW_VALKEY_URL", ""),
		MattermostURL: strings.TrimRight(get("JCLAW_MATTERMOST_URL", ""), "/"),
		WebDir:        get("JCLAW_WEB_DIR", ""),
		SetupToken:    get("JCLAW_SETUP_TOKEN", ""),
		DefaultLocale: get("JCLAW_DEFAULT_LOCALE", "ja"),
		TrustProxy:    get("JCLAW_TRUST_PROXY", "false") == "true",
		SecretKey:     get("JCLAW_SECRET_KEY", ""),
		AI: AIEnv{
			Model:            get("JCLAW_AI_MODEL", ""),
			OpenAIBaseURL:    get("OPENAI_BASE_URL", "https://apirouter.jp/v1"),
			OpenAIAPIKey:     get("OPENAI_API_KEY", ""),
			AnthropicBaseURL: get("ANTHROPIC_BASE_URL", "https://apirouter.jp"),
			AnthropicAPIKey:  get("ANTHROPIC_API_KEY", ""),
		},
	}

	var errs []error
	if cfg.DatabaseURL == "" {
		errs = append(errs, errors.New("JCLAW_DATABASE_URL is required"))
	}

	pub, err := url.Parse(get("JCLAW_PUBLIC_URL", "http://localhost:8080"))
	if err != nil || pub.Scheme == "" || pub.Host == "" {
		errs = append(errs, fmt.Errorf("JCLAW_PUBLIC_URL must be an absolute URL"))
	} else {
		pub.Path = strings.TrimRight(pub.Path, "/")
		cfg.PublicURL = pub
	}

	hours, err := strconv.Atoi(get("JCLAW_SESSION_TTL_HOURS", "720"))
	if err != nil || hours <= 0 {
		errs = append(errs, errors.New("JCLAW_SESSION_TTL_HOURS must be a positive integer"))
	}
	cfg.SessionTTL = time.Duration(hours) * time.Hour

	if cfg.MattermostURL != "" && len(cfg.SecretKey) < 16 {
		errs = append(errs, errors.New("JCLAW_SECRET_KEY (at least 16 characters) is required when JCLAW_MATTERMOST_URL is set"))
	}
	mb, err := strconv.ParseInt(get("JCLAW_MAX_UPLOAD_MB", "50"), 10, 64)
	if err != nil || mb <= 0 {
		errs = append(errs, errors.New("JCLAW_MAX_UPLOAD_MB must be a positive integer"))
	}
	cfg.MaxUploadMB = mb

	if cfg.DefaultLocale != "ja" && cfg.DefaultLocale != "en" {
		errs = append(errs, errors.New(`JCLAW_DEFAULT_LOCALE must be "ja" or "en"`))
	}

	return cfg, errors.Join(errs...)
}

// AIEnv is the AI provider configuration read from the environment.
type AIEnv struct {
	Model            string
	OpenAIBaseURL    string
	OpenAIAPIKey     string
	AnthropicBaseURL string
	AnthropicAPIKey  string
}
