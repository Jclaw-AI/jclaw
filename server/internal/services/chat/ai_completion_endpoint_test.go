package chat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAICompletionRequestsPreserveProviderVersionPath(t *testing.T) {
	for _, tc := range []struct{ base, path string }{
		{"", "/v1/chat/completions"},
		{"/v1/", "/v1/chat/completions"},
		{"/compatible-mode/v1", "/compatible-mode/v1/chat/completions"},
		{"/compatible-mode/v1/chat/completions", "/compatible-mode/v1/chat/completions"},
		{"/proxy/chat/completions", "/proxy/chat/completions"},
		{"/compatible-mode/v1?api-version=2026", "/compatible-mode/v1/chat/completions"},
		{"/tenant%2Fteam/v1", "/tenant%2Fteam/v1/chat/completions"},
		{"/tenant%2Fteam/v1/chat/completions", "/tenant%2Fteam/v1/chat/completions"},
	} {
		t.Run(tc.base, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.EscapedPath() != tc.path {
					t.Errorf("completion path = %q; want %q", r.URL.EscapedPath(), tc.path)
					http.NotFound(w, r)
					return
				}
				if strings.Contains(tc.base, "?") && r.URL.Query().Get("api-version") != "2026" {
					t.Error("provider query parameter lost")
				}
				if r.Header.Get("Authorization") != "Bearer fixture-only" {
					t.Error("provider authorization missing")
				}
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
					return
				}
				if payload["model"] != "qwen3.8-max" {
					t.Error("provider model override missing")
				}
				if payload["stream"] == true {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\ndata: [DONE]\n\n")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"hello"}}]}`)
			}))
			defer server.Close()
			service := &Service{}
			provider := &aiUpstream{base: server.URL + tc.base, key: "fixture-only", model: "qwen3.8-max"}
			payload := map[string]any{"messages": []any{map[string]any{"role": "user", "content": "hello"}}, "stream": false}
			response, err := service.postAICompletion(context.Background(), payload, provider)
			if err != nil || extractAIReply(response) != "hello" {
				t.Fatalf("nonstream completion failed: %v", err)
			}
			var answer strings.Builder
			err = service.streamAICompletion(context.Background(), payload, provider, func(delta string) { answer.WriteString(delta) })
			if err != nil || answer.String() != "hello" {
				t.Fatalf("stream completion failed: %v, answer %q", err, answer.String())
			}
		})
	}
}

func TestAICompletionFailureDoesNotExposeUpstreamBody(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 429, 500, 504} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"error":"secret-key-and-private-prompt"}`)
		}))
		service := &Service{}
		provider := &aiUpstream{base: server.URL + "/v1", model: "test"}
		_, err := service.postAICompletion(context.Background(), map[string]any{}, provider)
		if err == nil || strings.Contains(err.Error(), "secret-key") || !strings.Contains(err.Error(), aiCompletionFailureCategory(status, nil)) {
			t.Errorf("unsafe or unclassified completion error: %v", err)
		}
		err = service.streamAICompletion(context.Background(), map[string]any{}, provider, func(string) { t.Error("error response emitted answer") })
		if err == nil || strings.Contains(err.Error(), "secret-key") {
			t.Errorf("unsafe or missing stream error: %v", err)
		}
		server.Close()
	}
}

func TestAICompletionQwenForcedToolsPreserveConstraintAndPayloadIsolation(t *testing.T) {
	for _, choice := range []any{"required", map[string]any{"type": "function", "function": map[string]any{"name": "get_my_daily_plan"}}} {
		original := map[string]any{"model": "qwen3.8-max", "tool_choice": choice, "enable_thinking": true}
		request := aiCompletionProviderPayload("https://dashscope.aliyuncs.com/compatible-mode/v1/chat/completions", original)
		if request["enable_thinking"] != false {
			t.Fatal("forced tool call retained unsupported thinking mode")
		}
		before, _ := json.Marshal(original["tool_choice"])
		after, _ := json.Marshal(request["tool_choice"])
		if string(before) != string(after) || original["enable_thinking"] != true {
			t.Fatal("tool constraint relaxed or shared fallback payload changed")
		}
	}
	for _, tc := range []struct{ target, model, choice string }{
		{"https://dashscope.aliyuncs.com/compatible-mode/v1/chat/completions", "qwen3.8-max", "auto"},
		{"https://dashscope.aliyuncs.com/compatible-mode/v1/chat/completions", "qwen3.8-max", "none"},
		{"https://models.example.test/v1/chat/completions", "qwen3.8-max", "required"},
		{"https://dashscope.aliyuncs.com/compatible-mode/v1/chat/completions", "other-model", "required"},
	} {
		payload := map[string]any{"model": tc.model, "tool_choice": tc.choice}
		if _, changed := aiCompletionProviderPayload(tc.target, payload)["enable_thinking"]; changed {
			t.Errorf("unrelated request changed: %+v", tc)
		}
	}
}

func TestAICompletionTransportFailureRedactsQueryAndPreservesCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.Close()
	service := &Service{}
	provider := &aiUpstream{base: server.URL + "/v1?api_key=private-query-secret", model: "test"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, requestContext := range []context.Context{context.Background(), ctx} {
		_, err := service.postAICompletion(requestContext, map[string]any{}, provider)
		if err == nil || strings.Contains(err.Error(), "private-query-secret") || strings.Contains(err.Error(), server.URL) {
			t.Fatalf("unsafe or missing transport error: %v", err)
		}
		if requestContext == ctx && !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation lost: %v", err)
		}
		err = service.streamAICompletion(requestContext, map[string]any{}, provider, func(string) { t.Error("transport failure emitted an answer") })
		if err == nil || strings.Contains(err.Error(), "private-query-secret") || strings.Contains(err.Error(), server.URL) {
			t.Fatalf("unsafe or missing stream transport error: %v", err)
		}
		if requestContext == ctx && !errors.Is(err, context.Canceled) {
			t.Fatalf("stream cancellation lost: %v", err)
		}
	}
}
