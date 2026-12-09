package chat

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func TestManifest(t *testing.T) {
	svc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	m := svc.Manifest()
	if m.ID != "jclaw-chat" {
		t.Fatalf("manifest ID = %q, want jclaw-chat", m.ID)
	}
	if len(m.Menus) == 0 {
		t.Fatal("manifest menus are empty")
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest Validate() returned error: %v", err)
	}
}

func TestConfigFromEnvDefaultsFileServiceToResource(t *testing.T) {
	t.Setenv("JCLAW_FILE_SERVICE_URL", "")
	t.Setenv("FILE_SERVICE_URL", "")

	config := ConfigFromEnv()
	if config.FileServiceURL != "http://127.0.0.1:3462" {
		t.Fatalf("FileServiceURL = %q, want resource service URL", config.FileServiceURL)
	}
}

func TestConfigFromEnvStructuredSummaryRequiresOptIn(t *testing.T) {
	t.Setenv("JCLAW_CALL_STRUCTURED_SUMMARY_ENABLED", "")
	if ConfigFromEnv().CallSummaryEnabled {
		t.Fatal("structured call summary enrichment must be disabled by default")
	}
	t.Setenv("JCLAW_CALL_STRUCTURED_SUMMARY_ENABLED", "1")
	if !ConfigFromEnv().CallSummaryEnabled {
		t.Fatal("structured call summary enrichment was not enabled")
	}
}

func TestMessageRecordPostMapsPreservesSummaryPostShape(t *testing.T) {
	posts := messageRecordPostMaps([]MessageRecord{{
		ID:        "post-1",
		ChannelID: "channel-1",
		UserID:    "user-1",
		Username:  "jclaw",
		Message:   "📞 **通话纪要**\n\n【通话概要】概要\n\n【讨论议题】\n- 议题 A",
		CreateAt:  1234,
		Type:      "markdown",
		Props:     map[string]any{"from_bot": "true"},
		FileIDs:   []string{"file-1"},
	}})
	if len(posts) != 1 {
		t.Fatalf("posts = %#v", posts)
	}
	post := posts[0]
	for key, want := range map[string]any{
		"id":         "post-1",
		"channel_id": "channel-1",
		"user_id":    "user-1",
		"username":   "jclaw",
		"create_at":  int64(1234),
		"type":       "markdown",
	} {
		if got := post[key]; got != want {
			t.Fatalf("%s = %#v, want %#v; post=%#v", key, got, want, post)
		}
	}
	if !strings.Contains(anyString(post["message"]), "【讨论议题】") {
		t.Fatalf("message = %#v", post["message"])
	}
	if props, _ := post["props"].(map[string]any); props["from_bot"] != "true" {
		t.Fatalf("props = %#v", post["props"])
	}
	if files, _ := post["file_ids"].([]string); len(files) != 1 || files[0] != "file-1" {
		t.Fatalf("file_ids = %#v", post["file_ids"])
	}
}

func TestProductionRuntimeConfigValidation(t *testing.T) {
	cfg := validProductionChatRuntimeConfig(t)
	if err := cfg.ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error: %v", err)
	}

	cases := []struct {
		name       string
		mutate     func(*Config)
		wantReason string
	}{
		{
			name:       "missing session secret",
			mutate:     func(c *Config) { c.SessionSecret = "" },
			wantReason: "session_secret_required",
		},
		{
			name:       "missing database URL",
			mutate:     func(c *Config) { c.DatabaseURL = "" },
			wantReason: "database_url_required",
		},
		{
			name:       "missing Mattermost API URL",
			mutate:     func(c *Config) { c.MattermostAPIURL = "" },
			wantReason: "mattermost_api_url_required",
		},
		{
			name:       "invalid Mattermost API URL",
			mutate:     func(c *Config) { c.MattermostAPIURL = "://bad-url" },
			wantReason: "mattermost_api_url_invalid",
		},
		{
			name:       "missing Mattermost bot token",
			mutate:     func(c *Config) { c.MattermostBotToken = "" },
			wantReason: "mattermost_bot_token_required",
		},
		{
			name:       "missing Mattermost bot user",
			mutate:     func(c *Config) { c.MattermostBotUserID = "" },
			wantReason: "mattermost_bot_user_id_required",
		},
		{
			name:       "missing Mattermost team",
			mutate:     func(c *Config) { c.MattermostTeamID = "" },
			wantReason: "mattermost_team_id_required",
		},
		{
			name:       "invalid file service URL",
			mutate:     func(c *Config) { c.FileServiceURL = "://bad-url" },
			wantReason: "file_service_url_invalid",
		},
		{
			name:       "missing file service token",
			mutate:     func(c *Config) { c.FileServiceToken = "" },
			wantReason: "file_service_token_required",
		},
		{
			name:       "missing vault key",
			mutate:     func(c *Config) { c.VaultKeyFile = "" },
			wantReason: "vault_key_required",
		},
		{
			name: "invalid vault key file",
			mutate: func(c *Config) {
				path := filepath.Join(t.TempDir(), "vault.key")
				if err := os.WriteFile(path, []byte("short"), 0o600); err != nil {
					t.Fatal(err)
				}
				c.VaultKeyFile = path
			},
			wantReason: "vault_key_file_invalid",
		},
		{
			name:       "invalid AI base URL",
			mutate:     func(c *Config) { c.AIBaseURL = "://bad-url" },
			wantReason: "ai_base_url_invalid",
		},
		{
			name:       "missing AI model",
			mutate:     func(c *Config) { c.AIModel = "" },
			wantReason: "ai_model_required",
		},
		{
			name:       "missing worker URL",
			mutate:     func(c *Config) { c.WorkerURL = "" },
			wantReason: "worker_url_required",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validProductionChatRuntimeConfig(t)
			tt.mutate(&cfg)
			err := cfg.ValidateRuntimeConfig()
			if err == nil {
				t.Fatal("ValidateRuntimeConfig() returned nil, want error")
			}
			if !strings.Contains(err.Error(), tt.wantReason) {
				t.Fatalf("error = %q, want reason %q", err.Error(), tt.wantReason)
			}
		})
	}
}

func TestDevRuntimeConfigKeepsLooseDefaults(t *testing.T) {
	if err := (Config{Environment: "dev"}).ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error in dev mode: %v", err)
	}
	if _, err := New(Config{Environment: "dev"}); err != nil {
		t.Fatalf("New() returned error in dev mode: %v", err)
	}
}

func TestConfigFromEnvDefaultsToDevelopmentRuntime(t *testing.T) {
	for _, key := range []string{
		"JCLAW_ENV",
		"APP_ENV",
		"ENVIRONMENT",
		"JCLAW_DATABASE_URL",
		"DATABASE_URL",
		"JCLAW_CHAT_SESSION_SECRET",
		"JCLAW_AUTH_SESSION_SECRET",
		"DASHBOARD_SESSION_SECRET",
		"JCLAW_CHAT_MATTERMOST_API_URL",
		"JCLAW_MM_API_URL",
		"JCLAW_CHAT_MATTERMOST_URL",
		"JCLAW_MM_URL",
		"JCLAW_CHAT_MATTERMOST_BOT_TOKEN",
		"MATTERMOST_BOT_TOKEN",
		"JCLAW_BOT_TOKEN",
		"MM_TOKEN",
		"JCLAW_CHAT_MATTERMOST_BOT_USER_ID",
		"JCLAW_BOT_USER_ID",
		"MATTERMOST_BOT_USER_ID",
		"JCLAW_CHAT_MATTERMOST_TEAM_ID",
		"JCLAW_MM_TEAM_ID",
		"MM_TEAM_ID",
		"JCLAW_QQ_APP_ID",
		"JCLAW_QQ_APP_SECRET",
		"JCLAW_QQ_WEBHOOK_PATH",
		"JCLAW_DINGTALK_CLIENT_ID",
		"JCLAW_DINGTALK_CLIENT_SECRET",
		"JCLAW_FEISHU_APP_ID",
		"JCLAW_FEISHU_APP_SECRET",
		"JCLAW_EXTERNAL_BOT_IDENTITIES_FILE",
		"JCLAW_FILE_SERVICE_TOKEN",
		"FILE_SERVICE_TOKEN",
		"JCLAW_VAULT_KEY",
		"JCLAW_CHAT_VAULT_KEY",
		"JCLAW_CHAT_VAULT_KEY_FILE",
		"JCLAW_AUTH_VAULT_KEY_FILE",
		"JCLAW_CHAT_AI_BASE_URL",
		"JCLAW_AI_BASE_URL",
		"VLLM_HOST",
		"JCLAW_CHAT_AI_MODEL",
		"LLM_DEFAULT_MODEL",
		"VLLM_MODEL",
		"JCLAW_CHAT_WORKER_URL",
		"JCLAW_WORKER_URL",
		"JCLAW_CHAT_TASK_ACTION_TOKEN",
		"JCLAW_TASK_ACTION_SECRET",
		"CHAT_TOKEN",
	} {
		t.Setenv(key, "")
	}

	cfg := ConfigFromEnv()
	if cfg.Environment != "development" {
		t.Fatalf("ConfigFromEnv().Environment = %q, want development", cfg.Environment)
	}
	if err := cfg.ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error for default development runtime: %v", err)
	}
}

func TestConfigFromEnvUsesExplicitProductionRuntime(t *testing.T) {
	for _, key := range []string{
		"APP_ENV",
		"ENVIRONMENT",
		"JCLAW_DATABASE_URL",
		"DATABASE_URL",
		"JCLAW_CHAT_SESSION_SECRET",
		"JCLAW_AUTH_SESSION_SECRET",
		"DASHBOARD_SESSION_SECRET",
		"JCLAW_CHAT_MATTERMOST_API_URL",
		"JCLAW_MM_API_URL",
		"JCLAW_CHAT_MATTERMOST_URL",
		"JCLAW_MM_URL",
		"JCLAW_CHAT_MATTERMOST_BOT_TOKEN",
		"MATTERMOST_BOT_TOKEN",
		"JCLAW_BOT_TOKEN",
		"MM_TOKEN",
		"JCLAW_CHAT_MATTERMOST_BOT_USER_ID",
		"JCLAW_BOT_USER_ID",
		"MATTERMOST_BOT_USER_ID",
		"JCLAW_CHAT_MATTERMOST_TEAM_ID",
		"JCLAW_MM_TEAM_ID",
		"MM_TEAM_ID",
		"JCLAW_QQ_APP_ID",
		"JCLAW_QQ_APP_SECRET",
		"JCLAW_QQ_WEBHOOK_PATH",
		"JCLAW_DINGTALK_CLIENT_ID",
		"JCLAW_DINGTALK_CLIENT_SECRET",
		"JCLAW_FEISHU_APP_ID",
		"JCLAW_FEISHU_APP_SECRET",
		"JCLAW_EXTERNAL_BOT_IDENTITIES_FILE",
		"JCLAW_FILE_SERVICE_TOKEN",
		"FILE_SERVICE_TOKEN",
		"JCLAW_VAULT_KEY",
		"JCLAW_CHAT_VAULT_KEY",
		"JCLAW_CHAT_VAULT_KEY_FILE",
		"JCLAW_AUTH_VAULT_KEY_FILE",
		"JCLAW_CHAT_AI_BASE_URL",
		"JCLAW_AI_BASE_URL",
		"VLLM_HOST",
		"JCLAW_CHAT_AI_MODEL",
		"LLM_DEFAULT_MODEL",
		"VLLM_MODEL",
		"JCLAW_CHAT_WORKER_URL",
		"JCLAW_WORKER_URL",
		"JCLAW_CHAT_TASK_ACTION_TOKEN",
		"JCLAW_TASK_ACTION_SECRET",
		"CHAT_TOKEN",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("JCLAW_ENV", "production")

	cfg := ConfigFromEnv()
	if cfg.Environment != "production" {
		t.Fatalf("ConfigFromEnv().Environment = %q, want production", cfg.Environment)
	}
	err := cfg.ValidateRuntimeConfig()
	if err == nil {
		t.Fatal("ValidateRuntimeConfig() returned nil, want production runtime config failure")
	}
	for _, want := range []string{
		"session_secret_required",
		"database_url_required",
		"mattermost_api_url_required",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want reason %q", err.Error(), want)
		}
	}
}

func TestNewFailsFastInProductionWhenRuntimeConfigMissing(t *testing.T) {
	_, err := New(Config{Environment: "production"})
	if err == nil {
		t.Fatal("New() returned nil error, want production runtime config failure")
	}
	if !strings.Contains(err.Error(), "session_secret_required") ||
		!strings.Contains(err.Error(), "database_url_required") ||
		!strings.Contains(err.Error(), "mattermost_api_url_required") {
		t.Fatalf("error = %q, want production runtime config reasons", err.Error())
	}
}

func TestReadyzReportsOKAndProductionFailures(t *testing.T) {
	svc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	okReq := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	okRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(okRes, okReq)
	if okRes.Code != http.StatusOK || !strings.Contains(okRes.Body.String(), "\"ok\":true") {
		t.Fatalf("readyz ok status=%d body=%s", okRes.Code, okRes.Body.String())
	}

	prodSvc := &Service{config: Config{Environment: "production"}}
	failReq := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	failRes := httptest.NewRecorder()
	prodSvc.Routes().ServeHTTP(failRes, failReq)
	if failRes.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz failure status=%d body=%s", failRes.Code, failRes.Body.String())
	}
	if !strings.Contains(failRes.Body.String(), "session_secret_required") ||
		!strings.Contains(failRes.Body.String(), "database_uninitialized") {
		t.Fatalf("readyz failure body=%s, want config and service failure reasons", failRes.Body.String())
	}
}

func TestCheckReadyUsesLocalReadyzEndpoint(t *testing.T) {
	readyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			t.Fatalf("path = %s, want /readyz", r.URL.Path)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))
	defer readyServer.Close()
	if err := CheckReady(context.Background(), readyServer.Listener.Addr().String()); err != nil {
		t.Fatalf("CheckReady() returned error: %v", err)
	}

	notReadyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "failures": []string{"database_url_required"}})
	}))
	defer notReadyServer.Close()
	if err := CheckReady(context.Background(), notReadyServer.Listener.Addr().String()); err == nil {
		t.Fatal("CheckReady() returned nil, want non-ready error")
	}
}

func TestReadyURLFromAddr(t *testing.T) {
	cases := map[string]string{
		":3464":             "http://127.0.0.1:3464/readyz",
		"0.0.0.0:3464":      "http://127.0.0.1:3464/readyz",
		"127.0.0.1:3464":    "http://127.0.0.1:3464/readyz",
		"http://test:3464/": "http://test:3464/readyz",
	}
	for input, want := range cases {
		if got := ReadyURLFromAddr(input); got != want {
			t.Fatalf("ReadyURLFromAddr(%q) = %q, want %q", input, got, want)
		}
	}
}

func validProductionChatRuntimeConfig(t *testing.T) Config {
	t.Helper()
	vaultPath := filepath.Join(t.TempDir(), "vault.key")
	if err := os.WriteFile(vaultPath, []byte(strings.Repeat("x", 32)), 0o600); err != nil {
		t.Fatal(err)
	}
	return Config{
		Environment:         "production",
		SessionSecret:       "session-secret",
		DatabaseURL:         "postgres://jclaw:test@localhost:5432/jclaw",
		MattermostAPIURL:    "http://127.0.0.1:8065",
		MattermostBotToken:  "mattermost-bot-token",
		MattermostBotUserID: "mattermost-bot-user-id",
		MattermostTeamID:    "mattermost-team-id",
		FileServiceURL:      "http://127.0.0.1:3462",
		FileServiceToken:    "file-service-token",
		VaultKeyFile:        vaultPath,
		AIBaseURL:           "http://127.0.0.1:3457",
		AIModel:             "gpt-5-mini",
		WorkerURL:           "http://127.0.0.1:3461",
		EventsURL:           "http://127.0.0.1:3464",
	}
}

func TestChannelRecordLegacyShapeHandledInGo(t *testing.T) {
	body, err := json.Marshal(ChannelRecord{
		ID:           "channel-1",
		Name:         "bot-dm",
		DisplayName:  "JClaw",
		Type:         "D",
		Preview:      "latest message",
		LastPostAt:   1781000000000,
		Unread:       2,
		MentionCount: 1,
		Props:        map[string]any{"is_bot": true},
	})
	if err != nil {
		t.Fatalf("marshal channel: %v", err)
	}
	var row map[string]any
	if err := json.Unmarshal(body, &row); err != nil {
		t.Fatalf("decode channel: %v", err)
	}
	for _, key := range []string{"id", "name", "display_name", "type", "last_post_at", "unread", "mention_count", "is_bot", "preview", "purpose", "header"} {
		if _, ok := row[key]; !ok {
			t.Fatalf("channel missing %s: %s", key, string(body))
		}
	}
	if row["is_bot"] != true || row["preview"] != "latest message" {
		t.Fatalf("channel shape = %#v", row)
	}
}

func TestMattermostChannelsFilterNonJClawBotDMs(t *testing.T) {
	feedbackBotID := "97zesiky5pndfgkak694mgp"
	dir := t.TempDir()
	employeesFile := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesFile, []byte(`{
		"alice":{"display_name":"Alice","mm_user_id":"mm-alice","active":true},
		"bob":{"display_name":"Bob","mm_user_id":"mm-bob","active":true}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/users/me/teams":
			_, _ = w.Write([]byte(`[{"id":"team-1"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/users/me/teams/team-1/channels":
			_, _ = w.Write([]byte(`[
				{"id":"channel-human","name":"mm-alice__mm-bob","type":"D","last_post_at":300,"total_msg_count":5},
				{"id":"channel-jclaw","name":"mm-alice__mm-jclaw","type":"D","last_post_at":200,"total_msg_count":4},
				{"id":"channel-feedback","name":"mm-alice__97zesiky5pndfgkak694mgp","display_name":"97zesiky5pndfgkak694mgp","type":"D","purpose":"Feedbackbot collects user feedback.","last_post_at":100,"total_msg_count":7}
			]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/users/me/teams/team-1/channels/members":
			_, _ = w.Write([]byte(`[
				{"channel_id":"channel-human","msg_count":3,"mention_count":0},
				{"channel_id":"channel-jclaw","msg_count":4,"mention_count":0},
				{"channel_id":"channel-feedback","msg_count":1,"mention_count":0}
			]`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/users/ids":
			if !strings.Contains(string(body), feedbackBotID) {
				t.Fatalf("users/ids body missing feedback bot id: %s", string(body))
			}
			_, _ = w.Write([]byte(`[
				{"id":"mm-alice","username":"alice","is_bot":false},
				{"id":"mm-bob","username":"bob","is_bot":false},
				{"id":"mm-jclaw","username":"jclaw","is_bot":true},
				{"id":"97zesiky5pndfgkak694mgp","username":"feedbackbot","display_name":"Feedbackbot","is_bot":true}
			]`))
		default:
			t.Fatalf("unexpected mm request %s %s auth=%s body=%s", r.Method, r.URL.Path, r.Header.Get("Authorization"), string(body))
		}
	}))
	defer mm.Close()

	svc, err := New(Config{
		ChatFile:            filepath.Join(dir, "chat.json"),
		EmployeesFile:       employeesFile,
		MattermostAPIURL:    mm.URL,
		MattermostBotUserID: "mm-jclaw",
		SessionSecret:       "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/channels", nil)
	addChatSessionPayload(t, req, map[string]any{
		"username": "alice",
		"uid":      "mm-alice",
		"roles":    "member",
	})
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "unit-token"})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	body := res.Body.String()
	if res.Code != http.StatusOK ||
		!strings.Contains(body, `"id":"channel-human"`) ||
		!strings.Contains(body, `"id":"channel-jclaw"`) ||
		!strings.Contains(body, `"is_bot":true`) ||
		!strings.Contains(body, `"count":2`) ||
		!strings.Contains(body, `"total_unread":2`) ||
		strings.Contains(body, "channel-feedback") ||
		strings.Contains(body, feedbackBotID) ||
		strings.Contains(body, "Feedbackbot") {
		t.Fatalf("channels status=%d body=%s", res.Code, body)
	}
}

func TestChannelAdminRoutesRejectAnonymousBeforeBodyParsing(t *testing.T) {
	svc, err := New(Config{
		ChatFile:      filepath.Join(t.TempDir(), "chat.json"),
		SettingsFile:  filepath.Join(t.TempDir(), "settings.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	tests := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "bindings get", method: http.MethodGet, path: "/api/channels/bindings"},
		{name: "bindings put", method: http.MethodPut, path: "/api/channels/bindings", body: "{"},
		{name: "create", method: http.MethodPost, path: "/api/channels/create", body: "{"},
		{name: "rename", method: http.MethodPost, path: "/api/channels/channel-1/rename", body: "{"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			if tt.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != http.StatusUnauthorized || !strings.Contains(res.Body.String(), "not authenticated") {
				t.Fatalf("status=%d body=%s, want 401 not authenticated", res.Code, res.Body.String())
			}
			if strings.Contains(res.Body.String(), "请求体不是合法 JSON") {
				t.Fatalf("anonymous request reached body parser: status=%d body=%s", res.Code, res.Body.String())
			}
		})
	}
}

func TestChannelAdminRoutesRejectNonAdminSession(t *testing.T) {
	svc, err := New(Config{
		ChatFile:      filepath.Join(t.TempDir(), "chat.json"),
		SettingsFile:  filepath.Join(t.TempDir(), "settings.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	tests := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "bindings get", method: http.MethodGet, path: "/api/channels/bindings"},
		{name: "bindings put", method: http.MethodPut, path: "/api/channels/bindings", body: "{"},
		{name: "create", method: http.MethodPost, path: "/api/channels/create", body: "{"},
		{name: "rename", method: http.MethodPost, path: "/api/channels/channel-1/rename", body: "{"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			if tt.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			addChatSession(t, req, "alice", "system_user")
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "chat.channel.manage required") {
				t.Fatalf("status=%d body=%s, want 403 chat.channel.manage required", res.Code, res.Body.String())
			}
			if strings.Contains(res.Body.String(), "请求体不是合法 JSON") {
				t.Fatalf("non-admin request reached body parser: status=%d body=%s", res.Code, res.Body.String())
			}
		})
	}
}

func TestChannelBindingsAllowAdminSession(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		ChatFile:      filepath.Join(dir, "chat.json"),
		SettingsFile:  filepath.Join(dir, "settings.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	putReq := httptest.NewRequest(http.MethodPut, "/api/channels/bindings", strings.NewReader(`{"chat":"town-square","digest":"daily-digest"}`))
	addChatSession(t, putReq, "admin", "system_admin")
	putRes := httptest.NewRecorder()
	handler.ServeHTTP(putRes, putReq)
	if putRes.Code != http.StatusOK || !strings.Contains(putRes.Body.String(), `"ok":true`) || !strings.Contains(putRes.Body.String(), `"chat":"town-square"`) {
		t.Fatalf("put bindings status=%d body=%s", putRes.Code, putRes.Body.String())
	}

	getReq := httptest.NewRequest(http.MethodGet, "/api/channels/bindings", nil)
	addChatSession(t, getReq, "admin", "system_admin")
	getRes := httptest.NewRecorder()
	handler.ServeHTTP(getRes, getReq)
	if getRes.Code != http.StatusOK || !strings.Contains(getRes.Body.String(), `"bindings"`) || !strings.Contains(getRes.Body.String(), `"digest":"daily-digest"`) {
		t.Fatalf("get bindings status=%d body=%s", getRes.Code, getRes.Body.String())
	}
}

func TestChannelRenameUsesMattermostPatch(t *testing.T) {
	seenPath := ""
	seenMethod := ""
	var seenBody map[string]any
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		seenMethod = r.Method
		if r.Header.Get("Authorization") != "Bearer bot-token" {
			t.Fatalf("authorization = %q, want bot token", r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&seenBody); err != nil {
			t.Fatalf("decode mattermost body: %v", err)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":           "channel-1",
			"display_name": "新频道名",
			"type":         "O",
			"name":         "stable-name",
		})
	}))
	defer mm.Close()

	svc, err := New(Config{
		ChatFile:           filepath.Join(t.TempDir(), "chat.json"),
		SessionSecret:      "test-secret",
		MattermostAPIURL:   mm.URL,
		MattermostBotToken: "bot-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/channels/channel-1/rename", strings.NewReader(`{"display_name":" 新频道名 ","purpose":" 继续跟进 "}`))
	addChatSession(t, req, "admin", "system_admin")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"ok":true`) || !strings.Contains(res.Body.String(), `"display_name":"新频道名"`) {
		t.Fatalf("rename status=%d body=%s", res.Code, res.Body.String())
	}
	if seenMethod != http.MethodPut || seenPath != "/api/v4/channels/channel-1/patch" {
		t.Fatalf("mattermost request = %s %s, want PUT /api/v4/channels/channel-1/patch", seenMethod, seenPath)
	}
	if _, ok := seenBody["id"]; ok {
		t.Fatalf("rename patch payload must not include id: %#v", seenBody)
	}
	if seenBody["display_name"] != "新频道名" || seenBody["purpose"] != " 继续跟进 " {
		t.Fatalf("rename patch payload = %#v", seenBody)
	}
}

func TestChatMessagesMattermostPaginationQueries(t *testing.T) {
	tests := []struct {
		name      string
		query     string
		wantQuery map[string]string
	}{
		{
			name:      "default recent page",
			query:     "channel_id=channel-1",
			wantQuery: map[string]string{"per_page": "30"},
		},
		{
			name:      "since keeps incremental sync path",
			query:     "channel_id=channel-1&since=1781000000000&before=post-old",
			wantQuery: map[string]string{"since": "1781000000000"},
		},
		{
			name:      "before loads older history page",
			query:     "channel_id=channel-1&before=post-old",
			wantQuery: map[string]string{"before": "post-old", "per_page": "30"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			seenPostsPath := ""
			seenPostsQuery := url.Values{}
			mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer user-token" {
					t.Fatalf("authorization = %q, want user token", r.Header.Get("Authorization"))
				}
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-1":
					writeJSON(w, http.StatusOK, mattermostChannel{ID: "channel-1", Type: "P"})
				case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-1/posts":
					seenPostsPath = r.URL.Path
					seenPostsQuery = r.URL.Query()
					writeJSON(w, http.StatusOK, map[string]any{
						"order": []string{"post-1"},
						"posts": map[string]any{
							"post-1": map[string]any{
								"id":         "post-1",
								"channel_id": "channel-1",
								"user_id":    "user-1",
								"message":    "hello",
								"create_at":  1781000000001,
							},
						},
					})
				case r.Method == http.MethodPost && r.URL.Path == "/api/v4/users/ids":
					writeJSON(w, http.StatusOK, []map[string]any{{
						"id": "user-1", "username": "alice", "display_name": "Alice",
					}})
				default:
					t.Fatalf("unexpected Mattermost request: %s %s", r.Method, r.URL.String())
				}
			}))
			defer mm.Close()

			svc, err := New(Config{
				ChatFile:         filepath.Join(t.TempDir(), "chat.json"),
				SessionSecret:    "test-secret",
				MattermostAPIURL: mm.URL,
			})
			if err != nil {
				t.Fatalf("New() returned error: %v", err)
			}
			req := httptest.NewRequest(http.MethodGet, "/api/chat/messages?"+tt.query, nil)
			req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
			addChatSession(t, req, "alice", "system_user")
			res := httptest.NewRecorder()
			svc.Routes().ServeHTTP(res, req)
			if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"id":"post-1"`) {
				t.Fatalf("messages status=%d body=%s", res.Code, res.Body.String())
			}
			if seenPostsPath != "/api/v4/channels/channel-1/posts" {
				t.Fatalf("mattermost path=%s, want /api/v4/channels/channel-1/posts", seenPostsPath)
			}
			if len(seenPostsQuery) != len(tt.wantQuery) {
				t.Fatalf("query=%v, want %v", seenPostsQuery, tt.wantQuery)
			}
			for key, want := range tt.wantQuery {
				if got := seenPostsQuery.Get(key); got != want {
					t.Fatalf("query[%s]=%q, want %q; all=%v", key, got, want, seenPostsQuery)
				}
			}
		})
	}
}

func TestChatMembersUsesMattermostChannelMembership(t *testing.T) {
	seenMembers := false
	seenProfiles := false
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer user-token" {
			t.Errorf("authorization = %q, want user token", r.Header.Get("Authorization"))
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-1/members":
			seenMembers = true
			if r.URL.Query().Get("page") != "0" || r.URL.Query().Get("per_page") != "200" {
				t.Errorf("member query = %v", r.URL.Query())
			}
			writeJSON(w, http.StatusOK, []map[string]any{
				{"user_id": "mm-alice"},
				{"user_id": "mm-bob"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/users/ids":
			seenProfiles = true
			var ids []string
			if err := json.NewDecoder(r.Body).Decode(&ids); err != nil {
				t.Errorf("decode user ids: %v", err)
			}
			if fmt.Sprint(ids) != "[mm-alice mm-bob]" {
				t.Errorf("user ids = %v", ids)
			}
			writeJSON(w, http.StatusOK, []map[string]any{
				{"id": "mm-alice", "username": "alice", "display_name": "Alice"},
				{"id": "mm-bob", "username": "bob", "display_name": "Bob"},
			})
		default:
			t.Errorf("unexpected Mattermost request: %s %s", r.Method, r.URL.String())
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()

	svc, err := New(Config{
		ChatFile:         filepath.Join(t.TempDir(), "chat.json"),
		SessionSecret:    "test-secret",
		MattermostAPIURL: mm.URL,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/chat/members?channel_id=channel-1", nil)
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	addChatSession(t, req, "alice", "system_user")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("members status=%d body=%s", res.Code, res.Body.String())
	}
	var payload struct {
		OK      bool             `json:"ok"`
		Count   int              `json:"count"`
		Members []map[string]any `json:"members"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !payload.OK || payload.Count != 2 || len(payload.Members) != 2 {
		t.Fatalf("members response = %#v", payload)
	}
	if payload.Members[0]["username"] != "alice" || payload.Members[0]["is_self"] != true {
		t.Fatalf("first member = %#v", payload.Members[0])
	}
	if !seenMembers || !seenProfiles {
		t.Fatalf("Mattermost calls: members=%v profiles=%v", seenMembers, seenProfiles)
	}
}

func TestMattermostChatSendDedupesRecentClientMessageID(t *testing.T) {
	var stored mattermostPost
	postCreates := 0
	postReads := 0
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-1/posts":
			postReads++
			if got := r.URL.Query().Get("per_page"); got != "30" {
				t.Fatalf("per_page = %q, want 30", got)
			}
			if stored.ID == "" {
				_, _ = w.Write([]byte(`{"order":[],"posts":{}}`))
				return
			}
			writeJSON(w, http.StatusOK, mattermostPostsResponse{
				Order: []string{stored.ID},
				Posts: map[string]mattermostPost{
					stored.ID: stored,
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-1":
			writeJSON(w, http.StatusOK, mattermostChannel{
				ID:   "channel-1",
				Type: "P",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/posts":
			postCreates++
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode post body: %v", err)
			}
			if got := body["pending_post_id"]; got != "client-abc" {
				t.Fatalf("pending_post_id = %#v", got)
			}
			props, _ := body["props"].(map[string]any)
			if got := props["jclaw_client_msg_id"]; got != "client-abc" {
				t.Fatalf("jclaw_client_msg_id = %#v", got)
			}
			stored = mattermostPost{
				ID:        "post-1",
				ChannelID: "channel-1",
				UserID:    "mm-alice",
				Message:   "hello",
				CreateAt:  1780000000123,
				Props:     map[string]any{"jclaw_client_msg_id": "client-abc"},
			}
			writeJSON(w, http.StatusCreated, stored)
		default:
			t.Fatalf("unexpected Mattermost request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer mm.Close()

	svc, err := New(Config{
		ChatFile:         filepath.Join(t.TempDir(), "chat.json"),
		SessionSecret:    "test-secret",
		MattermostAPIURL: mm.URL,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/chat/send", strings.NewReader(`{"channel_id":"channel-1","message":"hello","client_msg_id":"client-abc"}`))
		addChatSessionPayload(t, req, map[string]any{
			"username": "alice",
			"uid":      "mm-alice",
			"roles":    "member",
		})
		req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "unit-token"})
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"client_msg_id":"client-abc"`) {
			t.Fatalf("send #%d status=%d body=%s", i+1, res.Code, res.Body.String())
		}
		if i == 1 && !strings.Contains(res.Body.String(), `"deduped":true`) {
			t.Fatalf("retry response should be deduped, body=%s", res.Body.String())
		}
	}
	if postReads != 2 || postCreates != 1 {
		t.Fatalf("postReads=%d postCreates=%d, want 2 reads and 1 create", postReads, postCreates)
	}
}

func TestChatFilenameDecoding(t *testing.T) {
	original := "【哲风壁纸_党徽+共产主义接班人.png"
	encoded := url.QueryEscape(original)
	if got := decodeChatFilename(encoded, "fallback.png"); got != original {
		t.Fatalf("decodeChatFilename() = %q, want %q", got, original)
	}

	safeEncoded := safeChatFilename(encoded)
	if got := normalizeChatAttachmentDisplayName(safeEncoded); got != original {
		t.Fatalf("normalizeChatAttachmentDisplayName() = %q, want %q from %q", got, original, safeEncoded)
	}
}

func TestChatAIHandledInGo(t *testing.T) {
	ai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Fatalf("ai path = %q, want /v1/chat/completions", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer unit-key" {
			t.Fatalf("ai auth = %q, want bearer", r.Header.Get("Authorization"))
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"model": "unit-model",
			"choices": []map[string]any{{
				"message": map[string]any{"role": "assistant", "content": "<think>hidden</think>hello from ai"},
			}},
		})
	}))
	defer ai.Close()

	svc, err := New(Config{
		AIBaseURL: ai.URL,
		AIAPIKey:  "unit-key",
		AIModel:   "unit-model",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	chatReq := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"message":"hello","userId":"alice"}`))
	chatRes := httptest.NewRecorder()
	handler.ServeHTTP(chatRes, chatReq)
	if chatRes.Code != http.StatusOK || !strings.Contains(chatRes.Body.String(), `"reply":"hello from ai"`) || !strings.Contains(chatRes.Body.String(), `"model":"unit-model"`) {
		t.Fatalf("chat status=%d body=%s", chatRes.Code, chatRes.Body.String())
	}

	streamReq := httptest.NewRequest(http.MethodPost, "/api/chat/stream", strings.NewReader(`{"message":"hello","userId":"alice"}`))
	streamRes := httptest.NewRecorder()
	handler.ServeHTTP(streamRes, streamReq)
	if streamRes.Code != http.StatusOK || !strings.Contains(streamRes.Body.String(), `data:`) || !strings.Contains(streamRes.Body.String(), `"full":"hello from ai"`) {
		t.Fatalf("stream status=%d body=%s", streamRes.Code, streamRes.Body.String())
	}
}

func TestMattermostBotDMRepliesWithSimpleLLM(t *testing.T) {
	aiSeen := make(chan map[string]any, 2)
	ai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode ai body: %v", err)
		}
		aiSeen <- body
		writeJSON(w, http.StatusOK, map[string]any{
			"model": "unit-model",
			"choices": []map[string]any{{
				"message": map[string]any{"role": "assistant", "content": "收到，我已经记录并会继续跟进。"},
			}},
		})
	}))
	defer ai.Close()

	botPosts := make(chan string, 1)
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-bot":
			if r.Header.Get("Authorization") != "Bearer user-token" {
				t.Errorf("channel auth = %q", r.Header.Get("Authorization"))
			}
			_, _ = w.Write([]byte(`{"id":"channel-bot","name":"mm-alice__mm-bot","type":"D"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/posts" && r.Header.Get("Authorization") == "Bearer user-token":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"post-user-1","channel_id":"channel-bot","user_id":"mm-alice","message":"给 @bob 核对资料","create_at":1780000000000}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/posts" && r.Header.Get("Authorization") == "Bearer bot-token":
			botPosts <- string(body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"post-bot-1","channel_id":"channel-bot","user_id":"mm-bot","message":"ok","create_at":1780000000100}`))
		default:
			t.Errorf("unexpected mm request %s %s auth=%s body=%s", r.Method, r.URL.Path, r.Header.Get("Authorization"), string(body))
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mm.Close()

	svc, err := New(Config{
		MattermostAPIURL:    mm.URL,
		MattermostBotToken:  "bot-token",
		MattermostBotUserID: "mm-bot",
		MattermostBotName:   "jclaw",
		AIBaseURL:           ai.URL,
		AIModel:             "unit-model",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/chat/send", strings.NewReader(`{"channel_id":"channel-bot","message":"给 @bob 核对资料"}`))
	req.Header.Set("X-JClaw-Username", "alice")
	req.Header.Set("X-JClaw-User-ID", "mm-alice")
	req.Header.Set("Cookie", "MMAUTHTOKEN=user-token")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"assistant_queued":true`) {
		t.Fatalf("send status=%d body=%s", res.Code, res.Body.String())
	}

	select {
	case body := <-aiSeen:
		if !strings.Contains(fmt.Sprint(body["messages"]), "给 @bob 核对资料") {
			t.Fatalf("ai body missing user message: %#v", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ai was not called")
	}
	select {
	case body := <-botPosts:
		if !strings.Contains(body, "收到") || !strings.Contains(body, "jclaw_assistant") {
			t.Fatalf("bot post body = %s", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("bot reply was not posted")
	}
}

func writeChatMemoryFixture(t *testing.T, path string, kind string, actor string, scope []string, text string, ts int64) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS memory_entry (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  kind TEXT NOT NULL,
  actor TEXT NOT NULL DEFAULT '',
  scope TEXT NOT NULL DEFAULT '[]',
  text TEXT NOT NULL,
  ts INTEGER NOT NULL,
  meta TEXT NOT NULL DEFAULT '{}'
)`)
	if err != nil {
		t.Fatalf("create memory table: %v", err)
	}
	scopeJSON, _ := json.Marshal(scope)
	if _, err := db.Exec(`INSERT INTO memory_entry (kind, actor, scope, text, ts, meta) VALUES (?, ?, ?, ?, ?, '{}')`, kind, actor, string(scopeJSON), text, ts); err != nil {
		t.Fatalf("insert memory: %v", err)
	}
}

func TestLegacyMattermostTaskCardFromAttachment(t *testing.T) {
	post := mattermostPost{
		ID:      "post-1",
		UserID:  "mm-bot",
		Message: "@zhangsan · 开会 · 时间片进度确认",
		Props: map[string]any{
			"attachments": []any{map[string]any{
				"title": "🟠 时间片追问",
				"text":  "**@zhangsan**\n项目：开会\n时间片：**10:00–12:00**\n本片：开会\n第 4 次追问，较长时间无回复。",
				"color": "#f59e0b",
			}},
		},
	}
	card := legacyTaskCardFromMattermostPost(post)
	if card == nil {
		t.Fatal("expected task card")
	}
	if card["phase"] != "slot-nag" || card["owner"] != "zhangsan" || card["title"] != "🟠 时间片追问" {
		t.Fatalf("card = %#v", card)
	}
	if !strings.Contains(fmt.Sprint(card["body"]), "项目：开会") {
		t.Fatalf("card body = %#v", card["body"])
	}
}

func TestChatWebSocketAndBroadcastHandledInGo(t *testing.T) {
	svc, err := New(Config{
		ChatToken: "unit-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	server := httptest.NewServer(svc.Routes())
	defer server.Close()

	conn, reader := openTestWebSocket(t, server.URL, "/ws?token=unit-token&uid=alice")
	defer conn.Close()
	if payload := readTestWebSocketFrame(t, reader); !strings.Contains(payload, "connected") {
		t.Fatalf("initial ws payload = %s", payload)
	}

	res, err := http.Post(server.URL+"/api/broadcast", "application/json", bytes.NewReader([]byte(`{"message":"hello ws","token":"unit-token"}`)))
	if err != nil {
		t.Fatalf("broadcast post: %v", err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(body), `"delivered":1`) {
		t.Fatalf("broadcast status=%d body=%s", res.StatusCode, string(body))
	}
	if payload := readTestWebSocketFrame(t, reader); !strings.Contains(payload, "hello ws") {
		t.Fatalf("broadcast ws payload = %s", payload)
	}
}

func TestWebSocketSessionRejectsSpoofedHeaderWhenSessionSecretConfigured(t *testing.T) {
	svc, err := New(Config{
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	spoofed := httptest.NewRequest(http.MethodGet, "/ws", nil)
	spoofed.Header.Set("X-JClaw-Username", "alice")
	if userID, ok := svc.resolveWebSocketUser(spoofed); ok || userID != "" {
		t.Fatalf("spoofed websocket identity unexpectedly accepted: ok=%v userID=%q", ok, userID)
	}

	signed := httptest.NewRequest(http.MethodGet, "/ws", nil)
	addChatSession(t, signed, "alice", "member")
	if userID, ok := svc.resolveWebSocketUser(signed); !ok || userID != "alice" {
		t.Fatalf("signed websocket identity rejected: ok=%v userID=%q", ok, userID)
	}
}

func TestCompatStatus(t *testing.T) {
	svc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/chat/compat", nil)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "go-chat-owned") {
		t.Fatalf("body = %q, want go-chat-owned", res.Body.String())
	}
}

func TestChatContactsDMWithAndGroupHandledInGo(t *testing.T) {
	dir := t.TempDir()
	employeesFile := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesFile, []byte(`{
		"alice":{"display_name":"Alice","role":"manager","email":"alice@example.com","mm_user_id":"mm-alice","active":true},
		"bob":{"display_name":"Bob","role":"member","email":"bob@example.com","mm_user_id":"mm-bob","active":true},
		"charlie":{"display_name":"Charlie","role":"member","email":"charlie@example.com","active":true},
		"dave":{"display_name":"Dave","role":"member","email":"dave@example.com","active":true},
		"eve":{"display_name":"Eve","role":"member","email":"eve@example.com","active":true},
		"frank":{"display_name":"Frank","role":"member","email":"frank@example.com","active":true},
		"disabled":{"display_name":"Disabled","active":false}
	}`), 0o600); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	svc, err := New(Config{
		ChatFile:      filepath.Join(dir, "chat.json"),
		EmployeesFile: employeesFile,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	teamReq := httptest.NewRequest(http.MethodGet, "/api/team", nil)
	teamReq.Header.Set("X-JClaw-Username", "alice")
	teamRes := httptest.NewRecorder()
	handler.ServeHTTP(teamRes, teamReq)
	if teamRes.Code != http.StatusOK || !strings.Contains(teamRes.Body.String(), `"is_self":true`) || !strings.Contains(teamRes.Body.String(), `"status":"active"`) || strings.Contains(teamRes.Body.String(), "Disabled") {
		t.Fatalf("team status=%d body=%s", teamRes.Code, teamRes.Body.String())
	}

	colleaguesReq := httptest.NewRequest(http.MethodGet, "/api/colleagues", nil)
	colleaguesReq.Header.Set("X-JClaw-Username", "alice")
	colleaguesRes := httptest.NewRecorder()
	handler.ServeHTTP(colleaguesRes, colleaguesReq)
	if colleaguesRes.Code != http.StatusOK || !strings.Contains(colleaguesRes.Body.String(), `"has_mm":true`) || !strings.Contains(colleaguesRes.Body.String(), `"active":true`) || strings.Contains(colleaguesRes.Body.String(), `"alice"`) {
		t.Fatalf("colleagues status=%d body=%s", colleaguesRes.Code, colleaguesRes.Body.String())
	}

	dmReq := httptest.NewRequest(http.MethodPost, "/api/chat/dm-with", strings.NewReader(`{"username":"bob"}`))
	dmReq.Header.Set("X-JClaw-Username", "alice")
	dmRes := httptest.NewRecorder()
	handler.ServeHTTP(dmRes, dmReq)
	if dmRes.Code != http.StatusOK || !strings.Contains(dmRes.Body.String(), `"ok":true`) || !strings.Contains(dmRes.Body.String(), `"target_uid":"mm-bob"`) || strings.Contains(dmRes.Body.String(), "need_relogin") {
		t.Fatalf("dm-with status=%d body=%s", dmRes.Code, dmRes.Body.String())
	}

	groupReq := httptest.NewRequest(http.MethodPost, "/api/chat/group", strings.NewReader(`{"usernames":["bob","charlie"]}`))
	groupReq.Header.Set("X-JClaw-Username", "alice")
	groupRes := httptest.NewRecorder()
	handler.ServeHTTP(groupRes, groupReq)
	if groupRes.Code != http.StatusOK || !strings.Contains(groupRes.Body.String(), `"total_members":3`) || !strings.Contains(groupRes.Body.String(), `"channel_id"`) {
		t.Fatalf("group status=%d body=%s", groupRes.Code, groupRes.Body.String())
	}

	largeGroupReq := httptest.NewRequest(http.MethodPost, "/api/chat/group", strings.NewReader(`{"usernames":["bob","charlie","dave","eve","frank"]}`))
	largeGroupReq.Header.Set("X-JClaw-Username", "alice")
	largeGroupRes := httptest.NewRecorder()
	handler.ServeHTTP(largeGroupRes, largeGroupReq)
	if largeGroupRes.Code != http.StatusOK || !strings.Contains(largeGroupRes.Body.String(), `"total_members":6`) || strings.Contains(largeGroupRes.Body.String(), "3-4") {
		t.Fatalf("large group status=%d body=%s", largeGroupRes.Code, largeGroupRes.Body.String())
	}
}

func TestChatGroupMembersAndDisbandHandledInGo(t *testing.T) {
	dir := t.TempDir()
	employeesFile := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesFile, []byte(`{
		"alice":{"display_name":"Alice","active":true},
		"bob":{"display_name":"Bob","active":true},
		"charlie":{"display_name":"Charlie","active":true},
		"dave":{"display_name":"Dave","active":true}
	}`), 0o600); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	svc, err := New(Config{
		ChatFile:      filepath.Join(dir, "chat.json"),
		EmployeesFile: employeesFile,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	groupReq := httptest.NewRequest(http.MethodPost, "/api/chat/group", strings.NewReader(`{"usernames":["bob","charlie"]}`))
	groupReq.Header.Set("X-JClaw-Username", "alice")
	groupRes := httptest.NewRecorder()
	handler.ServeHTTP(groupRes, groupReq)
	var groupPayload struct {
		ChannelID string `json:"channel_id"`
		Error     string `json:"error"`
	}
	if err := json.Unmarshal(groupRes.Body.Bytes(), &groupPayload); err != nil {
		t.Fatalf("decode group response: %v body=%s", err, groupRes.Body.String())
	}
	if groupRes.Code != http.StatusOK || groupPayload.ChannelID == "" || groupPayload.Error != "" {
		t.Fatalf("group status=%d payload=%#v body=%s", groupRes.Code, groupPayload, groupRes.Body.String())
	}

	addReq := httptest.NewRequest(http.MethodPost, "/api/chat/group/members", strings.NewReader(`{"channel_id":"`+groupPayload.ChannelID+`","action":"add","usernames":["dave"]}`))
	addReq.Header.Set("X-JClaw-Username", "alice")
	addRes := httptest.NewRecorder()
	handler.ServeHTTP(addRes, addReq)
	if addRes.Code != http.StatusOK || !strings.Contains(addRes.Body.String(), `"ok":true`) || !strings.Contains(addRes.Body.String(), `"dave"`) {
		t.Fatalf("add member status=%d body=%s", addRes.Code, addRes.Body.String())
	}

	removeReq := httptest.NewRequest(http.MethodPost, "/api/chat/group/members", strings.NewReader(`{"channel_id":"`+groupPayload.ChannelID+`","action":"remove","usernames":["bob"]}`))
	removeReq.Header.Set("X-JClaw-Username", "alice")
	removeRes := httptest.NewRecorder()
	handler.ServeHTTP(removeRes, removeReq)
	if removeRes.Code != http.StatusOK || !strings.Contains(removeRes.Body.String(), `"ok":true`) || !strings.Contains(removeRes.Body.String(), `"bob"`) {
		t.Fatalf("remove member status=%d body=%s", removeRes.Code, removeRes.Body.String())
	}

	membersReq := httptest.NewRequest(http.MethodGet, "/api/chat/members?channel_id="+url.QueryEscape(groupPayload.ChannelID), nil)
	membersReq.Header.Set("X-JClaw-Username", "alice")
	membersRes := httptest.NewRecorder()
	handler.ServeHTTP(membersRes, membersReq)
	if membersRes.Code != http.StatusOK || strings.Contains(membersRes.Body.String(), `"username":"bob"`) || !strings.Contains(membersRes.Body.String(), `"username":"dave"`) {
		t.Fatalf("members status=%d body=%s", membersRes.Code, membersRes.Body.String())
	}

	disbandReq := httptest.NewRequest(http.MethodPost, "/api/chat/group/disband", strings.NewReader(`{"channel_id":"`+groupPayload.ChannelID+`"}`))
	disbandReq.Header.Set("X-JClaw-Username", "alice")
	disbandRes := httptest.NewRecorder()
	handler.ServeHTTP(disbandRes, disbandReq)
	if disbandRes.Code != http.StatusOK || !strings.Contains(disbandRes.Body.String(), `"disbanded":true`) {
		t.Fatalf("disband status=%d body=%s", disbandRes.Code, disbandRes.Body.String())
	}
}

func TestMattermostSmallGroupUsesPrivateChannelWhenTeamConfigured(t *testing.T) {
	requests := []string{}
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests = append(requests, r.Method+" "+r.URL.Path+" "+string(body))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/channels/group":
			http.Error(w, `{"error":"group dm should not be used when team id is configured"}`, http.StatusInternalServerError)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/channels":
			if !strings.Contains(string(body), `"team_id":"team-1"`) || !strings.Contains(string(body), `"type":"P"`) {
				t.Fatalf("create channel body=%s", string(body))
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"private-small-1","display_name":"小群","type":"P"}`))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v4/channels/private-small-1/members"):
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"channel_id":"private-small-1"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()
	dir := t.TempDir()
	employeesFile := filepath.Join(dir, "employees.json")
	employees := `{
		"alice":{"display_name":"Alice","mm_user_id":"mm-alice","active":true},
		"bob":{"display_name":"Bob","mm_user_id":"mm-bob","active":true},
		"charlie":{"display_name":"Charlie","mm_user_id":"mm-charlie","active":true}
	}`
	if err := os.WriteFile(employeesFile, []byte(employees), 0o600); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	svc, err := New(Config{
		ChatFile:         filepath.Join(dir, "chat.json"),
		EmployeesFile:    employeesFile,
		MattermostAPIURL: mm.URL,
		MattermostTeamID: "team-1",
		SessionSecret:    "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/chat/group", strings.NewReader(`{"usernames":["bob","charlie"]}`))
	addChatSessionPayload(t, req, map[string]any{
		"username": "alice",
		"uid":      "mm-alice",
		"roles":    "member",
	})
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "unit-token"})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"kind":"channel"`) || !strings.Contains(res.Body.String(), `"channel_id":"private-small-1"`) || !strings.Contains(res.Body.String(), `"total_members":3`) {
		t.Fatalf("small mattermost group status=%d body=%s", res.Code, res.Body.String())
	}
	groupCalls := 0
	memberCalls := 0
	for _, item := range requests {
		if strings.Contains(item, "POST /api/v4/channels/group ") {
			groupCalls++
		}
		if strings.Contains(item, "POST /api/v4/channels/private-small-1/members ") {
			memberCalls++
		}
	}
	if groupCalls != 0 || memberCalls != 2 {
		t.Fatalf("groupCalls=%d memberCalls=%d requests=%v", groupCalls, memberCalls, requests)
	}
}

func TestMattermostLegacyGroupDisbandUpgradesAndArchives(t *testing.T) {
	requests := []string{}
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests = append(requests, r.Method+" "+r.URL.Path+" "+string(body))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/legacy-g/members/mm-alice":
			_, _ = w.Write([]byte(`{"channel_id":"legacy-g","user_id":"mm-alice"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/legacy-g":
			_, _ = w.Write([]byte(`{"id":"legacy-g","display_name":"旧小群","type":"G"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/channels/legacy-g/convert_to_channel":
			if !strings.Contains(string(body), `"channel_id":"legacy-g"`) ||
				!strings.Contains(string(body), `"team_id":"team-1"`) ||
				!strings.Contains(string(body), `"name":"jclaw-group-legacy-g"`) ||
				!strings.Contains(string(body), `"display_name":"旧小群"`) {
				t.Fatalf("convert body=%s", string(body))
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"legacy-g","display_name":"旧小群","type":"P"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v4/channels/legacy-g":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"OK"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()
	svc, err := New(Config{
		ChatFile:         filepath.Join(t.TempDir(), "chat.json"),
		MattermostAPIURL: mm.URL,
		MattermostTeamID: "team-1",
		SessionSecret:    "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/chat/group/disband", strings.NewReader(`{"channel_id":"legacy-g"}`))

	addChatSessionPayload(t, req, map[string]any{
		"username": "alice",
		"uid":      "mm-alice",
		"roles":    "system_admin",
	})
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "unit-token"})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"disbanded":true`) || !strings.Contains(res.Body.String(), `"legacy_upgraded":true`) {
		t.Fatalf("legacy group disband status=%d body=%s requests=%v", res.Code, res.Body.String(), requests)
	}
	convertCalls := 0
	archiveCalls := 0
	for _, item := range requests {
		if strings.Contains(item, "POST /api/v4/channels/legacy-g/convert_to_channel ") {
			convertCalls++
		}
		if strings.Contains(item, "DELETE /api/v4/channels/legacy-g ") {
			archiveCalls++
		}
	}
	if convertCalls != 1 || archiveCalls != 1 {
		t.Fatalf("convertCalls=%d archiveCalls=%d requests=%v", convertCalls, archiveCalls, requests)
	}
}

func TestLegacyGroupDisbandRejectedWithoutOwner(t *testing.T) {
	requests := []string{}
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests = append(requests, r.Method+" "+r.URL.Path+" "+string(body))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/all-hands/members/mm-bob":
			_, _ = w.Write([]byte(`{"channel_id":"all-hands","user_id":"mm-bob"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/all-hands":
			_, _ = w.Write([]byte(`{"id":"all-hands","display_name":"全员群","type":"P","team_id":"team-1"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()
	svc, err := New(Config{
		ChatFile:         filepath.Join(t.TempDir(), "chat.json"),
		MattermostAPIURL: mm.URL,
		MattermostTeamID: "team-1",
		SessionSecret:    "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/chat/group/disband", strings.NewReader(`{"channel_id":"all-hands"}`))
	addChatSessionPayload(t, req, map[string]any{
		"username": "bob",
		"uid":      "mm-bob",
		"roles":    "member",
	})
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "unit-token"})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if strings.Contains(res.Body.String(), `"disbanded":true`) {
		t.Fatalf("普通成员不该能解散无群主的历史群: status=%d body=%s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "没有群主") {
		t.Fatalf("应返回没有群主的提示: body=%s", res.Body.String())
	}
	for _, item := range requests {
		if strings.HasPrefix(item, "DELETE ") || strings.Contains(item, "convert_to_channel") {
			t.Fatalf("被拒后不该发出任何 MM 写请求: requests=%v", requests)
		}
	}

	settings, err := svc.store.GroupSettings(context.Background(), "all-hands")
	if err != nil {
		t.Fatalf("GroupSettings: %v", err)
	}
	if settings.OwnerUsername != "" {
		t.Fatalf("被拒的请求不该写入群主,却写成了 %q", settings.OwnerUsername)
	}
}

func TestGroupMembersReadDoesNotClaimOwner(t *testing.T) {
	dir := t.TempDir()
	employeesFile := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesFile, []byte(`{
		"alice":{"display_name":"Alice","active":true},
		"bob":{"display_name":"Bob","active":true},
		"charlie":{"display_name":"Charlie","active":true}
	}`), 0o600); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	chatFile := filepath.Join(dir, "chat.json")
	svc, err := New(Config{
		ChatFile:      chatFile,
		EmployeesFile: employeesFile,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	groupReq := httptest.NewRequest(http.MethodPost, "/api/chat/group", strings.NewReader(`{"usernames":["bob","charlie"]}`))
	groupReq.Header.Set("X-JClaw-Username", "alice")
	groupRes := httptest.NewRecorder()
	handler.ServeHTTP(groupRes, groupReq)
	var groupPayload struct {
		ChannelID string `json:"channel_id"`
	}
	if err := json.Unmarshal(groupRes.Body.Bytes(), &groupPayload); err != nil || groupPayload.ChannelID == "" {
		t.Fatalf("decode group response: %v body=%s", err, groupRes.Body.String())
	}
	channelID := groupPayload.ChannelID

	raw, err := os.ReadFile(chatFile)
	if err != nil {
		t.Fatalf("read chat file: %v", err)
	}
	var db map[string]any
	if err := json.Unmarshal(raw, &db); err != nil {
		t.Fatalf("decode chat file: %v", err)
	}
	channels, _ := db["channels"].(map[string]any)
	channel, _ := channels[channelID].(map[string]any)
	props, _ := channel["props"].(map[string]any)
	if props == nil {
		t.Fatalf("chat file 里没有该群的 props: %s", string(raw))
	}
	delete(props, "owner_username")
	patched, err := json.Marshal(db)
	if err != nil {
		t.Fatalf("encode chat file: %v", err)
	}
	if err := os.WriteFile(chatFile, patched, 0o600); err != nil {
		t.Fatalf("write chat file: %v", err)
	}
	if settings, err := svc.store.GroupSettings(context.Background(), channelID); err != nil || settings.OwnerUsername != "" {
		t.Fatalf("前置条件不成立,群主应为空: settings=%#v err=%v", settings, err)
	}

	membersReq := httptest.NewRequest(http.MethodGet, "/api/chat/members?channel_id="+url.QueryEscape(channelID), nil)
	membersReq.Header.Set("X-JClaw-Username", "bob")
	membersRes := httptest.NewRecorder()
	handler.ServeHTTP(membersRes, membersReq)
	if membersRes.Code != http.StatusOK {
		t.Fatalf("members status=%d body=%s", membersRes.Code, membersRes.Body.String())
	}
	settings, err := svc.store.GroupSettings(context.Background(), channelID)
	if err != nil {
		t.Fatalf("GroupSettings: %v", err)
	}
	if settings.OwnerUsername != "" {
		t.Fatalf("看一眼成员列表就把 %q 写成了群主", settings.OwnerUsername)
	}
}

func TestMattermostLegacyGroupMemberMutationUpgradesInPlace(t *testing.T) {
	requests := []string{}
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests = append(requests, r.Method+" "+r.URL.Path+" "+string(body))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/legacy-g/members/mm-alice":
			_, _ = w.Write([]byte(`{"channel_id":"legacy-g","user_id":"mm-alice"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/legacy-g":
			_, _ = w.Write([]byte(`{"id":"legacy-g","display_name":"旧小群","type":"G"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/channels/legacy-g/convert_to_channel":
			if !strings.Contains(string(body), `"channel_id":"legacy-g"`) ||
				!strings.Contains(string(body), `"team_id":"team-1"`) ||
				!strings.Contains(string(body), `"name":"jclaw-group-legacy-g"`) ||
				!strings.Contains(string(body), `"display_name":"旧小群"`) {
				t.Fatalf("convert body=%s", string(body))
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"legacy-g","display_name":"旧小群","type":"P"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/channels/legacy-g/members":
			if !strings.Contains(string(body), `"user_id":"mm-charlie"`) {
				t.Fatalf("add member body=%s", string(body))
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"channel_id":"legacy-g","user_id":"mm-charlie"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()
	dir := t.TempDir()
	employeesFile := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesFile, []byte(`{
		"alice":{"display_name":"Alice","mm_user_id":"mm-alice","active":true},
		"charlie":{"display_name":"Charlie","mm_user_id":"mm-charlie","active":true}
	}`), 0o600); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	svc, err := New(Config{
		ChatFile:         filepath.Join(dir, "chat.json"),
		EmployeesFile:    employeesFile,
		MattermostAPIURL: mm.URL,
		MattermostTeamID: "team-1",
		SessionSecret:    "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/chat/group/members", strings.NewReader(`{"channel_id":"legacy-g","action":"add","usernames":["charlie"]}`))
	addChatSessionPayload(t, req, map[string]any{"username": "alice", "uid": "mm-alice", "roles": "member"})
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "unit-token"})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"legacy_upgraded":true`) || !strings.Contains(res.Body.String(), `"changed_usernames":["charlie"]`) {
		t.Fatalf("legacy group mutation status=%d body=%s requests=%v", res.Code, res.Body.String(), requests)
	}
}

func TestLegacyGroupUpgradeTreatsConcurrentConversionAsSuccess(t *testing.T) {
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/channels/legacy-g/convert_to_channel":
			http.Error(w, `{"message":"channel is no longer a group message"}`, http.StatusNotFound)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/legacy-g":
			_, _ = w.Write([]byte(`{"id":"legacy-g","display_name":"旧小群","type":"P"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()
	svc := &Service{config: Config{MattermostTeamID: "team-1"}}
	client := mattermostUserClient{apiBase: mm.URL + "/api/v4", token: "unit-token", client: mm.Client()}
	upgraded, err := svc.upgradeLegacyMattermostGroup(context.Background(), client, mattermostChannel{
		ID: "legacy-g", Type: "G", DisplayName: "旧小群",
	}, "alice")
	if err != nil || !upgraded {
		t.Fatalf("upgrade result upgraded=%v err=%v", upgraded, err)
	}
}

func TestMattermostLargeGroupCreatesPrivateChannel(t *testing.T) {
	requests := []string{}
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests = append(requests, r.Method+" "+r.URL.Path+" "+string(body))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/channels/group":
			http.Error(w, `{"error":"group should not be used for large groups"}`, http.StatusInternalServerError)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/channels":
			if !strings.Contains(string(body), `"team_id":"team-1"`) || !strings.Contains(string(body), `"type":"P"`) {
				t.Fatalf("create channel body=%s", string(body))
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"private-channel-1","display_name":"大群","type":"P"}`))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v4/channels/private-channel-1/members"):
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"channel_id":"private-channel-1"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()
	dir := t.TempDir()
	employeesFile := filepath.Join(dir, "employees.json")
	employees := `{
		"alice":{"display_name":"Alice","mm_user_id":"mm-alice","active":true},
		"mate1":{"display_name":"Mate1","mm_user_id":"mm-mate1","active":true},
		"mate2":{"display_name":"Mate2","mm_user_id":"mm-mate2","active":true},
		"mate3":{"display_name":"Mate3","mm_user_id":"mm-mate3","active":true},
		"mate4":{"display_name":"Mate4","mm_user_id":"mm-mate4","active":true},
		"mate5":{"display_name":"Mate5","mm_user_id":"mm-mate5","active":true},
		"mate6":{"display_name":"Mate6","mm_user_id":"mm-mate6","active":true},
		"mate7":{"display_name":"Mate7","mm_user_id":"mm-mate7","active":true},
		"mate8":{"display_name":"Mate8","mm_user_id":"mm-mate8","active":true},
		"mate9":{"display_name":"Mate9","mm_user_id":"mm-mate9","active":true}
	}`
	if err := os.WriteFile(employeesFile, []byte(employees), 0o600); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	svc, err := New(Config{
		ChatFile:         filepath.Join(dir, "chat.json"),
		EmployeesFile:    employeesFile,
		MattermostAPIURL: mm.URL,
		MattermostTeamID: "team-1",
		SessionSecret:    "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/chat/group", strings.NewReader(`{"usernames":["mate1","mate2","mate3","mate4","mate5","mate6","mate7","mate8","mate9"]}`))
	addChatSessionPayload(t, req, map[string]any{
		"username": "alice",
		"uid":      "mm-alice",
		"roles":    "member",
	})
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "unit-token"})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"kind":"channel"`) || !strings.Contains(res.Body.String(), `"channel_id":"private-channel-1"`) || !strings.Contains(res.Body.String(), `"total_members":10`) {
		t.Fatalf("large mattermost group status=%d body=%s", res.Code, res.Body.String())
	}
	groupCalls := 0
	memberCalls := 0
	for _, item := range requests {
		if strings.Contains(item, "POST /api/v4/channels/group ") {
			groupCalls++
		}
		if strings.Contains(item, "POST /api/v4/channels/private-channel-1/members ") {
			memberCalls++
		}
	}
	if groupCalls != 0 || memberCalls != 9 {
		t.Fatalf("groupCalls=%d memberCalls=%d requests=%v", groupCalls, memberCalls, requests)
	}
}

func TestChatDirectMessagesUnreadAndMarkReadHandledInGo(t *testing.T) {
	dir := t.TempDir()
	employeesFile := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesFile, []byte(`{
		"alice":{"display_name":"Alice","active":true},
		"bob":{"display_name":"Bob","active":true}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{
		ChatFile:      filepath.Join(dir, "chat.json"),
		EmployeesFile: employeesFile,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	dmReq := httptest.NewRequest(http.MethodGet, "/api/chat/dm?peer=bob", nil)
	dmReq.Header.Set("X-JClaw-Username", "alice")
	dmRes := httptest.NewRecorder()
	handler.ServeHTTP(dmRes, dmReq)
	if dmRes.Code != http.StatusOK || !strings.Contains(dmRes.Body.String(), `"channel_id"`) {
		t.Fatalf("dm status=%d body=%s", dmRes.Code, dmRes.Body.String())
	}
	body := dmRes.Body.String()
	start := strings.Index(body, `"channel_id":"`)
	start += len(`"channel_id":"`)
	end := strings.Index(body[start:], `"`)
	channelID := body[start : start+end]

	sendReq := httptest.NewRequest(http.MethodPost, "/api/chat/send", strings.NewReader(`{"channel_id":"`+channelID+`","message":"hello bob","client_msg_id":"client-123"}`))
	sendReq.Header.Set("X-JClaw-Username", "alice")
	sendRes := httptest.NewRecorder()
	handler.ServeHTTP(sendRes, sendReq)
	if sendRes.Code != http.StatusOK || !strings.Contains(sendRes.Body.String(), `"ok":true`) || !strings.Contains(sendRes.Body.String(), `"client_msg_id":"client-123"`) {
		t.Fatalf("send status=%d body=%s", sendRes.Code, sendRes.Body.String())
	}

	msgReq := httptest.NewRequest(http.MethodGet, "/api/chat/messages?channel_id="+channelID, nil)
	msgReq.Header.Set("X-JClaw-Username", "bob")
	msgRes := httptest.NewRecorder()
	handler.ServeHTTP(msgRes, msgReq)
	if msgRes.Code != http.StatusOK || !strings.Contains(msgRes.Body.String(), "hello bob") || !strings.Contains(msgRes.Body.String(), `"client_msg_id":"client-123"`) {
		t.Fatalf("messages status=%d body=%s", msgRes.Code, msgRes.Body.String())
	}

	chReq := httptest.NewRequest(http.MethodGet, "/api/channels", nil)
	chReq.Header.Set("X-JClaw-Username", "bob")
	chRes := httptest.NewRecorder()
	handler.ServeHTTP(chRes, chReq)
	chBody := chRes.Body.String()
	if chRes.Code != http.StatusOK ||
		!strings.Contains(chBody, `"total_unread":1`) ||
		!strings.Contains(chBody, `"is_bot":false`) ||
		!strings.Contains(chBody, `"preview":"hello bob"`) ||
		!strings.Contains(chBody, `"purpose"`) ||
		!strings.Contains(chBody, `"header"`) {
		t.Fatalf("channels status=%d body=%s", chRes.Code, chRes.Body.String())
	}

	markReq := httptest.NewRequest(http.MethodPost, "/api/chat/mark-read", strings.NewReader(`{"channel_id":"`+channelID+`"}`))
	markReq.Header.Set("X-JClaw-Username", "bob")
	markRes := httptest.NewRecorder()
	handler.ServeHTTP(markRes, markReq)
	if markRes.Code != http.StatusOK || !strings.Contains(markRes.Body.String(), `"ok":true`) {
		t.Fatalf("mark-read status=%d body=%s", markRes.Code, markRes.Body.String())
	}

	unreadReq := httptest.NewRequest(http.MethodGet, "/api/chat/unread-summary", nil)
	unreadReq.Header.Set("X-JClaw-Username", "bob")
	unreadRes := httptest.NewRecorder()
	handler.ServeHTTP(unreadRes, unreadReq)
	if unreadRes.Code != http.StatusOK || !strings.Contains(unreadRes.Body.String(), `"total_unread":0`) {
		t.Fatalf("unread status=%d body=%s", unreadRes.Code, unreadRes.Body.String())
	}
}

func TestLocalChatSendDedupesRecentClientMessageID(t *testing.T) {
	dir := t.TempDir()
	employeesFile := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesFile, []byte(`{
		"alice":{"display_name":"Alice","active":true},
		"bob":{"display_name":"Bob","active":true}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	events := make(chan map[string]any, 4)
	activity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/internal/desktop-events" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode activity payload: %v", err)
		}
		events <- body
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))
	defer activity.Close()

	svc, err := New(Config{
		EventsURL:          activity.URL,
		ChatFile:           filepath.Join(dir, "chat.json"),
		EmployeesFile:      employeesFile,
		InternalEventToken: "event-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	dmReq := httptest.NewRequest(http.MethodGet, "/api/chat/dm?peer=bob", nil)
	dmReq.Header.Set("X-JClaw-Username", "alice")
	dmRes := httptest.NewRecorder()
	handler.ServeHTTP(dmRes, dmReq)
	if dmRes.Code != http.StatusOK || !strings.Contains(dmRes.Body.String(), `"channel_id"`) {
		t.Fatalf("dm status=%d body=%s", dmRes.Code, dmRes.Body.String())
	}
	body := dmRes.Body.String()
	start := strings.Index(body, `"channel_id":"`) + len(`"channel_id":"`)
	end := strings.Index(body[start:], `"`)
	channelID := body[start : start+end]

	for i := 0; i < 2; i++ {
		sendReq := httptest.NewRequest(http.MethodPost, "/api/chat/send", strings.NewReader(`{"channel_id":"`+channelID+`","message":"hello once","client_msg_id":"local-client-123"}`))
		sendReq.Header.Set("X-JClaw-Username", "alice")
		sendRes := httptest.NewRecorder()
		handler.ServeHTTP(sendRes, sendReq)
		if sendRes.Code != http.StatusOK || !strings.Contains(sendRes.Body.String(), `"client_msg_id":"local-client-123"`) {
			t.Fatalf("send #%d status=%d body=%s", i+1, sendRes.Code, sendRes.Body.String())
		}
		if i == 1 && !strings.Contains(sendRes.Body.String(), `"deduped":true`) {
			t.Fatalf("retry response should be deduped, body=%s", sendRes.Body.String())
		}
	}

	msgReq := httptest.NewRequest(http.MethodGet, "/api/chat/messages?channel_id="+channelID, nil)
	msgReq.Header.Set("X-JClaw-Username", "bob")
	msgRes := httptest.NewRecorder()
	handler.ServeHTTP(msgRes, msgReq)
	if msgRes.Code != http.StatusOK {
		t.Fatalf("messages status=%d body=%s", msgRes.Code, msgRes.Body.String())
	}
	if count := strings.Count(msgRes.Body.String(), "hello once"); count != 1 {
		t.Fatalf("message count=%d body=%s", count, msgRes.Body.String())
	}

	var postID string
	reconcileCount := 0
	richCount := 0
	for i := 0; i < 4; i++ {
		select {
		case body := <-events:
			if reflect.DeepEqual(body, map[string]any{"kind": "chat-reconcile"}) {
				reconcileCount++
				continue
			}
			recipients, _ := body["recipients"].([]any)
			if len(recipients) != 1 || recipients[0] != "bob" {
				t.Fatalf("event recipients = %#v", recipients)
			}
			payload, _ := body["payload"].(map[string]any)
			if got := payload["client_msg_id"]; got != "local-client-123" {
				t.Fatalf("event client_msg_id = %#v", got)
			}
			if got := payload["post_id"]; got == "" {
				t.Fatalf("event post_id is empty: %#v", payload)
			} else if richCount == 0 {
				postID = got.(string)
			} else if got != postID {
				t.Fatalf("dedupe fanout post_id = %#v, want %#v", got, postID)
			}
			richCount++
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for fanout event #%d", i+1)
		}
	}
	if reconcileCount != 2 || richCount != 2 {
		t.Fatalf("fanout counts reconcile=%d rich=%d", reconcileCount, richCount)
	}
}

func TestLocalChatRejectsWritesToInactiveOrUnknownDirectPeers(t *testing.T) {
	dir := t.TempDir()
	employeesFile := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesFile, []byte(`{
		"alice":{"display_name":"Alice","active":true},
		"former":{"display_name":"Former Employee","active":false}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{
		ChatFile:      filepath.Join(dir, "chat.json"),
		EmployeesFile: employeesFile,
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := svc.Routes()

	for _, tt := range []struct {
		peer      string
		wantError string
	}{
		{peer: "former", wantError: "该员工已离职，此会话仅供查看"},
		{peer: "canary-platform", wantError: "该联系人不可用，不能发送消息"},
	} {
		dmReq := httptest.NewRequest(http.MethodGet, "/api/chat/dm?peer="+url.QueryEscape(tt.peer), nil)
		dmReq.Header.Set("X-JClaw-Username", "alice")
		dmRes := httptest.NewRecorder()
		handler.ServeHTTP(dmRes, dmReq)
		var dmBody map[string]any
		if err := json.Unmarshal(dmRes.Body.Bytes(), &dmBody); err != nil {
			t.Fatal(err)
		}
		channelID := strings.TrimSpace(fmt.Sprint(dmBody["channel_id"]))
		if channelID == "" {
			t.Fatalf("create direct channel for %s: %s", tt.peer, dmRes.Body.String())
		}
		sendReq := httptest.NewRequest(http.MethodPost, "/api/chat/send", strings.NewReader(`{"channel_id":"`+channelID+`","message":"blocked"}`))
		sendReq.Header.Set("X-JClaw-Username", "alice")
		sendRes := httptest.NewRecorder()
		handler.ServeHTTP(sendRes, sendReq)
		if !strings.Contains(sendRes.Body.String(), tt.wantError) {
			t.Fatalf("peer=%s body=%s, want %q", tt.peer, sendRes.Body.String(), tt.wantError)
		}
	}
}

func TestChatMutationValidationContractsHandledInGo(t *testing.T) {
	svc, err := New(Config{
		ChatFile:      filepath.Join(t.TempDir(), "chat.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	taskMissingReq := httptest.NewRequest(http.MethodPost, "/api/chat/task-action", strings.NewReader(`{}`))
	addChatSession(t, taskMissingReq, "alice", "system_user")
	taskMissingRes := httptest.NewRecorder()
	handler.ServeHTTP(taskMissingRes, taskMissingReq)
	if taskMissingRes.Code != http.StatusOK || !strings.Contains(taskMissingRes.Body.String(), "post_id 和 action 必填") {
		t.Fatalf("task-action missing status=%d body=%s", taskMissingRes.Code, taskMissingRes.Body.String())
	}

	taskReq := httptest.NewRequest(http.MethodPost, "/api/chat/task-action", strings.NewReader(`{"post_id":"post-1","task_id":"task-1","action":"done"}`))
	addChatSession(t, taskReq, "alice", "system_user")
	taskRes := httptest.NewRecorder()
	handler.ServeHTTP(taskRes, taskReq)
	taskBody := taskRes.Body.String()
	if taskRes.Code != http.StatusOK ||
		!strings.Contains(taskBody, `"ok":true`) ||
		!strings.Contains(taskBody, `"action":"done"`) ||
		!strings.Contains(taskBody, `"task_id":"task-1"`) ||
		!strings.Contains(taskBody, `"task_url":"/m/?open_task_id=task-1"`) ||
		!strings.Contains(taskBody, "请到任务台进行状态更新。") {
		t.Fatalf("task-action status=%d body=%s", taskRes.Code, taskBody)
	}

	translateMissingReq := httptest.NewRequest(http.MethodPost, "/api/chat/translate", strings.NewReader(`{}`))
	addChatSession(t, translateMissingReq, "alice", "system_user")
	translateMissingRes := httptest.NewRecorder()
	handler.ServeHTTP(translateMissingRes, translateMissingReq)
	if translateMissingRes.Code != http.StatusOK || !strings.Contains(translateMissingRes.Body.String(), "channel_id、post_id、target_locale 必填") {
		t.Fatalf("translate missing status=%d body=%s", translateMissingRes.Code, translateMissingRes.Body.String())
	}

	translateChannel, err := svc.store.EnsureGroup(context.Background(), "alice", []string{"bob", "charlie"})
	if err != nil {
		t.Fatalf("create translate test channel: %v", err)
	}
	translateReq := httptest.NewRequest(http.MethodPost, "/api/chat/translate", strings.NewReader(`{"channel_id":"`+translateChannel.ID+`","post_id":"post-1","target_locale":"en","text":"こんにちは"}`))
	addChatSession(t, translateReq, "alice", "system_user")
	translateRes := httptest.NewRecorder()
	handler.ServeHTTP(translateRes, translateReq)
	translateBody := translateRes.Body.String()

	if translateRes.Code != http.StatusOK ||
		!strings.Contains(translateBody, `"post_id":"post-1"`) ||
		!strings.Contains(translateBody, `"target_locale":"en"`) ||
		!strings.Contains(translateBody, `"translated_text":`) {
		t.Fatalf("translate status=%d body=%s", translateRes.Code, translateBody)
	}
}

func openTestWebSocket(t *testing.T, serverURL string, path string) (net.Conn, *bufio.Reader) {
	t.Helper()
	parsed, err := url.Parse(serverURL)
	if err != nil {
		t.Fatalf("parse server URL: %v", err)
	}
	conn, err := net.Dial("tcp", parsed.Host)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	req := "GET " + path + " HTTP/1.1\r\n" +
		"Host: " + parsed.Host + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n" + // gitleaks:allow (test fixture)
		"Sec-WebSocket-Version: 13\r\n\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		t.Fatalf("write websocket handshake: %v", err)
	}
	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read websocket status: %v", err)
	}
	if !strings.Contains(status, "101") {
		t.Fatalf("websocket status = %s", status)
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read websocket header: %v", err)
		}
		if strings.TrimSpace(line) == "" {
			break
		}
	}
	return conn, reader
}

func readTestWebSocketFrame(t *testing.T, reader *bufio.Reader) string {
	t.Helper()
	var header [2]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		t.Fatalf("read websocket frame header: %v", err)
	}
	length := int(header[1] & 0x7F)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(reader, ext[:]); err != nil {
			t.Fatalf("read websocket frame length: %v", err)
		}
		length = int(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(reader, ext[:]); err != nil {
			t.Fatalf("read websocket frame length: %v", err)
		}
		length = int(binary.BigEndian.Uint64(ext[:]))
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(reader, payload); err != nil {
		t.Fatalf("read websocket frame payload: %v", err)
	}
	return string(payload)
}

func TestSyncAndPingHandledInGo(t *testing.T) {
	svc, err := New(Config{
		ChatFile: filepath.Join(t.TempDir(), "chat.json"),
		SyncDir:  filepath.Join(t.TempDir(), "sync"),
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	pushReq := httptest.NewRequest(http.MethodPost, "/api/sync/push", strings.NewReader(`{"userId":"alice","data":"{\"draft\":\"hello\"}"}`))
	pushRes := httptest.NewRecorder()
	handler.ServeHTTP(pushRes, pushReq)
	if pushRes.Code != http.StatusOK || !strings.Contains(pushRes.Body.String(), `"ok":true`) {
		t.Fatalf("push status=%d body=%s", pushRes.Code, pushRes.Body.String())
	}

	pullReq := httptest.NewRequest(http.MethodGet, "/api/sync/pull?userId=alice", nil)
	pullRes := httptest.NewRecorder()
	handler.ServeHTTP(pullRes, pullReq)
	if pullRes.Code != http.StatusOK || !strings.Contains(pullRes.Body.String(), `\"draft\":\"hello\"`) {
		t.Fatalf("pull status=%d body=%s", pullRes.Code, pullRes.Body.String())
	}

	clearReq := httptest.NewRequest(http.MethodDelete, "/api/sync/clear", strings.NewReader(`{"userId":"alice"}`))
	clearRes := httptest.NewRecorder()
	handler.ServeHTTP(clearRes, clearReq)
	if clearRes.Code != http.StatusOK || !strings.Contains(clearRes.Body.String(), `"ok":true`) {
		t.Fatalf("clear status=%d body=%s", clearRes.Code, clearRes.Body.String())
	}

	emptyReq := httptest.NewRequest(http.MethodGet, "/api/sync/pull?userId=alice", nil)
	emptyRes := httptest.NewRecorder()
	handler.ServeHTTP(emptyRes, emptyReq)
	if emptyRes.Code != http.StatusOK || !strings.Contains(emptyRes.Body.String(), `"data":null`) {
		t.Fatalf("empty pull status=%d body=%s", emptyRes.Code, emptyRes.Body.String())
	}

	pingReq := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
	pingRes := httptest.NewRecorder()
	handler.ServeHTTP(pingRes, pingReq)
	if pingRes.Code != http.StatusOK || !strings.Contains(pingRes.Body.String(), `"pong":true`) || !strings.Contains(pingRes.Body.String(), `"version"`) {
		t.Fatalf("ping status=%d body=%s", pingRes.Code, pingRes.Body.String())
	}
}

func addChatSession(t *testing.T, r *http.Request, username string, roles string) {
	t.Helper()
	addChatSessionPayload(t, r, map[string]any{
		"username": username,
		"roles":    roles,
	})
}

func addChatSessionPayload(t *testing.T, r *http.Request, payload map[string]any) {
	t.Helper()
	sessionPayload := map[string]any{
		"username": payload["username"],
		"roles":    payload["roles"],
		"exp":      time.Now().Add(time.Hour).UnixMilli(),
	}
	for _, key := range []string{"uid", "email", "mm_token_enc", "auth_method"} {
		if value, ok := payload[key]; ok {
			sessionPayload[key] = value
		}
	}
	r.AddCookie(&http.Cookie{
		Name:  requestauth.SessionCookieName,
		Value: signedChatSessionToken(t, "test-secret", sessionPayload),
	})
}

func signedChatSessionToken(t *testing.T, secret string, payload map[string]any) string {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal session payload: %v", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(encoded))
	return encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
