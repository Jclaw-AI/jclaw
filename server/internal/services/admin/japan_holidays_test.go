package admin

import (
	"strings"
	"testing"
)

func TestParseOfficialJapanCalendarUsesCabinetOfficeNames(t *testing.T) {
	csv := "国民の祝日・休日月日,国民の祝日・休日名称\n" +
		"2026/9/21,敬老の日\n" +
		"2026/9/22,休日\n" +
		"2026/9/23,秋分の日\n" +
		"2027/1/1,元日\n"
	items, err := parseOfficialJapanCalendar(strings.NewReader(csv), 2026)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("2026 rows=%d, want 3", len(items))
	}
	if got := items[1]; stringFromAny(got["date"]) != "2026-09-22" || stringFromAny(got["name"]) != "休日" {
		t.Fatalf("official citizen-holiday row=%+v", got)
	}
	for _, item := range items {
		if stringFromAny(item["country"]) != "JP" || stringFromAny(item["source"]) != japanHolidaySource {
			t.Fatalf("non-official Japan row: %+v", item)
		}
		if stringFromAny(item["name"]) == "国民の休日" {
			t.Fatalf("third-party holiday label leaked into official rows: %+v", item)
		}
	}
}

func TestOfficialJapanRowsReplaceLegacyProviderLabels(t *testing.T) {
	existing := []map[string]any{
		{"date": "2026-09-22", "country": "JP", "name": "国民の休日", "source": "nager.date", "status": "approved"},
		{"date": "2026-08-15", "country": "JP", "name": "会社休業日", "source": "manual", "status": "approved"},
	}
	pulled := []map[string]any{
		{"date": "2026-09-22", "country": "JP", "name": "休日", "source": japanHolidaySource, "holiday_type": "public"},
	}
	got, _, updated, _ := reconcileSyncedHolidays(existing, pulled, 2026, []string{"JP"}, "approved", "2026-01-01T00:00:00Z")
	if updated != 1 {
		t.Fatalf("updated=%d, want 1", updated)
	}
	byKey := map[string]map[string]any{}
	for _, item := range got {
		byKey[holidayKey(item)] = item
	}
	if stringFromAny(byKey["2026-09-22|JP"]["name"]) != "休日" || stringFromAny(byKey["2026-09-22|JP"]["source"]) != japanHolidaySource {
		t.Fatalf("legacy Japan row was not corrected: %+v", byKey["2026-09-22|JP"])
	}
	if byKey["2026-08-15|JP"] == nil {
		t.Fatal("manual Japan row was removed")
	}
}
