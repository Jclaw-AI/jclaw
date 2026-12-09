package call

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func TestPublicPwaCallControlRejectsBodyIdentityWithoutSignedSession(t *testing.T) {
	svc := &Service{config: Config{SessionSecret: "session-secret"}, store: NewMemoryCallStore()}
	tests := []struct {
		name    string
		path    string
		body    string
		handler http.HandlerFunc
	}{
		{name: "token", path: "/api/pwa-call/token", body: `{"username":"alice","channel_id":"channel-1","is_initiator":true,"participants":["bob"]}`, handler: svc.handlePwaCallToken},
		{name: "join request", path: "/api/pwa-call/join-request", body: `{"username":"alice","call_session_id":"call-1","channel_id":"channel-1"}`, handler: svc.handlePwaCallJoinRequest},
		{name: "join decision", path: "/api/pwa-call/join-request/decide", body: `{"actor":"alice","requester":"bob","call_session_id":"call-1","approved":true}`, handler: svc.handlePwaCallJoinDecision},
		{name: "answer", path: "/api/incoming-call/answer", body: `{"username":"alice","call_session_id":"call-1"}`, handler: svc.handleIncomingAnswer},
		{name: "dismiss", path: "/api/incoming-call/dismiss", body: `{"username":"alice","call_session_id":"call-1"}`, handler: svc.handleIncomingDismiss},
		{name: "timeout", path: "/api/incoming-call/timeout", body: `{"username":"alice","call_session_id":"call-1"}`, handler: svc.handleIncomingTimeout},
		{name: "end", path: "/api/pwa-call/end", body: `{"username":"alice","call_session_id":"call-1"}`, handler: svc.handlePwaCallEnd},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tt.path, bytes.NewBufferString(tt.body))
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			tt.handler(res, req)
			if res.Code != http.StatusUnauthorized || !strings.Contains(res.Body.String(), `"error":"no session"`) {
				t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
			}
		})
	}
}

func TestRequirePwaSessionUsesSignedIdentityInsteadOfBodyIdentity(t *testing.T) {
	svc := &Service{config: Config{SessionSecret: "session-secret"}}
	req := httptest.NewRequest(http.MethodPost, "/api/pwa-call/token", bytes.NewBufferString(`{"username":"mallory"}`))
	token := requestauth.SignIdentityToken("session-secret", requestauth.Identity{UID: "uid-alice", Username: "alice"}, time.Minute)
	req.AddCookie(&http.Cookie{Name: requestauth.SessionCookieName, Value: token})
	identity, ok := svc.requirePwaSession(httptest.NewRecorder(), req)
	if !ok || identity.Username != "alice" {
		t.Fatalf("identity=%#v ok=%v", identity, ok)
	}
}

func TestManifest(t *testing.T) {
	svc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	m := svc.Manifest()
	if m.ID != "jclaw-call" {
		t.Fatalf("manifest ID = %q, want jclaw-call", m.ID)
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

func TestProductionRuntimeConfigValidation(t *testing.T) {
	cfg := validProductionCallRuntimeConfig(t)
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
			name:       "missing calls bridge token",
			mutate:     func(c *Config) { c.CallsBridgeToken = "" },
			wantReason: "calls_bridge_token_required",
		},
		{
			name:       "missing database URL",
			mutate:     func(c *Config) { c.DatabaseURL = "" },
			wantReason: "database_url_required",
		},
		{
			name:       "invalid LiveKit API URL",
			mutate:     func(c *Config) { c.LiveKitAPIURL = "://bad-url" },
			wantReason: "livekit_api_url_invalid",
		},
		{
			name:       "missing LiveKit key",
			mutate:     func(c *Config) { c.LiveKitAPIKey = "" },
			wantReason: "livekit_api_key_required",
		},
		{
			name:       "missing LiveKit secret",
			mutate:     func(c *Config) { c.LiveKitAPISecret = "" },
			wantReason: "livekit_api_secret_required",
		},
		{
			name:       "invalid LiveKit signal URL",
			mutate:     func(c *Config) { c.LiveKitSignalURL = "https://livekit.example" },
			wantReason: "livekit_signal_url_invalid",
		},
		{
			name:       "missing recording dir",
			mutate:     func(c *Config) { c.LiveKitRecordingsDir = filepath.Join(t.TempDir(), "missing") },
			wantReason: "livekit_recordings_dir_unwritable",
		},
		{
			name: "invalid state file parent",

			mutate: func(c *Config) {
				c.DatabaseURL = ""
				c.CallsRecordingStateFile = filepath.Join(t.TempDir(), "missing", "state.json")
			},
			wantReason: "call_recording_state_file_unwritable",
		},
		{
			name:       "missing file service token",
			mutate:     func(c *Config) { c.FileServiceToken = "" },
			wantReason: "file_service_token_required",
		},
		{
			name:       "missing worker URL",
			mutate:     func(c *Config) { c.WorkerURL = "" },
			wantReason: "worker_url_required",
		},
		{
			name:       "missing push dispatch token",
			mutate:     func(c *Config) { c.PushDispatchToken = "" },
			wantReason: "push_dispatch_token_required",
		},
		{
			name:       "missing internal event token",
			mutate:     func(c *Config) { c.InternalEventToken = "" },
			wantReason: "internal_event_token_required",
		},
		{
			name:       "missing Mattermost API URL",
			mutate:     func(c *Config) { c.MattermostAPIURL = "" },
			wantReason: "mattermost_api_url_required",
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
			name:       "invalid ASR base URL",
			mutate:     func(c *Config) { c.ASRBaseURL = "://bad-url" },
			wantReason: "asr_base_url_invalid",
		},
		{
			name:       "invalid public base URL",
			mutate:     func(c *Config) { c.PublicBaseURL = "://bad-url" },
			wantReason: "public_base_url_invalid",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			candidate := cfg
			tc.mutate(&candidate)
			err := candidate.ValidateRuntimeConfig()
			if err == nil {
				t.Fatal("ValidateRuntimeConfig() returned nil, want error")
			}
			if !strings.Contains(err.Error(), tc.wantReason) {
				t.Fatalf("ValidateRuntimeConfig() error = %v, want %s", err, tc.wantReason)
			}
		})
	}
}

func TestDevelopmentRuntimeConfigValidationIsLenient(t *testing.T) {
	if err := (Config{Environment: "dev"}).ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error in dev mode: %v", err)
	}
	if _, err := New(Config{Environment: "dev"}); err != nil {
		t.Fatalf("New() returned error in dev mode: %v", err)
	}
}

func TestConfigFromEnvRuntimeEnvironment(t *testing.T) {
	t.Setenv("JCLAW_ENV", "production")
	t.Setenv("JCLAW_DATABASE_URL", "")
	t.Setenv("DATABASE_URL", "")
	cfg := ConfigFromEnv()
	if cfg.Environment != "production" {
		t.Fatalf("ConfigFromEnv().Environment = %q, want production", cfg.Environment)
	}
	err := cfg.ValidateRuntimeConfig()
	if err == nil {
		t.Fatal("ValidateRuntimeConfig() returned nil, want production runtime config failure")
	}
	if !strings.Contains(err.Error(), "database_url_required") {
		t.Fatalf("ValidateRuntimeConfig() error = %v, want database_url_required", err)
	}
}

func TestNewRejectsInvalidProductionRuntimeConfig(t *testing.T) {
	_, err := New(Config{Environment: "production"})
	if err == nil {
		t.Fatal("New() returned nil error, want production runtime config failure")
	}
	if !strings.Contains(err.Error(), "session_secret_required") {
		t.Fatalf("New() error = %v, want session_secret_required", err)
	}
}

func TestReadyEndpointReportsRuntimeFailures(t *testing.T) {
	readySvc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	okReq := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	okRes := httptest.NewRecorder()
	readySvc.Routes().ServeHTTP(okRes, okReq)
	if okRes.Code != http.StatusOK || !strings.Contains(okRes.Body.String(), "\"ok\":true") {
		t.Fatalf("readyz ok status=%d body=%s", okRes.Code, okRes.Body.String())
	}

	failingSvc := &Service{config: Config{Environment: "production"}}
	failReq := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	failRes := httptest.NewRecorder()
	failingSvc.Routes().ServeHTTP(failRes, failReq)
	if failRes.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz failure status=%d body=%s", failRes.Code, failRes.Body.String())
	}
	if !strings.Contains(failRes.Body.String(), "session_secret_required") || !strings.Contains(failRes.Body.String(), "database_uninitialized") {
		t.Fatalf("readyz failure body=%s, want config and service failure reasons", failRes.Body.String())
	}
}

func TestMattermostBotReadinessVerifiesCurrentUser(t *testing.T) {
	const botToken = "private-bot-token"
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v4/users/me" {
			t.Fatalf("Mattermost readiness request = %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+botToken {
			t.Fatalf("Mattermost readiness authorization = %q", got)
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": "bot-user-id"})
	}))
	defer mm.Close()

	svc := &Service{config: Config{
		MattermostAPIURL:    mm.URL,
		MattermostBotToken:  botToken,
		MattermostBotUserID: "bot-user-id",
	}}
	if failure := svc.mattermostBotReadinessFailure(); failure != "" {
		t.Fatalf("mattermostBotReadinessFailure() = %q, want empty", failure)
	}
}

func TestMattermostBotReadinessRejectsInvalidTokenWithoutLeakingIt(t *testing.T) {
	const botToken = "private-bot-token"
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "invalid token: "+botToken, http.StatusUnauthorized)
	}))
	defer mm.Close()

	svc := &Service{config: Config{
		MattermostAPIURL:    mm.URL,
		MattermostBotToken:  botToken,
		MattermostBotUserID: "bot-user-id",
	}}
	failure := svc.mattermostBotReadinessFailure()
	if failure != "mattermost_bot_token_rejected" {
		t.Fatalf("mattermostBotReadinessFailure() = %q, want token rejection", failure)
	}
	if strings.Contains(failure, botToken) {
		t.Fatalf("readiness failure leaked bot token: %q", failure)
	}
}

func TestReadyEndpointReportsMattermostBotTokenRejection(t *testing.T) {
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"message": "invalid token"})
	}))
	defer mm.Close()

	svc := &Service{config: Config{
		Environment:         "production",
		MattermostAPIURL:    mm.URL,
		MattermostBotToken:  "private-bot-token",
		MattermostBotUserID: "bot-user-id",
	}}
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz status=%d body=%s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "mattermost_bot_token_rejected") {
		t.Fatalf("readyz body=%s, want Mattermost token rejection", res.Body.String())
	}
	if strings.Contains(res.Body.String(), "private-bot-token") {
		t.Fatalf("readyz leaked bot token: %s", res.Body.String())
	}
}

func TestMattermostBotReadinessRejectsWrongIdentity(t *testing.T) {
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"id": "unexpected-user-id"})
	}))
	defer mm.Close()

	svc := &Service{config: Config{
		MattermostAPIURL:    mm.URL,
		MattermostBotToken:  "bot-token",
		MattermostBotUserID: "bot-user-id",
	}}
	if failure := svc.mattermostBotReadinessFailure(); failure != "mattermost_bot_identity_mismatch" {
		t.Fatalf("mattermostBotReadinessFailure() = %q, want identity mismatch", failure)
	}
}

func TestMattermostBotReadinessReportsTransportFailureWithoutDetails(t *testing.T) {
	const botToken = "private-bot-token"
	svc := &Service{
		config: Config{
			MattermostAPIURL:    "https://mattermost.invalid",
			MattermostBotToken:  botToken,
			MattermostBotUserID: "bot-user-id",
		},
		httpTransport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("dial failed with token %s", botToken)
		}),
	}
	failure := svc.mattermostBotReadinessFailure()
	if failure != "mattermost_api_unreachable" {
		t.Fatalf("mattermostBotReadinessFailure() = %q, want unreachable", failure)
	}
	if strings.Contains(failure, botToken) {
		t.Fatalf("readiness failure leaked transport details: %q", failure)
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

	notReadyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "failures": []string{"database_ping_failed"}})
	}))
	defer notReadyServer.Close()
	if err := CheckReady(context.Background(), notReadyServer.Listener.Addr().String()); err == nil {
		t.Fatal("CheckReady() returned nil, want non-ready error")
	}
}

func TestReadyURLFromAddr(t *testing.T) {
	cases := map[string]string{
		"":                  "http://127.0.0.1:3460/readyz",
		":3460":             "http://127.0.0.1:3460/readyz",
		"0.0.0.0:3460":      "http://127.0.0.1:3460/readyz",
		"127.0.0.1:3460":    "http://127.0.0.1:3460/readyz",
		"http://test:3460/": "http://test:3460/readyz",
	}
	for input, want := range cases {
		if got := ReadyURLFromAddr(input); got != want {
			t.Fatalf("ReadyURLFromAddr(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestLiveKitTranscribeHandledInGo(t *testing.T) {
	transcriber := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/audio/transcriptions" {
			t.Fatalf("transcriber path = %q, want /audio/transcriptions", r.URL.Path)
		}
		writeJSON(w, http.StatusOK, map[string]any{"text": "hello voice"})
	}))
	defer transcriber.Close()
	svc, err := New(Config{
		CallsBridgeToken:     "unit-token",
		ASRBaseURL:           transcriber.URL,
		LiveKitRecordingsDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	req := httptest.NewRequest(http.MethodPost, "/api/livekit/transcribe", strings.NewReader("audio"))
	req.Header.Set("Content-Type", "audio/webm")
	req.Header.Set("X-Calls-Bridge-Token", "unit-token")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"text":"hello voice"`) || !strings.Contains(res.Body.String(), `"provider":"openai_compatible"`) {
		t.Fatalf("transcribe status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestLiveKitStatusesHandledInGo(t *testing.T) {
	svc, err := New(Config{
		LiveKitAPIKey:    "lk-key",
		LiveKitAPISecret: "lk-secret",
		LiveKitSignalURL: "wss://livekit.example",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	cases := []string{
		"/api/livekit/status",
		"/api/livekit/pwa-realtime-transcription/status",
		"/api/calls-recording-bridge/status",
	}
	for _, path := range cases {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		body := res.Body.String()
		if res.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", path, res.Code, res.Body.String())
		}
		if path == "/api/livekit/pwa-realtime-transcription/status" {
			if !strings.Contains(body, `"enabled":true`) || !strings.Contains(body, `"activeRooms":0`) {
				t.Fatalf("%s body=%s", path, body)
			}
			continue
		}
		if !strings.Contains(body, `"configured":true`) {
			t.Fatalf("%s body=%s", path, body)
		}
	}
}

func TestLiveKitStatusReflectsASRRuntimeConfig(t *testing.T) {
	svc, err := New(Config{
		LiveKitAPIKey:    "lk-key",
		LiveKitAPISecret: "lk-secret",
		LiveKitSignalURL: "wss://livekit.example",
		ASRBaseURL:       "https://stt.example/v1",
		ASRModel:         "whisper-1",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	liveKitReq := httptest.NewRequest(http.MethodGet, "/api/livekit/status", nil)
	liveKitRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(liveKitRes, liveKitReq)
	liveKitBody := liveKitRes.Body.String()
	if liveKitRes.Code != http.StatusOK || !strings.Contains(liveKitBody, `"asrProvider":"openai_compatible"`) || !strings.Contains(liveKitBody, `"asrConfigured":true`) {
		t.Fatalf("livekit status=%d body=%s", liveKitRes.Code, liveKitBody)
	}

	realtimeReq := httptest.NewRequest(http.MethodGet, "/api/livekit/pwa-realtime-transcription/status", nil)
	realtimeRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(realtimeRes, realtimeReq)
	realtimeBody := realtimeRes.Body.String()
	if realtimeRes.Code != http.StatusOK || !strings.Contains(realtimeBody, `"provider":"openai_compatible"`) || !strings.Contains(realtimeBody, `"configured":true`) || !strings.Contains(realtimeBody, `"model":"whisper-1"`) {
		t.Fatalf("realtime status=%d body=%s", realtimeRes.Code, realtimeBody)
	}

	disabled, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	res := httptest.NewRecorder()
	disabled.Routes().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/livekit/status", nil))
	if !strings.Contains(res.Body.String(), `"asrProvider":"none"`) {
		t.Fatalf("unconfigured status body=%s", res.Body.String())
	}
}

func TestPwaRealtimeTokenHandledInGo(t *testing.T) {
	svc, err := New(Config{
		CallsBridgeToken: "unit-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/livekit/pwa-realtime-transcription/token", strings.NewReader(`{
		"roomName":"jclaw-room-1",
		"channelId":"channel-1",
		"callSessionId":"call-1",
		"requesterUsername":"alice",
		"ttlSec":600
	}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Calls-Bridge-Token", "unit-token")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	body := res.Body.String()
	if res.Code != http.StatusOK || !strings.Contains(body, `"wsPath":"/api/livekit/pwa-realtime-transcription/ws"`) || !strings.Contains(body, `"ttlSec":600`) {
		t.Fatalf("token status=%d body=%s", res.Code, body)
	}
	start := strings.Index(body, `"token":"`)
	if start < 0 {
		t.Fatalf("missing token body=%s", body)
	}
	start += len(`"token":"`)
	end := strings.Index(body[start:], `"`)
	token := body[start : start+end]
	payload, ok := svc.verifyPwaRealtimeToken(token)
	if !ok || payload.RoomName != "jclaw-room-1" || payload.ChannelID != "channel-1" || payload.Username != "alice" {
		t.Fatalf("payload=%+v ok=%v", payload, ok)
	}
}

func TestPwaRealtimeCompatTokenHandledInGo(t *testing.T) {
	t.Setenv("JCLAW_PUBLIC_PROTO", "https")
	t.Setenv("JCLAW_PUBLIC_HOST", "jclaw.example")
	svc, err := New(Config{
		CallsBridgeToken: "unit-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/pwa-call/realtime-transcription/token", strings.NewReader(`{
		"room":"jclaw-room-1",
		"channel_id":"channel-1",
		"call_session_id":"call-1"
	}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-JClaw-Username", "alice")
	req.Header.Set("X-JClaw-User-ID", "alice-id")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	body := res.Body.String()
	if res.Code != http.StatusOK || !strings.Contains(body, `"ws_url":"wss://jclaw.example/api/livekit/pwa-realtime-transcription/ws?token=`) || !strings.Contains(body, `"ttl_sec":1800`) {
		t.Fatalf("compat token status=%d body=%s", res.Code, body)
	}
	start := strings.Index(body, `"token":"`)
	if start < 0 {
		t.Fatalf("missing token body=%s", body)
	}
	start += len(`"token":"`)
	end := strings.Index(body[start:], `"`)
	token := body[start : start+end]
	payload, ok := svc.verifyPwaRealtimeToken(token)
	if !ok || payload.RoomName != "jclaw-room-1" || payload.ChannelID != "channel-1" || payload.CallSessionID != "call-1" || payload.Username != "alice" {
		t.Fatalf("payload=%+v ok=%v", payload, ok)
	}
}

func TestPwaRealtimeCompatTokenRejectsSpoofedHeaderWhenSessionSecretConfigured(t *testing.T) {
	svc, err := New(Config{
		CallsBridgeToken: "unit-token",
		SessionSecret:    "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/livekit/pwa-realtime-transcription/token", strings.NewReader(`{
		"room":"jclaw-room-1",
		"channel_id":"channel-1",
		"call_session_id":"call-1"
	}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-JClaw-Username", "alice")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized || !strings.Contains(res.Body.String(), `"unauthorized"`) {
		t.Fatalf("spoofed compat token status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestPwaRealtimeCompatTokenAllowsBridgeTokenIdentityHeaders(t *testing.T) {
	t.Setenv("JCLAW_PUBLIC_PROTO", "https")
	t.Setenv("JCLAW_PUBLIC_HOST", "jclaw.example")
	svc, err := New(Config{
		CallsBridgeToken: "unit-token",
		SessionSecret:    "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/livekit/pwa-realtime-transcription/token", strings.NewReader(`{
		"room":"jclaw-room-1",
		"channel_id":"channel-1",
		"call_session_id":"call-1"
	}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Calls-Bridge-Token", "unit-token")
	req.Header.Set("X-JClaw-Username", "alice")
	req.Header.Set("X-JClaw-User-ID", "alice-id")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	body := res.Body.String()
	if res.Code != http.StatusOK || !strings.Contains(body, `"ok":true`) || !strings.Contains(body, `"token"`) {
		t.Fatalf("bridge compat token status=%d body=%s", res.Code, body)
	}
}

func TestPublicRealtimeWSBaseURLPrefersPublicBaseURL(t *testing.T) {
	t.Setenv("JCLAW_PUBLIC_BASE_URL", "https://next.jclaw.example")
	t.Setenv("JCLAW_PUBLIC_HOST", "jclaw.example")

	if got := publicRealtimeWSBaseURL("request.example"); got != "wss://next.jclaw.example" {
		t.Fatalf("publicRealtimeWSBaseURL() = %q", got)
	}
}

func TestCompatStatus(t *testing.T) {
	svc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/call/compat", nil)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "go-call-owned") {
		t.Fatalf("body = %q, want go-call-owned", res.Body.String())
	}
}

func TestCallAnsweredRecipientsIncludeAllParticipants(t *testing.T) {
	invite := CallInvite{
		Caller:       "Alice",
		Participants: []string{"alice", "bob", "carol", "bob", ""},
	}
	got := callAnsweredRecipients(invite, "Bob")
	want := []string{"bob", "alice", "carol"}
	if !slices.Equal(got, want) {
		t.Fatalf("callAnsweredRecipients() = %#v, want %#v", got, want)
	}
}

func TestPwaCallEndFansOutToAllParticipantsIncludingActor(t *testing.T) {
	events := make(chan map[string]any, 8)
	activity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/internal/desktop-events" {
			t.Fatalf("activity path=%s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer event-token" {
			t.Fatalf("missing activity token")
		}
		var eventPayload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&eventPayload); err != nil {
			t.Fatalf("decode activity payload: %v", err)
		}
		events <- eventPayload
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"kind":       "call-ended",
			"recipients": []string{"alice", "bob", "carol"},
			"delivered":  0,
			"per_user":   map[string]int{"alice": 0, "bob": 0, "carol": 0},
		})
	}))
	defer activity.Close()
	svc, err := New(Config{
		LiveKitAPIKey:      "lk-key",
		LiveKitAPISecret:   "lk-secret",
		LiveKitSignalURL:   "wss://livekit.example",
		LiveKitTokenTTL:    3600,
		EventsURL:          activity.URL,
		InternalEventToken: "event-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	req := httptest.NewRequest(http.MethodPost, "/api/pwa-call/token", strings.NewReader(`{
		"channel_id":"channel1",
		"is_initiator":true,
		"peer_usernames":["bob","carol"]
	}`))
	req.Header.Set("X-JClaw-Username", "alice")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"ok":true`) {
		t.Fatalf("token status=%d body=%s", res.Code, res.Body.String())
	}
	start := strings.Index(res.Body.String(), `"call_session_id":"`)
	if start < 0 {
		t.Fatalf("missing call_session_id body=%s", res.Body.String())
	}
	start += len(`"call_session_id":"`)
	end := strings.Index(res.Body.String()[start:], `"`)
	callSessionID := res.Body.String()[start : start+end]

	endReq := httptest.NewRequest(http.MethodPost, "/api/pwa-call/end", strings.NewReader(`{"call_session_id":"`+callSessionID+`"}`))
	endReq.Header.Set("X-JClaw-Username", "bob")
	endRes := httptest.NewRecorder()
	handler.ServeHTTP(endRes, endReq)
	if endRes.Code != http.StatusOK || !strings.Contains(endRes.Body.String(), `"ok":true`) || !strings.Contains(endRes.Body.String(), `"notified":["alice","bob","carol"]`) {
		t.Fatalf("end status=%d body=%s", endRes.Code, endRes.Body.String())
	}

	var eventPayload map[string]any
	deadline := time.After(time.Second)
	for eventPayload == nil {
		select {
		case event := <-events:
			payload, _ := event["payload"].(map[string]any)
			if payload["kind"] == "call-ended" {
				eventPayload = event
			}
		case <-deadline:
			t.Fatal("timed out waiting for call-ended activity event")
		}
	}
	recipients, ok := eventPayload["recipients"].([]any)
	if !ok {
		t.Fatalf("activity recipients = %#v", eventPayload["recipients"])
	}
	got := make([]string, 0, len(recipients))
	for _, recipient := range recipients {
		got = append(got, recipient.(string))
	}
	want := []string{"alice", "bob", "carol"}
	if !slices.Equal(got, want) {
		t.Fatalf("activity recipients = %#v, want %#v", got, want)
	}
	payload, ok := eventPayload["payload"].(map[string]any)
	if !ok || payload["kind"] != "call-ended" || payload["actor"] != "bob" || payload["call_session_id"] != callSessionID {
		t.Fatalf("activity payload = %#v", eventPayload["payload"])
	}
}

func TestPwaCallEndParticipantLeaveKeepsGroupCallAlive(t *testing.T) {
	events := make(chan map[string]any, 8)
	activity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/internal/desktop-events" {
			t.Fatalf("activity path=%s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer event-token" {
			t.Fatalf("missing activity token")
		}
		var event map[string]any
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Fatalf("decode activity payload: %v", err)
		}
		select {
		case events <- event:
		default:
		}
		recipients := stringSliceFromAny(event["recipients"])
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"kind":       stringFromAny(event["kind"]),
			"recipients": recipients,
			"delivered":  len(recipients),
			"per_user":   map[string]int{},
		})
	}))
	defer activity.Close()
	svc, err := New(Config{
		LiveKitAPIKey:      "lk-key",
		LiveKitAPISecret:   "lk-secret",
		LiveKitSignalURL:   "wss://livekit.example",
		LiveKitTokenTTL:    3600,
		EventsURL:          activity.URL,
		InternalEventToken: "event-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	req := httptest.NewRequest(http.MethodPost, "/api/pwa-call/token", strings.NewReader(`{
		"channel_id":"channel1",
		"is_initiator":true,
		"peer_usernames":["bob","carol"]
	}`))
	req.Header.Set("X-JClaw-Username", "alice")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	body := res.Body.String()
	if res.Code != http.StatusOK || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("token status=%d body=%s", res.Code, body)
	}
	start := strings.Index(body, `"call_session_id":"`)
	if start < 0 {
		t.Fatalf("missing call_session_id body=%s", body)
	}
	start += len(`"call_session_id":"`)
	end := strings.Index(body[start:], `"`)
	callSessionID := body[start : start+end]

	for _, username := range []string{"bob", "carol"} {
		answerReq := httptest.NewRequest(http.MethodPost, "/api/incoming-call/answer", strings.NewReader(`{"call_session_id":"`+callSessionID+`"}`))
		answerReq.Header.Set("X-JClaw-Username", username)
		answerRes := httptest.NewRecorder()
		handler.ServeHTTP(answerRes, answerReq)
		if answerRes.Code != http.StatusOK || !strings.Contains(answerRes.Body.String(), `"ok":true`) {
			t.Fatalf("%s answer status=%d body=%s", username, answerRes.Code, answerRes.Body.String())
		}
	}

	bobEndReq := httptest.NewRequest(http.MethodPost, "/api/pwa-call/end", strings.NewReader(`{"call_session_id":"`+callSessionID+`","reason":"hangup"}`))
	bobEndReq.Header.Set("X-JClaw-Username", "bob")
	bobEndRes := httptest.NewRecorder()
	handler.ServeHTTP(bobEndRes, bobEndReq)
	if bobEndRes.Code != http.StatusOK || !strings.Contains(bobEndRes.Body.String(), `"ok":true`) || !strings.Contains(bobEndRes.Body.String(), `"notified":[]`) {
		t.Fatalf("bob end status=%d body=%s", bobEndRes.Code, bobEndRes.Body.String())
	}

	statusReq := httptest.NewRequest(http.MethodGet, "/api/pwa-call/status?call_session_id="+callSessionID, nil)
	statusReq.Header.Set("X-JClaw-Username", "alice")
	statusRes := httptest.NewRecorder()
	handler.ServeHTTP(statusRes, statusReq)
	if statusRes.Code != http.StatusOK || !strings.Contains(statusRes.Body.String(), `"status":"answered"`) || !strings.Contains(statusRes.Body.String(), `"terminal":false`) {
		t.Fatalf("status after bob leave=%d body=%s", statusRes.Code, statusRes.Body.String())
	}

	deadline := time.After(200 * time.Millisecond)
	for {
		select {
		case event := <-events:
			payload, _ := event["payload"].(map[string]any)
			if payload["kind"] == "call-ended" {
				t.Fatalf("bob leave should not fan out call-ended, got %#v", event)
			}
		case <-deadline:
			goto noTerminalAfterBob
		}
	}

noTerminalAfterBob:
	carolEndReq := httptest.NewRequest(http.MethodPost, "/api/pwa-call/end", strings.NewReader(`{"call_session_id":"`+callSessionID+`","reason":"hangup"}`))
	carolEndReq.Header.Set("X-JClaw-Username", "carol")
	carolEndRes := httptest.NewRecorder()
	handler.ServeHTTP(carolEndRes, carolEndReq)
	if carolEndRes.Code != http.StatusOK || !strings.Contains(carolEndRes.Body.String(), `"ok":true`) || !strings.Contains(carolEndRes.Body.String(), `"notified":["alice","bob","carol"]`) {
		t.Fatalf("carol end status=%d body=%s", carolEndRes.Code, carolEndRes.Body.String())
	}

	for {
		select {
		case event := <-events:
			payload, _ := event["payload"].(map[string]any)
			if payload["kind"] != "call-ended" {
				continue
			}
			if payload["actor"] != "carol" || payload["call_session_id"] != callSessionID {
				t.Fatalf("terminal payload = %#v", payload)
			}
			recipients := stringSliceFromAny(event["recipients"])
			if !slices.Equal(recipients, []string{"alice", "bob", "carol"}) {
				t.Fatalf("terminal recipients = %#v", recipients)
			}
			return
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for terminal call-ended")
		}
	}
}

func TestPwaCallRejoinAndApprovedChannelMemberEntry(t *testing.T) {
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v4/channels/channel1/members":
			_, _ = w.Write([]byte(`[{"user_id":"alice-id"},{"user_id":"bob-id"},{"user_id":"dave-id"}]`))
		case "/api/v4/users/ids":
			_, _ = w.Write([]byte(`[{"id":"alice-id","username":"alice"},{"id":"bob-id","username":"bob"},{"id":"dave-id","username":"dave"}]`))
		default:
			t.Fatalf("unexpected Mattermost path %s", r.URL.Path)
		}
	}))
	defer mm.Close()

	svc, err := New(Config{
		LiveKitAPIKey:      "lk-key",
		LiveKitAPISecret:   "lk-secret",
		LiveKitSignalURL:   "wss://livekit.example",
		LiveKitTokenTTL:    3600,
		MattermostAPIURL:   mm.URL,
		MattermostBotToken: "bot-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	ctx := context.Background()
	invite, err := svc.store.Create(ctx, CallInvite{
		CallSessionID: "7b20f26a-32cd-42e2-aab4-9fb93c0dd691",
		Room:          "jclaw-channel1-7b20f26a32cd42e2aab49fb93c0dd691",
		ChannelID:     "channel1",
		Caller:        "alice",
		Participants:  []string{"bob"},
	})
	if err != nil {
		t.Fatalf("create call: %v", err)
	}
	if _, joined, err := svc.store.Mark(ctx, invite.CallSessionID, "bob", "joined"); err != nil || !joined {
		t.Fatalf("bob initial join found=%v err=%v", joined, err)
	}
	handler := svc.Routes()

	statusReq := httptest.NewRequest(http.MethodGet, "/api/pwa-call/status?call_session_id="+invite.CallSessionID+"&channel_id=channel1", nil)
	statusReq.Header.Set("X-JClaw-Username", "dave")
	statusRes := httptest.NewRecorder()
	handler.ServeHTTP(statusRes, statusReq)
	if statusRes.Code != http.StatusOK || !strings.Contains(statusRes.Body.String(), `"can_request_join":true`) {
		t.Fatalf("channel viewer status=%d body=%s", statusRes.Code, statusRes.Body.String())
	}

	requestReq := httptest.NewRequest(http.MethodPost, "/api/pwa-call/join-request", strings.NewReader(`{"call_session_id":"`+invite.CallSessionID+`","channel_id":"channel1"}`))
	requestReq.Header.Set("X-JClaw-Username", "dave")
	requestRes := httptest.NewRecorder()
	handler.ServeHTTP(requestRes, requestReq)
	if requestRes.Code != http.StatusOK || !strings.Contains(requestRes.Body.String(), `"status":"pending"`) {
		t.Fatalf("join request status=%d body=%s", requestRes.Code, requestRes.Body.String())
	}

	unauthorizedReq := httptest.NewRequest(http.MethodPost, "/api/pwa-call/join-request/decide", strings.NewReader(`{"call_session_id":"`+invite.CallSessionID+`","requester":"dave","approved":true}`))
	unauthorizedReq.Header.Set("X-JClaw-Username", "bob")
	unauthorizedRes := httptest.NewRecorder()
	handler.ServeHTTP(unauthorizedRes, unauthorizedReq)
	if unauthorizedRes.Code != http.StatusForbidden {
		t.Fatalf("non-initiator decision status=%d body=%s", unauthorizedRes.Code, unauthorizedRes.Body.String())
	}

	approveReq := httptest.NewRequest(http.MethodPost, "/api/pwa-call/join-request/decide", strings.NewReader(`{"call_session_id":"`+invite.CallSessionID+`","requester":"dave","approved":true}`))
	approveReq.Header.Set("X-JClaw-Username", "alice")
	approveRes := httptest.NewRecorder()
	handler.ServeHTTP(approveRes, approveReq)
	if approveRes.Code != http.StatusOK || !strings.Contains(approveRes.Body.String(), `"status":"approved"`) {
		t.Fatalf("approve status=%d body=%s", approveRes.Code, approveRes.Body.String())
	}

	joinBody := `{"channel_id":"channel1","is_initiator":false,"room":"` + invite.Room + `","call_session_id":"` + invite.CallSessionID + `"}`
	joinReq := httptest.NewRequest(http.MethodPost, "/api/pwa-call/token", strings.NewReader(joinBody))
	joinReq.Header.Set("X-JClaw-Username", "dave")
	joinRes := httptest.NewRecorder()
	handler.ServeHTTP(joinRes, joinReq)
	if joinRes.Code != http.StatusOK || !strings.Contains(joinRes.Body.String(), `"ok":true`) {
		t.Fatalf("approved token status=%d body=%s", joinRes.Code, joinRes.Body.String())
	}

	if left, found, err := svc.store.End(ctx, invite.CallSessionID, "bob"); err != nil || !found || left.Status != "answered" {
		t.Fatalf("bob leave found=%v err=%v invite=%+v", found, err, left)
	}
	rejoinReq := httptest.NewRequest(http.MethodPost, "/api/pwa-call/token", strings.NewReader(joinBody))
	rejoinReq.Header.Set("X-JClaw-Username", "bob")
	rejoinRes := httptest.NewRecorder()
	handler.ServeHTTP(rejoinRes, rejoinReq)
	if rejoinRes.Code != http.StatusOK || !strings.Contains(rejoinRes.Body.String(), `"ok":true`) {
		t.Fatalf("rejoin token status=%d body=%s", rejoinRes.Code, rejoinRes.Body.String())
	}
}

func TestIncomingDeclineOnlyFansOutWhenCallTerminates(t *testing.T) {
	var eventsMu sync.Mutex
	events := []map[string]any{}
	activity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/internal/desktop-events" {
			t.Fatalf("activity path=%s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer event-token" {
			t.Fatalf("missing activity token")
		}
		var event map[string]any
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Fatalf("decode activity payload: %v", err)
		}
		eventsMu.Lock()
		events = append(events, event)
		eventsMu.Unlock()
		recipients := stringSliceFromAny(event["recipients"])
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"kind":       "call-declined",
			"recipients": recipients,
			"delivered":  0,
			"per_user":   map[string]int{},
		})
	}))
	defer activity.Close()
	svc, err := New(Config{
		LiveKitAPIKey:      "lk-key",
		LiveKitAPISecret:   "lk-secret",
		LiveKitSignalURL:   "wss://livekit.example",
		LiveKitTokenTTL:    3600,
		EventsURL:          activity.URL,
		InternalEventToken: "event-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	req := httptest.NewRequest(http.MethodPost, "/api/pwa-call/token", strings.NewReader(`{
		"channel_id":"channel1",
		"is_initiator":true,
		"peer_usernames":["bob","carol"]
	}`))
	req.Header.Set("X-JClaw-Username", "alice")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	body := res.Body.String()
	if res.Code != http.StatusOK || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("token status=%d body=%s", res.Code, body)
	}
	start := strings.Index(body, `"call_session_id":"`)
	if start < 0 {
		t.Fatalf("missing call_session_id body=%s", body)
	}
	start += len(`"call_session_id":"`)
	end := strings.Index(body[start:], `"`)
	callSessionID := body[start : start+end]

	bobReq := httptest.NewRequest(http.MethodPost, "/api/incoming-call/dismiss", strings.NewReader(`{"call_session_id":"`+callSessionID+`"}`))
	bobReq.Header.Set("X-JClaw-Username", "bob")
	bobRes := httptest.NewRecorder()
	handler.ServeHTTP(bobRes, bobReq)
	if bobRes.Code != http.StatusOK || !strings.Contains(bobRes.Body.String(), `"call_status":"ringing"`) || !strings.Contains(bobRes.Body.String(), `"notified":[]`) {
		t.Fatalf("bob decline status=%d body=%s", bobRes.Code, bobRes.Body.String())
	}

	eventsOfKind := func(kinds ...string) []map[string]any {
		eventsMu.Lock()
		defer eventsMu.Unlock()
		out := []map[string]any{}
		for _, e := range events {
			if payload, ok := e["payload"].(map[string]any); ok && slices.Contains(kinds, stringFromAny(payload["kind"])) {
				out = append(out, e)
			}
		}
		return out
	}
	terminalEvents := func() []map[string]any { return eventsOfKind("call-declined", "call-ended") }
	if got := terminalEvents(); len(got) != 0 {
		t.Fatalf("first decline should not fan out terminal event, got %#v", got)
	}

	carolReq := httptest.NewRequest(http.MethodPost, "/api/incoming-call/dismiss", strings.NewReader(`{"call_session_id":"`+callSessionID+`"}`))
	carolReq.Header.Set("X-JClaw-Username", "carol")
	carolRes := httptest.NewRecorder()
	handler.ServeHTTP(carolRes, carolReq)
	if carolRes.Code != http.StatusOK || !strings.Contains(carolRes.Body.String(), `"call_status":"declined"`) {
		t.Fatalf("carol decline status=%d body=%s", carolRes.Code, carolRes.Body.String())
	}
	terminal := terminalEvents()
	if len(terminal) != 1 {
		t.Fatalf("terminal decline should fan out once, got %#v", terminal)
	}
	recipients := stringSliceFromAny(terminal[0]["recipients"])
	if !slices.Equal(recipients, []string{"alice", "bob", "carol"}) {
		t.Fatalf("terminal recipients = %#v, want the complete channel audience", recipients)
	}
	payload, ok := terminal[0]["payload"].(map[string]any)
	if !ok || payload["kind"] != "call-declined" || payload["actor"] != "carol" || payload["call_session_id"] != callSessionID {
		t.Fatalf("terminal payload = %#v", terminal[0]["payload"])
	}

	deadline := time.Now().Add(5 * time.Second)
	cancels := eventsOfKind("call-cancel")
	for len(cancels) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
		cancels = eventsOfKind("call-cancel")
	}
	if len(cancels) != 1 {
		t.Fatalf("call-cancel should be dispatched once after termination, got %#v", cancels)
	}
	if got := stringSliceFromAny(cancels[0]["recipients"]); !slices.Equal(got, []string{"bob", "carol"}) {
		t.Fatalf("call-cancel recipients = %#v, want callees only", got)
	}
	if got := terminalEvents(); len(got) != 1 {
		t.Fatalf("terminal decline should still fan out exactly once, got %#v", got)
	}
}

func TestIncomingAnswerKeepsOtherParticipantsPending(t *testing.T) {
	events := make(chan map[string]any, 4)
	activity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/internal/desktop-events" {
			t.Fatalf("activity path=%s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer event-token" {
			t.Fatalf("missing activity token")
		}
		var event map[string]any
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Fatalf("decode activity payload: %v", err)
		}
		select {
		case events <- event:
		default:
		}
		recipients := stringSliceFromAny(event["recipients"])
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"kind":       stringFromAny(event["kind"]),
			"recipients": recipients,
			"delivered":  len(recipients),
			"per_user":   map[string]int{},
		})
	}))
	defer activity.Close()
	svc, err := New(Config{
		LiveKitAPIKey:      "lk-key",
		LiveKitAPISecret:   "lk-secret",
		LiveKitSignalURL:   "wss://livekit.example",
		LiveKitTokenTTL:    3600,
		EventsURL:          activity.URL,
		InternalEventToken: "event-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	req := httptest.NewRequest(http.MethodPost, "/api/pwa-call/token", strings.NewReader(`{
		"channel_id":"channel1",
		"is_initiator":true,
		"peer_usernames":["bob","carol"]
	}`))
	req.Header.Set("X-JClaw-Username", "alice")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	body := res.Body.String()
	if res.Code != http.StatusOK || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("token status=%d body=%s", res.Code, body)
	}
	start := strings.Index(body, `"call_session_id":"`)
	if start < 0 {
		t.Fatalf("missing call_session_id body=%s", body)
	}
	start += len(`"call_session_id":"`)
	end := strings.Index(body[start:], `"`)
	callSessionID := body[start : start+end]

	answerReq := httptest.NewRequest(http.MethodPost, "/api/incoming-call/answer", strings.NewReader(`{"call_session_id":"`+callSessionID+`"}`))
	answerReq.Header.Set("X-JClaw-Username", "bob")
	answerRes := httptest.NewRecorder()
	handler.ServeHTTP(answerRes, answerReq)
	if answerRes.Code != http.StatusOK || !strings.Contains(answerRes.Body.String(), `"ok":true`) {
		t.Fatalf("answer status=%d body=%s", answerRes.Code, answerRes.Body.String())
	}

	carolPendingReq := httptest.NewRequest(http.MethodGet, "/api/incoming-call/me", nil)
	carolPendingReq.Header.Set("X-JClaw-Username", "carol")
	carolPendingRes := httptest.NewRecorder()
	handler.ServeHTTP(carolPendingRes, carolPendingReq)
	if carolPendingRes.Code != http.StatusOK || !strings.Contains(carolPendingRes.Body.String(), callSessionID) {
		t.Fatalf("carol pending status=%d body=%s call=%s", carolPendingRes.Code, carolPendingRes.Body.String(), callSessionID)
	}

	bobPendingReq := httptest.NewRequest(http.MethodGet, "/api/incoming-call/me", nil)
	bobPendingReq.Header.Set("X-JClaw-Username", "bob")
	bobPendingRes := httptest.NewRecorder()
	handler.ServeHTTP(bobPendingRes, bobPendingReq)
	if bobPendingRes.Code != http.StatusOK || strings.Contains(bobPendingRes.Body.String(), callSessionID) {
		t.Fatalf("bob pending status=%d body=%s call=%s", bobPendingRes.Code, bobPendingRes.Body.String(), callSessionID)
	}

	deadline := time.After(2 * time.Second)
	for {
		select {
		case event := <-events:
			payload, _ := event["payload"].(map[string]any)
			if payload["kind"] != "call-cancel" {
				continue
			}
			recipients := stringSliceFromAny(event["recipients"])
			if !slices.Equal(recipients, []string{"bob"}) {
				t.Fatalf("call-cancel recipients = %#v, want bob only; event=%#v", recipients, event)
			}
			return
		case <-deadline:
			t.Fatal("timed out waiting for call-cancel event")
		}
	}
}

func TestPwaCallTokenCreatesIncomingCallInGo(t *testing.T) {
	activity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/internal/desktop-events" {
			t.Fatalf("activity path=%s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer event-token" {
			t.Fatalf("missing activity token")
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"kind":       "call-answered",
			"recipients": []string{"bob", "alice"},
			"delivered":  0,
			"per_user":   map[string]int{"bob": 0, "alice": 0},
		})
	}))
	defer activity.Close()
	svc, err := New(Config{
		LiveKitAPIKey:      "lk-key",
		LiveKitAPISecret:   "lk-secret",
		LiveKitSignalURL:   "wss://livekit.example",
		LiveKitTokenTTL:    3600,
		EventsURL:          activity.URL,
		InternalEventToken: "event-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	req := httptest.NewRequest(http.MethodPost, "/api/pwa-call/token", strings.NewReader(`{
		"channel_id":"channel1",
		"is_initiator":true,
		"peer_usernames":["bob"]
	}`))
	req.Header.Set("X-JClaw-Username", "alice")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	body := res.Body.String()
	if res.Code != http.StatusOK || !strings.Contains(body, `"ok":true`) || !strings.Contains(body, `"token"`) || !strings.Contains(body, `"recording_summary_enabled":true`) || !strings.Contains(body, `"realtime_transcription_enabled":true`) || !strings.Contains(body, `"call_invite_post_id":"`) {
		t.Fatalf("token status=%d body=%s", res.Code, res.Body.String())
	}
	start := strings.Index(body, `"call_session_id":"`)
	if start < 0 {
		t.Fatalf("missing call_session_id body=%s", body)
	}
	start += len(`"call_session_id":"`)
	end := strings.Index(body[start:], `"`)
	callSessionID := body[start : start+end]

	pendingReq := httptest.NewRequest(http.MethodGet, "/api/incoming-call/me", nil)
	pendingReq.Header.Set("X-JClaw-Username", "bob")
	pendingRes := httptest.NewRecorder()
	handler.ServeHTTP(pendingRes, pendingReq)
	if pendingRes.Code != http.StatusOK || !strings.Contains(pendingRes.Body.String(), callSessionID) {
		t.Fatalf("pending status=%d body=%s call=%s", pendingRes.Code, pendingRes.Body.String(), callSessionID)
	}

	answerReq := httptest.NewRequest(http.MethodPost, "/api/incoming-call/answer", strings.NewReader(`{"call_session_id":"`+callSessionID+`"}`))
	answerReq.Header.Set("X-JClaw-Username", "bob")
	answerRes := httptest.NewRecorder()
	handler.ServeHTTP(answerRes, answerReq)
	if answerRes.Code != http.StatusOK || !strings.Contains(answerRes.Body.String(), `"ok":true`) || !strings.Contains(answerRes.Body.String(), `"notified":["bob","alice"]`) {
		t.Fatalf("answer status=%d body=%s", answerRes.Code, answerRes.Body.String())
	}
}

func TestPwaCallTokenInfersParticipantsFromMattermostChannel(t *testing.T) {
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer bot-token" {
			t.Fatalf("authorization = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v4/channels/channel1/members":
			_, _ = w.Write([]byte(`[
				{"user_id":"alice-id"},
				{"user_id":"bob-id"},
				{"user_id":"bot-id"}
			]`))
		case "/api/v4/users/ids":
			_, _ = w.Write([]byte(`[
				{"id":"alice-id","username":"alice"},
				{"id":"bob-id","username":"bob"},
				{"id":"bot-id","username":"jclaw","is_bot":true}
			]`))
		default:
			t.Fatalf("unexpected mattermost path %s", r.URL.Path)
		}
	}))
	defer mm.Close()

	svc, err := New(Config{
		LiveKitAPIKey:       "lk-key",
		LiveKitAPISecret:    "lk-secret",
		LiveKitSignalURL:    "wss://livekit.example",
		LiveKitTokenTTL:     3600,
		MattermostAPIURL:    mm.URL,
		MattermostBotToken:  "bot-token",
		MattermostBotUserID: "bot-id",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	req := httptest.NewRequest(http.MethodPost, "/api/pwa-call/token", strings.NewReader(`{
		"channel_id":"channel1",
		"is_initiator":true
	}`))
	req.Header.Set("X-JClaw-Username", "alice")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	body := res.Body.String()
	if res.Code != http.StatusOK || !strings.Contains(body, `"ok":true`) || !strings.Contains(body, `"bob"`) || strings.Contains(body, `"jclaw"`) {
		t.Fatalf("token status=%d body=%s", res.Code, body)
	}
	start := strings.Index(body, `"call_session_id":"`)
	if start < 0 {
		t.Fatalf("missing call_session_id body=%s", body)
	}
	start += len(`"call_session_id":"`)
	end := strings.Index(body[start:], `"`)
	callSessionID := body[start : start+end]

	pendingReq := httptest.NewRequest(http.MethodGet, "/api/incoming-call/me", nil)
	pendingReq.Header.Set("X-JClaw-Username", "bob")
	pendingRes := httptest.NewRecorder()
	handler.ServeHTTP(pendingRes, pendingReq)
	if pendingRes.Code != http.StatusOK || !strings.Contains(pendingRes.Body.String(), callSessionID) {
		t.Fatalf("pending status=%d body=%s call=%s", pendingRes.Code, pendingRes.Body.String(), callSessionID)
	}
}

func TestPwaCallTokenUsesUserMattermostTokenBeforeBot(t *testing.T) {
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v4/channels/channel1/members":
			if r.Header.Get("Authorization") != "Bearer user-token" {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"您没有对应的权限。"}`))
				return
			}
			_, _ = w.Write([]byte(`[
				{"user_id":"alice-id"},
				{"user_id":"bob-id"}
			]`))
		case "/api/v4/users/ids":
			if r.Header.Get("Authorization") != "Bearer bot-token" {
				t.Fatalf("user lookup authorization = %q", r.Header.Get("Authorization"))
			}
			_, _ = w.Write([]byte(`[
				{"id":"alice-id","username":"alice"},
				{"id":"bob-id","username":"bob"}
			]`))
		default:
			t.Fatalf("unexpected mattermost path %s", r.URL.Path)
		}
	}))
	defer mm.Close()

	svc, err := New(Config{
		LiveKitAPIKey:       "lk-key",
		LiveKitAPISecret:    "lk-secret",
		LiveKitSignalURL:    "wss://livekit.example",
		LiveKitTokenTTL:     3600,
		MattermostAPIURL:    mm.URL,
		MattermostBotToken:  "bot-token",
		MattermostBotUserID: "bot-id",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/pwa-call/token", strings.NewReader(`{
		"channel_id":"channel1",
		"is_initiator":true
	}`))
	req.Header.Set("X-JClaw-Username", "alice")
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	body := res.Body.String()
	if res.Code != http.StatusOK || !strings.Contains(body, `"ok":true`) || !strings.Contains(body, `"bob"`) || strings.Contains(body, "resolve call members") {
		t.Fatalf("token status=%d body=%s", res.Code, body)
	}
}

func TestCallRecordingStreamHandledInGo(t *testing.T) {
	binDir := t.TempDir()
	ffmpegPath := filepath.Join(binDir, "ffmpeg")
	if err := os.WriteFile(ffmpegPath, []byte("#!/bin/sh\nlast=\"\"\nfor arg in \"$@\"; do last=\"$arg\"; done\ncp \"$3\" \"$last\"\n"), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("mp3-body"))
	}))
	defer source.Close()
	fileService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/files/fil_rec/presign-download" {
			t.Fatalf("file-service path=%s", r.URL.Path)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"file":     map[string]any{"file_id": "fil_rec", "mime_type": "audio/ogg"},
			"download": map[string]any{"url": source.URL + "/recording.ogg"},
		})
	}))
	defer fileService.Close()
	svc, err := New(Config{
		CallsBridgeToken: "unit-token",
		FileServiceURL:   fileService.URL,
		FileServiceToken: "file-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	if _, err := svc.store.UpsertHistory(context.Background(), CallHistorySession{
		ID:              "call-1",
		ChannelID:       "channel-1",
		Status:          "completed",
		RecordingFileID: "fil_rec",
	}); err != nil {
		t.Fatalf("upsert history: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/calls/call-1/recording/stream", nil)
	req.Header.Set("X-Calls-Bridge-Token", "unit-token")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK || res.Header().Get("Content-Type") != "audio/mpeg" || res.Body.String() != "mp3-body" {
		t.Fatalf("stream status=%d content-type=%s body=%q", res.Code, res.Header().Get("Content-Type"), res.Body.String())
	}
}

func TestPwaParticipantJoinedAutoStartsRecording(t *testing.T) {
	seen := []string{}
	roomHumans := 1
	recordingDir := t.TempDir()
	stateFile := t.TempDir() + "/recordings.json"
	livekit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path)
		switch r.URL.Path {
		case "/twirp/livekit.RoomService/CreateRoom":
			writeJSON(w, http.StatusOK, map[string]any{})
		case "/twirp/livekit.RoomService/ListParticipants":
			participants := make([]map[string]any, 0, roomHumans)
			for i := 0; i < roomHumans; i++ {
				participants = append(participants, map[string]any{"identity": fmt.Sprintf("human-%d", i), "kind": "STANDARD"})
			}
			writeJSON(w, http.StatusOK, map[string]any{"participants": participants})
		case "/twirp/livekit.Egress/StartRoomCompositeEgress":
			writeJSON(w, http.StatusOK, map[string]any{"egressId": "egress-auto"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer livekit.Close()

	svc, err := New(Config{
		CallsBridgeToken:        "unit-token",
		LiveKitAPIURL:           livekit.URL,
		LiveKitAPIKey:           "lk-key",
		LiveKitAPISecret:        "lk-secret",
		LiveKitSignalURL:        "wss://livekit.example",
		CallsRecordingStateFile: stateFile,
		LiveKitRecordingsDir:    recordingDir,
		LiveKitContainerRecDir:  "/recordings",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	if _, err := svc.ensurePwaRecordingRegistered(context.Background(), map[string]any{
		"roomName":      "jclaw-channel-auto",
		"channelId":     "channel-auto",
		"callSessionId": "call-auto",
		"rootPostId":    "call-auto",
	}, callBridgeAuth{Mode: "session", Username: "alice"}); err != nil {
		t.Fatalf("register room: %v", err)
	}

	soloReq := httptest.NewRequest(http.MethodPost, "/api/livekit/webhook", strings.NewReader(`{
		"event":"participant_joined",
		"room":{"name":"jclaw-channel-auto","numParticipants":1},
		"participant":{"identity":"alice"}
	}`))
	soloReq.Header.Set("Content-Type", "application/json")
	soloRes := httptest.NewRecorder()
	handler.ServeHTTP(soloRes, signLiveKitWebhookRequest(t, svc, soloReq))
	if soloRes.Code != http.StatusOK {
		t.Fatalf("solo webhook status=%d body=%s", soloRes.Code, soloRes.Body.String())
	}
	if strings.Contains(strings.Join(seen, ","), "StartRoomCompositeEgress") {
		t.Fatalf("egress should not start with 1 participant; seen=%v", seen)
	}

	roomHumans = 2
	joinReq := httptest.NewRequest(http.MethodPost, "/api/livekit/webhook", strings.NewReader(`{
		"event":"participant_joined",
		"room":{"name":"jclaw-channel-auto","numParticipants":2},
		"participant":{"identity":"bob"}
	}`))
	joinReq.Header.Set("Content-Type", "application/json")
	joinRes := httptest.NewRecorder()
	handler.ServeHTTP(joinRes, signLiveKitWebhookRequest(t, svc, joinReq))
	if joinRes.Code != http.StatusOK || !strings.Contains(joinRes.Body.String(), `"recordingEgressId":"egress-auto"`) {
		t.Fatalf("join webhook status=%d body=%s", joinRes.Code, joinRes.Body.String())
	}
	if !strings.Contains(strings.Join(seen, ","), "/twirp/livekit.Egress/StartRoomCompositeEgress") {
		t.Fatalf("egress start not attempted; seen=%v", seen)
	}

	before := len(seen)
	repeatReq := httptest.NewRequest(http.MethodPost, "/api/livekit/webhook", strings.NewReader(`{
		"event":"participant_joined",
		"room":{"name":"jclaw-channel-auto","numParticipants":3},
		"participant":{"identity":"carol"}
	}`))
	repeatReq.Header.Set("Content-Type", "application/json")
	repeatRes := httptest.NewRecorder()
	handler.ServeHTTP(repeatRes, signLiveKitWebhookRequest(t, svc, repeatReq))
	if repeatRes.Code != http.StatusOK {
		t.Fatalf("repeat webhook status=%d body=%s", repeatRes.Code, repeatRes.Body.String())
	}
	for _, path := range seen[before:] {
		if path == "/twirp/livekit.Egress/StartRoomCompositeEgress" {
			t.Fatalf("egress restarted on repeat join; seen=%v", seen)
		}
	}
}

func TestConcurrentPwaRecordingStartsCreateOneEgress(t *testing.T) {
	var mu sync.Mutex
	startCalls := 0
	livekit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/twirp/livekit.RoomService/CreateRoom":
			writeJSON(w, http.StatusOK, map[string]any{})
		case "/twirp/livekit.RoomService/ListParticipants":
			writeJSON(w, http.StatusOK, map[string]any{"participants": []map[string]any{
				{"identity": "alice", "kind": "STANDARD"},
				{"identity": "bob", "kind": "STANDARD"},
			}})
		case "/twirp/livekit.Egress/StartRoomCompositeEgress":
			mu.Lock()
			startCalls++
			mu.Unlock()
			time.Sleep(25 * time.Millisecond)
			writeJSON(w, http.StatusOK, map[string]any{"egressId": "egress-single"})
		case "/twirp/livekit.Egress/ListEgress":
			writeJSON(w, http.StatusOK, map[string]any{"items": []map[string]any{{
				"egressId": "egress-single", "status": "EGRESS_ACTIVE", "roomName": "room-concurrent",
			}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer livekit.Close()

	svc := &Service{config: Config{
		LiveKitAPIURL: livekit.URL, LiveKitAPIKey: "key", LiveKitAPISecret: "secret",
		CallsRecordingStateFile:  filepath.Join(t.TempDir(), "recordings.json"),
		RecordingMinParticipants: 2,
	}}
	body := map[string]any{"roomName": "room-concurrent", "channelId": "channel", "callSessionId": "call"}
	const callers = 8
	results := make(chan error, callers)
	for i := 0; i < callers; i++ {
		go func() {
			_, err := svc.startPwaCallRecording(context.Background(), body, callBridgeAuth{Mode: "auto", Username: "alice"})
			results <- err
		}()
	}
	for i := 0; i < callers; i++ {
		if err := <-results; err != nil {
			t.Fatalf("concurrent start: %v", err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if startCalls != 1 {
		t.Fatalf("StartRoomCompositeEgress calls = %d, want 1", startCalls)
	}
}

func TestPwaRecordingHandledInGo(t *testing.T) {
	seen := []string{}
	var egressPayload map[string]any
	egressComplete := false

	roomHumans := 2
	recordingDir := t.TempDir()
	stateFile := t.TempDir() + "/recordings.json"
	livekit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path)
		if r.Header.Get("Authorization") == "" {
			t.Fatalf("missing LiveKit admin authorization")
		}
		switch r.URL.Path {
		case "/twirp/livekit.RoomService/CreateRoom":
			writeJSON(w, http.StatusOK, map[string]any{})
		case "/twirp/livekit.RoomService/ListParticipants":
			participants := make([]map[string]any, 0, roomHumans)
			for i := 0; i < roomHumans; i++ {
				participants = append(participants, map[string]any{"identity": "human", "kind": "STANDARD"})
			}
			writeJSON(w, http.StatusOK, map[string]any{"participants": participants})
		case "/twirp/livekit.Egress/StartRoomCompositeEgress":
			if err := json.NewDecoder(r.Body).Decode(&egressPayload); err != nil {
				t.Fatalf("decode egress payload: %v", err)
			}
			writeJSON(w, http.StatusOK, map[string]any{"egressId": "egress-1"})
		case "/twirp/livekit.Egress/StopEgress":
			egressComplete = true
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		case "/twirp/livekit.Egress/ListEgress":
			status := "EGRESS_ACTIVE"
			if egressComplete {
				status = "EGRESS_COMPLETE"
			}
			writeJSON(w, http.StatusOK, map[string]any{"items": []map[string]any{{
				"egressId": "egress-1",
				"status":   status,
				"roomName": "jclaw-channel1",
				"file": map[string]any{
					"filepath": "/recordings/jclaw-channel1-final.mp4",
				},
			}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer livekit.Close()

	svc, err := New(Config{
		CallsBridgeToken:             "unit-token",
		LiveKitAPIURL:                livekit.URL,
		LiveKitAPIKey:                "lk-key",
		LiveKitAPISecret:             "lk-secret",
		LiveKitSignalURL:             "wss://livekit.example",
		CallsRecordingStateFile:      stateFile,
		LiveKitRecordingsDir:         recordingDir,
		LiveKitContainerRecDir:       "/recordings",
		LiveKitEgressTemplateBaseURL: "http://127.0.0.1:7980/",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	startReq := httptest.NewRequest(http.MethodPost, "/api/livekit/pwa-call-recording/start", strings.NewReader(`{
		"roomName":"jclaw-channel1",
		"channelId":"channel1",
		"callSessionId":"call-1",
		"title":"PWA call channel1"
	}`))
	startReq.Header.Set("Content-Type", "application/json")
	startReq.Header.Set("X-Calls-Bridge-Token", "unit-token")
	startRes := httptest.NewRecorder()
	handler.ServeHTTP(startRes, startReq)
	if startRes.Code != http.StatusOK || !strings.Contains(startRes.Body.String(), `"recordingEgressId":"egress-1"`) {
		t.Fatalf("start status=%d body=%s", startRes.Code, startRes.Body.String())
	}

	statusReq := httptest.NewRequest(http.MethodGet, "/api/pwa-call/recording/status?room=jclaw-channel1&call_session_id=call-1", nil)
	statusReq.Header.Set("X-JClaw-Username", "alice")
	statusRes := httptest.NewRecorder()
	handler.ServeHTTP(statusRes, statusReq)
	if statusRes.Code != http.StatusOK || !strings.Contains(statusRes.Body.String(), `"state":"recording"`) || !strings.Contains(statusRes.Body.String(), `"call_session_id":"call-1"`) {
		t.Fatalf("status status=%d body=%s", statusRes.Code, statusRes.Body.String())
	}

	roomHumans = 1
	leftReq := httptest.NewRequest(http.MethodPost, "/api/livekit/webhook", strings.NewReader(`{
		"event":"participant_left",
		"room":{"name":"jclaw-channel1"},
		"participant":{"identity":"bob-device","name":"bob"}
	}`))
	leftRes := httptest.NewRecorder()
	handler.ServeHTTP(leftRes, signLiveKitWebhookRequest(t, svc, leftReq))
	if leftRes.Code != http.StatusOK || egressComplete {
		t.Fatalf("participant_left with one human must keep recording: status=%d egressComplete=%v body=%s", leftRes.Code, egressComplete, leftRes.Body.String())
	}
	transientStopReq := httptest.NewRequest(http.MethodPost, "/api/livekit/pwa-call-recording/stop", strings.NewReader(`{"roomName":"jclaw-channel1"}`))
	transientStopReq.Header.Set("Content-Type", "application/json")
	transientStopReq.Header.Set("X-Calls-Bridge-Token", "unit-token")
	transientStopRes := httptest.NewRecorder()
	handler.ServeHTTP(transientStopRes, transientStopReq)
	if transientStopRes.Code != http.StatusOK || !strings.Contains(transientStopRes.Body.String(), `"status":"recording"`) || egressComplete {
		t.Fatalf("one remaining participant must keep recording: status=%d egressComplete=%v body=%s", transientStopRes.Code, egressComplete, transientStopRes.Body.String())
	}

	roomHumans = 0
	stopReq := httptest.NewRequest(http.MethodPost, "/api/livekit/pwa-call-recording/stop", strings.NewReader(`{"roomName":"jclaw-channel1"}`))
	stopReq.Header.Set("Content-Type", "application/json")
	stopReq.Header.Set("X-Calls-Bridge-Token", "unit-token")
	stopRes := httptest.NewRecorder()
	handler.ServeHTTP(stopRes, stopReq)
	if stopRes.Code != http.StatusOK || !strings.Contains(stopRes.Body.String(), `"status":"stopping_not_enough_participants"`) {
		t.Fatalf("stop status=%d body=%s", stopRes.Code, stopRes.Body.String())
	}

	reconcileReq := httptest.NewRequest(http.MethodGet, "/api/pwa-call/recording/status?room=jclaw-channel1&call_session_id=call-1", nil)
	reconcileReq.Header.Set("X-JClaw-Username", "alice")
	reconcileRes := httptest.NewRecorder()
	handler.ServeHTTP(reconcileRes, reconcileReq)
	if reconcileRes.Code != http.StatusOK || !strings.Contains(reconcileRes.Body.String(), `"state":"completed"`) || !strings.Contains(reconcileRes.Body.String(), `"recordingUrl":"/api/livekit/recording-file/`) {
		t.Fatalf("reconcile status=%d body=%s", reconcileRes.Code, reconcileRes.Body.String())
	}

	webhookReq := httptest.NewRequest(http.MethodPost, "/api/livekit/webhook", strings.NewReader(`{
		"event":"egress_ended",
		"egressInfo":{
			"roomName":"jclaw-channel1",
			"file":{"filepath":"/recordings/jclaw-channel1-final.mp4"}
		}
	}`))
	webhookReq.Header.Set("Content-Type", "application/json")
	webhookRes := httptest.NewRecorder()
	handler.ServeHTTP(webhookRes, signLiveKitWebhookRequest(t, svc, webhookReq))
	if webhookRes.Code != http.StatusOK || !strings.Contains(webhookRes.Body.String(), `"recordingUrl":"/api/livekit/recording-file/`) {
		t.Fatalf("webhook status=%d body=%s", webhookRes.Code, webhookRes.Body.String())
	}

	joined := strings.Join(seen, ",")
	if !strings.Contains(joined, "/twirp/livekit.RoomService/CreateRoom") ||
		!strings.Contains(joined, "/twirp/livekit.Egress/StartRoomCompositeEgress") ||
		!strings.Contains(joined, "/twirp/livekit.Egress/StopEgress") {
		t.Fatalf("livekit calls = %v", seen)
	}
	if egressPayload["customBaseUrl"] != "http://127.0.0.1:7980" {
		t.Fatalf("egress customBaseUrl = %#v", egressPayload["customBaseUrl"])
	}
}

func TestRoomFinishedWebhookEndsActiveCallWithoutSummarySignal(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryCallStore()
	invite, err := store.Create(ctx, CallInvite{
		CallSessionID: "call-room-webhook", Room: "room-webhook", ChannelID: "channel-webhook",
		Caller: "alice", Participants: []string{"bob"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.Mark(ctx, invite.CallSessionID, "bob", "joined"); err != nil || !found {
		t.Fatalf("answer found=%v err=%v", found, err)
	}
	svc := &Service{
		store:  store,
		config: Config{CallsRecordingStateFile: filepath.Join(t.TempDir(), "recordings.json")},
	}
	if _, err := svc.upsertRecordingSession(RecordingSession{
		SessionID: "pwa-room-webhook", Mode: "pwa-call", Status: "recording",
		RoomName: invite.Room, CallSessionID: invite.CallSessionID, ChannelID: invite.ChannelID,
		RecordingEgressID: "egress-room-webhook", CreatedAt: nowISO(),
	}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/livekit/webhook", strings.NewReader(`{
		"event":"room_finished",
		"room":{"name":"room-webhook"}
	}`))
	res := httptest.NewRecorder()
	svc.handleLiveKitWebhook(res, signLiveKitWebhookRequest(t, svc, req))
	if res.Code != http.StatusOK {
		t.Fatalf("room_finished status=%d body=%s", res.Code, res.Body.String())
	}
	history, found, err := store.GetHistory(ctx, invite.CallSessionID)
	if err != nil || !found || history.Status != "ended" || history.EndedAt == "" {
		t.Fatalf("history found=%v err=%v value=%+v", found, err, history)
	}
	recording, found, err := svc.findRecordingByRoom(invite.Room)
	if err != nil || !found || recording.Status != "stopping" || recording.RecordingStopRequestedAt == "" {
		t.Fatalf("recording found=%v err=%v value=%+v", found, err, recording)
	}
}

func validProductionCallRuntimeConfig(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	recordingsDir := filepath.Join(dir, "recordings")
	if err := os.MkdirAll(recordingsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	vaultKeyFile := filepath.Join(dir, "vault.key")
	if err := os.WriteFile(vaultKeyFile, []byte("12345678901234567890123456789012"), 0o600); err != nil {
		t.Fatal(err)
	}
	return Config{
		Environment:              "production",
		SessionSecret:            "session-secret",
		CallsBridgeToken:         "bridge-token",
		DatabaseURL:              "postgres://jclaw:jclaw@127.0.0.1:5432/jclaw?sslmode=disable",
		LiveKitAPIURL:            "http://127.0.0.1:7880",
		LiveKitAPIKey:            "lk-key",
		LiveKitAPISecret:         "lk-secret",
		LiveKitSignalURL:         "wss://livekit.example",
		LiveKitRecordingsDir:     recordingsDir,
		LiveKitContainerRecDir:   "/recordings",
		CallsRecordingStateFile:  filepath.Join(stateDir, "call-recordings.json"),
		ASRBaseURL:               "http://127.0.0.1:8000/v1",
		ASRModel:                 "whisper-1",
		PublicBaseURL:            "https://jclaw.example",
		FileServiceURL:           "http://127.0.0.1:3462",
		FileServiceToken:         "file-token",
		FileServiceActor:         "gateway",
		WorkerURL:                "http://127.0.0.1:3461",
		EventsURL:                "http://127.0.0.1:3464",
		InternalEventToken:       "internal-token",
		PushDispatchToken:        "push-token",
		MattermostAPIURL:         "http://127.0.0.1:8065",
		MattermostBotToken:       "mattermost-token",
		MattermostBotUserID:      "bot-user-id",
		VaultKeyFile:             vaultKeyFile,
		RecordingMinParticipants: 2,
		LiveKitTokenTTL:          6 * time.Hour,
	}
}
