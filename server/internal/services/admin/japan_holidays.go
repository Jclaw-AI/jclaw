package admin

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/transform"
)

const (
	japanHolidayCSVURL    = "https://www8.cao.go.jp/chosei/shukujitsu/syukujitsu.csv"
	japanHolidayNoticeURL = "https://www8.cao.go.jp/chosei/shukujitsu/gaiyou.html"
	japanHolidaySource    = "cao.go.jp"
)

var japanHolidayEnglishNames = map[string]string{
	"元日":     "New Year's Day",
	"成人の日":   "Coming of Age Day",
	"建国記念の日": "National Foundation Day",
	"天皇誕生日":  "Emperor's Birthday",
	"春分の日":   "Vernal Equinox Day",
	"昭和の日":   "Showa Day",
	"憲法記念日":  "Constitution Memorial Day",
	"みどりの日":  "Greenery Day",
	"こどもの日":  "Children's Day",
	"海の日":    "Marine Day",
	"山の日":    "Mountain Day",
	"敬老の日":   "Respect for the Aged Day",
	"秋分の日":   "Autumnal Equinox Day",
	"スポーツの日": "Sports Day",
	"文化の日":   "Culture Day",
	"勤労感謝の日": "Labor Thanksgiving Day",
	"休日":     "Holiday",
}

func fetchOfficialJapanCalendar(ctx context.Context, client *http.Client, year int) ([]map[string]any, error) {
	calendars, err := fetchOfficialJapanCalendars(ctx, client)
	if err != nil {
		return nil, err
	}
	items := calendars[year]
	if len(items) == 0 {
		return nil, fmt.Errorf("日本 %d 年官方节假日尚未由内阁府公布", year)
	}
	return items, nil
}

func fetchOfficialJapanCalendars(ctx context.Context, client *http.Client) (map[int][]map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, japanHolidayCSVURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "JClaw-HolidaySync/1.0")
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("内閣府 CSV HTTP %d", res.StatusCode)
	}
	return parseOfficialJapanCalendars(transform.NewReader(res.Body, japanese.ShiftJIS.NewDecoder()))
}

func parseOfficialJapanCalendar(reader io.Reader, year int) ([]map[string]any, error) {
	calendars, err := parseOfficialJapanCalendars(reader)
	if err != nil {
		return nil, err
	}
	items := calendars[year]
	if len(items) == 0 {
		return nil, fmt.Errorf("日本 %d 年官方节假日尚未由内阁府公布", year)
	}
	return items, nil
}

func parseOfficialJapanCalendars(reader io.Reader) (map[int][]map[string]any, error) {
	records, err := csv.NewReader(reader).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("解析内閣府 CSV: %w", err)
	}
	calendars := map[int][]map[string]any{}
	for _, record := range records {
		if len(record) < 2 {
			continue
		}
		day, err := time.Parse("2006/1/2", strings.TrimSpace(strings.TrimPrefix(record[0], "\ufeff")))
		if err != nil {
			continue
		}
		name := strings.TrimSpace(record[1])
		if name == "" {
			continue
		}
		nameEN := japanHolidayEnglishNames[name]
		if nameEN == "" {
			nameEN = name
		}
		year := day.Year()
		calendars[year] = append(calendars[year], map[string]any{
			"date": day.Format("2006-01-02"), "name": name, "name_en": nameEN,
			"country": "JP", "source": japanHolidaySource, "holiday_type": "public",
			"day_type": "holiday", "notice_url": japanHolidayNoticeURL, "official_year": year,
		})
	}
	return calendars, nil
}

func (s *Service) reconcileCurrentJapanCalendar(ctx context.Context) error {
	loc := time.FixedZone("JST", 9*3600)
	currentYear := time.Now().In(loc).Year()
	calendars, err := fetchOfficialJapanCalendars(ctx, &http.Client{Timeout: 15 * time.Second})
	if err != nil {
		return err
	}
	holidayRows, raw, err := s.loadHolidays()
	if err != nil {
		return err
	}
	if raw == nil {
		raw = map[string]any{}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	years := []int{}
	added, updated, removed := 0, 0, 0
	for year := currentYear - 1; year <= currentYear+1; year++ {
		items := calendars[year]
		if len(items) == 0 {
			continue
		}
		var newlyAdded []map[string]any
		var updatedForYear, removedForYear int
		holidayRows, newlyAdded, updatedForYear, removedForYear = reconcileSyncedHolidays(
			holidayRows, items, year, []string{"JP"}, "approved", now,
		)
		years = append(years, year)
		added += len(newlyAdded)
		updated += updatedForYear
		removed += removedForYear
	}
	if len(years) == 0 {
		return fmt.Errorf("内閣府 CSV 不含 %d 至 %d 年节假日", currentYear-1, currentYear+1)
	}
	raw["last_japan_calendar_reconciled_at"] = now
	raw["last_japan_calendar_years"] = years
	raw["last_japan_calendar_added"] = added
	raw["last_japan_calendar_updated"] = updated
	raw["last_japan_calendar_removed"] = removed
	return s.saveHolidays(raw, holidayRows, "last_updated_at", now)
}
