package chat

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestFileChatStoreRenameUpsertsMissingChannel(t *testing.T) {
	store := NewFileChatStore(filepath.Join(t.TempDir(), "chat.json"))
	ctx := context.Background()

	if err := store.RenameChannel(ctx, "chan-not-mirrored", "新群名"); err != nil {
		t.Fatalf("改不存在的频道应 upsert 成功,却报错: %v", err)
	}
	names, err := store.ChannelDisplayNames(ctx)
	if err != nil {
		t.Fatalf("ChannelDisplayNames: %v", err)
	}
	if names["chan-not-mirrored"] != "新群名" {
		t.Fatalf("覆盖显示名应为「新群名」,得 %q", names["chan-not-mirrored"])
	}

	if err := store.RenameChannel(ctx, "chan-not-mirrored", "再改一次"); err != nil {
		t.Fatalf("二次改名应成功: %v", err)
	}
	names, err = store.ChannelDisplayNames(ctx)
	if err != nil {
		t.Fatalf("ChannelDisplayNames second read: %v", err)
	}
	if names["chan-not-mirrored"] != "再改一次" {
		t.Fatalf("二次覆盖应生效,得 %q", names["chan-not-mirrored"])
	}
}

func TestSQLChatStoreRenameUpsertsMissingChannel(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`
CREATE TABLE chat_channels (
	id text PRIMARY KEY,
	type text NOT NULL DEFAULT 'direct',
	display_name text NOT NULL DEFAULT '',
	updated_at text NOT NULL DEFAULT CURRENT_TIMESTAMP
)`); err != nil {
		t.Fatalf("create chat_channels: %v", err)
	}
	store := NewSQLChatStore(db)
	ctx := context.Background()

	if err := store.RenameChannel(ctx, "mm-group-without-mirror", "跨端同步群"); err != nil {
		t.Fatalf("RenameChannel should upsert missing mirror row: %v", err)
	}
	names, err := store.ChannelDisplayNames(ctx)
	if err != nil {
		t.Fatalf("ChannelDisplayNames: %v", err)
	}
	if names["mm-group-without-mirror"] != "跨端同步群" {
		t.Fatalf("missing mirror display name = %q", names["mm-group-without-mirror"])
	}

	if err := store.RenameChannel(ctx, "mm-group-without-mirror", "桌面可见群名"); err != nil {
		t.Fatalf("RenameChannel second write: %v", err)
	}
	names, err = store.ChannelDisplayNames(ctx)
	if err != nil {
		t.Fatalf("ChannelDisplayNames second read: %v", err)
	}
	if names["mm-group-without-mirror"] != "桌面可见群名" {
		t.Fatalf("second display name = %q", names["mm-group-without-mirror"])
	}
}
