package chat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/llmconfig"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/llmcontrol"
)

func (s *Service) handleAIChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}

	if identity, ok := s.sessionIdentity(r); ok && identity.Username != "" &&
		s.restrictionFor(r.Context(), identity.Username).TaskOnly {
		writeJSON(w, http.StatusOK, map[string]any{"error": taskOnlyChatError})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	reply, model, err := s.generateAIReply(r, body)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reply": reply, "model": model, "runtime": false})
}

func (s *Service) handleAIChatStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	reply, model, err := s.generateAIReply(r, body)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	writeSSE(w, map[string]any{"chunk": reply, "done": false})
	writeSSE(w, map[string]any{"chunk": "", "done": true, "full": reply, "model": model, "runtime": false})
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (s *Service) generateAIReply(r *http.Request, body map[string]any) (string, string, error) {
	return s.generateAIReplyContext(r.Context(), body)
}

func (s *Service) generateAIReplyContext(ctx context.Context, body map[string]any, override ...*aiUpstream) (string, string, error) {
	payload, err := s.buildAICompletionPayload(body)
	if err != nil {
		return "", "", err
	}

	var chain []*aiUpstream
	if len(override) > 0 && override[0] != nil {
		chain = []*aiUpstream{override[0]}
	} else {
		chain = s.chatUpstreamChain()
	}
	if len(chain) == 0 {
		chain = []*aiUpstream{nil}
	}
	var lastErr error
	for _, upstream := range chain {
		applyUpstreamModel(payload, s.config.AIModel, upstream)
		for attempt := 0; attempt < 2; attempt++ {
			raw, err := s.postAICompletion(ctx, payload, upstream)
			if err != nil {
				lastErr = err
				continue
			}
			reply := cleanAIReply(extractAIReply(raw))
			if reply == "" {
				lastErr = fmt.Errorf("AI response did not include reply text")
				continue
			}
			model := firstString(chatAnyString(raw["model"]), upstreamModelName(upstream, s.config.AIModel))
			return reply, model, nil
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no usable chat upstream")
	}
	return "", "", lastErr
}

func upstreamModelName(u *aiUpstream, fallback string) string {
	if u != nil && strings.TrimSpace(u.model) != "" {
		return strings.TrimSpace(u.model)
	}
	return fallback
}

type aiUpstream struct {
	base     string
	key      string
	model    string
	protocol string
}

func llmRouteUpstream(binding *llmcontrol.RouteBinding) *aiUpstream {
	if binding == nil {
		return nil
	}
	return &aiUpstream{
		base:     strings.TrimSpace(binding.Primary.BaseURL),
		key:      strings.TrimSpace(binding.Primary.APIKey),
		model:    strings.TrimSpace(binding.Primary.ModelKey),
		protocol: strings.TrimSpace(binding.Primary.Protocol),
	}
}

func llmRouteFallbackUpstream(binding *llmcontrol.RouteBinding) *aiUpstream {
	if binding == nil || binding.Fallback == nil {
		return nil
	}
	return &aiUpstream{
		base:     strings.TrimSpace(binding.Fallback.BaseURL),
		key:      strings.TrimSpace(binding.Fallback.APIKey),
		model:    strings.TrimSpace(binding.Fallback.ModelKey),
		protocol: strings.TrimSpace(binding.Fallback.Protocol),
	}
}

func (s *Service) chatUpstreamChain() []*aiUpstream {
	chain := []*aiUpstream{}
	seen := map[string]bool{}
	add := func(u *aiUpstream) {
		if u == nil || u.base == "" {
			return
		}
		k := u.base + "\x00" + u.model
		if seen[k] {
			return
		}
		seen[k] = true
		chain = append(chain, u)
	}
	if binding, err := llmcontrol.Resolve(context.Background(), s.db, "chat", "main"); err == nil && binding != nil {
		add(llmRouteUpstream(binding))
		add(llmRouteFallbackUpstream(binding))
	}
	if fileUp, ok := s.chatUpstreamFromSettings(); ok {
		add(fileUp)
	}
	return chain
}

func aiUpstreamFromSection(section llmconfig.Section) *aiUpstream {
	return &aiUpstream{
		base:  strings.TrimSpace(section.Base),
		key:   strings.TrimSpace(section.Key),
		model: strings.TrimSpace(section.Model),
	}
}

func applyUpstreamModel(payload map[string]any, fallbackModel string, override *aiUpstream) {
	if override == nil || strings.TrimSpace(override.model) == "" {
		return
	}

	_ = fallbackModel
	payload["model"] = strings.TrimSpace(override.model)
}

func (s *Service) visionUpstream() (*aiUpstream, bool) {
	res := llmconfig.Resolve(context.Background(), llmconfig.Request{
		DB: s.db, SettingsFile: s.config.SettingsFile, Capability: "vision",
	})
	if !res.OK {
		return nil, false
	}
	if res.Source == llmconfig.SourceControlPlane {
		return llmRouteUpstream(res.Route), true
	}
	return aiUpstreamFromSection(res.Section), true
}

func (s *Service) chatUpstream() (*aiUpstream, bool) {

	res := llmconfig.Resolve(context.Background(), llmconfig.Request{
		DB: s.db, SettingsFile: s.config.SettingsFile,
		Capability: "chat", Aliases: []string{"main"},
		SectionName: "chat", InheritSection: "main",
	})
	if !res.OK {
		return nil, false
	}
	if res.Source == llmconfig.SourceControlPlane {
		return llmRouteUpstream(res.Route), true
	}
	if strings.TrimSpace(res.Section.Model) == "" {
		return nil, false
	}
	return aiUpstreamFromSection(res.Section), true
}

func (s *Service) chatUpstreamFromSettings() (*aiUpstream, bool) {
	section, ok := llmconfig.SettingsSection(s.config.SettingsFile, "chat", "main")
	if !ok || strings.TrimSpace(section.Model) == "" {
		return nil, false
	}
	return aiUpstreamFromSection(section), true
}

func (s *Service) buildAICompletionPayload(body map[string]any) (map[string]any, error) {
	messages := []map[string]any{}
	appendMessage := func(msg map[string]any) {
		if msg == nil {
			return
		}
		role := firstString(chatAnyString(msg["role"]), "user")

		switch c := msg["content"].(type) {
		case []map[string]any:
			if len(c) > 0 {
				messages = append(messages, map[string]any{"role": role, "content": c})
			}
			return
		case []any:
			if len(c) > 0 {
				messages = append(messages, map[string]any{"role": role, "content": c})
			}
			return
		}
		content := chatAnyString(msg["content"])
		if strings.TrimSpace(content) == "" {
			return
		}
		messages = append(messages, map[string]any{"role": role, "content": content})
	}
	switch rawMessages := body["messages"].(type) {
	case []any:
		for _, raw := range rawMessages {
			msg, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			appendMessage(msg)
		}
	case []map[string]any:
		for _, msg := range rawMessages {
			appendMessage(msg)
		}
	}
	if len(messages) == 0 {
		if memory := chatAnyString(body["memory"]); memory != "" {
			messages = append(messages, map[string]any{"role": "system", "content": memory})
		}
		message := chatAnyString(body["message"])
		if message == "" {
			return nil, fmt.Errorf("message required")
		}
		messages = append(messages, map[string]any{"role": "user", "content": message})
	}
	payload := map[string]any{
		"model":       firstString(chatAnyString(body["model"]), s.config.AIModel),
		"messages":    messages,
		"stream":      false,
		"temperature": firstNonNilChat(body["temperature"], 0.7),
		"max_tokens":  firstNonNilChat(body["max_tokens"], 2048),
	}
	return payload, nil
}

func (s *Service) postAICompletion(ctx context.Context, payload map[string]any, override ...*aiUpstream) (map[string]any, error) {
	base := strings.TrimRight(strings.TrimSpace(s.config.AIBaseURL), "/")
	apiKey := strings.TrimSpace(s.config.AIAPIKey)

	protocol := ""
	if len(override) > 0 && override[0] != nil && strings.TrimSpace(override[0].base) != "" {
		applyUpstreamModel(payload, s.config.AIModel, override[0])
		base = strings.TrimRight(strings.TrimSpace(override[0].base), "/")
		apiKey = strings.TrimSpace(override[0].key)
		protocol = override[0].protocol
	}
	if base == "" {
		return nil, fmt.Errorf("JCLAW_CHAT_AI_BASE_URL is not configured")
	}

	if isAnthropicProtocol(protocol) {
		return s.postAnthropicMessages(ctx, base, apiKey, payload)
	}
	target, err := aiCompletionURL(base)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(aiCompletionProviderPayload(target, payload))
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	res, err := (&http.Client{Timeout: 120 * time.Second}).Do(req)
	if err != nil {
		logAICompletionFailure(ctx, target, payload, 0, err)
		return nil, &aiCompletionTransportError{cause: err}
	}
	defer res.Body.Close()
	rawBody, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	out := map[string]any{}
	_ = json.Unmarshal(rawBody, &out)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		err := aiCompletionStatusError(res.StatusCode)
		logAICompletionFailure(ctx, target, payload, res.StatusCode, err)
		return out, err
	}
	return out, nil
}

func (s *Service) streamAICompletion(ctx context.Context, payload map[string]any, override *aiUpstream, onDelta func(string)) error {
	base := strings.TrimRight(strings.TrimSpace(s.config.AIBaseURL), "/")
	apiKey := strings.TrimSpace(s.config.AIAPIKey)
	protocol := ""
	if override != nil && strings.TrimSpace(override.base) != "" {
		applyUpstreamModel(payload, s.config.AIModel, override)
		base = strings.TrimRight(strings.TrimSpace(override.base), "/")
		apiKey = strings.TrimSpace(override.key)
		protocol = override.protocol
	}
	if base == "" {
		return fmt.Errorf("JCLAW_CHAT_AI_BASE_URL is not configured")
	}

	if isAnthropicProtocol(protocol) {
		resp, err := s.postAnthropicMessages(ctx, base, apiKey, payload)
		if err != nil {
			return err
		}
		text := strings.TrimSpace(chatAnyString(extractAIReply(resp)))
		if text == "" {
			return fmt.Errorf("anthropic response did not include reply text")
		}
		onDelta(text)
		return nil
	}
	target, err := aiCompletionURL(base)
	if err != nil {
		return err
	}
	payload["stream"] = true
	encoded, err := json.Marshal(aiCompletionProviderPayload(target, payload))
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	res, err := (&http.Client{Timeout: 120 * time.Second}).Do(req)
	if err != nil {
		logAICompletionFailure(ctx, target, payload, 0, err)
		return &aiCompletionTransportError{cause: err}
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		err := aiCompletionStatusError(res.StatusCode)
		logAICompletionFailure(ctx, target, payload, res.StatusCode, err)
		return err
	}
	reader := bufio.NewReaderSize(res.Body, 64<<10)
	for {
		line, rerr := reader.ReadString('\n')
		if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "data:") {
			data := strings.TrimSpace(trimmed[5:])
			if data == "[DONE]" {
				break
			}
			var chunk struct {
				Choices []struct {
					Delta struct {
						Content string `json:"content"`
					} `json:"delta"`
				} `json:"choices"`
			}
			if json.Unmarshal([]byte(data), &chunk) == nil && len(chunk.Choices) > 0 {
				if c := chunk.Choices[0].Delta.Content; c != "" {
					onDelta(c)
				}
			}
		}
		if rerr != nil {
			if rerr != io.EOF {
				return rerr
			}
			break
		}
	}
	return nil
}

func sentenceBoundary(s string) int {
	const enders = "。!?！？\n;；…：:"
	for i, r := range s {
		if strings.ContainsRune(enders, r) {
			return i + len(string(r))
		}
	}
	return -1
}

func extractAIReply(payload map[string]any) string {
	choices, _ := payload["choices"].([]any)
	if len(choices) == 0 {
		return firstString(chatAnyString(payload["reply"]), chatAnyString(payload["content"]))
	}
	first, _ := choices[0].(map[string]any)
	message, _ := first["message"].(map[string]any)
	if content := chatAnyString(message["content"]); content != "" {
		return content
	}
	delta, _ := first["delta"].(map[string]any)
	return chatAnyString(delta["content"])
}

func writeSSE(w http.ResponseWriter, value map[string]any) {
	body, _ := json.Marshal(value)
	_, _ = w.Write([]byte("data: "))
	_, _ = w.Write(body)
	_, _ = w.Write([]byte("\n\n"))
}

func chatAnyString(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case nil:
		return ""
	default:
		return strings.TrimSpace(fmt.Sprint(typed))
	}
}

func firstNonNilChat(values ...any) any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func cleanAIReply(value string) string {
	value = regexp.MustCompile(`(?s)<think>.*?</think>`).ReplaceAllString(value, "")
	value = regexp.MustCompile(`(?s)<think>.*`).ReplaceAllString(value, "")
	value = regexp.MustCompile(`(?s)^.*?</think>`).ReplaceAllString(value, "")
	return strings.TrimSpace(value)
}
