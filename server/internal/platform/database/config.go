package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Driver          string
	URL             string
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
	ConnMaxIdleTime time.Duration
	PingTimeout     time.Duration

	StatementTimeout         time.Duration
	IdleInTransactionTimeout time.Duration
}

func ConfigFromEnv() Config {
	cfg := Config{
		Driver:       env("JCLAW_DATABASE_DRIVER", "pgx"),
		URL:          firstEnv("JCLAW_DATABASE_URL", "DATABASE_URL"),
		MaxOpenConns: intEnv("JCLAW_DATABASE_MAX_OPEN_CONNS", 16),

		MaxIdleConns:    intEnv("JCLAW_DATABASE_MAX_IDLE_CONNS", 2),
		ConnMaxLifetime: durationEnv("JCLAW_DATABASE_CONN_MAX_LIFETIME", 30*time.Minute),

		ConnMaxIdleTime: durationEnv("JCLAW_DATABASE_CONN_MAX_IDLE_TIME", 90*time.Second),
		PingTimeout:     durationEnv("JCLAW_DATABASE_PING_TIMEOUT", 5*time.Second),

		StatementTimeout:         durationEnv("JCLAW_DATABASE_STATEMENT_TIMEOUT", 0),
		IdleInTransactionTimeout: durationEnv("JCLAW_DATABASE_IDLE_IN_TRANSACTION_SESSION_TIMEOUT", 0),
	}

	if cfg.MaxOpenConns > 0 && cfg.MaxIdleConns > cfg.MaxOpenConns {
		cfg.MaxIdleConns = cfg.MaxOpenConns
	}
	return cfg
}

var applicationNameUnsafe = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

func applicationName() string {
	name := strings.TrimSpace(os.Getenv("JCLAW_DATABASE_APPLICATION_NAME"))
	if name == "" && len(os.Args) > 0 {
		name = filepath.Base(os.Args[0])
	}
	name = applicationNameUnsafe.ReplaceAllString(name, "-")
	if len(name) > 63 {
		name = name[:63]
	}
	return name
}

func withApplicationName(dsn, name string) string {
	if name == "" || strings.Contains(dsn, "application_name") {
		return dsn
	}
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err != nil {
			return dsn
		}
		q := u.Query()
		q.Set("application_name", name)
		u.RawQuery = q.Encode()
		return u.String()
	}
	if strings.Contains(dsn, "=") {
		return dsn + " application_name=" + name
	}
	return dsn
}

func (c Config) Validate() error {
	if c.Driver == "" {
		return errors.New("database driver is required")
	}
	if c.URL == "" {
		return errors.New("database URL is required")
	}
	if c.MaxOpenConns < 1 {
		return fmt.Errorf("max open conns must be positive, got %d", c.MaxOpenConns)
	}
	if c.MaxIdleConns < 0 {
		return fmt.Errorf("max idle conns cannot be negative, got %d", c.MaxIdleConns)
	}
	if c.MaxIdleConns > c.MaxOpenConns {
		return fmt.Errorf("max idle conns %d exceeds max open conns %d", c.MaxIdleConns, c.MaxOpenConns)
	}
	if c.StatementTimeout < 0 || c.IdleInTransactionTimeout < 0 {
		return errors.New("database timeouts cannot be negative")
	}
	return nil
}

func Open(ctx context.Context, config Config) (*sql.DB, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if config.Driver == "postgres" {
		config.Driver = "pgx"
	}
	var db *sql.DB
	if config.Driver == "pgx" {
		opened, err := openPGX(withApplicationName(config.URL, applicationName()), config)
		if err != nil {
			return nil, err
		}
		db = opened
	} else {
		opened, err := sql.Open(config.Driver, config.URL)
		if err != nil {
			return nil, err
		}
		db = opened
	}
	db.SetMaxOpenConns(config.MaxOpenConns)
	db.SetMaxIdleConns(config.MaxIdleConns)
	db.SetConnMaxLifetime(config.ConnMaxLifetime)
	if config.ConnMaxIdleTime > 0 {
		db.SetConnMaxIdleTime(config.ConnMaxIdleTime)
	}
	if config.PingTimeout > 0 {
		pingCtx, cancel := context.WithTimeout(ctx, config.PingTimeout)
		defer cancel()
		if err := db.PingContext(pingCtx); err != nil {
			_ = db.Close()
			return nil, err
		}
		if config.Driver == "pgx" {
			logSessionSettings(pingCtx, db)
		}
	}
	return db, nil
}

func env(key string, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func firstEnv(keys ...string) string {
	for _, key := range keys {
		if value := os.Getenv(key); value != "" {
			return value
		}
	}
	return ""
}

func intEnv(key string, fallback int) int {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func durationEnv(key string, fallback time.Duration) time.Duration {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return fallback
	}
	return parsed
}
