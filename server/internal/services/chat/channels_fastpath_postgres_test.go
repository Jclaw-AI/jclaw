package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestChannelsFastPathPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the /api/channels 304 fast-path integration test")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.Config{Driver: "pgx", URL: url, MaxOpenConns: 4, MaxIdleConns: 2, PingTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	items, err := migrations.List()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Apply(ctx, db, items); err != nil {
		t.Fatal(err)
	}
	exec := func(target *sql.DB, stmt string, args ...any) {
		t.Helper()
		if _, err := target.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	exec(db, `DROP SCHEMA IF EXISTS cfp_mm CASCADE`)
	exec(db, `CREATE SCHEMA cfp_mm`)
	defer func() { _, _ = db.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS cfp_mm CASCADE`) }()
	exec(db, `CREATE TABLE cfp_mm.users (id text PRIMARY KEY, username text NOT NULL, deleteat bigint NOT NULL DEFAULT 0, updateat bigint NOT NULL DEFAULT 0, isbot boolean NOT NULL DEFAULT false)`)
	exec(db, `CREATE TABLE cfp_mm.channels (id text PRIMARY KEY, teamid text NOT NULL DEFAULT '', type text NOT NULL, name text NOT NULL, displayname text NOT NULL DEFAULT '',
		purpose text NOT NULL DEFAULT '', header text NOT NULL DEFAULT '', lastpostat bigint NOT NULL DEFAULT 0, totalmsgcount bigint NOT NULL DEFAULT 0,
		createat bigint NOT NULL DEFAULT 1, updateat bigint NOT NULL DEFAULT 1, deleteat bigint NOT NULL DEFAULT 0)`)
	exec(db, `CREATE TABLE cfp_mm.channelmembers (channelid text NOT NULL, userid text NOT NULL, msgcount bigint NOT NULL DEFAULT 0, mentioncount bigint NOT NULL DEFAULT 0,
		lastviewedat bigint NOT NULL DEFAULT 0, lastupdateat bigint NOT NULL DEFAULT 0, notifyprops jsonb NOT NULL DEFAULT '{}', PRIMARY KEY (channelid, userid))`)

	exec(db, `CREATE TABLE cfp_mm.posts (id text PRIMARY KEY, channelid text NOT NULL, userid text NOT NULL DEFAULT '', message text NOT NULL DEFAULT '',
		type text NOT NULL DEFAULT '', fileids text NOT NULL DEFAULT '[]', props jsonb NOT NULL DEFAULT '{}', createat bigint NOT NULL DEFAULT 0, deleteat bigint NOT NULL DEFAULT 0)`)
	mmDB, err := database.Open(ctx, database.Config{Driver: "pgx", URL: url + map[bool]string{true: "&", false: "?"}[strings.Contains(url, "?")] + "search_path=cfp_mm", MaxOpenConns: 2, MaxIdleConns: 1, PingTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer mmDB.Close()

	cleanup := func() {
		for _, stmt := range []string{
			`DELETE FROM chat_channels WHERE id LIKE 'cfp-%'`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cfp_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cfp_%')`,
			`DELETE FROM users WHERE username LIKE 'cfp_%'`,
		} {
			_, _ = db.ExecContext(context.Background(), stmt)
		}
	}
	cleanup()
	defer cleanup()
	for _, name := range []string{"cfp_alice", "cfp_bob", "cfp_carol"} {
		exec(db, `INSERT INTO users (username, display_name, status, principal_type, mattermost_user_id) VALUES ($1, $1, 'active', 'employee', 'mm-' || $1)`, name)
		exec(db, `INSERT INTO employee_profiles (user_id, active, directory_visible) SELECT id, true, true FROM users WHERE username = $1`, name)
		exec(mmDB, `INSERT INTO users (id, username) VALUES ('mm-' || $1, $1)`, name)
	}
	exec(mmDB, `INSERT INTO users (id, username, isbot) VALUES ('mm-jclawbot', 'jclaw', true)`)
	exec(mmDB, `INSERT INTO channels (id, teamid, type, name, displayname, lastpostat, totalmsgcount) VALUES
		('cfp-group', 'team-hq', 'P', 'cfp-group', 'CFP 小组', 100, 5),
		('cfp-dm', '', 'D', 'mm-cfp_alice__mm-cfp_bob', '', 90, 3)`)
	exec(mmDB, `INSERT INTO channelmembers (channelid, userid, msgcount) VALUES
		('cfp-group', 'mm-cfp_alice', 4), ('cfp-group', 'mm-cfp_bob', 5),
		('cfp-dm', 'mm-cfp_alice', 3), ('cfp-dm', 'mm-cfp_bob', 3)`)

	var teams atomic.Value
	teams.Store([]string{"team-hq"})
	var channelListCalls atomic.Int64
	queryJSON := func(w http.ResponseWriter, query string, args ...any) {
		var body []byte
		if err := mmDB.QueryRowContext(context.Background(), query, args...).Scan(&body); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		me := strings.TrimPrefix(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), "tok-")
		meID := "mm-" + me
		path := strings.TrimPrefix(r.URL.Path, "/api/v4")
		switch {
		case r.Method == http.MethodGet && path == "/users/me":
			writeJSON(w, http.StatusOK, map[string]any{"id": meID, "username": me})
		case r.Method == http.MethodGet && path == "/users/me/teams":
			out := []map[string]any{}
			for _, id := range teams.Load().([]string) {
				out = append(out, map[string]any{"id": id})
			}
			writeJSON(w, http.StatusOK, out)
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/users/me/teams/") && strings.HasSuffix(path, "/channels/members"):
			queryJSON(w, `SELECT COALESCE(json_agg(json_build_object('channel_id', channelid, 'user_id', userid, 'msg_count', msgcount, 'mention_count', mentioncount)), '[]') FROM channelmembers WHERE userid = $1`, meID)
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/users/me/teams/") && strings.HasSuffix(path, "/channels"):
			channelListCalls.Add(1)
			team := strings.TrimSuffix(strings.TrimPrefix(path, "/users/me/teams/"), "/channels")
			queryJSON(w, `SELECT COALESCE(json_agg(json_build_object('id', c.id, 'team_id', c.teamid, 'type', c.type, 'name', c.name, 'display_name', c.displayname,
				'purpose', c.purpose, 'header', c.header, 'last_post_at', c.lastpostat, 'total_msg_count', c.totalmsgcount, 'create_at', c.createat, 'update_at', c.updateat)), '[]')
				FROM channels c JOIN channelmembers m ON m.channelid = c.id AND m.userid = $1 WHERE c.deleteat = 0 AND (c.teamid = $2 OR c.teamid = '')`, meID, team)
		case r.Method == http.MethodPost && path == "/users/ids":
			var ids []string
			_ = json.NewDecoder(r.Body).Decode(&ids)
			queryJSON(w, `SELECT COALESCE(json_agg(json_build_object('id', id, 'username', username, 'is_bot', isbot, 'delete_at', deleteat)), '[]') FROM users WHERE id = ANY($1)`, ids)
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/channels/") && strings.HasSuffix(path, "/members"):
			if r.URL.Query().Get("page") != "" && r.URL.Query().Get("page") != "0" {
				writeJSON(w, http.StatusOK, []any{})
				return
			}
			id := strings.TrimSuffix(strings.TrimPrefix(path, "/channels/"), "/members")
			queryJSON(w, `SELECT COALESCE(json_agg(json_build_object('channel_id', channelid, 'user_id', userid)), '[]') FROM channelmembers WHERE channelid = $1`, id)
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/channels/"):
			id := strings.TrimPrefix(path, "/channels/")
			queryJSON(w, `SELECT COALESCE((SELECT json_build_object('id', id, 'team_id', teamid, 'type', type, 'name', name, 'display_name', displayname) FROM channels WHERE id = $1), 'null')`, id)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()

	now := time.Now()
	cache := etagjson.NewVersionCache(channelsFastMaxAge, channelsFastMinStable, 64)
	cache.SetClock(func() time.Time { return now })
	svc := &Service{
		config: Config{SessionSecret: "test-secret", MattermostAPIURL: mm.URL, MattermostBotUserID: "mm-jclawbot"},
		store:  NewSQLChatStore(db), people: NewSQLContactDirectory(db), db: db,
		channelsFastOverride: cache, mmVersionDBOverride: mmDB,
	}
	do := func(t *testing.T, user, inm string) *httptest.ResponseRecorder {
		t.Helper()
		svc.boundary = nil
		req := httptest.NewRequest(http.MethodGet, "/api/channels", nil)
		addChatSessionPayload(t, req, map[string]any{"username": user, "uid": "mm-" + user})
		req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "tok-" + user})
		if inm != "" {
			req.Header.Set("If-None-Match", inm)
		}
		res := httptest.NewRecorder()
		svc.handleChannels(res, req)
		return res
	}
	arm := func(t *testing.T, user string) string {
		t.Helper()
		first := do(t, user, "")
		if first.Code != http.StatusOK || first.Header().Get("ETag") == "" || !strings.Contains(first.Body.String(), "cfp-") {
			t.Fatalf("arm: status=%d body=%s", first.Code, first.Body.String())
		}
		etag := first.Header().Get("ETag")
		now = now.Add(channelsFastMinStable + time.Second)
		if res := do(t, user, etag); res.Code != http.StatusNotModified {
			t.Fatalf("arm second: status=%d body=%s", res.Code, res.Body.String())
		}
		before := channelListCalls.Load()
		if res := do(t, user, etag); res.Code != http.StatusNotModified || channelListCalls.Load() != before {
			t.Fatalf("armed request must be a fast-path 304 without listing MM channels: status=%d", res.Code)
		}
		return etag
	}
	expectRecompute := func(t *testing.T, user, etag string, bodyChanges bool) {
		t.Helper()
		before := channelListCalls.Load()
		res := do(t, user, etag)

		if res.Code == http.StatusNotModified && channelListCalls.Load() == before {
			t.Fatalf("input changed but fast path still answered (status=%d)", res.Code)
		}
		if bodyChanges && (res.Code != http.StatusOK || res.Header().Get("ETag") == etag) {
			t.Fatalf("changed body must be 200 with a new ETag: status=%d body=%s", res.Code, res.Body.String())
		}
	}

	etag := arm(t, "cfp_alice")
	expectRecompute(t, "cfp_bob", etag, false)

	exec(mmDB, `UPDATE channelmembers SET lastviewedat = lastviewedat + 1, lastupdateat = lastupdateat + 1 WHERE userid = 'mm-cfp_alice'`)
	exec(db, `UPDATE users SET updated_at = now() WHERE username = 'cfp_bob'`)
	before := channelListCalls.Load()
	if res := do(t, "cfp_alice", etag); res.Code != http.StatusNotModified || channelListCalls.Load() != before {
		t.Fatalf("view-only / updated_at-only changes should keep the fast path: status=%d", res.Code)
	}

	steps := []struct {
		name        string
		mutate      func()
		bodyChanges bool
	}{
		{"new post", func() {
			exec(mmDB, `UPDATE channels SET lastpostat = lastpostat + 10, totalmsgcount = totalmsgcount + 1 WHERE id = 'cfp-group'`)
		}, true},
		{"read up", func() {
			exec(mmDB, `UPDATE channelmembers SET msgcount = (SELECT totalmsgcount FROM channels WHERE id = 'cfp-group') WHERE channelid = 'cfp-group' AND userid = 'mm-cfp_alice'`)
		}, true},
		{"mention", func() {
			exec(mmDB, `UPDATE channelmembers SET mentioncount = mentioncount + 1 WHERE channelid = 'cfp-dm' AND userid = 'mm-cfp_alice'`)
		}, true},
		{"MM channel renamed", func() { exec(mmDB, `UPDATE channels SET displayname = displayname || '!' WHERE id = 'cfp-group'`) }, true},
		{"JClaw group display name", func() {
			exec(db, `INSERT INTO chat_channels (id, type, display_name) VALUES ('cfp-group', 'group', 'CFP 改名') ON CONFLICT (id) DO UPDATE SET display_name = chat_channels.display_name || '!'`)
		}, true},
		{"group member joined", func() {
			exec(mmDB, `INSERT INTO channelmembers (channelid, userid) VALUES ('cfp-group', 'mm-cfp_carol')`)
		}, false},
		{"group member left", func() {
			exec(mmDB, `DELETE FROM channelmembers WHERE channelid = 'cfp-group' AND userid = 'mm-cfp_carol'`)
		}, false},
		{"peer display name", func() { exec(db, `UPDATE users SET display_name = display_name || '!' WHERE username = 'cfp_bob'`) }, true},
		{"peer hidden from directory", func() {
			exec(db, `UPDATE employee_profiles SET directory_visible = NOT directory_visible WHERE user_id = (SELECT id FROM users WHERE username = 'cfp_bob')`)
		}, true},
		{"peer deactivated in MM", func() {
			exec(mmDB, `UPDATE users SET deleteat = CASE WHEN deleteat = 0 THEN 1 ELSE 0 END, updateat = updateat + 1 WHERE id = 'mm-cfp_bob'`)
		}, false},
		{"channel archived", func() {
			exec(mmDB, `UPDATE channels SET deleteat = CASE WHEN deleteat = 0 THEN 1 ELSE 0 END WHERE id = 'cfp-group'`)
		}, true},
		{"left team", func() { teams.Store([]string{}) }, true},
		{"role changed", func() {
			exec(db, `WITH d AS (DELETE FROM user_roles WHERE user_id = (SELECT id FROM users WHERE username = 'cfp_alice') RETURNING 1)
				INSERT INTO user_roles (user_id, role_id) SELECT (SELECT id FROM users WHERE username = 'cfp_alice'), id FROM roles WHERE NOT EXISTS (SELECT 1 FROM d) ORDER BY key LIMIT 1`)
		}, false},
	}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			step.mutate()
			expectRecompute(t, "cfp_alice", etag, step.bodyChanges)

			switch step.name {
			case "left team":
				teams.Store([]string{"team-hq"})
				expectRecompute(t, "cfp_alice", etag, false)
			case "peer hidden from directory", "channel archived", "peer deactivated in MM":
				step.mutate()
				expectRecompute(t, "cfp_alice", etag, false)
			}
			etag = arm(t, "cfp_alice")
		})
	}
}
