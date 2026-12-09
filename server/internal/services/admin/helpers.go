package admin

import (
	"strings"
	"time"
)

func isSyncedHolidaySource(source string) bool {
	return source == "nager.date" || source == legacyHolidayAutoSource || source == japanHolidaySource
}

var adminJST = time.FixedZone("JST", 9*60*60)

func jstLocation() *time.Location { return adminJST }

func nullableString(value any) any {
	text := strings.TrimSpace(stringFromAny(value))
	if text == "" {
		return nil
	}
	return text
}
func uniqueStrings(values []string) []string {
	seen := map[string]struct{}{}
	out := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}
