package admin

import (
	"context"
	"log"
	"net/http"
	"time"
)

const legacyHolidayAutoSource = "nager.date:auto"

func (s *Service) StartBackground(ctx context.Context) {
	s.backgroundOnce.Do(func() {
		go func() {
			startupCtx, startupCancel := context.WithTimeout(ctx, 45*time.Second)
			if err := s.reconcileCurrentJapanCalendar(startupCtx); err != nil {
				log.Printf("admin startup Japan holiday reconciliation failed: %v", err)
			}
			startupCancel()
			if !s.config.AutoHolidaySyncEnabled {
				return
			}

			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			s.runBackgroundOnce(ctx)
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					s.runBackgroundOnce(ctx)
				}
			}
		}()
	})
}

func (s *Service) runBackgroundOnce(ctx context.Context) {
	runCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := s.runAutoHolidaySync(runCtx, time.Now().UTC()); err != nil {
		log.Printf("admin auto holiday sync failed: %v", err)
	}
}

func (s *Service) runAutoHolidaySync(ctx context.Context, now time.Time) error {
	if !s.config.AutoHolidaySyncEnabled {
		return nil
	}
	loc := time.FixedZone("JST", 9*3600)
	local := now.In(loc)
	if local.Hour() != s.config.AutoHolidaySyncHour || local.Minute() != s.config.AutoHolidaySyncMinute {
		return nil
	}
	if s.autoHolidaySyncAlreadyRanToday(ctx, local.Format("2006-01-02")) {
		return nil
	}
	return s.syncHolidays(ctx, local.Year(), []string{"JP"})
}

func (s *Service) autoHolidaySyncAlreadyRanToday(ctx context.Context, date string) bool {
	raw, handled, err := s.loadJSONSetting(ctx, holidaysMetaKey)
	if err != nil || !handled || raw == nil {
		return false
	}
	return firstNonEmpty(stringFromAny(raw["last_auto_synced_date"]), stringFromAny(raw["last_synced_date"])) == date
}

func (s *Service) syncHolidays(ctx context.Context, year int, countries []string) error {
	if year <= 0 {
		year = time.Now().Year()
	}
	countries = holidayCountries(countries)
	client := &http.Client{Timeout: 15 * time.Second}
	pulled := []map[string]any{}
	errorsOut := []string{}
	syncedCountries := []string{}
	for _, country := range countries {
		items, err := fetchPublicHolidays(ctx, client, year, country)
		if err != nil {
			errorsOut = append(errorsOut, country+": "+err.Error())
			continue
		}
		pulled = append(pulled, items...)
		syncedCountries = append(syncedCountries, country)
	}
	holidays, raw, err := s.loadHolidays()
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	holidays, _, _, _ = reconcileSyncedHolidays(holidays, pulled, year, syncedCountries, "approved", now)
	if raw == nil {
		raw = map[string]any{}
	}
	raw["last_auto_sync_errors"] = errorsOut
	raw["last_auto_synced_date"] = time.Now().In(time.FixedZone("JST", 9*3600)).Format("2006-01-02")
	raw["last_auto_synced_at"] = now
	raw["last_auto_synced_year"] = year
	raw["last_auto_synced_countries"] = countries
	return s.saveHolidays(raw, holidays, "last_synced_at", now)
}
