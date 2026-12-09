package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/assistant"
	"github.com/Jclaw-AI/jclaw/server/internal/config"
)

// fakeLLM is an OpenAI-compatible streaming endpoint.
type fakeLLM struct {
	mu       sync.Mutex
	requests []map[string]any
	srv      *httptest.Server
}

func newFakeLLM(t *testing.T) *fakeLLM {
	f := &fakeLLM{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"message":"bad key"}}`)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.requests = append(f.requests, body)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		for _, s := range []string{"了解", "しました"} {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", s)
			w.(http.Flusher).Flush()
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeLLM) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func newAIServer(t *testing.T, env config.AIEnv) (string, *fakeChat, *client, *client) {
	return newChatServerWith(t, func(s *Server) {
		s.AI = assistant.New(&assistant.Assistant{
			Chat: s.Chat, DB: s.DB, Box: s.Box, Env: env, Locale: "ja", Log: s.Log,
			Names: func(ctx context.Context, ids []string) map[string]string {
				m, _ := s.Users.ByChatUserIDs(ctx, ids)
				out := map[string]string{}
				for id, u := range m {
					out[id] = u.DisplayName
				}
				return out
			},
		})
	})
}

// waitForPost polls a channel until a post by the assistant matches want.
func waitForPost(t *testing.T, c *client, cid string, want func(msg string) bool) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, body := c.do("GET", "/api/chat/channels/"+cid+"/posts", nil)
		posts, _ := body["posts"].([]any)
		for _, p := range posts {
			pm := p.(map[string]any)
			u, _ := pm["user"].(map[string]any)
			if u != nil && u["bot"] == true && want(pm["message"].(string)) {
				return pm["message"].(string)
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("assistant did not reply")
	return ""
}

func TestAIRepliesInDirectMessage(t *testing.T) {
	llmSrv := newFakeLLM(t)
	_, _, admin, member := newAIServer(t, config.AIEnv{OpenAIBaseURL: llmSrv.srv.URL, OpenAIAPIKey: "sk-test", Model: "test-model"})

	_, body := member.do("GET", "/api/chat/users", nil)
	first := body["users"].([]any)[0].(map[string]any)
	if first["id"] != "ai" || first["bot"] != true {
		t.Fatalf("assistant missing from user list: %v", body)
	}
	code, body := member.do("POST", "/api/chat/direct", map[string]any{"user_id": "ai"})
	if code != 200 {
		t.Fatalf("open AI DM: %d %v", code, body)
	}
	cid := body["channel"].(map[string]any)["id"].(string)
	member.do("POST", "/api/chat/channels/"+cid+"/posts", map[string]any{"message": "来週の予定をまとめて"})
	msg := waitForPost(t, member, cid, func(m string) bool { return m == "了解しました" })
	if msg != "了解しました" {
		t.Fatalf("reply %q", msg)
	}

	llmSrv.mu.Lock()
	req := llmSrv.requests[0]
	llmSrv.mu.Unlock()
	msgs := req["messages"].([]any)
	last := msgs[len(msgs)-1].(map[string]any)
	if req["model"] != "test-model" || msgs[0].(map[string]any)["role"] != "system" || last["content"] != "佐藤 花子: 来週の予定をまとめて" {
		t.Fatalf("LLM request: %v", req)
	}

	// The DM shows up with the assistant as peer.
	_, body = member.do("GET", "/api/chat/channels", nil)
	found := false
	for _, c := range body["channels"].([]any) {
		if p, _ := c.(map[string]any)["peer"].(map[string]any); p != nil && p["bot"] == true {
			found = true
		}
	}
	if !found {
		t.Fatalf("AI DM not listed: %v", body)
	}
	_ = admin
}

func TestAIRepliesToMentionOnly(t *testing.T) {
	llmSrv := newFakeLLM(t)
	_, _, admin, _ := newAIServer(t, config.AIEnv{OpenAIBaseURL: llmSrv.srv.URL, OpenAIAPIKey: "sk-test", Model: "m"})
	_, body := admin.do("POST", "/api/chat/channels", map[string]any{"display_name": "dev", "private": true})
	cid := body["channel"].(map[string]any)["id"].(string)

	admin.do("POST", "/api/chat/channels/"+cid+"/posts", map[string]any{"message": "普通の会話"})
	time.Sleep(300 * time.Millisecond)
	if llmSrv.count() != 0 {
		t.Fatal("assistant replied without a mention")
	}
	admin.do("POST", "/api/chat/channels/"+cid+"/posts", map[string]any{"message": "@ai 要約して"})
	waitForPost(t, admin, cid, func(m string) bool { return m == "了解しました" })
}

func TestAINotConfigured(t *testing.T) {
	_, _, admin, _ := newAIServer(t, config.AIEnv{OpenAIBaseURL: "https://apirouter.jp/v1"})
	_, body := admin.do("POST", "/api/chat/direct", map[string]any{"user_id": "ai"})
	cid := body["channel"].(map[string]any)["id"].(string)
	admin.do("POST", "/api/chat/channels/"+cid+"/posts", map[string]any{"message": "hi"})
	waitForPost(t, admin, cid, func(m string) bool { return strings.Contains(m, "設定されていません") })
}

func TestAIProviderErrorShown(t *testing.T) {
	llmSrv := newFakeLLM(t)
	_, _, admin, _ := newAIServer(t, config.AIEnv{OpenAIBaseURL: llmSrv.srv.URL, OpenAIAPIKey: "wrong", Model: "m"})
	_, body := admin.do("POST", "/api/chat/direct", map[string]any{"user_id": "ai"})
	cid := body["channel"].(map[string]any)["id"].(string)
	admin.do("POST", "/api/chat/channels/"+cid+"/posts", map[string]any{"message": "hi"})
	waitForPost(t, admin, cid, func(m string) bool { return strings.Contains(m, "HTTP 401") && strings.Contains(m, "bad key") })
}

func TestAdminAISettings(t *testing.T) {
	llmSrv := newFakeLLM(t)
	_, _, admin, member := newAIServer(t, config.AIEnv{OpenAIBaseURL: "https://apirouter.jp/v1", AnthropicBaseURL: "https://apirouter.jp"})

	if code, _ := member.do("GET", "/api/admin/ai", nil); code != 403 {
		t.Fatalf("member reads AI settings: %d", code)
	}
	code, body := admin.do("GET", "/api/admin/ai", nil)
	st := body["settings"].(map[string]any)
	if code != 200 || st["source"] != "env" || st["base_url"] != "https://apirouter.jp/v1" || st["enabled"] != false {
		t.Fatalf("defaults: %d %v", code, body)
	}

	bad := map[string]any{"enabled": true, "protocol": "openai", "base_url": "ftp://x", "model": "m"}
	if code, body := admin.do("PUT", "/api/admin/ai", bad); code != 400 || errCode(body) != "invalid_base_url" {
		t.Fatalf("bad url: %d %v", code, body)
	}
	noKey := map[string]any{"enabled": true, "protocol": "openai", "base_url": llmSrv.srv.URL, "model": "m"}
	if code, body := admin.do("PUT", "/api/admin/ai", noKey); code != 400 || errCode(body) != "missing_api_key" {
		t.Fatalf("no key: %d %v", code, body)
	}

	code, body = admin.do("POST", "/api/admin/ai/test", map[string]any{"protocol": "openai", "base_url": llmSrv.srv.URL, "model": "m", "api_key": "sk-test"})
	if code != 200 || body["ok"] != true || body["reply"] != "了解しました" {
		t.Fatalf("test connection: %d %v", code, body)
	}
	code, body = admin.do("POST", "/api/admin/ai/test", map[string]any{"protocol": "openai", "base_url": llmSrv.srv.URL, "model": "m", "api_key": "nope"})
	if code != 200 || body["ok"] != false || !strings.Contains(body["error"].(string), "401") {
		t.Fatalf("failed test: %d %v", code, body)
	}

	good := map[string]any{"enabled": true, "protocol": "openai", "base_url": llmSrv.srv.URL + "/", "model": "m", "api_key": "sk-test"}
	code, body = admin.do("PUT", "/api/admin/ai", good)
	st = body["settings"].(map[string]any)
	if code != 200 || st["source"] != "settings" || st["has_api_key"] != true || st["base_url"] != llmSrv.srv.URL {
		t.Fatalf("save: %d %v", code, body)
	}
	if _, leaked := st["api_key"]; leaked {
		t.Fatal("API key returned to the client")
	}
	// Saving without api_key keeps the stored key.
	delete(good, "api_key")
	good["model"] = "m2"
	if _, body := admin.do("PUT", "/api/admin/ai", good); body["settings"].(map[string]any)["has_api_key"] != true {
		t.Fatalf("key dropped: %v", body)
	}
	// And the assistant uses the saved settings.
	_, body = admin.do("POST", "/api/chat/direct", map[string]any{"user_id": "ai"})
	cid := body["channel"].(map[string]any)["id"].(string)
	admin.do("POST", "/api/chat/channels/"+cid+"/posts", map[string]any{"message": "hi"})
	waitForPost(t, admin, cid, func(m string) bool { return m == "了解しました" })
	llmSrv.mu.Lock()
	model := llmSrv.requests[len(llmSrv.requests)-1]["model"]
	llmSrv.mu.Unlock()
	if model != "m2" {
		t.Fatalf("model %v", model)
	}
}

func TestAIRepliesToMentionInPublicChannel(t *testing.T) {
	llmSrv := newFakeLLM(t)
	_, _, admin, _ := newAIServer(t, config.AIEnv{OpenAIBaseURL: llmSrv.srv.URL, OpenAIAPIKey: "sk-test", Model: "m"})
	_, body := admin.do("POST", "/api/chat/channels", map[string]any{"display_name": "general"})
	cid := body["channel"].(map[string]any)["id"].(string)
	admin.do("POST", "/api/chat/channels/"+cid+"/posts", map[string]any{"message": "@jclaw-ai 議題は？"})
	waitForPost(t, admin, cid, func(m string) bool { return m == "了解しました" })
}
