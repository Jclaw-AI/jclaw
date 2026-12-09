package llmcontrol

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
)

type Upstream struct {
	ProviderKey      string
	ProviderName     string
	Protocol         string
	BaseURL          string
	APIKey           string
	ProviderMetadata map[string]any

	ModelKey      string
	ModelName     string
	ModelType     string
	ContextWindow int
	Tags          []string
	ModelMetadata map[string]any
}

type RouteBinding struct {
	BusinessKey string
	DisplayName string
	Enabled     bool
	Status      string
	TimeoutMS   int
	RetryCount  int
	Metadata    map[string]any
	Primary     Upstream
	Fallback    *Upstream
}

const resolveRouteQuery = `
SELECT
  r.capability_key,
  COALESCE(r.display_name, ''),
  r.enabled,
  COALESCE(r.status, 'draft'),
  r.timeout_ms,
  r.retry_count,
  COALESCE(r.metadata, '{}'::jsonb)::text,
  COALESCE(p.key, ''),
  COALESCE(p.name, ''),
  COALESCE(p.protocol, 'openai_compatible'),
  COALESCE(p.base_url, ''),
  COALESCE(p.status, 'draft'),
  COALESCE(p.enabled, false),
  COALESCE(ps.api_key, ''),
  COALESCE(p.metadata, '{}'::jsonb)::text,
  COALESCE(m.key, ''),
  COALESCE(m.name, ''),
  COALESCE(m.enabled, false),
  COALESCE(m.context_window, 0),
  COALESCE(m.metadata, '{}'::jsonb)::text,
  COALESCE(fp.key, ''),
  COALESCE(fp.name, ''),
  COALESCE(fp.protocol, 'openai_compatible'),
  COALESCE(fp.base_url, ''),
  COALESCE(fp.status, 'draft'),
  COALESCE(fp.enabled, false),
  COALESCE(fps.api_key, ''),
  COALESCE(fp.metadata, '{}'::jsonb)::text,
  COALESCE(fm.key, ''),
  COALESCE(fm.name, ''),
  COALESCE(fm.enabled, false),
  COALESCE(fm.context_window, 0),
  COALESCE(fm.metadata, '{}'::jsonb)::text
FROM llm_routes r
LEFT JOIN llm_providers p ON p.id = r.provider_id
LEFT JOIN llm_provider_secrets ps ON ps.provider_id = p.id
LEFT JOIN llm_models m ON m.provider_id = r.provider_id AND m.key = r.primary_model
LEFT JOIN llm_providers fp ON fp.id = r.fallback_provider_id
LEFT JOIN llm_provider_secrets fps ON fps.provider_id = fp.id
LEFT JOIN llm_models fm ON fm.provider_id = r.fallback_provider_id AND fm.key = r.fallback_model
WHERE r.capability_key = $1
LIMIT 1`

func Resolve(ctx context.Context, db *sql.DB, keys ...string) (*RouteBinding, error) {
	if db == nil {
		return nil, nil
	}
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		binding, found, err := resolveOne(ctx, db, key)
		if err != nil {
			return nil, err
		}
		if found {
			return binding, nil
		}
	}
	return nil, nil
}

func resolveOne(ctx context.Context, db *sql.DB, businessKey string) (*RouteBinding, bool, error) {
	row := db.QueryRowContext(ctx, resolveRouteQuery, businessKey)
	var (
		routeKey, displayName, routeStatus, routeMetadataRaw string
		routeEnabled                                         bool
		timeoutMS, retryCount                                int

		providerKey, providerName, protocol, baseURL, providerStatus, apiKey, providerMetadataRaw string
		providerEnabled                                                                           bool
		modelKey, modelName, modelMetadataRaw                                                     string
		modelEnabled                                                                              bool
		contextWindow                                                                             int

		fallbackProviderKey, fallbackProviderName, fallbackProtocol, fallbackBaseURL string
		fallbackProviderStatus, fallbackAPIKey, fallbackProviderMetadataRaw          string
		fallbackProviderEnabled                                                      bool
		fallbackModelKey, fallbackModelName, fallbackModelMetadataRaw                string
		fallbackModelEnabled                                                         bool
		fallbackContextWindow                                                        int
	)
	if err := row.Scan(
		&routeKey,
		&displayName,
		&routeEnabled,
		&routeStatus,
		&timeoutMS,
		&retryCount,
		&routeMetadataRaw,
		&providerKey,
		&providerName,
		&protocol,
		&baseURL,
		&providerStatus,
		&providerEnabled,
		&apiKey,
		&providerMetadataRaw,
		&modelKey,
		&modelName,
		&modelEnabled,
		&contextWindow,
		&modelMetadataRaw,
		&fallbackProviderKey,
		&fallbackProviderName,
		&fallbackProtocol,
		&fallbackBaseURL,
		&fallbackProviderStatus,
		&fallbackProviderEnabled,
		&fallbackAPIKey,
		&fallbackProviderMetadataRaw,
		&fallbackModelKey,
		&fallbackModelName,
		&fallbackModelEnabled,
		&fallbackContextWindow,
		&fallbackModelMetadataRaw,
	); err != nil {
		if err == sql.ErrNoRows {
			return nil, false, nil
		}
		return nil, false, err
	}
	if !routeEnabled || !runtimeStatusUsable(routeStatus) {
		return nil, false, nil
	}
	primary, ok := buildUpstream(
		providerKey,
		providerName,
		protocol,
		baseURL,
		providerStatus,
		providerEnabled,
		apiKey,
		providerMetadataRaw,
		modelKey,
		modelName,
		modelEnabled,
		contextWindow,
		modelMetadataRaw,
	)
	if !ok {
		return nil, false, nil
	}
	binding := &RouteBinding{
		BusinessKey: routeKey,
		DisplayName: displayName,
		Enabled:     routeEnabled,
		Status:      routeStatus,
		TimeoutMS:   timeoutMS,
		RetryCount:  retryCount,
		Metadata:    jsonMap(routeMetadataRaw),
		Primary:     primary,
	}
	if fallback, ok := buildUpstream(
		fallbackProviderKey,
		fallbackProviderName,
		fallbackProtocol,
		fallbackBaseURL,
		fallbackProviderStatus,
		fallbackProviderEnabled,
		fallbackAPIKey,
		fallbackProviderMetadataRaw,
		fallbackModelKey,
		fallbackModelName,
		fallbackModelEnabled,
		fallbackContextWindow,
		fallbackModelMetadataRaw,
	); ok {
		binding.Fallback = &fallback
	}
	return binding, true, nil
}

func buildUpstream(
	providerKey string,
	providerName string,
	protocol string,
	baseURL string,
	providerStatus string,
	providerEnabled bool,
	apiKey string,
	providerMetadataRaw string,
	modelKey string,
	modelName string,
	modelEnabled bool,
	contextWindow int,
	modelMetadataRaw string,
) (Upstream, bool) {
	if strings.TrimSpace(providerKey) == "" || strings.TrimSpace(baseURL) == "" || strings.TrimSpace(modelKey) == "" {
		return Upstream{}, false
	}
	if !providerEnabled || !modelEnabled || !runtimeStatusUsable(providerStatus) {
		return Upstream{}, false
	}
	modelMetadata := jsonMap(modelMetadataRaw)
	return Upstream{
		ProviderKey:      strings.TrimSpace(providerKey),
		ProviderName:     strings.TrimSpace(providerName),
		Protocol:         strings.TrimSpace(protocol),
		BaseURL:          strings.TrimSpace(baseURL),
		APIKey:           strings.TrimSpace(apiKey),
		ProviderMetadata: jsonMap(providerMetadataRaw),
		ModelKey:         strings.TrimSpace(modelKey),
		ModelName:        strings.TrimSpace(modelName),
		ModelType:        metadataString(modelMetadata, "model_type", "type"),
		ContextWindow:    contextWindow,
		Tags:             metadataStrings(modelMetadata, "tags", "labels"),
		ModelMetadata:    modelMetadata,
	}, true
}

func runtimeStatusUsable(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", "draft", "active":
		return true
	case "disabled", "archived":
		return false
	default:
		return true
	}
}

func jsonMap(raw string) map[string]any {
	out := map[string]any{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	if out == nil {
		out = map[string]any{}
	}
	return out
}

func metadataString(metadata map[string]any, keys ...string) string {
	for _, key := range keys {
		value, ok := metadata[key]
		if !ok {
			continue
		}
		if text := strings.TrimSpace(anyString(value)); text != "" {
			return text
		}
	}
	return ""
}

func metadataStrings(metadata map[string]any, keys ...string) []string {
	for _, key := range keys {
		value, ok := metadata[key]
		if !ok {
			continue
		}
		switch typed := value.(type) {
		case []any:
			out := make([]string, 0, len(typed))
			for _, item := range typed {
				if text := strings.TrimSpace(anyString(item)); text != "" {
					out = append(out, text)
				}
			}
			if len(out) > 0 {
				return out
			}
		case []string:
			out := make([]string, 0, len(typed))
			for _, item := range typed {
				if text := strings.TrimSpace(item); text != "" {
					out = append(out, text)
				}
			}
			if len(out) > 0 {
				return out
			}
		case string:
			text := strings.TrimSpace(typed)
			if text != "" {
				return []string{text}
			}
		}
	}
	return nil
}

func anyString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case nil:
		return ""
	default:
		body, _ := json.Marshal(typed)
		return string(body)
	}
}
