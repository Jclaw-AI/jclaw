package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestManifest(t *testing.T) {
	adapter := New(Config{})
	m := adapter.Manifest()
	if m.ID != "jclaw-ai" {
		t.Fatalf("manifest ID = %q, want jclaw-ai", m.ID)
	}
	if len(m.Menus) == 0 {
		t.Fatal("manifest menus are empty")
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest Validate() returned error: %v", err)
	}
}

func TestBuildOpenAIModelsURL(t *testing.T) {
	cases := map[string]string{
		"https://api.example.com/v1/models":           "https://api.example.com/v1/models",
		"https://api.example.com/v1":                  "https://api.example.com/v1/models",
		"https://api.example.com/v1/chat/completions": "https://api.example.com/v1/models",
		"https://api.example.com":                     "https://api.example.com/v1/models",
	}
	for input, want := range cases {
		t.Run(input, func(t *testing.T) {
			got, err := BuildOpenAIModelsURL(input)
			if err != nil {
				t.Fatalf("BuildOpenAIModelsURL() returned error: %v", err)
			}
			if got.String() != want {
				t.Fatalf("BuildOpenAIModelsURL() = %q, want %q", got.String(), want)
			}
		})
	}
}

func TestResolveUpstreamPrefersSettings(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	body := `{"llm":{"main":{"base":"https://api.example.com/v1","key":"settings-key","model":"settings-model","enabled":true}}}`
	if err := os.WriteFile(settingsPath, []byte(body), 0o644); err != nil {
		t.Fatalf("WriteFile() returned error: %v", err)
	}

	adapter := New(Config{
		UpstreamBase: "https://ollama.com/api",
		UpstreamKey:  "env-key",
		DefaultModel: "env-model",
		SettingsFile: settingsPath,
	})

	upstream := adapter.ResolveUpstream()
	if upstream.Source != "settings" {
		t.Fatalf("Source = %q, want settings", upstream.Source)
	}
	if upstream.Mode != "passthrough" {
		t.Fatalf("Mode = %q, want passthrough", upstream.Mode)
	}
	if upstream.Key != "settings-key" || upstream.Model != "settings-model" {
		t.Fatalf("upstream = %+v, want settings key/model", upstream)
	}
}

func TestValidateRuntimeConfigProduction(t *testing.T) {
	cfg := Config{
		Environment:  "production",
		Addr:         "127.0.0.1:3457",
		UpstreamBase: "https://api.example.com/v1",
		UpstreamKey:  "upstream-key",
		LocalAPIKey:  "local-key",
		DefaultModel: "model",
	}
	if err := cfg.ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error: %v", err)
	}
}

func TestValidateRuntimeConfigProductionFailures(t *testing.T) {
	cfg := Config{
		Environment:  "production",
		Addr:         "127.0.0.1:3457",
		UpstreamBase: "://bad-url",
	}
	err := cfg.ValidateRuntimeConfig()
	if err == nil {
		t.Fatal("ValidateRuntimeConfig() returned nil, want error")
	}
	message := err.Error()
	for _, want := range []string{
		"upstream_base_invalid",
		"upstream_key_required",
	} {
		if !strings.Contains(message, want) {
			t.Fatalf("ValidateRuntimeConfig() error = %v, want %s", err, want)
		}
	}
}

func TestValidateRuntimeConfigProductionAllowsEmptyLocalAPIKey(t *testing.T) {
	cfg := Config{
		Environment:  "production",
		Addr:         "127.0.0.1:3457",
		UpstreamBase: "https://api.example.com/v1",
		UpstreamKey:  "upstream-key",
		DefaultModel: "model",
	}
	if err := cfg.ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error: %v", err)
	}
}

func TestValidateRuntimeConfigDevAllowsEmpty(t *testing.T) {
	if err := (Config{Environment: "dev"}).ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error in dev mode: %v", err)
	}
}

func TestReadyzDoesNotCallUpstream(t *testing.T) {
	upstreamCalled := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalled = true
		writeTestJSON(w, map[string]any{"unexpected": true})
	}))
	defer upstream.Close()

	adapter := New(Config{
		Environment:  "production",
		Addr:         "127.0.0.1:3457",
		UpstreamBase: upstream.URL,
		UpstreamKey:  "upstream-key",
		LocalAPIKey:  "local-key",
		DefaultModel: "model",
	})

	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	res := httptest.NewRecorder()
	adapter.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("readyz status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
	if upstreamCalled {
		t.Fatal("readyz called upstream; readiness should only validate runtime contract")
	}
}

func TestReadyzReportsConfigFailure(t *testing.T) {
	adapter := New(Config{
		Environment:  "production",
		Addr:         "127.0.0.1:3457",
		UpstreamBase: "https://api.example.com/v1",
	})

	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	res := httptest.NewRecorder()
	adapter.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz status = %d, want 503; body=%s", res.Code, res.Body.String())
	}
	body := res.Body.String()
	for _, want := range []string{"upstream_key_required"} {
		if !strings.Contains(body, want) {
			t.Fatalf("readyz body = %s, want %s", body, want)
		}
	}
}

func TestCheckReady(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			t.Fatalf("path = %s, want /readyz", r.URL.Path)
		}
		writeTestJSON(w, map[string]any{"ok": true})
	}))
	defer server.Close()

	if err := CheckReady(context.Background(), server.URL); err != nil {
		t.Fatalf("CheckReady() returned error: %v", err)
	}
}

func TestReadyURLFromAddr(t *testing.T) {
	cases := map[string]string{
		"":                  "http://127.0.0.1:3457/readyz",
		":3457":             "http://127.0.0.1:3457/readyz",
		"0.0.0.0:3457":      "http://127.0.0.1:3457/readyz",
		"127.0.0.1:3457":    "http://127.0.0.1:3457/readyz",
		"http://test:3457/": "http://test:3457/readyz",
	}
	for input, want := range cases {
		t.Run(input, func(t *testing.T) {
			if got := ReadyURLFromAddr(input); got != want {
				t.Fatalf("ReadyURLFromAddr(%q) = %q, want %q", input, got, want)
			}
		})
	}
}

func TestOpenAIToOllamaAndBack(t *testing.T) {
	payload := map[string]any{
		"model":       "client-model",
		"temperature": 0.2,
		"max_tokens":  128,
		"messages": []any{
			map[string]any{"role": "user", "content": "hi"},
		},
	}

	ollama := OpenAIToOllama(payload, Upstream{Model: "fallback-model"})
	if ollama["model"] != "client-model" {
		t.Fatalf("ollama model = %q, want client-model", ollama["model"])
	}
	options := ollama["options"].(map[string]any)
	if options["num_predict"] != 128 {
		t.Fatalf("num_predict = %v, want 128", options["num_predict"])
	}

	openai := OllamaToOpenAI(map[string]any{
		"model":             "client-model",
		"message":           map[string]any{"content": "hello"},
		"done":              true,
		"prompt_eval_count": float64(3),
		"eval_count":        float64(4),
	}, "fallback-model")
	choices := openai["choices"].([]map[string]any)
	message := choices[0]["message"].(map[string]any)
	if message["content"] != "hello" {
		t.Fatalf("content = %q, want hello", message["content"])
	}
	usage := openai["usage"].(map[string]any)
	if usage["total_tokens"] != 7 {
		t.Fatalf("total_tokens = %v, want 7", usage["total_tokens"])
	}
}

func TestChatCompletionsPassthrough(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Fatalf("upstream path = %q, want /v1/chat/completions", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer up-key" {
			t.Fatalf("Authorization = %q, want Bearer up-key", r.Header.Get("Authorization"))
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode upstream body: %v", err)
		}
		if body["model"] != "server-model" {
			t.Fatalf("model = %q, want server-model", body["model"])
		}
		writeTestJSON(w, map[string]any{
			"id":      "ok",
			"object":  "chat.completion",
			"choices": []map[string]any{{"message": map[string]any{"content": "pong"}}},
		})
	}))
	defer upstream.Close()

	adapter := New(Config{
		UpstreamBase: upstream.URL,
		UpstreamKey:  "up-key",
		LocalAPIKey:  "local-key",
		DefaultModel: "server-model",
	})

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"messages":[{"role":"user","content":"ping"}]}`))
	req.Header.Set("Authorization", "Bearer local-key")
	res := httptest.NewRecorder()
	adapter.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "pong") {
		t.Fatalf("body = %q, want pong", res.Body.String())
	}
}

func TestModelsOllamaMode(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ollama/api/tags" {
			t.Fatalf("upstream path = %q, want /ollama/api/tags", r.URL.Path)
		}
		writeTestJSON(w, map[string]any{
			"models": []map[string]any{
				{"name": "gemma4:31b", "modified_at": "2026-06-04T00:00:00Z"},
			},
		})
	}))
	defer upstream.Close()

	adapter := New(Config{
		UpstreamBase: upstream.URL + "/ollama/api",
		UpstreamKey:  "up-key",
		DefaultModel: "gemma4:31b",
	})

	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	res := httptest.NewRecorder()
	adapter.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "gemma4:31b") {
		t.Fatalf("body = %q, want model name", res.Body.String())
	}
}

func writeTestJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func TestResolveUpstreamNoDBFallsBackToSettings(t *testing.T) {

	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	body := `{"llm":{"main":{"base":"https://api.example.com/v1","key":"k","model":"m","enabled":true}}}`
	if err := os.WriteFile(settingsPath, []byte(body), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	adapter := New(Config{SettingsFile: settingsPath, UpstreamBase: "https://ollama.com/api"})
	if adapter.db != nil {
		t.Fatalf("db should be nil when DatabaseURL unset")
	}
	up := adapter.ResolveUpstream()
	if up.Source != "settings" {
		t.Fatalf("expected settings fallback when no db, got source=%q", up.Source)
	}

	if _, ok := adapter.controlPlaneUpstream(); ok {
		t.Fatalf("controlPlaneUpstream should be false when db is nil")
	}
}

func TestChatCompletionPrimaryRetryThenSuccess(t *testing.T) {
	var calls atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			writeError(w, http.StatusInternalServerError, "temporary")
			return
		}
		writeCompletion(t, w, "primary answer", false)
	}))
	defer primary.Close()

	res := requestCompletion(t, Config{
		UpstreamBase: primary.URL, UpstreamKey: "primary-key", DefaultModel: "primary-model",
		RequestTimeout: time.Second, RetryCount: 1,
	}, false)
	if res.Code != http.StatusOK || calls.Load() != 2 {
		t.Fatalf("status=%d calls=%d body=%s", res.Code, calls.Load(), res.Body.String())
	}
	if res.Header().Get("X-JClaw-LLM-Route") != "primary" || res.Header().Get("X-JClaw-LLM-Attempts") != "2" {
		t.Fatalf("unexpected route headers: %v", res.Header())
	}
	if strings.Contains(res.Body.String(), degradedNotice) {
		t.Fatalf("primary response contains degradation notice: %s", res.Body.String())
	}
}

func TestChatCompletionTimeoutFallsBackWithVisibleJSONNotice(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(80 * time.Millisecond)
		writeCompletion(t, w, "late", false)
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeCompletion(t, w, "fallback answer", false)
	}))
	defer fallback.Close()

	res := requestCompletion(t, Config{
		UpstreamBase: primary.URL, UpstreamKey: "primary-key", DefaultModel: "primary-model",
		FallbackUpstreamBase: fallback.URL, FallbackUpstreamKey: "fallback-key", FallbackModel: "fallback-model",
		RequestTimeout: 20 * time.Millisecond,
	}, false)
	assertFallbackResponse(t, res)
	if !strings.Contains(res.Body.String(), "fallback answer") || !strings.Contains(res.Body.String(), degradedNotice) {
		t.Fatalf("fallback body missing answer or notice: %s", res.Body.String())
	}
}

func TestChatCompletion429FallsBackWithVisibleSSENotice(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusTooManyRequests, "rate limited")
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeCompletion(t, w, "stream answer", true)
	}))
	defer fallback.Close()

	res := requestCompletion(t, Config{
		UpstreamBase: primary.URL, UpstreamKey: "primary-key", DefaultModel: "primary-model",
		FallbackUpstreamBase: fallback.URL, FallbackUpstreamKey: "fallback-key", FallbackModel: "fallback-model",
		RequestTimeout: time.Second,
	}, true)
	assertFallbackResponse(t, res)
	body := res.Body.String()
	if !strings.Contains(body, degradedNotice) || strings.Index(body, degradedNotice) > strings.Index(body, "data: [DONE]") {
		t.Fatalf("SSE notice must appear before DONE: %s", body)
	}
}

func TestChatCompletionTruncatedStreamFallsBack(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n"))
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeCompletion(t, w, "complete fallback", true)
	}))
	defer fallback.Close()

	res := requestCompletion(t, Config{
		UpstreamBase: primary.URL, UpstreamKey: "primary-key", DefaultModel: "primary-model",
		FallbackUpstreamBase: fallback.URL, FallbackUpstreamKey: "fallback-key", FallbackModel: "fallback-model",
		RequestTimeout: time.Second,
	}, true)
	assertFallbackResponse(t, res)
	if !strings.Contains(res.Body.String(), "complete fallback") || !strings.Contains(res.Body.String(), degradedNotice) {
		t.Fatalf("truncated stream fallback is incomplete: %s", res.Body.String())
	}
}

func TestChatCompletionClientErrorDoesNotFallback(t *testing.T) {
	var fallbackCalls atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusBadRequest, "invalid request")
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fallbackCalls.Add(1)
		writeCompletion(t, w, "must not run", false)
	}))
	defer fallback.Close()

	res := requestCompletion(t, Config{
		UpstreamBase: primary.URL, UpstreamKey: "primary-key", DefaultModel: "primary-model",
		FallbackUpstreamBase: fallback.URL, FallbackUpstreamKey: "fallback-key", FallbackModel: "fallback-model",
		RequestTimeout: time.Second, RetryCount: 3,
	}, false)
	if res.Code != http.StatusBadRequest || fallbackCalls.Load() != 0 {
		t.Fatalf("status=%d fallback_calls=%d body=%s", res.Code, fallbackCalls.Load(), res.Body.String())
	}
}

func TestChatCompletionBothRoutesFailExplicitly(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusServiceUnavailable, "primary down")
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusBadGateway, "fallback down")
	}))
	defer fallback.Close()

	res := requestCompletion(t, Config{
		UpstreamBase: primary.URL, UpstreamKey: "primary-key", DefaultModel: "primary-model",
		FallbackUpstreamBase: fallback.URL, FallbackUpstreamKey: "fallback-key", FallbackModel: "fallback-model",
		RequestTimeout: time.Second,
	}, false)
	if res.Code != http.StatusBadGateway || !strings.Contains(res.Body.String(), "主通道和备用通道") {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestChatCompletionFallbackClientErrorIsSanitized(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusServiceUnavailable, "primary down")
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": map[string]any{"code": "Arrearage", "message": "provider account detail"},
		})
	}))
	defer fallback.Close()

	res := requestCompletion(t, Config{
		UpstreamBase: primary.URL, UpstreamKey: "primary-key", DefaultModel: "primary-model",
		FallbackUpstreamBase: fallback.URL, FallbackUpstreamKey: "fallback-key", FallbackModel: "fallback-model",
		RequestTimeout: time.Second,
	}, false)
	if res.Code != http.StatusBadGateway || !strings.Contains(res.Body.String(), "主通道和备用通道") {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	if strings.Contains(res.Body.String(), "Arrearage") || strings.Contains(res.Body.String(), "provider account detail") {
		t.Fatalf("provider error leaked to caller: %s", res.Body.String())
	}
	if res.Header().Get("X-JClaw-LLM-Route") != "fallback" {
		t.Fatalf("route=%q, want fallback", res.Header().Get("X-JClaw-LLM-Route"))
	}
}

func TestConfigFromEnvReadsAdapterKeyFile(t *testing.T) {
	secretPath := filepath.Join(t.TempDir(), "adapter-key")
	if err := os.WriteFile(secretPath, []byte("secret-from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LLM_ADAPTER_API_KEY", "")
	t.Setenv("LLM_ADAPTER_API_KEY_FILE", secretPath)
	if got := ConfigFromEnv().LocalAPIKey; got != "secret-from-file" {
		t.Fatalf("LocalAPIKey=%q, want secret-from-file", got)
	}
}

func TestSettingsRouteHonorsInstanceTimeoutCap(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	body := `{"llm":{"main":{"base":"https://api.example.com/v1","key":"key","model":"model","enabled":true},"timeout_ms":120000}}`
	if err := os.WriteFile(settingsPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	adapter := New(Config{
		SettingsFile: settingsPath, RequestTimeout: 120 * time.Second,
		MaxRequestTimeout: 30 * time.Second,
	})
	if got := adapter.ResolveRoute().Timeout; got != 30*time.Second {
		t.Fatalf("route timeout=%s, want 30s", got)
	}
}

func requestCompletion(t *testing.T, config Config, stream bool) *httptest.ResponseRecorder {
	t.Helper()
	adapter := New(config)
	body := `{"messages":[{"role":"user","content":"ping"}]}`
	if stream {
		body = `{"stream":true,"messages":[{"role":"user","content":"ping"}]}`
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	res := httptest.NewRecorder()
	adapter.Routes().ServeHTTP(res, req)
	return res
}

func writeCompletion(t *testing.T, w http.ResponseWriter, content string, stream bool) {
	t.Helper()
	if stream {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`data: {"choices":[{"index":0,"delta":{"content":"` + content + `"}}]}` + "\n\ndata: [DONE]\n\n"))
		return
	}
	writeTestJSON(w, map[string]any{
		"id": "completion", "object": "chat.completion",
		"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": content}}},
	})
}

func assertFallbackResponse(t *testing.T, res *httptest.ResponseRecorder) {
	t.Helper()
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	if res.Header().Get("X-JClaw-LLM-Route") != "fallback" || res.Header().Get("X-JClaw-LLM-Degraded") != "true" {
		t.Fatalf("unexpected fallback headers: %v", res.Header())
	}
	if res.Header().Get("Warning") == "" {
		t.Fatal("fallback response is missing Warning header")
	}
}
