package chat

import (
	"context"
	"database/sql"
	"log"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
)

var (
	mmSearchDBOnce sync.Once
	mmSearchDB     *sql.DB
)

func (s *Service) mattermostSearchDB() *sql.DB {
	mmSearchDBOnce.Do(func() {
		dsn := strings.TrimSpace(os.Getenv("JCLAW_MM_DATABASE_URL"))
		if dsn == "" {
			dsn = mmDSNFromPrimary(s.config.DatabaseURL)
		}
		if dsn == "" {
			return
		}
		db, err := database.Open(context.Background(), mmSearchDBConfig(dsn))
		if err != nil {
			log.Printf("chat: open Mattermost search db: %v", err)
			return
		}
		mmSearchDB = db
	})
	return mmSearchDB
}

func mmSearchDBConfig(dsn string) database.Config {
	cfg := database.ConfigFromEnv()
	cfg.Driver = "pgx"
	cfg.URL = dsn
	cfg.MaxOpenConns = 2
	cfg.MaxIdleConns = 1
	cfg.ConnMaxIdleTime = 90 * time.Second
	cfg.PingTimeout = 0
	return cfg
}

func mmDSNFromPrimary(primary string) string {
	primary = strings.TrimSpace(primary)
	if primary == "" {
		return ""
	}
	u, err := url.Parse(primary)
	if err != nil || u.Host == "" {
		return ""
	}
	u.Path = "/mattermost"
	return u.String()
}

func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}
