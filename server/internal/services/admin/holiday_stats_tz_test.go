package admin

import (
	"testing"
	"time"
)

func TestHolidayStatsUpcomingUsesTokyoDate(t *testing.T) {
	holidays := []map[string]any{
		{"date": "2026-11-04", "status": "approved"},
		{"date": "2026-11-05", "status": "approved"},
		{"date": "2026-11-06", "status": "pending"},
	}
	now := time.Date(2026, 11, 5, 3, 0, 0, 0, jstLocation())
	stats := holidayStatsAt(holidays, now)
	if got := intFromAny(stats["upcoming_approved"]); got != 1 {
		t.Fatalf("upcoming_approved=%d want 1 (only 11-05): %#v", got, stats)
	}
	if intFromAny(stats["approved"]) != 2 || intFromAny(stats["pending"]) != 1 || intFromAny(stats["total"]) != 3 {
		t.Fatalf("counts changed: %#v", stats)
	}
}
