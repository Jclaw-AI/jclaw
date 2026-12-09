package chat

import (
	"encoding/json"
	"testing"
)

func TestAnthropicRequestFromOpenAI(t *testing.T) {
	payload := map[string]any{
		"model":       "claude-sonnet-5",
		"temperature": 0.2,
		"messages": []map[string]any{
			{"role": "system", "content": "你是管家"},
			{"role": "user", "content": "今天谁在岗"},
			{"role": "assistant", "content": "", "tool_calls": []any{map[string]any{
				"id": "call_1", "type": "function",
				"function": map[string]any{"name": "get_today_attendance", "arguments": "{}"},
			}}},
			{"role": "tool", "tool_call_id": "call_1", "content": "【实时出勤】7人到岗"},
		},
		"tools": []map[string]any{{
			"type": "function",
			"function": map[string]any{
				"name": "get_today_attendance", "description": "查出勤",
				"parameters": map[string]any{"type": "object", "properties": map[string]any{}},
			},
		}},
	}
	out := anthropicRequestFromOpenAI(payload)
	if out["system"] != "你是管家" {
		t.Fatalf("system 收拢失败: %v", out["system"])
	}
	if out["max_tokens"] != 2048 {
		t.Fatalf("缺省 max_tokens 应抬底 2048(thinking 模型预算): %v", out["max_tokens"])
	}
	msgs := out["messages"].([]map[string]any)

	if len(msgs) != 3 || msgs[0]["role"] != "user" || msgs[1]["role"] != "assistant" || msgs[2]["role"] != "user" {
		t.Fatalf("消息角色序错: %+v", msgs)
	}
	asstBlocks := msgs[1]["content"].([]map[string]any)
	if asstBlocks[0]["type"] != "tool_use" || asstBlocks[0]["name"] != "get_today_attendance" {
		t.Fatalf("tool_use 翻译错: %+v", asstBlocks)
	}
	resBlocks := msgs[2]["content"].([]map[string]any)
	if resBlocks[0]["type"] != "tool_result" || resBlocks[0]["tool_use_id"] != "call_1" {
		t.Fatalf("tool_result 翻译错: %+v", resBlocks)
	}
	tools := out["tools"].([]map[string]any)
	if len(tools) != 1 || tools[0]["name"] != "get_today_attendance" || tools[0]["input_schema"] == nil {
		t.Fatalf("tools 翻译错: %+v", tools)
	}
}

func TestAnthropicRequestMapsRequiredToolChoiceToAny(t *testing.T) {
	out := anthropicRequestFromOpenAI(map[string]any{
		"messages": []map[string]any{{"role": "user", "content": "查大阪房源"}},
		"tools": []map[string]any{{
			"type": "function",
			"function": map[string]any{
				"name":       "search_properties",
				"parameters": map[string]any{"type": "object", "properties": map[string]any{}},
			},
		}},
		"tool_choice": "required",
	})
	choice, _ := out["tool_choice"].(map[string]any)
	if choice["type"] != "any" {
		t.Fatalf("required tool_choice should map to Anthropic any: %+v", choice)
	}
}

func TestAnthropicRequestMapsNamedToolChoice(t *testing.T) {
	payload := map[string]any{
		"messages": []map[string]any{{"role": "user", "content": "统计任务"}},
		"tools": []map[string]any{{"type": "function", "function": map[string]any{
			"name": "get_visible_task_stats", "parameters": map[string]any{"type": "object"},
		}}},
		"tool_choice": map[string]any{"type": "function", "function": map[string]any{"name": "get_visible_task_stats"}},
	}
	out := anthropicRequestFromOpenAI(payload)
	choice, _ := out["tool_choice"].(map[string]any)
	if choice["type"] != "tool" || choice["name"] != "get_visible_task_stats" {
		t.Fatalf("named tool choice=%+v", choice)
	}
}

func TestAnthropicResponseToOpenAI(t *testing.T) {
	raw := `{"id":"msg_1","model":"claude-sonnet-5","stop_reason":"tool_use","content":[
	  {"type":"text","text":"我查一下。"},
	  {"type":"tool_use","id":"toolu_1","name":"search_resources","input":{"query":"报销"}}
	]}`
	var resp map[string]any
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatal(err)
	}
	out := anthropicResponseToOpenAI(resp)
	msg := agenticMessage(out)
	if msg == nil {
		t.Fatal("choices/message 形状不对")
	}
	calls := agenticToolCalls(msg)
	if len(calls) != 1 {
		t.Fatalf("tool_calls 应 1 个: %+v", calls)
	}
	id, name, args := agenticParseCall(calls[0])
	if id != "toolu_1" || name != "search_resources" || agenticStrArg(args, "query") != "报销" {
		t.Fatalf("tool_use→tool_calls 翻译错: %s %s %v", id, name, args)
	}

	raw2 := `{"id":"m2","stop_reason":"end_turn","content":[{"type":"text","text":"答案"}]}`
	var resp2 map[string]any
	_ = json.Unmarshal([]byte(raw2), &resp2)
	out2 := anthropicResponseToOpenAI(resp2)
	if extractAIReply(out2) != "答案" {
		t.Fatalf("纯文本响应经 extractAIReply 应得到答案: %v", out2)
	}
}

func TestAnthropicEndpointNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"https://api.anthropic.com":             "https://api.anthropic.com/v1/messages",
		"https://api.anthropic.com/v1":          "https://api.anthropic.com/v1/messages",
		"https://relay.example.com/v1/messages": "https://relay.example.com/v1/messages",
	} {
		if got := anthropicEndpoint(in); got != want {
			t.Errorf("endpoint(%q)=%q want %q", in, got, want)
		}
	}
	if !isAnthropicProtocol("anthropic") || !isAnthropicProtocol("Claude") || isAnthropicProtocol("openai_compatible") {
		t.Fatal("isAnthropicProtocol 判定错")
	}
}

func TestApplyUpstreamModelForcesPerUpstream(t *testing.T) {

	payload := map[string]any{"model": "gpt-5.4"}
	applyUpstreamModel(payload, "gpt-5.4", &aiUpstream{base: "x", model: "claude-sonnet-5"})
	if payload["model"] != "claude-sonnet-5" {
		t.Fatalf("上游1未生效: %v", payload["model"])
	}
	applyUpstreamModel(payload, "gpt-5.4", &aiUpstream{base: "y", model: "gpt-5.4"})
	if payload["model"] != "gpt-5.4" {
		t.Fatalf("上游2被污染的模型没换回: %v", payload["model"])
	}
}

func TestAnthropicThinkingRoundTrip(t *testing.T) {

	raw := `{"id":"m","stop_reason":"tool_use","content":[
	  {"type":"thinking","thinking":"考虑一下","signature":"sig"},
	  {"type":"tool_use","id":"t1","name":"f","input":{}}
	]}`
	var resp map[string]any
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatal(err)
	}
	out := anthropicResponseToOpenAI(resp)
	msg := agenticMessage(out)
	rawBlocks, ok := msg["_anthropic_content"].([]any)
	if !ok || len(rawBlocks) != 2 {
		t.Fatalf("原始块未携带: %v", msg["_anthropic_content"])
	}
	req := anthropicRequestFromOpenAI(map[string]any{
		"messages": []map[string]any{
			{"role": "user", "content": "hi"},
			{"role": "assistant", "content": "", "tool_calls": msg["tool_calls"], "_anthropic_content": rawBlocks},
			{"role": "tool", "tool_call_id": "t1", "content": "结果"},
		},
	})
	msgs := req["messages"].([]map[string]any)
	asst := msgs[1]["content"].([]map[string]any)
	if len(asst) != 2 || asst[0]["type"] != "thinking" || asst[1]["type"] != "tool_use" {
		t.Fatalf("thinking 块未原样回带: %+v", asst)
	}
	if req["max_tokens"] != 2048 {
		t.Fatalf("max_tokens 应抬底 2048: %v", req["max_tokens"])
	}
}

func agenticMessage(resp map[string]any) map[string]any {
	choices, ok := resp["choices"].([]any)
	if !ok || len(choices) == 0 {
		return nil
	}
	c0, ok := choices[0].(map[string]any)
	if !ok {
		return nil
	}
	msg, _ := c0["message"].(map[string]any)
	return msg
}

func agenticStrArg(args map[string]any, key string) string {
	return chatAnyString(args[key])
}
