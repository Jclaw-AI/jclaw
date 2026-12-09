package chat

import (
	"context"
	"database/sql"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/Jclaw-AI/jclaw/server/internal/platform/database"
)

func TestChatPushStorePostgres(t *testing.T) {
	raw := os.Getenv("JCLAW_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL for isolated PostgreSQL test")
	}
	ctx := context.Background()
	admin, err := sql.Open("pgx", raw)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := "chat_push_test_" + strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "_")
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`)
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	applyChatPushTables(t, db)
	store := &sqlChatPushStore{db: db}

	if sub, found, err := store.Get(ctx, "president"); err != nil || found || sub.Enabled {
		t.Fatalf("空表 Get = %+v found=%v err=%v", sub, found, err)
	}

	if _, err := store.ClearToken(ctx, "president"); err != nil {
		t.Fatalf("ClearToken on missing row: %v", err)
	}
	sub, err := store.SetEnabled(ctx, "president", true)
	if err != nil || !sub.Enabled || sub.TokenHash != "" || !sub.TokenIssuedAt.IsZero() {
		t.Fatalf("SetEnabled = %+v err=%v", sub, err)
	}
	hashA := chatPushTokenHash("cpush_a")
	issued := time.Date(2026, 10, 6, 5, 0, 0, 0, time.UTC)
	sub, err = store.SetToken(ctx, "president", hashA, "cpush_…aaaa", issued)
	if err != nil || sub.TokenHash != hashA || sub.TokenHint != "cpush_…aaaa" || !sub.TokenIssuedAt.Equal(issued) || !sub.Enabled {
		t.Fatalf("SetToken = %+v err=%v(设令牌不该动 enabled)", sub, err)
	}
	if got, found, err := store.ByTokenHash(ctx, hashA); err != nil || !found || got.Username != "president" {
		t.Fatalf("ByTokenHash = %+v found=%v err=%v", got, found, err)
	}
	if _, found, err := store.ByTokenHash(ctx, chatPushTokenHash("cpush_other")); err != nil || found {
		t.Fatalf("未知令牌应查不到: found=%v err=%v", found, err)
	}

	if sub, err := store.SetEnabled(ctx, "president", false); err != nil || sub.Enabled || sub.TokenHash != hashA {
		t.Fatalf("SetEnabled(false) = %+v err=%v", sub, err)
	}

	if _, err := store.SetToken(ctx, "president", "cpush_plaintext", "x", issued); err == nil {
		t.Fatal("非 sha256 形态的 token_hash 应被 CHECK 约束拒绝")
	}

	if _, err := store.SetToken(ctx, "ceo2", hashA, "x", issued); err == nil {
		t.Fatal("同一令牌哈希给第二个人应被唯一索引拒绝")
	}
	sub, err = store.ClearToken(ctx, "president")
	if err != nil || sub.TokenHash != "" || sub.TokenHint != "" || !sub.TokenIssuedAt.IsZero() {
		t.Fatalf("ClearToken = %+v err=%v", sub, err)
	}
	if _, found, _ := store.ByTokenHash(ctx, hashA); found {
		t.Fatal("吊销后旧令牌不该再查得到")
	}
}

func applyChatPushTables(t *testing.T, db *sql.DB) {
	t.Helper()
	ddl, err := migrations.TableDDL("chat_push_subscriptions", "chat_push_webhook_deliveries")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ddl); err != nil {
		t.Fatalf("apply chat push DDL: %v", err)
	}
}
