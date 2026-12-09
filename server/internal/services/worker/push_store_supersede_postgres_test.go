package worker

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestSQLPushStoreRegisterSupersedesOldTokenOnSameDevicePostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed push token supersede test")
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

	base := items[:0]
	for _, item := range items {
		if item.Version < 100 {
			base = append(base, item)
		}
	}
	if _, err := migrations.Apply(ctx, db, base); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	const user = "pushsup_tanaka"
	cleanup := func() {
		for _, stmt := range []string{
			`DELETE FROM push_tokens WHERE device_id IN (SELECT d.id FROM devices d JOIN users u ON u.id = d.user_id WHERE u.username = 'pushsup_tanaka')`,
			`DELETE FROM devices WHERE user_id IN (SELECT id FROM users WHERE username = 'pushsup_tanaka')`,
			`DELETE FROM users WHERE username = 'pushsup_tanaka'`,
		} {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("%s: %v", stmt, err)
			}
		}
	}
	cleanup()
	defer cleanup()

	store := NewSQLPushDeviceStore(db)
	register := func(provider, token, installationID string) {
		t.Helper()
		if _, err := store.Register(ctx, PushRegistration{
			Username: user, DeviceToken: token, Platform: "ios", Provider: provider,
			Environment: "production", InstallationID: installationID,
			Metadata: map[string]any{"device_id": installationID},
		}); err != nil {
			t.Fatal(err)
		}
	}
	register("apns-voip", hexToken(1), "pushsup-device-1")
	register("apns", hexToken(2), "pushsup-device-1")
	register("apns-voip", hexToken(3), "pushsup-device-2")
	register("apns-voip", hexToken(4), "voip:"+hexToken(4))
	register("apns-voip", hexToken(5), "voip:"+hexToken(5))
	register("apns-voip", hexToken(6), "pushsup-device-1")

	tokens, err := store.TokensForUser(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, token := range tokens {
		got[token.DeviceToken] = true
	}
	for _, want := range []int{2, 3, 4, 5, 6} {
		if !got[hexToken(want)] {
			t.Fatalf("token %d missing from %v", want, got)
		}
	}
	if got[hexToken(1)] || len(got) != 5 {
		t.Fatalf("superseded device-1 VoIP token still enabled: %v", got)
	}
}
