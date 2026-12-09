package companysettings

import (
	"context"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

type probeCounter struct{ probes atomic.Int64 }

func (c *probeCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "to_regprocedure") {
		c.probes.Add(1)
	}
	return ctx
}

func (c *probeCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestAvailableProbeCachedPerDBPostgres(t *testing.T) {
	raw := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if raw == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed company settings probe test")
	}
	ctx := context.Background()
	cfg, err := pgx.ParseConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	counter := &probeCounter{}
	cfg.Tracer = counter
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	items, err := migrations.List()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Apply(ctx, db, items); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	counter.probes.Store(0)
	for i := 0; i < 5; i++ {
		if !Available(ctx, db) {
			t.Fatal("company_setting_of_user should exist after migrations")
		}
		_ = Exprs(ctx, db, "u.id", KeyTimezone, KeyHolidayCountry)
		_, _ = BatchJoin(ctx, db, "u.id", "cs", KeyTimezone)
	}
	if got := counter.probes.Load(); got != 1 {
		t.Fatalf("probe ran %d times for one *sql.DB, want 1", got)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	_ = Available(ctx, tx)
	_ = Available(ctx, tx)
	if got := counter.probes.Load(); got != 3 {
		t.Fatalf("probe count after two tx calls = %d, want 3 (transactions are not cached)", got)
	}

	other := stdlib.OpenDB(*cfg)
	defer other.Close()
	_ = Available(ctx, other)
	_ = Available(ctx, other)
	if got := counter.probes.Load(); got != 4 {
		t.Fatalf("probe count after a second pool = %d, want 4", got)
	}
}
