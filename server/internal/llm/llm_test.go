package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOpenAIStream(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("bad request %s %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, s := range []string{"こん", "にちは"} {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", s)
		}
		fmt.Fprint(w, ": keep-alive\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	var deltas []string
	text, err := New().Stream(context.Background(), Config{Protocol: OpenAI, BaseURL: srv.URL + "/v1/", APIKey: "k", Model: "m"},
		"be nice", []Message{{"user", "hi"}}, func(s string) { deltas = append(deltas, s) })
	if err != nil || text != "こんにちは" || len(deltas) != 2 {
		t.Fatalf("text=%q deltas=%v err=%v", text, deltas, err)
	}
	msgs := got["messages"].([]any)
	if got["stream"] != true || len(msgs) != 2 || msgs[0].(map[string]any)["role"] != "system" {
		t.Fatalf("request body: %v", got)
	}
}

func TestAnthropicStream(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "k" || r.Header.Get("anthropic-version") == "" {
			t.Errorf("bad request %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\"}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"Hello\"}}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\" world\"}}\n\n")
		fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()

	text, err := New().Stream(context.Background(), Config{Protocol: Anthropic, BaseURL: srv.URL, APIKey: "k", Model: "m"},
		"sys", []Message{{"assistant", "earlier"}, {"user", "a"}, {"user", "b"}}, nil)
	if err != nil || text != "Hello world" {
		t.Fatalf("text=%q err=%v", text, err)
	}
	msgs := got["messages"].([]any)
	if got["system"] != "sys" || len(msgs) != 1 || msgs[0].(map[string]any)["content"] != "a\n\nb" {
		t.Fatalf("request body: %v", got)
	}
}

func TestProviderError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"message":"invalid api key"}}`)
	}))
	defer srv.Close()
	_, err := New().Stream(context.Background(), Config{Protocol: OpenAI, BaseURL: srv.URL, APIKey: "k", Model: "m"}, "", []Message{{"user", "x"}}, nil)
	var pe *Error
	if !errors.As(err, &pe) || pe.Status != 401 || !strings.Contains(pe.Message, "invalid api key") {
		t.Fatalf("err = %v", err)
	}
}

func TestConfigValidation(t *testing.T) {
	c := New()
	if _, err := c.Stream(context.Background(), Config{Protocol: OpenAI, Model: "m"}, "", nil, nil); err == nil {
		t.Fatal("missing key accepted")
	}
	if _, err := c.Stream(context.Background(), Config{Protocol: "x", APIKey: "k", Model: "m"}, "", nil, nil); err == nil {
		t.Fatal("unknown protocol accepted")
	}
}
