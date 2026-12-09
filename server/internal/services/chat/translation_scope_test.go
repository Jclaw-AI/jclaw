package chat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestDynamicTranslationUsesExplicitTextWithoutMattermostLookup(t *testing.T) {
	mmCalls := 0
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mmCalls++
		http.NotFound(w, r)
	}))
	defer mm.Close()

	aiCalls := 0
	ai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aiCalls++
		if r.URL.Path != "/v1/chat/completions" {
			t.Fatalf("AI path = %q", r.URL.Path)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"model": "unit-model",
			"choices": []map[string]any{{
				"message": map[string]any{"role": "assistant", "content": "Hello"},
			}},
		})
	}))
	defer ai.Close()

	svc := newTranslationScopeTestService(t, mm.URL, ai.URL)
	res := requestTranslation(t, svc, `{"channel_id":"dynamic-field","post_id":"dynamic-k9-zh-CN","target_locale":"en","text":"你好"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["ok"] != true || body["translated_text"] != "Hello" || mmCalls != 0 || aiCalls != 1 {
		t.Fatalf("body=%v mmCalls=%d aiCalls=%d", body, mmCalls, aiCalls)
	}
}

func TestDynamicTranslationRejectsMalformedRequestsBeforeExternalCalls(t *testing.T) {
	for _, test := range []struct {
		name       string
		body       string
		wantStatus int
	}{
		{"missing explicit text", `{"channel_id":"dynamic-field","post_id":"dynamic-k9-en","target_locale":"en"}`, http.StatusForbidden},
		{"blank explicit text", `{"channel_id":"dynamic-field","post_id":"dynamic-k9-en","target_locale":"en","text":"   "}`, http.StatusForbidden},
		{"invalid synthetic id", `{"channel_id":"dynamic-field","post_id":"post-1","target_locale":"en","text":"你好"}`, http.StatusForbidden},
		{"unsafe synthetic id", `{"channel_id":"dynamic-field","post_id":"dynamic-../../post-1","target_locale":"en","text":"你好"}`, http.StatusForbidden},
		{"overlong text", `{"channel_id":"dynamic-field","post_id":"dynamic-k9-en","target_locale":"en","text":"` + strings.Repeat("a", dynamicTranslationMaxTextBytes+1) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		t.Run(test.name, func(t *testing.T) {
			externalCalls := 0
			external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				externalCalls++
				http.NotFound(w, r)
			}))
			defer external.Close()

			svc := newTranslationScopeTestService(t, external.URL, external.URL)
			res := requestTranslation(t, svc, test.body)
			if res.Code != test.wantStatus || externalCalls != 0 {
				t.Fatalf("status=%d want=%d externalCalls=%d body=%s", res.Code, test.wantStatus, externalCalls, res.Body.String())
			}
		})
	}
}

func TestRealMessageTranslationStillRequiresMattermostChannelMembership(t *testing.T) {
	mmCalls := 0
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mmCalls++
		http.Error(w, "not a member", http.StatusForbidden)
	}))
	defer mm.Close()

	aiCalls := 0
	ai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aiCalls++
		http.NotFound(w, r)
	}))
	defer ai.Close()

	svc := newTranslationScopeTestService(t, mm.URL, ai.URL)
	res := requestTranslationWithMattermostToken(t, svc, `{"channel_id":"real-channel","post_id":"post-1","target_locale":"en","text":"你好"}`)
	if res.Code != http.StatusForbidden || mmCalls == 0 || aiCalls != 0 {
		t.Fatalf("status=%d mmCalls=%d aiCalls=%d body=%s", res.Code, mmCalls, aiCalls, res.Body.String())
	}
}

func newTranslationScopeTestService(t *testing.T, mattermostURL, aiURL string) *Service {
	t.Helper()
	svc, err := New(Config{
		ChatFile:         filepath.Join(t.TempDir(), "chat.json"),
		SessionSecret:    "test-secret",
		MattermostAPIURL: mattermostURL,
		AIBaseURL:        aiURL,
		AIAPIKey:         "unit-key",
		AIModel:          "unit-model",
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func requestTranslation(t *testing.T, svc *Service, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/chat/translate", strings.NewReader(body))
	addChatSessionPayload(t, req, map[string]any{"username": "alice", "uid": "mm-alice"})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	return res
}

func requestTranslationWithMattermostToken(t *testing.T, svc *Service, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/chat/translate", strings.NewReader(body))
	addChatSessionPayload(t, req, map[string]any{"username": "alice", "uid": "mm-alice"})
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	return res
}
