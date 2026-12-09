package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type PushHistoryFilter struct {
	Limit    int
	Scope    string
	Status   string
	Username string
	Query    string
}

type PushWindowStats struct {
	Start                    time.Time      `json:"start"`
	End                      time.Time      `json:"end"`
	LogicalPushes            int64          `json:"logical_pushes"`
	ActiveRecipients         int64          `json:"active_recipients"`
	PushesPerActiveRecipient float64        `json:"pushes_per_active_recipient"`
	CriticalDelayP50MS       float64        `json:"critical_delay_p50_ms"`
	CriticalDelayP95MS       float64        `json:"critical_delay_p95_ms"`
	CriticalDelayMaxMS       float64        `json:"critical_delay_max_ms"`
	MergedCount              int64          `json:"merged_count"`
	SuppressedCount          int64          `json:"suppressed_count"`
	DigestCount              int64          `json:"digest_count"`
	PolicyActions            map[string]int `json:"policy_actions"`
}

func (s *Service) pushWindowStats(ctx context.Context, start, end time.Time) (PushWindowStats, error) {
	out := PushWindowStats{Start: start.UTC(), End: end.UTC(), PolicyActions: map[string]int{}}
	if s.db == nil {
		return out, errors.New("push convergence stats require PostgreSQL")
	}
	err := s.db.QueryRowContext(ctx, `
WITH logical AS (
 SELECT DISTINCT p.id,lower(r->>'username') username
 FROM push_history_events p
 CROSS JOIN LATERAL jsonb_array_elements(COALESCE(p.payload->'results','[]'::jsonb)) r
 WHERE p.event='dispatch' AND r->>'status'='sent' AND p.created_at >= $1 AND p.created_at < $2
)
SELECT count(*),count(DISTINCT username),COALESCE(count(*)::float8/NULLIF(count(DISTINCT username),0),0)
FROM logical`, start, end).Scan(&out.LogicalPushes, &out.ActiveRecipients, &out.PushesPerActiveRecipient)
	if err != nil {
		return out, err
	}
	_ = s.db.QueryRowContext(ctx, `
SELECT COALESCE(percentile_cont(.5) WITHIN GROUP (ORDER BY extract(epoch FROM (released_at-scheduled_at))*1000),0),
       COALESCE(percentile_cont(.95) WITHIN GROUP (ORDER BY extract(epoch FROM (released_at-scheduled_at))*1000),0),
       COALESCE(max(extract(epoch FROM (released_at-scheduled_at))*1000),0)
FROM push_history_events
WHERE event='dispatch' AND priority='critical' AND created_at >= $1 AND created_at < $2
  AND released_at IS NOT NULL AND scheduled_at IS NOT NULL`, start, end).Scan(&out.CriticalDelayP50MS, &out.CriticalDelayP95MS, &out.CriticalDelayMaxMS)
	rows, err := s.db.QueryContext(ctx, `SELECT policy_action,count(*) FROM push_history_events WHERE created_at >= $1 AND created_at < $2 AND policy_action <> '' GROUP BY policy_action`, start, end)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var action string
		var count int
		if err := rows.Scan(&action, &count); err != nil {
			return out, err
		}
		out.PolicyActions[action] = count
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if err := rows.Close(); err != nil {
		return out, err
	}
	err = s.db.QueryRowContext(ctx, `
SELECT COALESCE(sum(GREATEST(jsonb_array_length(event_ids)-1,0)),0),
       count(*) FILTER (WHERE state='cancelled'),
       count(*) FILTER (WHERE policy_action='digest')
FROM notification_push_intents WHERE created_at >= $1 AND created_at < $2`, start, end).Scan(&out.MergedCount, &out.SuppressedCount, &out.DigestCount)
	return out, err
}

func comparePushWindows(before, after PushWindowStats) map[string]any {
	totalReduction := 0.0
	if before.LogicalPushes > 0 {
		totalReduction = float64(before.LogicalPushes-after.LogicalPushes) * 100 / float64(before.LogicalPushes)
	}
	perRecipientReduction := 0.0
	if before.PushesPerActiveRecipient > 0 {
		perRecipientReduction = (before.PushesPerActiveRecipient - after.PushesPerActiveRecipient) * 100 / before.PushesPerActiveRecipient
	}
	return map[string]any{
		"before": before, "after": after,
		"reduction_percent":               perRecipientReduction,
		"per_recipient_reduction_percent": perRecipientReduction,
		"total_reduction_percent":         totalReduction,
		"acceptance_metric":               "pushes_per_active_recipient",
		"target_percent":                  50, "target_met": perRecipientReduction > 50,
	}
}

func (s *Service) appendPushHistory(entry map[string]any) error {
	if s.pushHistory != nil {
		return s.pushHistory.Append(context.Background(), entry)
	}
	file := strings.TrimSpace(s.config.PushHistoryFile)
	if file == "" {
		return nil
	}
	now := time.Now().UTC()
	if stringFromAny(entry["id"]) == "" {
		entry["id"] = "push-" + now.Format("20060102T150405.000000000")
	}
	if stringFromAny(entry["at"]) == "" {
		entry["at"] = now.Format(time.RFC3339Nano)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	body, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	fh, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer fh.Close()
	_, err = fh.Write(append(body, '\n'))
	return err
}

func (s *Service) listPushHistory(filter PushHistoryFilter) ([]map[string]any, error) {
	if s.pushHistory != nil {
		return s.pushHistory.List(context.Background(), filter)
	}
	filter = normalizePushHistoryFilter(filter)
	rows, err := readPushHistoryFile(s.config.PushHistoryFile)
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for i := len(rows) - 1; i >= 0; i-- {
		row := rows[i]
		if filter.Scope != "" && normalizeUsername(stringFromAny(row["scope"])) != filter.Scope {
			continue
		}
		if filter.Status != "" && normalizeUsername(stringFromAny(row["status"])) != filter.Status {
			continue
		}
		if filter.Username != "" && normalizeUsername(stringFromAny(row["username"])) != filter.Username {
			if !pushHistoryRecipientsContain(row["recipients"], filter.Username) {
				continue
			}
		}
		if filter.Query != "" {
			body, _ := json.Marshal(row)
			if !strings.Contains(strings.ToLower(string(body)), filter.Query) {
				continue
			}
		}
		out = append(out, row)
		if len(out) >= filter.Limit {
			break
		}
	}
	return out, nil
}

func readPushHistoryFile(file string) ([]map[string]any, error) {
	file = strings.TrimSpace(file)
	if file == "" {
		return []map[string]any{}, nil
	}
	fh, err := os.Open(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []map[string]any{}, nil
		}
		return nil, err
	}
	defer fh.Close()
	scanner := bufio.NewScanner(fh)
	scanner.Buffer(make([]byte, 1024), 2*1024*1024)
	out := []map[string]any{}
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err == nil && len(row) > 0 {
			out = append(out, row)
		}
	}
	return out, scanner.Err()
}

func pushHistoryRecipientsContain(value any, username string) bool {
	username = normalizeUsername(username)
	for _, item := range stringSliceFromAny(value) {
		if normalizeUsername(item) == username {
			return true
		}
	}
	return false
}

func (s *Service) pushLogStats(ctx context.Context) map[string]any {
	tokens, err := s.push.ListTokens(ctx)
	if err != nil {
		tokens = []PushTokenRecord{}
	}
	users := map[string]struct{}{}
	for _, token := range tokens {
		if username := normalizeUsername(token.Username); username != "" {
			users[username] = struct{}{}
		}
	}
	recent, _ := s.listPushHistory(PushHistoryFilter{Limit: 200})
	failures := 0
	for _, entry := range recent {
		status := normalizeUsername(stringFromAny(entry["status"]))
		if status == "failed" || status == "partial" {
			failures++
		}
	}
	health, _ := s.listPushHistory(PushHistoryFilter{Limit: 1, Scope: "healthcheck"})
	var latestHealthcheck any
	if len(health) > 0 {
		latestHealthcheck = health[0]
	}
	stats := map[string]any{
		"active_subscriptions": len(tokens),
		"active_users":         len(users),
		"recent_failures":      failures,
		"latest_healthcheck":   latestHealthcheck,
	}
	if s.pushIntents != nil {
		stats["intent_queue"] = s.pushIntentQueueHealth(ctx, time.Now().UTC())
	}
	return stats
}

func (s *Service) pushIntentQueueHealth(ctx context.Context, now time.Time) map[string]any {
	result := map[string]any{"pending": 0, "processing": 0, "oldest_active_age_seconds": 0, "age_sla_seconds": int64(s.config.NotificationIntentMaxAge.Seconds()), "age_sla_breached": false}
	if s.db == nil {
		return result
	}
	var pending, processing int64
	var oldest *time.Time
	err := s.db.QueryRowContext(ctx, `
SELECT count(*) FILTER (WHERE state='pending'),count(*) FILTER (WHERE state='processing'),min(created_at)
FROM notification_push_intents WHERE state IN ('pending','processing')`).Scan(&pending, &processing, &oldest)
	if err != nil {
		result["error"] = err.Error()
		return result
	}
	result["pending"] = pending
	result["processing"] = processing
	if oldest != nil {
		age := now.Sub(oldest.UTC())
		if age < 0 {
			age = 0
		}
		result["oldest_active_created_at"] = oldest.UTC()
		result["oldest_active_age_seconds"] = int64(age.Seconds())
		result["age_sla_breached"] = s.config.NotificationIntentMaxAge > 0 && age > s.config.NotificationIntentMaxAge
	}
	return result
}

func pushDispatchStatus(results []PushDeliveryResult) string {
	if len(results) == 0 {
		return "skipped"
	}
	sent := 0
	failed := 0
	for _, result := range results {
		switch normalizeUsername(result.Status) {
		case "sent":
			sent++
		case "failed":
			failed++
		}
	}
	if failed > 0 && sent > 0 {
		return "partial"
	}
	if failed > 0 {
		return "failed"
	}
	if sent > 0 {
		return "sent"
	}
	return "skipped"
}

func pushRegisterHistory(record PushDeviceRecord, event string) map[string]any {
	return map[string]any{
		"scope":    "subscription",
		"event":    event,
		"status":   "ok",
		"username": record.Username,
		"provider": record.Provider,
		"platform": record.Platform,
		"at":       time.Now().UTC().Format(time.RFC3339Nano),
	}
}

func sortPushHistoryRows(rows []map[string]any) {
	sort.Slice(rows, func(i, j int) bool {
		return stringFromAny(rows[i]["at"]) > stringFromAny(rows[j]["at"])
	})
}
