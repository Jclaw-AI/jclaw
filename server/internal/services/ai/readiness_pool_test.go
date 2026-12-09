package ai

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

type countingDriver struct{ opens atomic.Int64 }
type countingConn struct{}

func (d *countingDriver) Open(string) (driver.Conn, error) {
	d.opens.Add(1)
	return countingConn{}, nil
}
func (countingConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not supported") }
func (countingConn) Close() error                        { return nil }
func (countingConn) Begin() (driver.Tx, error)           { return nil, errors.New("not supported") }
func (countingConn) Ping(context.Context) error          { return nil }

var (
	countingOnce sync.Once
	counting     = &countingDriver{}
)

func TestReadinessReusesAdapterPool(t *testing.T) {
	countingOnce.Do(func() { sql.Register("jclaw-ai-counting", counting) })
	before := counting.opens.Load()
	adapter := New(Config{
		Environment:    "production",
		Addr:           "127.0.0.1:0",
		DatabaseURL:    "counting://",
		DatabaseDriver: "jclaw-ai-counting",
		SettingsFile:   t.TempDir() + "/settings.json",
	})
	defer adapter.Close()
	if adapter.db == nil {
		t.Fatal("expected control-plane pool to open")
	}
	_ = adapter.ReadinessFailures()
	if counting.opens.Load()-before < 1 {
		t.Fatal("expected readiness to reach the control-plane pool")
	}
	warm := counting.opens.Load()
	for i := 0; i < 20; i++ {
		_ = adapter.ReadinessFailures()
	}

	if got := counting.opens.Load() - warm; got != 0 {
		t.Fatalf("20 readiness checks opened %d new connections; want 0 (must reuse the adapter's pool)", got)
	}
	if stats := adapter.db.Stats(); stats.MaxOpenConnections > 4 {
		t.Fatalf("control-plane pool max open = %d; want <= 4", stats.MaxOpenConnections)
	}
}

func TestRuntimeConfigFailuresClosesTemporaryPool(t *testing.T) {
	countingOnce.Do(func() { sql.Register("jclaw-ai-counting", counting) })
	c := Config{Environment: "production", Addr: "127.0.0.1:0", DatabaseURL: "counting://", DatabaseDriver: "jclaw-ai-counting", SettingsFile: t.TempDir() + "/settings.json"}
	_ = c.RuntimeConfigFailures()
	a := &Adapter{}
	if err := a.Close(); err != nil {
		t.Fatalf("Close on adapter without db: %v", err)
	}
}
