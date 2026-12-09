package chat

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
)

func TestChannelLastPostsPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the channel last-post preview test")
	}
	ctx := context.Background()
	admin, err := database.Open(ctx, database.Config{Driver: "pgx", URL: url, MaxOpenConns: 2, MaxIdleConns: 1, PingTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	for _, stmt := range []string{
		`DROP SCHEMA IF EXISTS clp_mm CASCADE`,
		`CREATE SCHEMA clp_mm`,
		`CREATE TABLE clp_mm.posts (id text PRIMARY KEY, channelid text NOT NULL, message text NOT NULL DEFAULT '', type text NOT NULL DEFAULT '',
			fileids text NOT NULL DEFAULT '[]', props jsonb NOT NULL DEFAULT '{}', createat bigint NOT NULL, deleteat bigint NOT NULL DEFAULT 0)`,
		`INSERT INTO clp_mm.posts (id, channelid, message, createat) VALUES ('p1', 'chA', '旧消息', 1), ('p2', 'chA', E'  明天\n开会吧  ', 2)`,
		`INSERT INTO clp_mm.posts (id, channelid, message, type, createat) VALUES ('p3', 'chA', 'alice joined', 'system_join_channel', 3)`,
		`INSERT INTO clp_mm.posts (id, channelid, message, createat, deleteat) VALUES ('p4', 'chA', '已撤回', 4, 5)`,
		`INSERT INTO clp_mm.posts (id, channelid, message, props, createat) VALUES ('p5', 'chB', '', '{"jclaw_files":[{"id":"fil_1"}]}', 9)`,
		`INSERT INTO clp_mm.posts (id, channelid, message, fileids, createat) VALUES ('p6', 'chC', '', '["mmfile"]', 9)`,
		`INSERT INTO clp_mm.posts (id, channelid, message, createat) VALUES ('p7', 'chD', '` + strings.Repeat("长", 90) + `', 9)`,
	} {
		if _, err := admin.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	defer func() { _, _ = admin.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS clp_mm CASCADE`) }()
	mmDB, err := database.Open(ctx, database.Config{Driver: "pgx", URL: url + map[bool]string{true: "&", false: "?"}[strings.Contains(url, "?")] + "search_path=clp_mm", MaxOpenConns: 2, MaxIdleConns: 1, PingTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer mmDB.Close()

	svc := &Service{mmVersionDBOverride: mmDB}
	summary := ChannelSummary{Channels: []ChannelRecord{
		{ID: "chA", Preview: "群介绍"}, {ID: "chB"}, {ID: "chC"}, {ID: "chD"}, {ID: "chEmpty", Preview: "群介绍"}, {ID: "bad'id", Preview: "群介绍"},
	}}
	if ok := svc.fillChannelLastPostPreviews(ctx, &summary); !ok {
		t.Fatal("fill failed")
	}
	want := map[string]string{
		"chA":     "明天 开会吧",
		"chB":     channelAttachmentLabel,
		"chC":     channelAttachmentLabel,
		"chD":     strings.Repeat("长", channelLastPostMaxRune) + "…",
		"chEmpty": "",
		"bad'id":  "",
	}
	for _, channel := range summary.Channels {
		if channel.Preview != want[channel.ID] {
			t.Errorf("%s preview=%q want %q", channel.ID, channel.Preview, want[channel.ID])
		}
	}
}
