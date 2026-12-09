package database

import (
	"testing"
	"time"
)

func TestConfigValidate(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		cfg := Config{
			Driver:          "postgres",
			URL:             "postgres://jclaw:test@localhost:5432/jclaw",
			MaxOpenConns:    8,
			MaxIdleConns:    2,
			ConnMaxLifetime: time.Minute,
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("Validate() returned error: %v", err)
		}
	})

	t.Run("missing URL", func(t *testing.T) {
		cfg := Config{Driver: "postgres", MaxOpenConns: 1}
		if err := cfg.Validate(); err == nil {
			t.Fatal("Validate() returned nil, want error")
		}
	})

	t.Run("idle exceeds open", func(t *testing.T) {
		cfg := Config{Driver: "postgres", URL: "postgres://db", MaxOpenConns: 1, MaxIdleConns: 2}
		if err := cfg.Validate(); err == nil {
			t.Fatal("Validate() returned nil, want error")
		}
	})
}

func TestConfigFromEnvDefaultsBoundConnections(t *testing.T) {

	cfg := ConfigFromEnv()
	if cfg.MaxIdleConns > 2 {
		t.Fatalf("default MaxIdleConns = %d, want <= 2 (避免空闲连接堆积)", cfg.MaxIdleConns)
	}
	if cfg.ConnMaxIdleTime <= 0 {
		t.Fatalf("default ConnMaxIdleTime = %v, want > 0 (空闲连接必须能被回收)", cfg.ConnMaxIdleTime)
	}
}

func TestConfigFromEnvClampsIdleToOpen(t *testing.T) {

	t.Setenv("JCLAW_DATABASE_MAX_OPEN_CONNS", "3")
	t.Setenv("JCLAW_DATABASE_MAX_IDLE_CONNS", "4")
	cfg := ConfigFromEnv()
	if cfg.MaxOpenConns != 3 || cfg.MaxIdleConns != 3 {
		t.Fatalf("open/idle = %d/%d, want 3/3", cfg.MaxOpenConns, cfg.MaxIdleConns)
	}
	cfg.URL = "postgres://db"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
}

func TestWithApplicationName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"postgres://u:p@127.0.0.1:5432/jclaw?sslmode=disable", "postgres://u:p@127.0.0.1:5432/jclaw?application_name=jclaw-worker&sslmode=disable"},
		{"postgres://u:p@h/db", "postgres://u:p@h/db?application_name=jclaw-worker"},                   // trufflehog:ignore (test fixture)
		{"postgres://u:p@h/db?application_name=custom", "postgres://u:p@h/db?application_name=custom"}, // trufflehog:ignore (test fixture)
		{"host=h dbname=db", "host=h dbname=db application_name=jclaw-worker"},
		{"", ""},
	}
	for _, c := range cases {
		if got := withApplicationName(c.in, "jclaw-worker"); got != c.want {
			t.Fatalf("withApplicationName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	t.Setenv("JCLAW_DATABASE_APPLICATION_NAME", "jclaw chat/1")
	if got := applicationName(); got != "jclaw-chat-1" {
		t.Fatalf("applicationName() = %q", got)
	}
}
