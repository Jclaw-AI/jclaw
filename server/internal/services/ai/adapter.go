package ai

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/llmconfig"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/llmcontrol"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
)

const (
	defaultUpstreamBase = "https://ollama.com/api"
	defaultModel        = "gemma4:31b"
)

type Config struct {
	Environment          string
	Addr                 string
	UpstreamBase         string
	UpstreamKey          string
	FallbackUpstreamBase string
	FallbackUpstreamKey  string
	FallbackModel        string
	LocalAPIKey          string
	DefaultModel         string
	SettingsFile         string
	DatabaseURL          string
	DatabaseDriver       string
	RequestTimeout       time.Duration
	MaxRequestTimeout    time.Duration
	RetryCount           int
}

type Adapter struct {
	config Config
	client *http.Client
	db     *sql.DB
}

type Upstream struct {
	Base   string `json:"base"`
	Key    string `json:"-"`
	Model  string `json:"model"`
	Mode   string `json:"mode"`
	Source string `json:"source"`
}

type Route struct {
	Primary    Upstream
	Fallback   *Upstream
	Timeout    time.Duration
	RetryCount int
	Source     string
}

type completionAttempt struct {
	Tier     string
	Upstream Upstream
}

type completionResult struct {
	Response  upstreamResponse
	Attempt   completionAttempt
	Attempts  int
	Degraded  bool
	LastError error
}

const degradedNotice = "系统提示：主模型通道暂时不可用，本次已自动切换到备用通道。"

func LoadEnvFile(candidates ...string) {
	for _, candidate := range candidates {
		if strings.TrimSpace(candidate) == "" {
			continue
		}
		if loadEnvFile(candidate) {
			return
		}
	}
}

func ConfigFromEnv() Config {
	addr := env("JCLAW_AI_ADDR", "")
	if addr == "" {
		addr = ":" + env("LLM_ADAPTER_PORT", "3457")
	}
	return Config{
		Environment:          env("JCLAW_ENV", env("GO_ENV", "dev")),
		Addr:                 addr,
		UpstreamBase:         strings.TrimRight(env("LLM_UPSTREAM_BASE", defaultUpstreamBase), "/"),
		UpstreamKey:          env("LLM_UPSTREAM_KEY", ""),
		FallbackUpstreamBase: strings.TrimRight(env("LLM_FALLBACK_UPSTREAM_BASE", ""), "/"),
		FallbackUpstreamKey:  env("LLM_FALLBACK_UPSTREAM_KEY", ""),
		FallbackModel:        env("LLM_FALLBACK_MODEL", ""),
		LocalAPIKey:          envOrFile("LLM_ADAPTER_API_KEY", ""),
		DefaultModel:         env("LLM_DEFAULT_MODEL", defaultModel),
		SettingsFile: env("JCLAW_SETTINGS_FILE",
			filepath.Join("data", "settings.json"),
		),
		DatabaseURL:       env("JCLAW_DATABASE_URL", env("DATABASE_URL", "")),
		DatabaseDriver:    env("JCLAW_DATABASE_DRIVER", "pgx"),
		RequestTimeout:    envDuration("LLM_REQUEST_TIMEOUT", 120*time.Second),
		MaxRequestTimeout: envDuration("LLM_MAX_REQUEST_TIMEOUT", 0),
		RetryCount:        envInt("LLM_RETRY_COUNT", 0),
	}
}

func New(config Config) *Adapter {
	if config.UpstreamBase == "" {
		config.UpstreamBase = defaultUpstreamBase
	}
	if config.DefaultModel == "" {
		config.DefaultModel = defaultModel
	}
	if config.RequestTimeout <= 0 {
		config.RequestTimeout = 120 * time.Second
	}
	config.RetryCount = boundedRetryCount(config.RetryCount)
	a := &Adapter{
		config: config,
		client: &http.Client{},
	}

	if strings.TrimSpace(config.DatabaseURL) != "" {
		if db, err := database.Open(context.Background(), database.Config{
			Driver: firstNonEmptyStr(config.DatabaseDriver, "pgx"),
			URL:    config.DatabaseURL,

			MaxOpenConns:    4,
			MaxIdleConns:    1,
			ConnMaxLifetime: 30 * time.Minute,
			ConnMaxIdleTime: 90 * time.Second,

			StatementTimeout:         database.ConfigFromEnv().StatementTimeout,
			IdleInTransactionTimeout: database.ConfigFromEnv().IdleInTransactionTimeout,
		}); err != nil {
			log.Printf("jclaw-ai: 控制平面 DB 打开失败，回退 settings.json: %v", err)
		} else {
			a.db = db
		}
	}
	return a
}

func (a *Adapter) Close() error {
	if a == nil || a.db == nil {
		return nil
	}
	err := a.db.Close()
	a.db = nil
	return err
}

func firstNonEmptyStr(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func (a *Adapter) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", a.handleHealth)
	mux.HandleFunc("/readyz", a.handleReady)
	mux.HandleFunc("/.well-known/jclaw-app.json", a.handleManifest)
	mux.HandleFunc("/_debug/upstream", a.handleDebugUpstream)
	mux.HandleFunc("/v1/models", a.handleModels)
	mux.HandleFunc("/v1/chat/completions", a.handleChatCompletions)
	return mux
}

func (a *Adapter) Manifest() manifest.Manifest {
	return manifest.LoadRuntime(manifest.Manifest{
		ID:          "jclaw-ai",
		Name:        "JClaw AI",
		Type:        manifest.TypeAPIService,
		Version:     "0.1.0",
		Description: "OpenAI-compatible AI adapter for JClaw services.",
		Health:      "/healthz",
		Entry:       "/",
		Menus: []manifest.MenuItem{
			{Key: "ai.models", Label: "模型列表", Path: "/v1/models", Icon: "brain", Permission: "ai.models", Order: 10, UIPath: "/vue/admin?tab=llm-control", UISection: "ai"},
			{Key: "ai.upstream", Label: "上游配置", Path: "/_debug/upstream", Icon: "route", Permission: "ai.models", Order: 20, UIPath: "/vue/admin?tab=llm-control", UISection: "ai"},
		},
		API: manifest.APIContract{
			OpenAPI: "/openapi.json",
		},
		Permissions: []manifest.Permission{
			{Key: "ai.chat", Label: "AI 对话"},
			{Key: "ai.models", Label: "查看模型"},
		},
	}, "JCLAW_AI_MANIFEST_FILE")
}

func (a *Adapter) ResolveUpstream() Upstream {
	return a.ResolveRoute().Primary
}

func (a *Adapter) ResolveRoute() Route {

	if route, ok := a.controlPlaneRoute(); ok {
		return route
	}
	if route, ok := a.readSettingsRoute(); ok {
		llmconfig.LogFallback("main", llmconfig.SourceSettingsFile)
		return route
	}
	llmconfig.LogFallback("main", llmconfig.SourceEnv)
	primary := Upstream{
		Base:   strings.TrimRight(a.config.UpstreamBase, "/"),
		Key:    a.config.UpstreamKey,
		Model:  a.config.DefaultModel,
		Mode:   modeForBase(a.config.UpstreamBase),
		Source: "env",
	}
	return Route{
		Primary: primary, Fallback: configuredFallback(a.config),
		Timeout: a.config.RequestTimeout, RetryCount: boundedRetryCount(a.config.RetryCount), Source: "env",
	}
}

func (a *Adapter) controlPlaneUpstream() (Upstream, bool) {
	route, ok := a.controlPlaneRoute()
	if !ok {
		return Upstream{}, false
	}
	return route.Primary, true
}

func (a *Adapter) controlPlaneRoute() (Route, bool) {
	if a.db == nil {
		return Route{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	binding, err := llmcontrol.Resolve(ctx, a.db, "main")
	if err != nil || binding == nil {
		return Route{}, false
	}
	base := strings.TrimRight(strings.TrimSpace(binding.Primary.BaseURL), "/")
	model := strings.TrimSpace(binding.Primary.ModelKey)
	if base == "" || model == "" {
		return Route{}, false
	}
	primary := Upstream{
		Base:   base,
		Key:    strings.TrimSpace(binding.Primary.APIKey),
		Model:  model,
		Mode:   modeForBase(base),
		Source: "control-plane",
	}
	var fallback *Upstream
	if binding.Fallback != nil {
		fallbackBase := strings.TrimRight(strings.TrimSpace(binding.Fallback.BaseURL), "/")
		fallbackModel := strings.TrimSpace(binding.Fallback.ModelKey)
		if fallbackBase != "" && fallbackModel != "" {
			fallback = &Upstream{
				Base: fallbackBase, Key: strings.TrimSpace(binding.Fallback.APIKey), Model: fallbackModel,
				Mode: modeForBase(fallbackBase), Source: "control-plane-fallback",
			}
		}
	}
	timeout := time.Duration(binding.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = a.config.RequestTimeout
	}
	timeout = capRequestTimeout(timeout, a.config.MaxRequestTimeout)
	return Route{
		Primary: primary, Fallback: fallback, Timeout: timeout,
		RetryCount: boundedRetryCount(binding.RetryCount), Source: "control-plane",
	}, true
}

func (a *Adapter) BuildOpenAIModelsURL(base string) (*url.URL, error) {
	return BuildOpenAIModelsURL(base)
}

func BuildOpenAIModelsURL(base string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return nil, err
	}
	pathname := strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(pathname, "/models"):
		u.Path = pathname
	case strings.HasSuffix(pathname, "/chat/completions"):
		u.Path = strings.TrimSuffix(pathname, "/chat/completions") + "/models"
	case strings.HasSuffix(pathname, "/v1"):
		u.Path = pathname + "/models"
	default:
		u.Path = pathname + "/v1/models"
	}
	return u, nil
}

func (a *Adapter) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"service": "jclaw-ai",
		"mode":    a.ResolveUpstream().Mode,
	})
}

func (a *Adapter) handleManifest(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, a.Manifest())
}

func (a *Adapter) handleDebugUpstream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	route := a.ResolveRoute()
	upstream := route.Primary
	fallbackConfigured := route.Fallback != nil
	writeJSON(w, http.StatusOK, map[string]any{
		"base":                 upstream.Base,
		"key":                  maskKey(upstream.Key),
		"model":                upstream.Model,
		"mode":                 upstream.Mode,
		"source":               upstream.Source,
		"fallback_configured":  fallbackConfigured,
		"request_timeout_ms":   route.Timeout.Milliseconds(),
		"retry_count":          route.RetryCount,
		"settings_file":        a.config.SettingsFile,
		"settings_file_exists": fileExists(a.config.SettingsFile),
	})
}

func (a *Adapter) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !a.authOK(r) {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var payload map[string]any
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeError(w, http.StatusBadRequest, "bad json")
		return
	}
	route := a.ResolveRoute()
	if route.Primary.Key == "" {
		writeError(w, http.StatusServiceUnavailable, "no upstream key - set dashboard LLM settings or LLM_UPSTREAM_KEY")
		return
	}

	result := a.executeCompletion(r, payload, route)
	setRouteHeaders(w, result)
	if result.LastError != nil {
		log.Printf("jclaw-ai: all completion routes failed attempts=%d source=%s err=%v", result.Attempts, route.Source, result.LastError)
		writeError(w, http.StatusBadGateway, "模型服务暂时不可用，主通道和备用通道均未能完成请求，请稍后重试。")
		return
	}
	if result.Response.status < 200 || result.Response.status >= 300 {
		writeUpstreamResponse(w, result.Response)
		return
	}
	writeCompletionResponse(w, result)
}

func (a *Adapter) executeCompletion(r *http.Request, payload map[string]any, route Route) completionResult {
	attempts := make([]completionAttempt, 0, route.RetryCount+2)
	for i := 0; i <= route.RetryCount; i++ {
		attempts = append(attempts, completionAttempt{Tier: "primary", Upstream: route.Primary})
	}
	if route.Fallback != nil && route.Fallback.Key != "" {
		attempts = append(attempts, completionAttempt{Tier: "fallback", Upstream: *route.Fallback})
	}

	var result completionResult
	for index, attempt := range attempts {
		result.Attempts = index + 1
		result.Attempt = attempt
		response, err := a.executeAttempt(r, payload, attempt.Upstream, route.Timeout)
		if err == nil && response.status >= 200 && response.status < 300 {
			result.Response = response
			result.Attempt = attempt
			result.Degraded = attempt.Tier == "fallback"
			result.LastError = nil
			if result.Degraded {
				log.Printf("jclaw-ai: fallback route succeeded attempts=%d provider=%s model=%s", result.Attempts, providerForBase(attempt.Upstream.Base), attempt.Upstream.Model)
			}
			return result
		}

		retryable := err != nil || isRetryableStatus(response.status)
		if !retryable {
			result.Response = response
			result.Attempt = attempt
			result.Degraded = attempt.Tier == "fallback"
			if result.Degraded {
				result.LastError = fmt.Errorf("fallback upstream HTTP %d", response.status)
			} else {
				result.LastError = nil
			}
			return result
		}
		if err != nil {
			result.LastError = err
		} else {
			result.LastError = fmt.Errorf("upstream HTTP %d", response.status)
		}
		log.Printf("jclaw-ai: transient completion failure tier=%s attempt=%d status=%d err=%v", attempt.Tier, result.Attempts, response.status, err)
		if index+1 < len(attempts) && attempts[index+1].Tier == attempt.Tier {
			if !waitForRetry(r.Context(), index) {
				result.LastError = r.Context().Err()
				return result
			}
		}
	}
	return result
}

func (a *Adapter) executeAttempt(r *http.Request, payload map[string]any, upstream Upstream, timeout time.Duration) (upstreamResponse, error) {
	cloned, err := clonePayload(payload)
	if err != nil {
		return upstreamResponse{}, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	attemptRequest := r.Clone(ctx)
	if upstream.Mode == "ollama" {
		ollamaPayload := OpenAIToOllama(cloned, upstream)
		response, forwardErr := a.forwardToOllama(attemptRequest, ollamaPayload, upstream)
		if forwardErr == nil && response.status >= 200 && response.status < 300 {
			converted := OllamaToOpenAI(response.json, modelFromPayload(ollamaPayload, upstream.Model))
			response.raw, forwardErr = json.Marshal(converted)
			response.contentType = "application/json; charset=utf-8"
		}
		return response, forwardErr
	}
	if upstream.Model != "" {
		cloned["model"] = upstream.Model
	}
	response, err := a.forwardOpenAI(attemptRequest, cloned, upstream)
	if err == nil && response.status >= 200 && response.status < 300 && streamRequested(cloned) && !bytes.Contains(response.raw, []byte("data: [DONE]")) {
		return response, errors.New("upstream stream ended before completion marker")
	}
	return response, err
}

func streamRequested(payload map[string]any) bool {
	stream, _ := payload["stream"].(bool)
	return stream
}

func clonePayload(payload map[string]any) (map[string]any, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	var cloned map[string]any
	if err := json.Unmarshal(raw, &cloned); err != nil {
		return nil, err
	}
	return cloned, nil
}

func isRetryableStatus(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500
}

func waitForRetry(ctx context.Context, retryIndex int) bool {
	delay := time.Duration(retryIndex+1) * 100 * time.Millisecond
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func setRouteHeaders(w http.ResponseWriter, result completionResult) {
	tier := result.Attempt.Tier
	if tier == "" {
		tier = "failed"
	}
	w.Header().Set("X-JClaw-LLM-Route", tier)
	w.Header().Set("X-JClaw-LLM-Degraded", fmt.Sprintf("%t", result.Degraded))
	w.Header().Set("X-JClaw-LLM-Attempts", fmt.Sprintf("%d", result.Attempts))
	if result.Attempt.Upstream.Base != "" {
		w.Header().Set("X-JClaw-LLM-Provider", providerForBase(result.Attempt.Upstream.Base))
		w.Header().Set("X-JClaw-LLM-Model", result.Attempt.Upstream.Model)
	}
	if result.Degraded {
		w.Header().Set("Warning", `199 jclaw-ai "primary model unavailable; fallback route used"`)
	}
}

func writeCompletionResponse(w http.ResponseWriter, result completionResult) {
	response := result.Response
	if result.Degraded {
		response.raw = appendDegradedNotice(response.raw, response.contentType)
	}
	writeUpstreamResponse(w, response)
}

func writeUpstreamResponse(w http.ResponseWriter, response upstreamResponse) {
	contentType := response.contentType
	if contentType == "" {
		contentType = "application/json; charset=utf-8"
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(response.status)
	_, _ = w.Write(response.raw)
}

func appendDegradedNotice(raw []byte, contentType string) []byte {
	if strings.Contains(strings.ToLower(contentType), "text/event-stream") || bytes.Contains(raw, []byte("data: [DONE]")) {
		event := map[string]any{
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{"content": "\n\n" + degradedNotice}, "finish_reason": nil}},
		}
		encoded, _ := json.Marshal(event)
		line := append([]byte("data: "), encoded...)
		line = append(line, []byte("\n\n")...)
		marker := []byte("data: [DONE]")
		if index := bytes.LastIndex(raw, marker); index >= 0 {
			out := make([]byte, 0, len(raw)+len(line))
			out = append(out, raw[:index]...)
			out = append(out, line...)
			out = append(out, raw[index:]...)
			return out
		}
		return append(append(raw, '\n'), line...)
	}
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil {
		return raw
	}
	choices, _ := payload["choices"].([]any)
	if len(choices) == 0 {
		return raw
	}
	choice, _ := choices[0].(map[string]any)
	message, _ := choice["message"].(map[string]any)
	content, _ := message["content"].(string)
	message["content"] = strings.TrimSpace(content) + "\n\n" + degradedNotice
	encoded, err := json.Marshal(payload)
	if err != nil {
		return raw
	}
	return encoded
}

func providerForBase(base string) string {
	host := strings.ToLower(base)
	switch {
	case strings.Contains(host, "dashscope"):
		return "dashscope"
	case strings.Contains(host, "openai"):
		return "openai"
	case strings.Contains(host, "ollama"):
		return "ollama"
	default:
		return "openai-compatible"
	}
}

func (a *Adapter) handleModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !a.authOK(r) {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	upstream := a.ResolveUpstream()
	if upstream.Mode == "ollama" {
		target, err := url.Parse(strings.TrimSuffix(strings.TrimSuffix(upstream.Base, "/chat"), "/") + "/tags")
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		response, err := a.doJSON(r, http.MethodGet, target, nil, upstream.Key)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, ollamaModelsToOpenAI(response.json))
		return
	}
	target, err := BuildOpenAIModelsURL(upstream.Base)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	response, err := a.doJSON(r, http.MethodGet, target, nil, upstream.Key)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeRawJSON(w, response.status, response.raw)
}

func OpenAIToOllama(payload map[string]any, upstream Upstream) map[string]any {
	options := map[string]any{}
	for openAIKey, ollamaKey := range map[string]string{
		"temperature": "temperature",
		"top_p":       "top_p",
		"max_tokens":  "num_predict",
		"stop":        "stop",
	} {
		if value, ok := payload[openAIKey]; ok {
			options[ollamaKey] = value
		}
	}
	model, _ := payload["model"].(string)
	if strings.TrimSpace(model) == "" {
		model = upstream.Model
	}
	messages, _ := payload["messages"].([]any)
	return map[string]any{
		"model":    model,
		"messages": messages,
		"stream":   false,
		"options":  options,
	}
}

func OllamaToOpenAI(payload map[string]any, fallbackModel string) map[string]any {
	content := ""
	if msg, ok := payload["message"].(map[string]any); ok {
		content, _ = msg["content"].(string)
	}
	if content == "" {
		content, _ = payload["response"].(string)
	}
	model, _ := payload["model"].(string)
	if model == "" {
		model = fallbackModel
	}
	promptTokens := numberAsInt(payload["prompt_eval_count"])
	completionTokens := numberAsInt(payload["eval_count"])
	finishReason, _ := payload["done_reason"].(string)
	if finishReason == "" {
		if done, _ := payload["done"].(bool); done {
			finishReason = "stop"
		} else {
			finishReason = "length"
		}
	}
	return map[string]any{
		"id":      fmt.Sprintf("chatcmpl-%d", time.Now().UnixNano()),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   model,
		"choices": []map[string]any{
			{
				"index": 0,
				"message": map[string]any{
					"role":    "assistant",
					"content": content,
				},
				"finish_reason": finishReason,
			},
		},
		"usage": map[string]any{
			"prompt_tokens":     promptTokens,
			"completion_tokens": completionTokens,
			"total_tokens":      promptTokens + completionTokens,
		},
	}
}

func (a *Adapter) forwardToOllama(r *http.Request, payload map[string]any, upstream Upstream) (upstreamResponse, error) {
	target := upstream.Base
	if !strings.HasSuffix(target, "/chat") {
		target += "/chat"
	}
	u, err := url.Parse(target)
	if err != nil {
		return upstreamResponse{}, err
	}
	return a.doJSON(r, http.MethodPost, u, payload, upstream.Key)
}

func (a *Adapter) forwardOpenAI(r *http.Request, payload map[string]any, upstream Upstream) (upstreamResponse, error) {
	target := upstream.Base
	if !strings.HasSuffix(target, "/chat/completions") {
		if strings.HasSuffix(target, "/v1") {
			target += "/chat/completions"
		} else {
			target += "/v1/chat/completions"
		}
	}
	u, err := url.Parse(target)
	if err != nil {
		return upstreamResponse{}, err
	}
	return a.doJSON(r, http.MethodPost, u, payload, upstream.Key)
}

func (a *Adapter) doJSON(r *http.Request, method string, target *url.URL, payload any, bearer string) (upstreamResponse, error) {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return upstreamResponse{}, err
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(r.Context(), method, target.String(), body)
	if err != nil {
		return upstreamResponse{}, err
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := a.client.Do(req)
	if err != nil {
		return upstreamResponse{}, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return upstreamResponse{}, err
	}
	parsed := map[string]any{}
	_ = json.Unmarshal(raw, &parsed)
	return upstreamResponse{status: res.StatusCode, raw: raw, json: parsed, contentType: res.Header.Get("Content-Type")}, nil
}

func (a *Adapter) readSettingsUpstream() (Upstream, bool) {
	route, ok := a.readSettingsRoute()
	if !ok {
		return Upstream{}, false
	}
	return route.Primary, true
}

type settingsUpstream struct {
	Base    string `json:"base"`
	Key     string `json:"key"`
	Model   string `json:"model"`
	Enabled *bool  `json:"enabled"`
}

func (a *Adapter) readSettingsRoute() (Route, bool) {
	if strings.TrimSpace(a.config.SettingsFile) == "" {
		return Route{}, false
	}
	body, err := os.ReadFile(a.config.SettingsFile)
	if err != nil {
		return Route{}, false
	}
	var settings struct {
		LLM struct {
			Main       settingsUpstream `json:"main"`
			Fallback   settingsUpstream `json:"fallback"`
			TimeoutMS  int              `json:"timeout_ms"`
			RetryCount int              `json:"retry_count"`
		} `json:"llm"`
	}
	if err := json.Unmarshal(body, &settings); err != nil {
		return Route{}, false
	}
	base := strings.TrimRight(strings.TrimSpace(settings.LLM.Main.Base), "/")
	if base == "" {
		return Route{}, false
	}
	if settings.LLM.Main.Enabled != nil && !*settings.LLM.Main.Enabled {
		return Route{}, false
	}
	key := settings.LLM.Main.Key
	if key == "" {
		key = a.config.UpstreamKey
	}
	model := settings.LLM.Main.Model
	if model == "" {
		model = a.config.DefaultModel
	}
	primary := Upstream{
		Base:   base,
		Key:    key,
		Model:  model,
		Mode:   modeForBase(base),
		Source: "settings",
	}
	var fallback *Upstream
	fallbackBase := strings.TrimRight(strings.TrimSpace(settings.LLM.Fallback.Base), "/")
	if fallbackBase != "" && (settings.LLM.Fallback.Enabled == nil || *settings.LLM.Fallback.Enabled) {
		fallbackKey := firstNonEmptyStr(settings.LLM.Fallback.Key, a.config.FallbackUpstreamKey)
		fallbackModel := firstNonEmptyStr(settings.LLM.Fallback.Model, a.config.FallbackModel, a.config.DefaultModel)
		fallback = &Upstream{
			Base: fallbackBase, Key: fallbackKey, Model: fallbackModel,
			Mode: modeForBase(fallbackBase), Source: "settings-fallback",
		}
	} else {
		fallback = configuredFallback(a.config)
	}
	timeout := time.Duration(settings.LLM.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = a.config.RequestTimeout
	}
	timeout = capRequestTimeout(timeout, a.config.MaxRequestTimeout)
	retryCount := settings.LLM.RetryCount
	if retryCount == 0 {
		retryCount = a.config.RetryCount
	}
	return Route{
		Primary: primary, Fallback: fallback, Timeout: timeout,
		RetryCount: boundedRetryCount(retryCount), Source: "settings",
	}, true
}

func configuredFallback(config Config) *Upstream {
	base := strings.TrimRight(strings.TrimSpace(config.FallbackUpstreamBase), "/")
	if base == "" {
		return nil
	}
	return &Upstream{
		Base: base, Key: firstNonEmptyStr(config.FallbackUpstreamKey, config.UpstreamKey),
		Model: firstNonEmptyStr(config.FallbackModel, config.DefaultModel),
		Mode:  modeForBase(base), Source: "env-fallback",
	}
}

func boundedRetryCount(value int) int {
	if value < 0 {
		return 0
	}
	if value > 3 {
		return 3
	}
	return value
}

func capRequestTimeout(timeout, maximum time.Duration) time.Duration {
	if maximum > 0 && timeout > maximum {
		return maximum
	}
	return timeout
}

func (a *Adapter) authOK(r *http.Request) bool {
	if a.config.LocalAPIKey == "" {
		return true
	}
	got := strings.TrimSpace(r.Header.Get("Authorization"))
	got = regexp.MustCompile(`(?i)^Bearer\s+`).ReplaceAllString(got, "")
	return got == a.config.LocalAPIKey
}

type upstreamResponse struct {
	status      int
	raw         []byte
	json        map[string]any
	contentType string
}

func ollamaModelsToOpenAI(payload map[string]any) map[string]any {
	models, _ := payload["models"].([]any)
	data := make([]map[string]any, 0, len(models))
	for _, item := range models {
		model, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := model["name"].(string)
		if name == "" {
			continue
		}
		created := time.Now().Unix()
		if raw, _ := model["modified_at"].(string); raw != "" {
			if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
				created = parsed.Unix()
			}
		}
		data = append(data, map[string]any{
			"id":       name,
			"object":   "model",
			"created":  created,
			"owned_by": "ollama",
		})
	}
	return map[string]any{"object": "list", "data": data}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	body, err := json.Marshal(value)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeRawJSON(w, status, body)
}

func writeRawJSON(w http.ResponseWriter, status int, body []byte) {
	if len(body) == 0 {
		body = []byte("{}")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"error": message})
}

func modeForBase(base string) string {
	if regexp.MustCompile(`(?i)ollama`).MatchString(base) {
		return "ollama"
	}
	return "passthrough"
}

func modelFromPayload(payload map[string]any, fallback string) string {
	model, _ := payload["model"].(string)
	if model == "" {
		return fallback
	}
	return model
}

func numberAsInt(value any) int {
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	case json.Number:
		n, _ := typed.Int64()
		return int(n)
	default:
		return 0
	}
}

func maskKey(value string) string {
	if value == "" {
		return "(none)"
	}
	if len(value) <= 8 {
		return "****"
	}
	return value[:4] + "..." + value[len(value)-4:]
}

func loadEnvFile(path string) bool {
	body, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		_ = os.Setenv(strings.TrimSpace(key), strings.TrimSpace(value))
	}
	return true
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil || !errors.Is(err, os.ErrNotExist)
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func envOrFile(key, fallback string) string {
	if path := strings.TrimSpace(os.Getenv(key + "_FILE")); path != "" {
		if raw, err := os.ReadFile(path); err == nil {
			if value := strings.TrimSpace(string(raw)); value != "" {
				return value
			}
		}
	}
	return env(key, fallback)
}

func envDuration(key string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func envInt(key string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	var parsed int
	if _, err := fmt.Sscanf(value, "%d", &parsed); err != nil {
		return fallback
	}
	return parsed
}
