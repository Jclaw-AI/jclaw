package call

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

type countingCallStore struct {
	CallStore
	lists atomic.Int64
}

func (c *countingCallStore) ListHistory(ctx context.Context, channelID string, limit int, offset int) ([]CallHistorySession, int, error) {
	c.lists.Add(1)
	return c.CallStore.ListHistory(ctx, channelID, limit, offset)
}

func (c *countingCallStore) ListUserHistory(ctx context.Context, username string, limit int) ([]CallHistorySession, int, error) {
	c.lists.Add(1)
	return c.CallStore.ListUserHistory(ctx, username, limit)
}

func TestCallHistoryFastPathPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the call history 304 fast-path integration test")
	}
	t.Setenv("JCLAW_CALL_HISTORY_ETAG", "1")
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
	mustExec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	suffix := strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	alice, bob, carol := "fp-alice-"+suffix, "fp-bob-"+suffix, "fp-carol-"+suffix
	channelID := "fpchan" + suffix
	userIDs := map[string]string{}
	for _, name := range []string{alice, bob, carol} {
		id := uuid.NewString()
		userIDs[name] = id
		mustExec(`INSERT INTO users (id, username, display_name, status, principal_type) VALUES ($1::uuid, $2, $2, 'active', 'employee')`, id, name)
		mustExec(`INSERT INTO employee_profiles (user_id, active, directory_visible) VALUES ($1::uuid, true, true)`, id)
	}
	callID := uuid.NewString()
	defer func() {
		bg := context.Background()
		_, _ = db.ExecContext(bg, `DELETE FROM call_sessions WHERE id = $1::uuid OR channel_id = $2`, callID, channelID)
		for _, id := range userIDs {
			_, _ = db.ExecContext(bg, `DELETE FROM employee_profiles WHERE user_id = $1::uuid`, id)
			_, _ = db.ExecContext(bg, `DELETE FROM users WHERE id = $1::uuid`, id)
		}
	}()
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)
	mustExec(`INSERT INTO call_sessions (id, legacy_call_id, room_name, channel_id, caller_user_id, status, started_at, answered_at, ended_at, metadata)
VALUES ($1::uuid, $1, 'fp-room', $2, $3::uuid, 'ended', $4, $5, $6, '{}'::jsonb)`, callID, channelID, userIDs[alice], start, start.Add(time.Second), start.Add(time.Minute))
	mustExec(`INSERT INTO call_participants (call_session_id, user_id, status, joined_at) VALUES ($1::uuid, $2::uuid, 'joined', $3), ($1::uuid, $4::uuid, 'left', $5)`,
		callID, userIDs[alice], start, userIDs[bob], start.Add(time.Second))

	withCarol := atomic.Bool{}
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/v4/channels/") && strings.HasSuffix(r.URL.Path, "/members"):
			members := []map[string]any{{"user_id": "mm-alice"}, {"user_id": "mm-bob"}}
			if withCarol.Load() {
				members = append(members, map[string]any{"user_id": "mm-carol"})
			}
			_ = json.NewEncoder(w).Encode(members)
		case r.URL.Path == "/api/v4/users/ids":
			var ids []string
			_ = json.NewDecoder(r.Body).Decode(&ids)
			names := map[string]string{"mm-alice": alice, "mm-bob": bob, "mm-carol": carol}
			out := []map[string]any{}
			for _, id := range ids {
				out = append(out, map[string]any{"id": id, "username": names[id]})
			}
			_ = json.NewEncoder(w).Encode(out)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()

	now := time.Now()
	store := &countingCallStore{CallStore: NewSQLCallStore(db)}
	svc := &Service{
		config: Config{SessionSecret: "fp-secret", MattermostAPIURL: mm.URL + "/api/v4", MattermostBotToken: "bot-token"},
		db:     db, store: store, historyFast: newCallHistoryFastCache(),
	}
	svc.historyFast.SetClock(func() time.Time { return now })

	do := func(t *testing.T, user, query, inm string) *httptest.ResponseRecorder {
		t.Helper()
		svc.boundary = nil
		req := httptest.NewRequest(http.MethodGet, "/api/calls/history?"+query, nil)
		req.Header.Set("X-JClaw-Session", requestauth.SignIdentityToken("fp-secret", requestauth.Identity{Username: user}, time.Hour))
		if inm != "" {
			req.Header.Set("If-None-Match", inm)
		}
		res := httptest.NewRecorder()
		svc.handleCallHistory(res, req)
		return res
	}

	arm := func(t *testing.T, user, query string) string {
		t.Helper()
		first := do(t, user, query, "")
		if first.Code != http.StatusOK || first.Header().Get("ETag") == "" {
			t.Fatalf("arm %s %s: status=%d body=%s", user, query, first.Code, first.Body.String())
		}
		etag := first.Header().Get("ETag")
		now = now.Add(callHistoryFastMinStable + time.Second)
		if res := do(t, user, query, etag); res.Code != http.StatusNotModified {
			t.Fatalf("arm second: status=%d", res.Code)
		}
		before := store.lists.Load()
		if res := do(t, user, query, etag); res.Code != http.StatusNotModified || store.lists.Load() != before {
			t.Fatalf("armed request must be a fast-path 304 without listing: status=%d lists %d→%d", res.Code, before, store.lists.Load())
		}
		return etag
	}
	expectRecompute := func(t *testing.T, user, query, etag string, bodyChanges bool) string {
		t.Helper()
		before := store.lists.Load()
		res := do(t, user, query, etag)
		if store.lists.Load() == before {
			t.Fatalf("input changed but fast path still answered (status=%d)", res.Code)
		}
		if bodyChanges {
			if res.Code != http.StatusOK || res.Header().Get("ETag") == etag {
				t.Fatalf("changed body must be 200 with a new ETag: status=%d etag=%q", res.Code, res.Header().Get("ETag"))
			}
		}
		return res.Header().Get("ETag")
	}

	for _, tc := range []struct {
		name  string
		query string
	}{
		{"mine", "mine=1&limit=50"},
		{"channel", "channelId=" + channelID + "&limit=30&offset=0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			etag := arm(t, alice, tc.query)

			expectRecompute(t, bob, tc.query, etag, false)

			mustExec(`UPDATE users SET updated_at = now() WHERE id = $1::uuid`, userIDs[bob])
			before := store.lists.Load()
			if res := do(t, alice, tc.query, etag); res.Code != http.StatusNotModified || store.lists.Load() != before {
				t.Fatalf("updated_at-only touch should keep the fast path: status=%d", res.Code)
			}

			steps := []struct {
				name        string
				mutate      func()
				bodyChanges bool
			}{
				{"call status without updated_at", func() {
					mustExec(`UPDATE call_sessions SET status = CASE WHEN status = 'missed' THEN 'ended' ELSE 'missed' END WHERE id = $1::uuid`, callID)
				}, true},
				{"participant removed", func() {
					mustExec(`DELETE FROM call_participants WHERE call_session_id = $1::uuid AND user_id = $2::uuid`, callID, userIDs[bob])
				}, true},
				{"participant added back", func() {
					mustExec(`INSERT INTO call_participants (call_session_id, user_id, status, joined_at) VALUES ($1::uuid, $2::uuid, 'left', $3)`, callID, userIDs[bob], start.Add(time.Second))
				}, true},
				{"peer renamed", func() {
					mustExec(`UPDATE users SET display_name = display_name || '!' WHERE id = $1::uuid`, userIDs[bob])
				}, false},
				{"role granted", func() {
					mustExec(`WITH d AS (DELETE FROM user_roles WHERE user_id = $1::uuid RETURNING 1)
INSERT INTO user_roles (user_id, role_id) SELECT $1::uuid, id FROM roles WHERE NOT EXISTS (SELECT 1 FROM d) ORDER BY key LIMIT 1`, userIDs[carol])
				}, false},
				{"new call", func() {
					mustExec(`INSERT INTO call_sessions (legacy_call_id, room_name, channel_id, caller_user_id, status, started_at, metadata)
VALUES ($1, 'fp-room-2', $2, $3::uuid, 'ended', $4, '{}'::jsonb)`, "fp2-"+suffix+tc.name, channelID, userIDs[alice], start.Add(time.Minute))
				}, true},
			}
			for _, step := range steps {
				step.mutate()
				etag = expectRecompute(t, alice, tc.query, etag, step.bodyChanges)
				etag = arm(t, alice, tc.query)
			}
			if tc.name == "channel" {

				withCarol.Store(true)
				etag = expectRecompute(t, alice, tc.query, etag, false)
				withCarol.Store(false)
			}
			_ = etag
		})
	}

	mineETag := arm(t, alice, "mine=1&limit=50")
	expectRecompute(t, alice, "channelId="+channelID+"&limit=30&offset=0", mineETag, false)

	etag := arm(t, alice, "mine=1&limit=50")
	now = now.Add(callHistoryFastMaxAge)
	expectRecompute(t, alice, "mine=1&limit=50", etag, false)
}
