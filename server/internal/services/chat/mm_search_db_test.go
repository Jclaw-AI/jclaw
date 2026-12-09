package chat

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
)

func TestMMSearchDBConfigCarriesServiceTimeouts(t *testing.T) {
	t.Setenv("JCLAW_DATABASE_STATEMENT_TIMEOUT", "10s")
	t.Setenv("JCLAW_DATABASE_IDLE_IN_TRANSACTION_SESSION_TIMEOUT", "30s")
	t.Setenv("JCLAW_DATABASE_MAX_OPEN_CONNS", "8")
	cfg := mmSearchDBConfig("postgres://jclaw@127.0.0.1:5432/mattermost")
	if cfg.StatementTimeout != 10*time.Second || cfg.IdleInTransactionTimeout != 30*time.Second {
		t.Fatalf("超时没带上: %+v", cfg)
	}
	if cfg.MaxOpenConns != 2 || cfg.MaxIdleConns != 1 {
		t.Fatalf("池上限必须保持 2/1,不能沿用主库池的 8: %+v", cfg)
	}
	if cfg.PingTimeout != 0 {
		t.Fatal("不能 ping:MM 库一时连不上会让检索在本进程内永久失效")
	}
	if cfg.URL != "postgres://jclaw@127.0.0.1:5432/mattermost" || cfg.Driver != "pgx" {
		t.Fatalf("URL/driver 不对: %+v", cfg)
	}
}

func TestMMSearchDBConfigAppliesStatementTimeoutPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed MM search db config test")
	}
	t.Setenv("JCLAW_DATABASE_STATEMENT_TIMEOUT", "7s")
	db, err := database.Open(context.Background(), mmSearchDBConfig(url))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var got string
	if err := db.QueryRow(`SHOW statement_timeout`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "7s" {
		t.Fatalf("statement_timeout = %q, want 7s", got)
	}
}
