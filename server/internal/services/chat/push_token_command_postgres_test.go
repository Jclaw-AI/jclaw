package chat

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPushTokenCommandPostgres(t *testing.T) {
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
	schema := "push_cli_" + strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "_")
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`)
	u, _ := url.Parse(raw)
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	dsn := u.String()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ddl := `
CREATE TABLE users (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), username text NOT NULL UNIQUE, status text NOT NULL DEFAULT 'active');
CREATE TABLE roles (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), key text NOT NULL UNIQUE, name text NOT NULL DEFAULT '');
CREATE TABLE user_roles (user_id uuid NOT NULL REFERENCES users(id), role_id uuid NOT NULL REFERENCES roles(id), PRIMARY KEY (user_id, role_id));
CREATE TABLE audit_events (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), actor_user_id uuid, action text NOT NULL,
  target_type text NOT NULL DEFAULT '', target_id text NOT NULL DEFAULT '', reason text NOT NULL DEFAULT '',
  metadata jsonb NOT NULL DEFAULT '{}'::jsonb, created_at timestamptz NOT NULL DEFAULT now());
INSERT INTO roles (key) VALUES ('boss'), ('member');
INSERT INTO users (username, status) VALUES ('President', 'active'), ('alice', 'active'), ('ghost', 'disabled');
INSERT INTO user_roles SELECT u.id, r.id FROM users u, roles r WHERE (u.username='President' AND r.key='boss')
  OR (u.username='alice' AND r.key='member') OR (u.username='ghost' AND r.key='boss');`
	if _, err := db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	applyChatPushTables(t, db)

	for user, want := range map[string]string{"president": "boss", "alice": "member", "ghost": "", "nobody": ""} {
		roles, err := pushTokenRBACRoles(ctx, db, user)
		if err != nil || strings.Join(roles, ",") != want {
			t.Errorf("roles(%s) = %v err=%v, want %q", user, roles, err, want)
		}
	}

	if err := pushTokenAudit(ctx, db, "chat.push.token_issued", "president", map[string]any{"issued_by": "cli:ops", "token_hint": "cpush_…abcd"}); err != nil {
		t.Fatal(err)
	}
	var action, target, metaRaw string
	if err := db.QueryRow(`SELECT action, target_id, metadata::text FROM audit_events`).Scan(&action, &target, &metaRaw); err != nil {
		t.Fatal(err)
	}
	var meta map[string]any
	_ = json.Unmarshal([]byte(metaRaw), &meta)
	if action != "chat.push.token_issued" || target != "president" || meta["issued_by"] != "cli:ops" || meta["username"] != "president" {
		t.Fatalf("audit = %s %s %v", action, target, meta)
	}

	t.Setenv("JCLAW_DATABASE_URL", dsn)

	for _, k := range []string{"JCLAW_CHAT_MATTERMOST_API_URL", "JCLAW_MM_API_URL", "JCLAW_CHAT_MATTERMOST_URL", "JCLAW_MM_URL"} {
		t.Setenv(k, "")
	}
	run := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := RunPushTokenCommand(ctx, args, &out, &errb)
		return code, out.String(), errb.String()
	}
	if code, out, errOut := run("-user", "alice"); code != 1 || out != "" || !strings.Contains(errOut, "不是 boss/ceo") {
		t.Fatalf("社员应被拒: %d %q %s", code, out, errOut)
	}
	if code, out, errOut := run("-user", "ghost"); code != 1 || out != "" || !strings.Contains(errOut, "不是 boss/ceo") {
		t.Fatalf("停用的社长账号应被拒: %d %q %s", code, out, errOut)
	}
	if code, out, errOut := run("-user", "president"); code != 1 || out != "" || !strings.Contains(errOut, "Mattermost 令牌未就绪") {
		t.Fatalf("MM 不可用时真实装配应拒: %d %q %s", code, out, errOut)
	}
	var subs int
	db.QueryRow(`SELECT count(*) FROM chat_push_subscriptions WHERE token_hash IS NOT NULL`).Scan(&subs)
	if subs != 0 {
		t.Fatal("被拒时不该写令牌")
	}

	if code, out, errOut := run("-user", "president", "-revoke", "-issued-by", "gha:example-user"); code != 0 || out != "" {
		t.Fatalf("revoke: %d %q %s", code, out, errOut)
	}
	var revokedBy string
	if err := db.QueryRow(`SELECT metadata->>'issued_by' FROM audit_events WHERE action='chat.push.token_revoked'`).Scan(&revokedBy); err != nil || revokedBy != "gha:example-user" {
		t.Fatalf("吊销审计 = %q %v", revokedBy, err)
	}
	var enabled bool
	if err := db.QueryRow(`SELECT enabled FROM chat_push_subscriptions WHERE username='president'`).Scan(&enabled); err != nil || enabled {
		t.Fatalf("吊销后推送应关: %v %v", enabled, err)
	}
}
