package admin

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLLMModelsDiscoveryURL(t *testing.T) {
	cases := map[string]string{
		"https://api.deepseek.com":                        "https://api.deepseek.com/v1/models",
		"https://api.deepseek.com/v1":                     "https://api.deepseek.com/v1/models",
		"https://api.deepseek.com/v1/":                    "https://api.deepseek.com/v1/models",
		"https://api.deepseek.com/v1/chat/completions":    "https://api.deepseek.com/v1/models",
		"https://api.deepseek.com/chat/completions":       "https://api.deepseek.com/models",
		"https://api.deepseek.com/v1/models":              "https://api.deepseek.com/v1/models",
		"https://api.deepseek.com/custom-openai-endpoint": "https://api.deepseek.com/custom-openai-endpoint/models",
	}
	for input, want := range cases {
		got, err := llmModelsDiscoveryURL(input)
		if err != nil {
			t.Fatalf("llmModelsDiscoveryURL(%q) error = %v", input, err)
		}
		if got != want {
			t.Fatalf("llmModelsDiscoveryURL(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestAdminDiscoverLLMProviderModelsUsesStoredSecret(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Fatalf("path = %s, want /v1/models", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-stored-secret" {
			t.Fatalf("authorization = %q, want stored secret", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"deepseek-chat","object":"model","owned_by":"deepseek"},{"id":"deepseek-reasoner","object":"model","owned_by":"deepseek"}]}`))
	}))
	defer server.Close()

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()

	_, err = db.Exec(`
CREATE TABLE llm_providers (
  id TEXT PRIMARY KEY,
  key TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  protocol TEXT NOT NULL DEFAULT 'openai_compatible',
  base_url TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'draft',
  enabled BOOLEAN NOT NULL DEFAULT 1,
  owner_username TEXT NOT NULL DEFAULT '',
  metadata TEXT NOT NULL DEFAULT '{}',
  created_at TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE llm_provider_secrets (
  provider_id TEXT PRIMARY KEY,
  api_key TEXT NOT NULL DEFAULT '',
  metadata TEXT NOT NULL DEFAULT '{}',
  updated_at TEXT NOT NULL DEFAULT ''
);
INSERT INTO llm_providers (id, key, name, protocol, base_url, status, enabled, owner_username, metadata, created_at, updated_at)
VALUES ('provider-1', 'deepseek-prod', 'DeepSeek', 'openai_compatible', '` + server.URL + `/v1', 'active', 1, 'alice', '{}', '', '');
INSERT INTO llm_provider_secrets (provider_id, api_key, metadata, updated_at)
VALUES ('provider-1', 'sk-stored-secret', '{}', '');
`)
	if err != nil {
		t.Fatalf("seed sqlite: %v", err)
	}

	svc := &Service{
		config: Config{SessionSecret: "test-secret"},
		db:     db,
		store:  NewSQLAdminStore(db, ""),
	}
	handler := adminTestHandler(t, svc.Routes())

	req := httptest.NewRequest(http.MethodPost, "/api/llm-control-plane/discover-models", strings.NewReader(`{
  "key":"deepseek-prod",
  "name":"DeepSeek",
  "protocol":"openai_compatible",
  "base_url":"`+server.URL+`/v1"
}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	body := res.Body.String()
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", res.Code, body)
	}
	for _, want := range []string{`"used_stored_secret":true`, `"deepseek-chat"`, `"deepseek-reasoner"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %s: %s", want, body)
		}
	}
}

func TestLLMBuildModelMetadataAddsCatalog(t *testing.T) {
	metadata := llmBuildModelMetadata("dashscope_realtime", "qwen3-omni-flash-realtime", map[string]any{})
	if got := stringValue(metadata["model_type"]); got != "realtime" {
		t.Fatalf("model_type=%q, want realtime", got)
	}
	catalog := mapFrom(metadata["ui_catalog"])
	if stringValue(catalog["default_voice"]) != "Cherry" {
		t.Fatalf("default_voice=%q, want Cherry", stringValue(catalog["default_voice"]))
	}
	options := mapFrom(catalog["options"])
	voices := anySlice(options["voice"])
	if len(voices) == 0 {
		t.Fatalf("voice catalog is empty")
	}
	first := mapFrom(voices[0])
	if stringValue(first["value"]) == "" {
		t.Fatalf("first voice option missing value: %#v", first)
	}
}

func TestStaticProtocolModels(t *testing.T) {
	cases := map[string]string{
		"dashscope_asr":      "paraformer-v2",
		"dashscope_realtime": "qwen3.5-omni-flash-realtime",
		"dashscope_tts":      "cosyvoice-v2",
	}
	for protocol, wantKey := range cases {
		models := llmStaticProtocolModels(protocol)
		if len(models) == 0 {
			t.Fatalf("%s returned no models", protocol)
		}
		if models[0].Key != wantKey {
			t.Fatalf("%s first key=%q, want %q", protocol, models[0].Key, wantKey)
		}
		if got := stringValue(models[0].Metadata["discovery_source"]); got != "builtin_catalog" {
			t.Fatalf("%s discovery_source=%q, want builtin_catalog", protocol, got)
		}
	}
}
