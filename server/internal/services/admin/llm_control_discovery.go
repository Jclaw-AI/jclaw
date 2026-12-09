package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type llmDiscoveredModel struct {
	Key           string         `json:"key"`
	Name          string         `json:"name"`
	Enabled       bool           `json:"enabled"`
	Capabilities  []string       `json:"capabilities"`
	ContextWindow int            `json:"context_window"`
	Metadata      map[string]any `json:"metadata"`
}

func (s *Service) handleLLMControlProviderDiscover(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if s.db == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "llm model discovery requires database-backed admin store"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	provider, models, usedStoredSecret, err := s.discoverLLMProviderModels(r.Context(), body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"provider":           provider,
		"models":             models,
		"count":              len(models),
		"used_stored_secret": usedStoredSecret,
	})
}

func (s *Service) discoverLLMProviderModels(ctx context.Context, payload map[string]any) (map[string]any, []map[string]any, bool, error) {
	providerKey := strings.TrimSpace(stringFromAny(payload["key"]))
	if providerKey == "" {
		providerKey = strings.TrimSpace(stringFromAny(payload["provider_key"]))
	}
	protocol := strings.ToLower(firstNonEmpty(strings.TrimSpace(stringFromAny(payload["protocol"])), "openai_compatible"))
	baseURL := strings.TrimSpace(stringFromAny(payload["base_url"]))
	apiKey := strings.TrimSpace(stringFromAny(payload["api_key"]))
	name := firstNonEmpty(strings.TrimSpace(stringFromAny(payload["name"])), providerKey)
	usedStoredSecret := false

	if baseURL == "" {
		return nil, nil, false, fmt.Errorf("provider base_url required")
	}
	if apiKey == "" && providerKey != "" {
		if stored, err := s.lookupLLMProviderSecret(ctx, providerKey); err == nil && strings.TrimSpace(stored) != "" {
			apiKey = strings.TrimSpace(stored)
			usedStoredSecret = true
		}
	}

	var (
		discovered []llmDiscoveredModel
		err        error
	)
	switch protocol {
	case "openai_compatible":
		modelsURL, urlErr := llmModelsDiscoveryURL(baseURL)
		if urlErr != nil {
			return nil, nil, false, urlErr
		}
		discovered, err = fetchOpenAICompatibleModels(ctx, modelsURL, apiKey)
	case "anthropic":
		modelsURL, urlErr := llmModelsDiscoveryURL(baseURL)
		if urlErr != nil {
			return nil, nil, false, urlErr
		}
		discovered, err = fetchAnthropicModels(ctx, modelsURL, apiKey)
	case "dashscope_asr", "dashscope_realtime", "dashscope_tts":
		discovered = llmStaticProtocolModels(protocol)
	default:
		return nil, nil, false, fmt.Errorf("provider protocol %q does not support auto discovery yet", protocol)
	}
	if err != nil {
		return nil, nil, false, err
	}
	models := make([]map[string]any, 0, len(discovered))
	for _, item := range discovered {
		metadata := llmBuildModelMetadata(protocol, item.Key, item.Metadata)
		models = append(models, map[string]any{
			"provider_key":   providerKey,
			"provider_name":  name,
			"key":            item.Key,
			"name":           item.Name,
			"enabled":        item.Enabled,
			"capabilities":   item.Capabilities,
			"context_window": item.ContextWindow,
			"metadata":       metadata,
		})
	}
	return map[string]any{
		"key":       providerKey,
		"name":      name,
		"protocol":  protocol,
		"base_url":  baseURL,
		"api_key":   "",
		"has_key":   strings.TrimSpace(apiKey) != "",
		"key_saved": usedStoredSecret || strings.TrimSpace(stringFromAny(payload["api_key"])) != "",
	}, models, usedStoredSecret, nil
}

func llmStaticProtocolModels(protocol string) []llmDiscoveredModel {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "dashscope_asr":
		return []llmDiscoveredModel{
			{
				Key:           "paraformer-v2",
				Name:          "Paraformer V2",
				Enabled:       true,
				Capabilities:  []string{"asr"},
				ContextWindow: 0,
				Metadata: map[string]any{
					"discovery_source": "builtin_catalog",
				},
			},
		}
	case "dashscope_realtime":
		return []llmDiscoveredModel{
			{

				Key:           "qwen3.5-omni-flash-realtime",
				Name:          "Qwen3.5 Omni Flash Realtime",
				Enabled:       true,
				Capabilities:  []string{"realtime"},
				ContextWindow: 0,
				Metadata: map[string]any{
					"discovery_source":         "builtin_catalog",
					"voice":                    "Tina",
					"silence_duration_ms":      "1500",
					"input_audio_sample_rate":  "16000",
					"output_audio_sample_rate": "24000",
					"tags":                     []string{"phone", "realtime"},
				},
			},
		}
	case "dashscope_tts":
		return []llmDiscoveredModel{
			{

				Key:           "cosyvoice-v2",
				Name:          "CosyVoice V2",
				Enabled:       true,
				Capabilities:  []string{"tts"},
				ContextWindow: 0,
				Metadata: map[string]any{
					"discovery_source":      "builtin_catalog",
					"voice":                 "longxiaochun_v2",
					"format":                "pcm",
					"sample_rate":           "24000",
					"assistant_format":      "pcm",
					"assistant_sample_rate": "24000",
					"reminder_format":       "wav",
					"reminder_sample_rate":  "24000",
					"rate":                  "1",
					"pitch":                 "1",
					"volume":                "100",
				},
			},
		}
	default:
		return nil
	}
}

func (s *Service) lookupLLMProviderSecret(ctx context.Context, providerKey string) (string, error) {
	if s.db == nil || strings.TrimSpace(providerKey) == "" {
		return "", sql.ErrNoRows
	}
	var apiKey string
	err := s.db.QueryRowContext(ctx, `
SELECT COALESCE(ps.api_key, '')
FROM llm_providers p
LEFT JOIN llm_provider_secrets ps ON ps.provider_id = p.id
WHERE p.key = $1
LIMIT 1`, providerKey).Scan(&apiKey)
	if err != nil {
		return "", err
	}
	return apiKey, nil
}

func llmModelsDiscoveryURL(baseURL string) (string, error) {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return "", fmt.Errorf("provider base_url required")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("provider base_url invalid: %w", err)
	}
	path := strings.TrimRight(parsed.Path, "/")
	switch {
	case path == "":
		parsed.Path = "/v1/models"
	case strings.HasSuffix(path, "/chat/completions"):
		parsed.Path = strings.TrimSuffix(path, "/chat/completions") + "/models"
	case strings.HasSuffix(path, "/responses"):
		parsed.Path = strings.TrimSuffix(path, "/responses") + "/models"
	case strings.HasSuffix(path, "/models"):
		parsed.Path = path
	case strings.HasSuffix(path, "/v1"):
		parsed.Path = path + "/models"
	default:
		parsed.Path = path + "/models"
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String(), nil
}

func fetchAnthropicModels(ctx context.Context, endpoint string, apiKey string) ([]llmDiscoveredModel, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build discovery request: %w", err)
	}
	req.Header.Set("anthropic-version", "2023-06-01")
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("x-api-key", strings.TrimSpace(apiKey))
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	}
	req.Header.Set("Accept", "application/json")
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch provider models failed: %w", err)
	}
	defer res.Body.Close()
	rawBody, _ := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		message := strings.TrimSpace(string(rawBody))
		if message == "" {
			message = res.Status
		}
		return nil, fmt.Errorf("fetch provider models failed: %s", message)
	}
	var payload struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		return nil, fmt.Errorf("decode provider models failed: %w", err)
	}
	out := make([]llmDiscoveredModel, 0, len(payload.Data))
	seen := map[string]struct{}{}
	for _, item := range payload.Data {
		key := strings.TrimSpace(stringFromAny(item["id"]))
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		name := firstNonEmpty(strings.TrimSpace(stringFromAny(item["display_name"])), key)
		out = append(out, llmDiscoveredModel{Key: key, Name: name, Enabled: true})
	}
	return out, nil
}

func fetchOpenAICompatibleModels(ctx context.Context, endpoint string, apiKey string) ([]llmDiscoveredModel, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build discovery request: %w", err)
	}
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	}
	req.Header.Set("Accept", "application/json")
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch provider models failed: %w", err)
	}
	defer res.Body.Close()
	rawBody, _ := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		message := strings.TrimSpace(string(rawBody))
		if message == "" {
			message = res.Status
		}
		return nil, fmt.Errorf("fetch provider models failed: %s", message)
	}

	var payload struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		return nil, fmt.Errorf("decode provider models failed: %w", err)
	}
	out := make([]llmDiscoveredModel, 0, len(payload.Data))
	seen := map[string]struct{}{}
	for _, item := range payload.Data {
		key := strings.TrimSpace(stringFromAny(item["id"]))
		if key == "" {
			key = strings.TrimSpace(stringFromAny(item["name"]))
		}
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		metadata := map[string]any{
			"object":           strings.TrimSpace(stringFromAny(item["object"])),
			"owned_by":         strings.TrimSpace(stringFromAny(item["owned_by"])),
			"discovery_source": "provider_api",
		}
		if created := int64FromAny(item["created"]); created > 0 {
			metadata["created"] = created
		}
		out = append(out, llmDiscoveredModel{
			Key:           key,
			Name:          firstNonEmpty(strings.TrimSpace(stringFromAny(item["name"])), key),
			Enabled:       true,
			Capabilities:  []string{},
			ContextWindow: 0,
			Metadata:      metadata,
		})
	}
	return out, nil
}
