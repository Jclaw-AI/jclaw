package chat

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (s *Service) handleChatPushWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	username, ok := s.chatPushSettingsIdentity(w, r)
	if !ok {
		return
	}
	var body struct {
		Enabled *bool   `json:"enabled"`
		URL     *string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Enabled == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "body 必须是 {\"enabled\": true|false, \"url\": \"https://…\"}"})
		return
	}
	sub, _, err := s.pushStore.Get(r.Context(), username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	webhookURL := sub.WebhookURL
	if body.URL != nil {
		webhookURL = strings.TrimSpace(*body.URL)
	}
	if webhookURL != "" {
		normalized, err := s.validateChatPushWebhookURL(r.Context(), webhookURL)
		if err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		webhookURL = normalized
	}
	if *body.Enabled {
		if webhookURL == "" {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "开启 Webhook 需要先填 https 地址"})
			return
		}
		if sub.WebhookSecretEnc == "" {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "开启 Webhook 前请先生成密钥"})
			return
		}
	}
	if _, err := s.pushStore.SetWebhook(r.Context(), username, *body.Enabled, webhookURL); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	s.reconcileChatPush(r.Context(), username)
	s.writeChatPushSettings(w, r, username)
}

func (s *Service) handleChatPushWebhookSecret(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	username, ok := s.chatPushSettingsIdentity(w, r)
	if !ok {
		return
	}
	secret, err := newChatPushWebhookSecret()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	enc, err := s.encryptVaultValue(secret)
	if err != nil {

		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "加密存储不可用,无法生成密钥"})
		return
	}
	sub, err := s.pushStore.SetWebhookSecret(r.Context(), username, enc, chatPushWebhookSecretHint(secret), s.chatPushNow().UTC())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"secret":                   secret,
		"webhook_secret_hint":      sub.WebhookSecretHint,
		"webhook_secret_issued_at": sub.WebhookSecretIssuedAt.In(chatPushJST).Format(time.RFC3339),
		"note":                     "密钥明文只显示这一次,请立刻保存;之后只能重置,不能再查看。重置后旧密钥立即失效",
	})
}

func (s *Service) handleChatPushWebhookTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	username, ok := s.chatPushSettingsIdentity(w, r)
	if !ok {
		return
	}
	sub, _, err := s.pushStore.Get(r.Context(), username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if sub.WebhookURL == "" || sub.WebhookSecretEnc == "" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "请先填 Webhook 地址并生成密钥"})
		return
	}

	if _, err := s.validateChatPushWebhookURL(r.Context(), sub.WebhookURL); err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
		return
	}
	secret, err := s.decryptVaultValue(sub.WebhookSecretEnc)
	if err != nil || strings.TrimSpace(secret) == "" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "密钥无法解密,请重新生成"})
		return
	}
	body, eventID := chatPushWebhookTestBody(username, s.chatPushNow())

	result := s.sendChatPushWebhook(r.Context(), sub.WebhookURL, secret, eventID, body)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          result.ok(),
		"status_code": result.StatusCode,
		"error":       result.Err,
		"latency_ms":  result.Latency.Milliseconds(),
		"event_id":    eventID,
	})
}

func (s *Service) handleChatPushWebhookDeliveries(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	username, ok := s.chatPushSettingsIdentity(w, r)
	if !ok {
		return
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	switch status {
	case "", "pending", "delivered", "failed":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "status 只能是 pending / delivered / failed"})
		return
	}
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "limit 必须是正整数"})
			return
		}
		if n < limit {
			limit = n
		}
	}
	rows, err := s.pushStore.ListDeliveries(r.Context(), username, status, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for _, d := range rows {
		items = append(items, chatPushDeliveryView(d))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Service) chatPushWebhookSettings(r *http.Request, sub chatPushSubscription) map[string]any {
	issued := ""
	if !sub.WebhookSecretIssuedAt.IsZero() {
		issued = sub.WebhookSecretIssuedAt.In(chatPushJST).Format(time.RFC3339)
	}
	stats := map[string]any{"pending": 0, "failed_24h": 0, "last_delivered_at": ""}
	if st, err := s.pushStore.DeliveryStats(r.Context(), sub.Username, s.chatPushNow()); err == nil {
		stats["pending"], stats["failed_24h"] = st.Pending, st.Failed24h
		if !st.LastDeliveredAt.IsZero() {
			stats["last_delivered_at"] = st.LastDeliveredAt.In(chatPushJST).Format(time.RFC3339)
		}
	}
	return map[string]any{
		"webhook_enabled":          sub.WebhookEnabled,
		"webhook_url":              sub.WebhookURL,
		"webhook_secret_hint":      sub.WebhookSecretHint,
		"webhook_secret_issued_at": issued,
		"webhook_stats":            stats,
	}
}
