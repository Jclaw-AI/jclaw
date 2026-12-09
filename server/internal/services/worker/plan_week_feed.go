package worker

import (
	"strings"
	"time"
)

func planWeekRefID(user, weekOf string) string {
	return "plan:" + normalizeUsername(user) + ":" + weekOf
}

func parsePlanWeekRefID(refID string) (user, weekOf string, ok bool) {
	parts := strings.SplitN(refID, ":", 3)
	if len(parts) != 3 || parts[0] != "plan" || parts[1] == "" || parts[2] == "" {
		return "", "", false
	}
	return parts[1], parts[2], true
}

func planWeekTitleKey(kind string) string {
	return "notif.kind." + kind + ".week.title"
}

func isPlanWeekItem(item NotificationFeedItem) bool {
	if feedCategory(item.Kind) != notifCatPlan || item.RefType != "digest" || stringFromAny(item.Payload["task_id"]) != "" {
		return false
	}
	_, _, ok := parsePlanWeekRefID(item.RefID)
	return ok
}

func planWeekDedupeBucket(now time.Time) string {
	return now.UTC().Truncate(10 * time.Minute).Format("200601021504")
}
