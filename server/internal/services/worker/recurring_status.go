package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"
)

const recurringIndexTTL = 30 * time.Second

var recurringIndex struct {
	mu        sync.Mutex
	byID      map[string]RecurringTask
	loadedAt  time.Time
	refresher func() ([]RecurringTask, error)

	fingerprint string
}

func setRecurringIndex(list []RecurringTask) {
	byID := make(map[string]RecurringTask, len(list))
	for _, t := range list {
		byID[t.ID] = t
	}
	fingerprint := recurringListFingerprint(byID)
	recurringIndex.mu.Lock()
	recurringIndex.byID, recurringIndex.loadedAt, recurringIndex.fingerprint = byID, time.Now(), fingerprint
	recurringIndex.mu.Unlock()
}

func (s *Service) installRecurringIndexRefresher() {
	s.bindRecurringIndex()
	invalidateRecurringIndex()
}

func (s *Service) bindRecurringIndex() {
	refresher := func() ([]RecurringTask, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return s.recurringSnapshotRaw(ctx)
	}
	recurringIndex.mu.Lock()
	recurringIndex.refresher = refresher
	recurringIndex.mu.Unlock()
}

func lookupRecurringTemplate(id string) (RecurringTask, bool) {
	refreshRecurringIndexIfStale()
	recurringIndex.mu.Lock()
	defer recurringIndex.mu.Unlock()
	t, ok := recurringIndex.byID[id]
	return t, ok
}

func refreshRecurringIndexIfStale() {
	recurringIndex.mu.Lock()
	stale := recurringIndex.byID == nil || time.Since(recurringIndex.loadedAt) > recurringIndexTTL
	refresher := recurringIndex.refresher
	recurringIndex.mu.Unlock()
	if stale && refresher != nil {
		if list, err := refresher(); err == nil {
			setRecurringIndex(list)
		}
	}
}

func recurringIndexFingerprint() string {
	refreshRecurringIndexIfStale()
	recurringIndex.mu.Lock()
	defer recurringIndex.mu.Unlock()
	if recurringIndex.byID == nil {
		return "unloaded"
	}
	return recurringIndex.fingerprint
}

func recurringListFingerprint(byID map[string]RecurringTask) string {
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	h := sha256.New()
	for _, id := range ids {
		body, _ := json.Marshal(byID[id])
		_, _ = h.Write(body)
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func applyRecurringStatus(view map[string]any, meta map[string]any, now time.Time) {
	templateID := strings.TrimSpace(stringFromAny(meta["recur_template_id"]))
	if templateID == "" {
		return
	}
	view["recur_template_id"] = templateID
	t, ok := lookupRecurringTemplate(templateID)
	rule := normalizeRecurrence(firstString(t.Recurrence, stringFromAny(meta["recur_kind"])))
	view["recur_rule_label"] = rule
	view["recur_active"] = ok && t.Active
	view["recur_stopped_at"] = nil
	view["recur_next_at"] = nil
	view["recur_state"] = recurringState(t, ok)
	if ok && !t.Active {
		if at, valid := workbenchJSTTime(t.StoppedAt); valid {
			view["recur_stopped_at"] = at
		}
	}
	if ok && t.Active {
		if next := nextRecurringRun(t, now); next != "" {
			view["recur_next_at"] = next
		}
	}
}

func nextRecurringRun(t RecurringTask, now time.Time) string {
	rule := normalizeRecurrence(t.Recurrence)
	if rule == "" {
		return ""
	}
	loc := workerLocation()
	day := now.In(loc)
	start := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
	if last, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(t.LastRun), loc); err == nil && !last.Before(start) {
		start = last.AddDate(0, 0, 1)
	}
	for i := 0; i < 14; i++ {
		candidate := start.AddDate(0, 0, i)
		if shouldRunRecurringOn(candidate, rule) {
			return candidate.Format("2006-01-02")
		}
	}
	return ""
}

func invalidateRecurringIndex() {
	recurringIndex.mu.Lock()
	recurringIndex.loadedAt = time.Time{}
	recurringIndex.byID = nil
	recurringIndex.fingerprint = ""
	recurringIndex.mu.Unlock()
}

func recurringState(t RecurringTask, found bool) string {
	switch {
	case found && t.Active:
		return "active"
	case !found:
		return recurringStopByUser
	case t.StopReason == recurringStopWeekEnd && t.StoppedAt == "":
		return recurringStopWeekEnd
	case t.StopReason == "" && t.StoppedAt == "" && strings.TrimSpace(t.PlanKind) != "":
		return recurringStopWeekEnd
	}
	return recurringStopByUser
}
