// Package llm streams chat completions from OpenAI-compatible or
// Anthropic-compatible APIs. Any provider that speaks one of the two
// protocols works; APIRouter is the suggested default.
package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Protocols.
const (
	OpenAI    = "openai"
	Anthropic = "anthropic"
)

// Default endpoints (APIRouter).
const (
	DefaultOpenAIBaseURL    = "https://apirouter.jp/v1"
	DefaultAnthropicBaseURL = "https://apirouter.jp"
)

// Config selects a provider and model.
type Config struct {
	Protocol  string
	BaseURL   string
	APIKey    string
	Model     string
	MaxTokens int
}

// Message is one turn of the conversation.
type Message struct {
	Role    string // "user" or "assistant"
	Content string
}

// Error is a provider error with its HTTP status.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("llm: HTTP %d: %s", e.Status, e.Message) }

// Client calls the provider.
type Client struct {
	HTTP *http.Client
}

// New returns a client with sane timeouts for streaming.
func New() *Client {
	return &Client{HTTP: &http.Client{Timeout: 5 * time.Minute}}
}

// Stream sends the conversation and calls onDelta with each text fragment.
// It returns the full text.
func (c *Client) Stream(ctx context.Context, cfg Config, system string, msgs []Message, onDelta func(string)) (string, error) {
	if cfg.APIKey == "" {
		return "", errors.New("llm: API key is not set")
	}
	if cfg.Model == "" {
		return "", errors.New("llm: model is not set")
	}
	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = 2048
	}
	var req *http.Request
	var err error
	switch cfg.Protocol {
	case OpenAI:
		req, err = openAIRequest(ctx, cfg, system, msgs)
	case Anthropic:
		req, err = anthropicRequest(ctx, cfg, system, msgs)
	default:
		return "", fmt.Errorf("llm: unknown protocol %q", cfg.Protocol)
	}
	if err != nil {
		return "", err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", providerError(resp)
	}
	var out strings.Builder
	emit := func(s string) {
		if s == "" {
			return
		}
		out.WriteString(s)
		if onDelta != nil {
			onDelta(s)
		}
	}
	if cfg.Protocol == OpenAI {
		err = readOpenAI(resp.Body, emit)
	} else {
		err = readAnthropic(resp.Body, emit)
	}
	return out.String(), err
}

func joinURL(base, path string) string {
	return strings.TrimRight(base, "/") + path
}

func openAIRequest(ctx context.Context, cfg Config, system string, msgs []Message) (*http.Request, error) {
	type msg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	body := struct {
		Model     string `json:"model"`
		Messages  []msg  `json:"messages"`
		Stream    bool   `json:"stream"`
		MaxTokens int    `json:"max_tokens"`
	}{Model: cfg.Model, Stream: true, MaxTokens: cfg.MaxTokens}
	if system != "" {
		body.Messages = append(body.Messages, msg{"system", system})
	}
	for _, m := range msgs {
		body.Messages = append(body.Messages, msg{m.Role, m.Content})
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinURL(cfg.BaseURL, "/chat/completions"), bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	return req, nil
}

func anthropicRequest(ctx context.Context, cfg Config, system string, msgs []Message) (*http.Request, error) {
	type msg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	body := struct {
		Model     string `json:"model"`
		System    string `json:"system,omitempty"`
		Messages  []msg  `json:"messages"`
		Stream    bool   `json:"stream"`
		MaxTokens int    `json:"max_tokens"`
	}{Model: cfg.Model, System: system, Stream: true, MaxTokens: cfg.MaxTokens}
	for _, m := range mergeRoles(msgs) {
		body.Messages = append(body.Messages, msg{m.Role, m.Content})
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinURL(cfg.BaseURL, "/v1/messages"), bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("x-api-key", cfg.APIKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	return req, nil
}

// mergeRoles joins consecutive messages with the same role and makes sure
// the conversation starts with a user turn, as the Anthropic API requires.
func mergeRoles(msgs []Message) []Message {
	var out []Message
	for _, m := range msgs {
		if len(out) > 0 && out[len(out)-1].Role == m.Role {
			out[len(out)-1].Content += "\n\n" + m.Content
			continue
		}
		if len(out) == 0 && m.Role != "user" {
			continue
		}
		out = append(out, m)
	}
	return out
}

// sseData yields the data payloads of a Server-Sent Events stream.
func sseData(r io.Reader, fn func(event, data string) (stop bool, err error)) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	event := ""
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			event = ""
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			stop, err := fn(event, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			if err != nil || stop {
				return err
			}
		}
	}
	return sc.Err()
}

func readOpenAI(r io.Reader, emit func(string)) error {
	return sseData(r, func(_, data string) (bool, error) {
		if data == "[DONE]" {
			return true, nil
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return false, nil // tolerate keep-alive or vendor extras
		}
		if chunk.Error != nil {
			return true, &Error{Status: http.StatusBadGateway, Message: chunk.Error.Message}
		}
		for _, c := range chunk.Choices {
			emit(c.Delta.Content)
		}
		return false, nil
	})
}

func readAnthropic(r io.Reader, emit func(string)) error {
	return sseData(r, func(event, data string) (bool, error) {
		var ev struct {
			Type  string `json:"type"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return false, nil
		}
		switch ev.Type {
		case "content_block_delta":
			if ev.Delta.Type == "text_delta" {
				emit(ev.Delta.Text)
			}
		case "message_stop":
			return true, nil
		case "error":
			msg := "provider error"
			if ev.Error != nil {
				msg = ev.Error.Message
			}
			return true, &Error{Status: http.StatusBadGateway, Message: msg}
		}
		return false, nil
	})
}

func providerError(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	msg := strings.TrimSpace(string(b))
	if json.Unmarshal(b, &e) == nil {
		if e.Error.Message != "" {
			msg = e.Error.Message
		} else if e.Message != "" {
			msg = e.Message
		}
	}
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return &Error{Status: resp.StatusCode, Message: msg}
}
