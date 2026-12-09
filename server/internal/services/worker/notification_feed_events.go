package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"
)

const notificationFeedUpdatedEvent = "notification-feed-updated"

func (s *Service) postNotificationFeedEvent(recipients []string, feedKind string, refType string, refID string) {
	eventsURL := strings.TrimRight(strings.TrimSpace(s.config.EventsURL), "/")
	token := strings.TrimSpace(s.config.InternalEventToken)
	recipients = uniqueUsernames(recipients)
	if eventsURL == "" || token == "" || len(recipients) == 0 {
		return
	}
	payload := map[string]any{
		"kind":      notificationFeedUpdatedEvent,
		"feed_kind": strings.TrimSpace(feedKind),
		"ref_type":  strings.TrimSpace(refType),
		"ref_id":    strings.TrimSpace(refID),
	}
	encoded, err := json.Marshal(map[string]any{
		"kind":       notificationFeedUpdatedEvent,
		"recipients": recipients,
		"payload":    payload,
	})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		eventsURL+"/api/internal/desktop-events",
		bytes.NewReader(encoded),
	)
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-JClaw-Internal-Token", token)
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		log.Printf("worker notification feed event dispatch failed: %v", err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		log.Printf("worker notification feed event dispatch rejected: HTTP %d", resp.StatusCode)
	}
}
