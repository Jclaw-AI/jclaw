package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const anthropicVersion = "2023-06-01"

func isAnthropicProtocol(protocol string) bool {
	p := strings.ToLower(strings.TrimSpace(protocol))
	return strings.Contains(p, "anthropic") || strings.Contains(p, "claude")
}

func anthropicEndpoint(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	base = strings.TrimSuffix(base, "/v1/messages")
	base = strings.TrimSuffix(base, "/v1")
	return base + "/v1/messages"
}

func anthropicRequestFromOpenAI(payload map[string]any) map[string]any {
	out := map[string]any{}
	if m := strings.TrimSpace(chatAnyString(payload["model"])); m != "" {
		out["model"] = m
	}
	if t, ok := payload["temperature"]; ok {
		out["temperature"] = t
	}
	maxTokens := intFromAny(payload["max_tokens"])

	if maxTokens < 2048 {
		maxTokens = 2048
	}
	out["max_tokens"] = maxTokens

	systemParts := []string{}
	type amsg struct {
		role    string
		content []map[string]any
	}
	msgs := []amsg{}
	appendMsg := func(role string, blocks ...map[string]any) {
		if len(blocks) == 0 {
			return
		}
		if n := len(msgs); n > 0 && msgs[n-1].role == role {
			msgs[n-1].content = append(msgs[n-1].content, blocks...)
			return
		}
		msgs = append(msgs, amsg{role: role, content: blocks})
	}
	textBlock := func(text string) map[string]any {
		return map[string]any{"type": "text", "text": text}
	}

	rawMessages, _ := payload["messages"].([]map[string]any)
	if rawMessages == nil {
		if anyList, ok := payload["messages"].([]any); ok {
			for _, item := range anyList {
				if m, ok := item.(map[string]any); ok {
					rawMessages = append(rawMessages, m)
				}
			}
		}
	}
	for _, m := range rawMessages {
		role := strings.TrimSpace(chatAnyString(m["role"]))
		switch role {
		case "system":
			if c := strings.TrimSpace(chatAnyString(m["content"])); c != "" {
				systemParts = append(systemParts, c)
			}
		case "user":
			blocks := anthropicContentBlocks(m["content"])
			appendMsg("user", blocks...)
		case "assistant":

			if raw, ok := m["_anthropic_content"].([]any); ok && len(raw) > 0 {
				blocks := make([]map[string]any, 0, len(raw))
				for _, rb := range raw {
					if bm, ok := rb.(map[string]any); ok {
						blocks = append(blocks, bm)
					}
				}
				appendMsg("assistant", blocks...)
				continue
			}
			blocks := []map[string]any{}
			if c := strings.TrimSpace(chatAnyString(m["content"])); c != "" {
				blocks = append(blocks, textBlock(c))
			}
			for _, call := range agenticToolCalls(m) {
				id, name, args := agenticParseCall(call)
				if name == "" {
					continue
				}
				blocks = append(blocks, map[string]any{
					"type": "tool_use", "id": firstString(id, "call_"+name), "name": name, "input": args,
				})
			}
			appendMsg("assistant", blocks...)
		case "tool":

			appendMsg("user", map[string]any{
				"type":        "tool_result",
				"tool_use_id": chatAnyString(m["tool_call_id"]),
				"content":     chatAnyString(m["content"]),
			})
		}
	}
	if len(systemParts) > 0 {
		out["system"] = strings.Join(systemParts, "\n\n")
	}

	if len(msgs) > 0 && msgs[0].role != "user" {
		msgs = append([]amsg{{role: "user", content: []map[string]any{textBlock("（继续）")}}}, msgs...)
	}
	outMsgs := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		outMsgs = append(outMsgs, map[string]any{"role": m.role, "content": m.content})
	}
	out["messages"] = outMsgs

	if rawTools, ok := payload["tools"].([]map[string]any); ok && len(rawTools) > 0 {
		tools := make([]map[string]any, 0, len(rawTools))
		for _, t := range rawTools {
			fn, _ := t["function"].(map[string]any)
			if fn == nil {
				continue
			}
			name := strings.TrimSpace(chatAnyString(fn["name"]))
			if name == "" {
				continue
			}
			schema := fn["parameters"]
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			tools = append(tools, map[string]any{
				"name": name, "description": chatAnyString(fn["description"]), "input_schema": schema,
			})
		}
		if len(tools) > 0 {
			out["tools"] = tools
			choice := map[string]any{"type": "auto"}
			if strings.EqualFold(strings.TrimSpace(chatAnyString(payload["tool_choice"])), "required") {
				choice["type"] = "any"
			} else if selected, ok := payload["tool_choice"].(map[string]any); ok {
				function, _ := selected["function"].(map[string]any)
				if name := strings.TrimSpace(chatAnyString(function["name"])); name != "" {
					choice = map[string]any{"type": "tool", "name": name}
				}
			}
			out["tool_choice"] = choice
		}
	}
	return out
}

func anthropicContentBlocks(content any) []map[string]any {
	blocks := []map[string]any{}
	switch c := content.(type) {
	case string:
		if strings.TrimSpace(c) != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": c})
		}
	case []any:
		for _, item := range c {
			part, ok := item.(map[string]any)
			if !ok {
				continue
			}
			switch chatAnyString(part["type"]) {
			case "text":
				if t := strings.TrimSpace(chatAnyString(part["text"])); t != "" {
					blocks = append(blocks, map[string]any{"type": "text", "text": t})
				}
			case "image_url":
				urlStr := ""
				if iu, ok := part["image_url"].(map[string]any); ok {
					urlStr = strings.TrimSpace(chatAnyString(iu["url"]))
				}
				if urlStr != "" {
					blocks = append(blocks, map[string]any{
						"type": "image", "source": map[string]any{"type": "url", "url": urlStr},
					})
				}
			}
		}
	case []map[string]any:
		anyList := make([]any, 0, len(c))
		for _, m := range c {
			anyList = append(anyList, m)
		}
		return anthropicContentBlocks(anyList)
	}
	return blocks
}

func anthropicResponseToOpenAI(resp map[string]any) map[string]any {
	texts := []string{}
	toolCalls := []any{}
	if blocks, ok := resp["content"].([]any); ok {
		for _, b := range blocks {
			block, ok := b.(map[string]any)
			if !ok {
				continue
			}
			switch chatAnyString(block["type"]) {
			case "text":
				if t := chatAnyString(block["text"]); t != "" {
					texts = append(texts, t)
				}
			case "tool_use":
				args := "{}"
				if raw, err := json.Marshal(block["input"]); err == nil {
					args = string(raw)
				}
				toolCalls = append(toolCalls, map[string]any{
					"id":   chatAnyString(block["id"]),
					"type": "function",
					"function": map[string]any{
						"name":      chatAnyString(block["name"]),
						"arguments": args,
					},
				})
			}
		}
	}
	finish := "stop"
	switch chatAnyString(resp["stop_reason"]) {
	case "tool_use":
		finish = "tool_calls"
	case "max_tokens":
		finish = "length"
	}
	message := map[string]any{"role": "assistant", "content": strings.Join(texts, "")}
	if len(toolCalls) > 0 {
		message["tool_calls"] = toolCalls
	}
	if rawBlocks, ok := resp["content"].([]any); ok && len(rawBlocks) > 0 {
		message["_anthropic_content"] = rawBlocks
	}
	out := map[string]any{
		"id":      chatAnyString(resp["id"]),
		"model":   chatAnyString(resp["model"]),
		"choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finish}},
	}
	if usage, ok := resp["usage"]; ok {
		out["usage"] = usage
	}
	return out
}

func (s *Service) postAnthropicMessages(ctx context.Context, base string, apiKey string, payload map[string]any) (map[string]any, error) {
	body := anthropicRequestFromOpenAI(payload)
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, anthropicEndpoint(base), bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("anthropic-version", anthropicVersion)
	if apiKey != "" {
		req.Header.Set("x-api-key", apiKey)

		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	res, err := (&http.Client{Timeout: 120 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	rawBody, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	raw := map[string]any{}
	_ = json.Unmarshal(rawBody, &raw)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		errMsg := ""
		if e, ok := raw["error"].(map[string]any); ok {
			errMsg = chatAnyString(e["message"])
		}
		return nil, fmt.Errorf("%s", firstString(errMsg, strings.TrimSpace(string(rawBody)), fmt.Sprintf("anthropic HTTP %d", res.StatusCode)))
	}
	return anthropicResponseToOpenAI(raw), nil
}

func intFromAny(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int32:
		return int(n)
	case int64:
		return int(n)
	case float32:
		return int(n)
	case float64:
		return int(n)
	}
	return 0
}

func agenticToolCalls(msg map[string]any) []map[string]any {
	raw, ok := msg["tool_calls"].([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func agenticParseCall(c map[string]any) (callID string, name string, args map[string]any) {
	callID = chatAnyString(c["id"])
	args = map[string]any{}
	fn, _ := c["function"].(map[string]any)
	if fn != nil {
		name = strings.TrimSpace(chatAnyString(fn["name"]))
		if raw := strings.TrimSpace(chatAnyString(fn["arguments"])); raw != "" {
			_ = json.Unmarshal([]byte(raw), &args)
		}
	}
	return callID, name, args
}
