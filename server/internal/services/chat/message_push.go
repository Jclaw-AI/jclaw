package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (s *Service) fanoutChatMessageToLocalMembers(channelID, sender, text string, hasFiles bool, postID string, createAt int64, clientMessageID string) {
	channelID = strings.TrimSpace(channelID)
	if channelID == "" || s.store == nil || !s.chatMessageFanoutEnabled() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	s.postDesktopChatReconcile(ctx)
	members, source, err := s.resolveLocalFanoutMembers(ctx, channelID)
	if err != nil {
		log.Printf("[jclaw-chat] fanout delivery_result=member_lookup_failed source=local channel=%s post=%s error=%v", channelID, postID, err)
		return
	}
	log.Printf("[jclaw-chat] fanout member_lookup=success source=%s channel=%s post=%s members=%d", source, channelID, postID, len(members))
	s.fanoutChatMessageToRecipients(ctx, members, channelID, sender, text, hasFiles, postID, createAt, clientMessageID)
}

func (s *Service) fanoutMattermostChatMessage(client mattermostUserClient, channelID, sender, text string, hasFiles bool, postID string, createAt int64, clientMessageID string) {
	if !s.chatMessageFanoutEnabled() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	s.postDesktopChatReconcile(ctx)
	members, source, err := s.resolveMattermostFanoutMembers(ctx, client, channelID)
	if err != nil {
		log.Printf("[jclaw-chat] fanout delivery_result=member_lookup_failed source=mattermost channel=%s post=%s error=%v", channelID, postID, err)
		return
	}
	log.Printf("[jclaw-chat] fanout member_lookup=success source=%s channel=%s post=%s members=%d", source, channelID, postID, len(members))
	members = s.mattermostFanoutCompanyGate(ctx, client, channelID, members)
	s.fanoutChatMessageToRecipients(ctx, members, channelID, sender, text, hasFiles, postID, createAt, clientMessageID)
}

func (s *Service) mattermostFanoutCompanyGate(ctx context.Context, client mattermostUserClient, channelID string, members []string) []string {
	split, err := s.companiesSplit(ctx)
	if err == nil && !split {
		return members
	}
	channelType, teamID := "O", ""
	if err == nil {
		lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		channel, lookupErr := client.channel(lookupCtx, channelID)
		cancel()
		if lookupErr == nil {
			channelType, teamID = channel.Type, channel.TeamID
		} else {
			log.Printf("[jclaw-chat] fanout company_gate=channel_lookup_failed channel=%s error=%v", channelID, lookupErr)
		}
	}
	return s.fanoutRecipientsForCompany(ctx, members, channelType, teamID)
}

func (s *Service) resolveMattermostFanoutMembers(ctx context.Context, client mattermostUserClient, channelID string) ([]string, string, error) {
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		profiles, err := client.channelMembers(attemptCtx, channelID)
		cancel()
		if err == nil {
			members := make([]string, 0, len(profiles))
			for _, profile := range profiles {
				if username := normalizeUsername(profile.Username); username != "" {
					members = append(members, username)
				}
			}
			members = uniquePresenceNames(members, 2000)
			return members, "mattermost_api", nil
		}
		lastErr = err
		log.Printf("[jclaw-chat] fanout member_lookup=retry source=mattermost channel=%s attempt=%d error=%v", channelID, attempt, err)
		if attempt < 3 {
			select {
			case <-ctx.Done():
				attempt = 3
			case <-time.After(time.Duration(attempt) * 100 * time.Millisecond):
			}
		}
	}
	return nil, "", lastErr
}

func (s *Service) resolveLocalFanoutMembers(ctx context.Context, channelID string) ([]string, string, error) {
	var lastErr error
	for attempt := 1; attempt <= 2; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		members, err := s.store.ChannelMembers(attemptCtx, channelID)
		cancel()
		if err == nil {
			return members, "local_store", nil
		}
		lastErr = err
	}
	return nil, "", lastErr
}

func (s *Service) postDesktopChatReconcile(ctx context.Context) {
	eventsURL := strings.TrimRight(strings.TrimSpace(s.config.EventsURL), "/")
	token := strings.TrimSpace(s.config.InternalEventToken)
	if eventsURL == "" || token == "" {
		return
	}
	encoded := []byte(`{"kind":"chat-reconcile"}`)
	var lastErr error
	for attempt := 1; attempt <= 2; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
		req, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, eventsURL+"/api/internal/desktop-events", bytes.NewReader(encoded))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("X-JClaw-Internal-Token", token)
			resp, requestErr := (&http.Client{Timeout: 750 * time.Millisecond}).Do(req)
			if requestErr == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
				_ = resp.Body.Close()
				if resp.StatusCode >= 200 && resp.StatusCode < 300 {
					cancel()
					log.Printf("[jclaw-chat] fanout reconcile_result=accepted attempt=%d", attempt)
					return
				}
				lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			} else {
				lastErr = requestErr
			}
		} else {
			lastErr = err
		}
		cancel()
		if attempt < 2 {
			select {
			case <-ctx.Done():
				attempt = 2
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	log.Printf("[jclaw-chat] fanout reconcile_result=failed attempts=2 error=%v", lastErr)
}

func (s *Service) chatMessageFanoutEnabled() bool {
	desktopEnabled := strings.TrimSpace(s.config.EventsURL) != "" && strings.TrimSpace(s.config.InternalEventToken) != ""
	mobileEnabled := s.config.MessagePushEnabled && strings.TrimSpace(s.config.WorkerURL) != ""
	return desktopEnabled || mobileEnabled
}

func (s *Service) fanoutChatMessageToRecipients(ctx context.Context, members []string, channelID, sender, text string, hasFiles bool, postID string, createAt int64, clientMessageID string) {
	senderLc := strings.ToLower(strings.TrimSpace(sender))
	recipients := make([]string, 0, len(members))
	seen := map[string]struct{}{}
	for _, member := range members {
		username := strings.ToLower(strings.TrimSpace(member))
		if username == "" || username == senderLc {
			continue
		}
		if _, exists := seen[username]; exists {
			continue
		}
		seen[username] = struct{}{}
		recipients = append(recipients, username)
	}
	if len(recipients) == 0 {
		return
	}
	body := strings.TrimSpace(text)
	if body == "" && hasFiles {
		body = "发来一个附件"
	}
	if r := []rune(body); len(r) > 80 {
		body = string(r[:80]) + "…"
	}
	postID = strings.TrimSpace(postID)
	clientMessageID = strings.TrimSpace(clientMessageID)
	if createAt <= 0 {
		createAt = time.Now().UnixMilli()
	}
	deepLink := "/app/?tab=chat&channel=" + url.QueryEscape(channelID)
	if postID != "" {
		deepLink += "&post=" + url.QueryEscape(postID)
	}
	eventID := "chat:" + postID
	if postID == "" {
		eventID = "chat-client:" + clientMessageID
	}
	payload := map[string]any{
		"recipients":    recipients,
		"title":         sender,
		"body":          body,
		"message":       text,
		"has_files":     hasFiles,
		"kind":          "chat-message",
		"event_id":      eventID,
		"post_id":       postID,
		"client_msg_id": clientMessageID,
		"create_at":     createAt,
		"preview":       body,
		"tag":           "chat-" + channelID,
		"threadId":      "chat-" + channelID,
		"collapseId":    "chat-" + channelID,
		"sound":         "default",
		"highPriority":  true,
		"channel_id":    channelID,
		"sender":        sender,
		"url":           deepLink,
		"data": map[string]any{
			"kind":          "chat-message",
			"event_id":      eventID,
			"channel_id":    channelID,
			"post_id":       postID,
			"client_msg_id": clientMessageID,
			"create_at":     createAt,
			"message":       text,
			"has_files":     hasFiles,

			"sender": sender,
			"url":    deepLink,
		},
	}
	s.postDesktopChatEvent(ctx, recipients, payload)
	if s.config.MessagePushEnabled {
		s.postMobileChatPush(ctx, payload)
	}
}

func (s *Service) postDesktopChatEvent(ctx context.Context, recipients []string, payload map[string]any) {
	eventsURL := strings.TrimRight(strings.TrimSpace(s.config.EventsURL), "/")
	token := strings.TrimSpace(s.config.InternalEventToken)
	if eventsURL == "" || token == "" {
		return
	}
	encoded, err := json.Marshal(map[string]any{
		"kind":       "chat-message",
		"recipients": recipients,
		"payload":    payload,
	})
	if err != nil {
		return
	}
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, eventsURL+"/api/internal/desktop-events", bytes.NewReader(encoded))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-JClaw-Internal-Token", token)
	startedAt := time.Now()
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		log.Printf("[jclaw-chat] fanout delivery_result=transport_failed channel=%v recipients=%d elapsed_ms=%d error=%v", payload["channel_id"], len(recipients), time.Since(startedAt).Milliseconds(), err)
		return
	}
	defer resp.Body.Close()
	responseBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Printf("[jclaw-chat] fanout delivery_result=rejected channel=%v recipients=%d status=%d elapsed_ms=%d", payload["channel_id"], len(recipients), resp.StatusCode, time.Since(startedAt).Milliseconds())
		return
	}
	var result struct {
		Delivered int `json:"delivered"`
	}
	_ = json.Unmarshal(responseBody, &result)
	log.Printf("[jclaw-chat] fanout delivery_result=accepted channel=%v recipients=%d connections=%d elapsed_ms=%d", payload["channel_id"], len(recipients), result.Delivered, time.Since(startedAt).Milliseconds())
}

func (s *Service) postMobileChatPush(ctx context.Context, payload map[string]any) {
	if err := s.dispatchMobileChatPush(ctx, payload); err != nil {
		log.Printf("[jclaw-chat] message push dispatch failed: %v", err)
	}
}

func (s *Service) dispatchMobileChatPush(ctx context.Context, payload map[string]any) error {
	base := strings.TrimRight(strings.TrimSpace(s.config.WorkerURL), "/")
	if base == "" {
		return nil
	}
	token := strings.TrimSpace(s.config.PushDispatchToken)
	if token == "" {
		return fmt.Errorf("JCLAW_PUSH_DISPATCH_TOKEN 未配置，worker 会拒绝推送")
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/push/dispatch", bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Push-Dispatch-Token", token)
	resp, err := (&http.Client{Timeout: 6 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		return fmt.Errorf("worker 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	return nil
}
