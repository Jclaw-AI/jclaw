package worker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPlanChatCompletionsURL(t *testing.T) {
	cases := []struct{ name, base, want string }{
		{
			name: "控制面里的标准写法：base 已带 /v1，不许再补一个",
			base: "https://llm.example.com/v1",
			want: "https://llm.example.com/v1/chat/completions",
		},
		{
			name: "带尾斜杠的同一个 base",
			base: "https://llm.example.com/v1/",
			want: "https://llm.example.com/v1/chat/completions",
		},
		{
			name: "已经是完整端点：原样返回，不许再拼",
			base: "https://llm.example.com/v1/chat/completions",
			want: "https://llm.example.com/v1/chat/completions",
		},
		{

			name: "裸 base（jclaw-ai 适配器）：仍要补完整路径",
			base: "http://jclaw-ai:3457",
			want: "http://jclaw-ai:3457/v1/chat/completions",
		},
		{
			name: "空 base：返回空串，别拼出一个只有路径的 URL",
			base: "   ",
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := planChatCompletionsURL(tc.base); got != tc.want {
				t.Fatalf("base=%q\n got=%q\nwant=%q", tc.base, got, tc.want)
			}
		})
	}
}

func TestCallPlanLLMHitsSingleV1Path(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if !strings.HasSuffix(r.URL.Path, "/v1/chat/completions") || strings.Contains(r.URL.Path, "/v1/v1/") {

			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}],"usage":{"completion_tokens":1}}`))
	}))
	defer server.Close()

	svc := newPoolTestService(t)

	up := &planLLMUpstream{base: server.URL + "/compatible-mode/v1", model: "gpt-5-mini"}
	got := svc.callPlanLLM(context.Background(), up, "hi", 50)
	if got != "ok" {
		t.Fatalf("调用应成功, got=%q path=%q", got, gotPath)
	}
	if strings.Contains(gotPath, "/v1/v1/") {
		t.Fatalf("打出去的路径出现了双 v1: %q", gotPath)
	}
	if gotPath != "/compatible-mode/v1/chat/completions" {
		t.Fatalf("path=%q want=/compatible-mode/v1/chat/completions", gotPath)
	}
}
