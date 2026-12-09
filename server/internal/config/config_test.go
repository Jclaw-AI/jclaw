package config

import (
	"testing"
	"time"
)

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := load(envMap(map[string]string{"JCLAW_DATABASE_URL": "postgres://x"}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.ListenAddr != ":8080" || cfg.DefaultLocale != "ja" {
		t.Fatalf("bad defaults: %+v", cfg)
	}
	if cfg.SessionTTL != 720*time.Hour {
		t.Fatalf("bad ttl: %v", cfg.SessionTTL)
	}
	if cfg.SecureCookies() {
		t.Fatal("http public URL must not use secure cookies")
	}
}

func TestLoadHTTPS(t *testing.T) {
	cfg, err := load(envMap(map[string]string{
		"JCLAW_DATABASE_URL": "postgres://x",
		"JCLAW_PUBLIC_URL":   "https://chat.example.com/",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.SecureCookies() || cfg.PublicURL.String() != "https://chat.example.com" {
		t.Fatalf("unexpected: %v", cfg.PublicURL)
	}
}

func TestLoadErrors(t *testing.T) {
	_, err := load(envMap(map[string]string{
		"JCLAW_PUBLIC_URL":        "not a url",
		"JCLAW_SESSION_TTL_HOURS": "-1",
		"JCLAW_DEFAULT_LOCALE":    "fr",
	}))
	if err == nil {
		t.Fatal("expected errors")
	}
}
