package worker

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
	_ "modernc.org/sqlite"
)

func TestManifest(t *testing.T) {
	svc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	m := svc.Manifest()
	if m.ID != "jclaw-worker" {
		t.Fatalf("manifest ID = %q, want jclaw-worker", m.ID)
	}
	if len(m.Menus) == 0 {
		t.Fatal("manifest menus are empty")
	}
	if m.API.AgentActions != "/openapi.json" || m.API.AgentActionsRevision == "" {
		t.Fatalf("manifest agent contract = %+v", m.API)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest Validate() returned error: %v", err)
	}
}

func TestCompatStatus(t *testing.T) {
	svc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/worker/compat", nil)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "go-worker-owned") {
		t.Fatalf("body = %q, want go-worker-owned", res.Body.String())
	}
}

func TestProductionRuntimeConfigValidation(t *testing.T) {
	cfg := validProductionWorkerRuntimeConfig(t)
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
			name:       "missing task action secret",
			mutate:     func(c *Config) { c.TaskActionSecret = "" },
			wantReason: "task_action_secret_required",
		},
		{
			name:       "missing push dispatch token",
			mutate:     func(c *Config) { c.PushDispatchToken = "" },
			wantReason: "push_dispatch_token_required",
		},
		{
			name:       "missing mattermost API URL",
			mutate:     func(c *Config) { c.MattermostAPIURL = "" },
			wantReason: "mattermost_api_url_required",
		},
		{
			name:       "missing mattermost bot token",
			mutate:     func(c *Config) { c.MattermostBotToken = "" },
			wantReason: "mattermost_bot_token_required",
		},
		{
			name:       "invalid resource URL",
			mutate:     func(c *Config) { c.ResourceURL = "://bad-url" },
			wantReason: "resource_url_invalid",
		},
		{
			name:       "missing VAPID config",
			mutate:     func(c *Config) { c.VAPIDKeysFile = "" },
			wantReason: "vapid_keys_file_required",
		},
		{
			name:       "missing APNS key path",
			mutate:     func(c *Config) { c.APNSKeyPath = "" },
			wantReason: "apns_key_path_required",
		},
		{
			name: "invalid APNS key",
			mutate: func(c *Config) {
				path := filepath.Join(t.TempDir(), "apns.p8")
				if err := os.WriteFile(path, []byte("not-a-key"), 0o600); err != nil {
					t.Fatal(err)
				}
				c.APNSKeyPath = path
			},
			wantReason: "apns_key_invalid",
		},
		{
			name: "invalid voice quiet hours",
			mutate: func(c *Config) {
				c.TaskVoiceEnabled = true
				c.VoiceQuietStart = "bad"
				c.VoiceQuietEnd = "10:00"
			},
			wantReason: "voice_quiet_hours_invalid",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validProductionWorkerRuntimeConfig(t)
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

func TestConfigFromEnvVoiceDispatchTokenUsesCanonicalInternalEventToken(t *testing.T) {
	t.Setenv("JCLAW_VOICE_DISPATCH_TOKEN", "")
	t.Setenv("JCLAW_INTERNAL_EVENT_TOKEN", "event-token")
	t.Setenv("JCLAW_INTERNAL_TOKEN", "legacy-internal-token")
	t.Setenv("JCLAW_TASK_ACTION_SECRET", "task-token")

	if got := ConfigFromEnv().VoiceDispatchToken; got != "event-token" {
		t.Fatalf("VoiceDispatchToken = %q, want canonical internal event token", got)
	}

	t.Setenv("JCLAW_VOICE_DISPATCH_TOKEN", "voice-token")
	if got := ConfigFromEnv().VoiceDispatchToken; got != "voice-token" {
		t.Fatalf("VoiceDispatchToken = %q, want explicit voice token", got)
	}
}

func TestConfigFromEnvVoiceDispatchTokenUsesCallAcceptedFallbacks(t *testing.T) {
	keys := []string{
		"JCLAW_VOICE_DISPATCH_TOKEN",
		"JCLAW_INTERNAL_EVENT_TOKEN",
		"JCLAW_CALLS_BRIDGE_SHARED_TOKEN",
		"CALLS_BRIDGE_SHARED_TOKEN",
		"JCLAW_PUSH_DISPATCH_TOKEN",
		"JCLAW_CALL_PUSH_DISPATCH_TOKEN",
		"CHAT_TOKEN",
		"JCLAW_INTERNAL_TOKEN",
		"JCLAW_TASK_ACTION_SECRET",
	}
	for _, selected := range []string{
		"JCLAW_CALLS_BRIDGE_SHARED_TOKEN",
		"CALLS_BRIDGE_SHARED_TOKEN",
		"JCLAW_PUSH_DISPATCH_TOKEN",
		"JCLAW_CALL_PUSH_DISPATCH_TOKEN",
		"CHAT_TOKEN",
	} {
		t.Run(selected, func(t *testing.T) {
			for _, key := range keys {
				t.Setenv(key, "")
			}
			t.Setenv(selected, "call-token")

			if got := ConfigFromEnv().VoiceDispatchToken; got != "call-token" {
				t.Fatalf("VoiceDispatchToken = %q, want Call-accepted token from %s", got, selected)
			}
		})
	}
}

func TestConfigFromEnvDefaultsToDevelopmentRuntime(t *testing.T) {
	for _, key := range []string{
		"JCLAW_ENV",
		"APP_ENV",
		"ENVIRONMENT",
		"JCLAW_DATABASE_URL",
		"DATABASE_URL",
		"JCLAW_WORKER_SESSION_SECRET",
		"JCLAW_AUTH_SESSION_SECRET",
		"DASHBOARD_SESSION_SECRET",
		"JCLAW_TASK_ACTION_SECRET",
		"JCLAW_BOT_TOKEN",
		"MATTERMOST_BOT_TOKEN",
		"CHAT_TOKEN",
		"JCLAW_PUSH_DISPATCH_TOKEN",
		"JCLAW_WORKER_MATTERMOST_API_URL",
		"JCLAW_MM_API_URL",
		"JCLAW_CHAT_MATTERMOST_API_URL",
		"JCLAW_WORKER_MATTERMOST_BOT_TOKEN",
		"MM_TOKEN",
		"JCLAW_WORKER_VAPID_PUBLIC",
		"JCLAW_VAPID_PUBLIC",
		"JCLAW_WORKER_VAPID_PRIVATE",
		"JCLAW_VAPID_PRIVATE",
		"JCLAW_WORKER_VAPID_KEYS_FILE",
		"JCLAW_VAPID_KEYS_FILE",
		"APNS_KEY_PATH",
		"JCLAW_APNS_KEY_PATH",
		"APNS_KEY_ID",
		"JCLAW_APNS_KEY_ID",
		"APNS_TEAM_ID",
		"JCLAW_APNS_TEAM_ID",
		"APNS_VOIP_TOPIC",
		"JCLAW_APNS_VOIP_TOPIC",
		"JCLAW_FCM_SERVICE_ACCOUNT_JSON",
		"FCM_SERVICE_ACCOUNT_JSON",
		"JCLAW_FCM_SERVICE_ACCOUNT_JSON_PATH",
		"JCLAW_FCM_SERVICE_ACCOUNT_PATH",
		"FCM_SERVICE_ACCOUNT_JSON_PATH",
		"JCLAW_FCM_PROJECT_ID",
		"FCM_PROJECT_ID",
		"GOOGLE_CLOUD_PROJECT",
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
		"JCLAW_WORKER_SESSION_SECRET",
		"JCLAW_AUTH_SESSION_SECRET",
		"DASHBOARD_SESSION_SECRET",
		"JCLAW_TASK_ACTION_SECRET",
		"JCLAW_BOT_TOKEN",
		"MATTERMOST_BOT_TOKEN",
		"CHAT_TOKEN",
		"JCLAW_PUSH_DISPATCH_TOKEN",
		"JCLAW_WORKER_MATTERMOST_API_URL",
		"JCLAW_MM_API_URL",
		"JCLAW_CHAT_MATTERMOST_API_URL",
		"JCLAW_WORKER_MATTERMOST_BOT_TOKEN",
		"MM_TOKEN",
		"JCLAW_WORKER_VAPID_PUBLIC",
		"JCLAW_VAPID_PUBLIC",
		"JCLAW_WORKER_VAPID_PRIVATE",
		"JCLAW_VAPID_PRIVATE",
		"JCLAW_WORKER_VAPID_KEYS_FILE",
		"JCLAW_VAPID_KEYS_FILE",
		"APNS_KEY_PATH",
		"JCLAW_APNS_KEY_PATH",
		"APNS_KEY_ID",
		"JCLAW_APNS_KEY_ID",
		"APNS_TEAM_ID",
		"JCLAW_APNS_TEAM_ID",
		"APNS_VOIP_TOPIC",
		"JCLAW_APNS_VOIP_TOPIC",
		"JCLAW_FCM_SERVICE_ACCOUNT_JSON",
		"FCM_SERVICE_ACCOUNT_JSON",
		"JCLAW_FCM_SERVICE_ACCOUNT_JSON_PATH",
		"JCLAW_FCM_SERVICE_ACCOUNT_PATH",
		"FCM_SERVICE_ACCOUNT_JSON_PATH",
		"JCLAW_FCM_PROJECT_ID",
		"FCM_PROJECT_ID",
		"GOOGLE_CLOUD_PROJECT",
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
		"vapid_keys_file_required",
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
		!strings.Contains(err.Error(), "vapid_keys_file_required") {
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
		":3461":             "http://127.0.0.1:3461/readyz",
		"0.0.0.0:3461":      "http://127.0.0.1:3461/readyz",
		"127.0.0.1:3461":    "http://127.0.0.1:3461/readyz",
		"http://test:3461/": "http://test:3461/readyz",
	}
	for input, want := range cases {
		if got := ReadyURLFromAddr(input); got != want {
			t.Fatalf("ReadyURLFromAddr(%q) = %q, want %q", input, got, want)
		}
	}
}

func validProductionWorkerRuntimeConfig(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	vapidPath := filepath.Join(dir, ".vapid-keys.json")
	if err := os.WriteFile(vapidPath, []byte("{\"publicKey\":\"public\",\"privateKey\":\"private\"}"), 0o600); err != nil {
		t.Fatal(err)
	}
	apnsPath := filepath.Join(dir, "apns.p8")
	if err := os.WriteFile(apnsPath, testECDSAPrivateKeyPEM(t), 0o600); err != nil {
		t.Fatal(err)
	}
	fcmPath := filepath.Join(dir, "fcm.json")
	fcmBody := "{\"project_id\":\"jclaw-test\",\"client_email\":\"fcm@example.iam.gserviceaccount.com\",\"private_key\":\"-----BEGIN PRIVATE KEY-----\\nkey\\n-----END PRIVATE KEY-----\\n\"}"
	if err := os.WriteFile(fcmPath, []byte(fcmBody), 0o600); err != nil {
		t.Fatal(err)
	}
	return Config{
		Environment:        "production",
		SessionSecret:      "session-secret",
		DatabaseURL:        "postgres://jclaw:test@localhost:5432/jclaw",
		TaskActionSecret:   "task-action-secret",
		PushDispatchToken:  "push-dispatch-token",
		MattermostAPIURL:   "http://127.0.0.1:8065",
		MattermostBotToken: "mattermost-bot-token",
		ResourceURL:        "http://127.0.0.1:3462",
		PeopleURL:          "http://127.0.0.1:3465",
		VAPIDKeysFile:      vapidPath,
		APNSKeyPath:        apnsPath,
		APNSKeyID:          "apns-key-id",
		APNSTeamID:         "apns-team-id",
		APNSVoIPTopic:      "com.example.jclaw.voip",
		FCMServiceJSONPath: fcmPath,
	}
}

func testECDSAPrivateKeyPEM(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
}

func TestPushRegisterAPNsHandledInGo(t *testing.T) {
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(t.TempDir(), "push-devices.json"),
		TasksFile:       filepath.Join(t.TempDir(), "tasks.json"),
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/push/register-apns", strings.NewReader(`{
		"device_token":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"platform":"ios",
		"aps_environment":"development"
	}`))
	req.Header.Set("X-JClaw-Username", "alice")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"provider":"apns"`) || !strings.Contains(res.Body.String(), `"aps_environment":"development"`) {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestPushRegisterFCMHandledInGo(t *testing.T) {
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(t.TempDir(), "push-devices.json"),
		TasksFile:       filepath.Join(t.TempDir(), "tasks.json"),
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/push/register", strings.NewReader(`{
		"device_token":"fcm-token-that-is-long-enough-for-android",
		"platform":"android",
		"firebase_project_id":"jclaw-test"
	}`))
	req.Header.Set("X-JClaw-Username", "bob")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"provider":"fcm"`) || strings.Contains(res.Body.String(), "push-api") {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestFCMIncomingCallUsesDataOnlyMessage(t *testing.T) {
	message := fcmMessage("fcm-token", PushPayload{
		Title:      "张灿坤",
		Body:       "张灿坤 邀请你语音通话",
		Kind:       "incoming-call",
		Tag:        "incoming-call-call-1",
		CollapseID: "incoming-call-call-1",
		Data: map[string]any{
			"call_session_id": "call-1",
			"caller":          "zck-zr",
		},
	})
	outer := message["message"].(map[string]any)

	if outer["notification"] != nil {
		t.Fatalf("incoming-call must be data-only (no top-level notification): %#v", message)
	}
	android := outer["android"].(map[string]any)
	if android["priority"] != "HIGH" || android["ttl"] != "90s" || android["collapse_key"] != "incoming-call-call-1" {
		t.Fatalf("android config = %#v", android)
	}
	if android["notification"] != nil {
		t.Fatalf("incoming-call must be data-only (no android.notification): %#v", android)
	}
	data := outer["data"].(map[string]string)
	if data["kind"] != "incoming-call" || data["call_session_id"] != "call-1" {
		t.Fatalf("data = %#v", data)
	}

	if data["title"] != "张灿坤" || strings.TrimSpace(data["body"]) == "" {
		t.Fatalf("incoming-call data must carry title/body: %#v", data)
	}
}

func TestFCMCallCancelUsesDataOnlyMessage(t *testing.T) {
	message := fcmMessage("fcm-token", PushPayload{
		Kind:       "call-cancel",
		Tag:        "incoming-call-call-1",
		CollapseID: "incoming-call-call-1",
		Silent:     true,
		Data: map[string]any{
			"call_session_id": "call-1",
			"reason":          "answered-elsewhere",
		},
	})
	outer := message["message"].(map[string]any)
	if outer["notification"] != nil {
		t.Fatalf("call-cancel must be data-only (no top-level notification): %#v", message)
	}
	android := outer["android"].(map[string]any)
	if android["priority"] != "HIGH" || android["ttl"] != "30s" || android["collapse_key"] != "incoming-call-call-1" {
		t.Fatalf("android config = %#v", android)
	}
	if android["notification"] != nil {
		t.Fatalf("call-cancel must not render android.notification: %#v", android)
	}
	data := outer["data"].(map[string]string)
	if data["kind"] != "call-cancel" || data["call_session_id"] != "call-1" || data["silent"] != "true" {
		t.Fatalf("data = %#v", data)
	}
}

func TestFCMAlertKeepsNotification(t *testing.T) {
	message := fcmMessage("fcm-token", PushPayload{
		Title: "提醒", Body: "你有一条新提醒", Kind: "alert",
	})
	outer := message["message"].(map[string]any)
	if outer["notification"] == nil {
		t.Fatalf("alert push must keep top-level notification: %#v", message)
	}
	android := outer["android"].(map[string]any)
	if android["notification"] == nil {
		t.Fatalf("alert push must keep android.notification: %#v", android)
	}
}

func TestPushRegisterVoIPHandledInGo(t *testing.T) {
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(t.TempDir(), "push-devices.json"),
		TasksFile:       filepath.Join(t.TempDir(), "tasks.json"),
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/push/register-voip", strings.NewReader(`{
		"device_token":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		"device_id":"ios-device-1",
		"aps_environment":"development"
	}`))
	req.Header.Set("X-JClaw-Username", "alice")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"provider":"apns-voip"`) || !strings.Contains(res.Body.String(), `"aps_environment":"development"`) {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestIncomingCallDispatchPrefersVoIPOverSameDeviceAPNs(t *testing.T) {
	svc, err := New(Config{
		PushDevicesFile:   filepath.Join(t.TempDir(), "push-devices.json"),
		TasksFile:         filepath.Join(t.TempDir(), "tasks.json"),
		PushDispatchToken: "unit-dispatch",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	registers := []struct {
		path string
		body string
	}{
		{
			path: "/api/push/register-apns",
			body: `{"device_token":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","platform":"ios","device_id":"ios-device-1","aps_environment":"development"}`,
		},
		{
			path: "/api/push/register-voip",
			body: `{"device_token":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","device_id":"ios-device-1","aps_environment":"development"}`,
		},
	}
	for _, item := range registers {
		req := httptest.NewRequest(http.MethodPost, item.path, strings.NewReader(item.body))
		req.Header.Set("X-JClaw-Username", "alice")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", item.path, res.Code, res.Body.String())
		}
	}
	dispatchReq := httptest.NewRequest(http.MethodPost, "/api/push/dispatch", strings.NewReader(`{
		"recipients":["alice"],
		"kind":"incoming-call",
		"title":"Alice",
		"body":"Alice 邀请你语音通话",
		"data":{"call_session_id":"call-1"}
	}`))
	dispatchReq.Header.Set("X-JClaw-Service-Token", "unit-dispatch")
	dispatchRes := httptest.NewRecorder()
	handler.ServeHTTP(dispatchRes, dispatchReq)
	body := dispatchRes.Body.String()
	if dispatchRes.Code != http.StatusOK || !strings.Contains(body, `"provider":"apns-voip"`) || strings.Contains(body, `"provider":"apns"`) {
		t.Fatalf("dispatch status=%d body=%s", dispatchRes.Code, body)
	}
}

func TestWebPushDispatchHandledInGo(t *testing.T) {
	pushHits := 0
	pushGateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pushHits++
		if r.Method != http.MethodPost {
			t.Fatalf("method=%s, want POST", r.Method)
		}
		if r.Header.Get("Content-Encoding") != "aes128gcm" {
			t.Fatalf("content-encoding=%q", r.Header.Get("Content-Encoding"))
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "vapid t=") {
			t.Fatalf("authorization=%q", r.Header.Get("Authorization"))
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer pushGateway.Close()

	browserKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate browser key: %v", err)
	}
	authSecret := make([]byte, 16)
	if _, err := rand.Read(authSecret); err != nil {
		t.Fatalf("auth secret: %v", err)
	}
	dir := t.TempDir()
	svc, err := New(Config{
		PushDevicesFile:   filepath.Join(dir, "push-devices.json"),
		TasksFile:         filepath.Join(dir, "tasks.json"),
		PushDispatchToken: "unit-dispatch",
		VAPIDKeysFile:     filepath.Join(dir, ".vapid-keys.json"),
		VAPIDSubject:      "mailto:test@jclaw.local",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	configRes := httptest.NewRecorder()
	handler.ServeHTTP(configRes, httptest.NewRequest(http.MethodGet, "/api/push/config", nil))
	if configRes.Code != http.StatusOK || !strings.Contains(configRes.Body.String(), `"publicKey":"`) {
		t.Fatalf("config status=%d body=%s", configRes.Code, configRes.Body.String())
	}
	subscribeReq := httptest.NewRequest(http.MethodPost, "/api/push/subscribe", strings.NewReader(jsonBody(map[string]any{
		"endpoint": pushGateway.URL + "/subscription/1",
		"keys": map[string]any{
			"p256dh": base64.RawURLEncoding.EncodeToString(browserKey.PublicKey().Bytes()),
			"auth":   base64.RawURLEncoding.EncodeToString(authSecret),
		},
	})))
	subscribeReq.Header.Set("X-JClaw-Username", "alice")
	subscribeRes := httptest.NewRecorder()
	handler.ServeHTTP(subscribeRes, subscribeReq)
	if subscribeRes.Code != http.StatusOK || !strings.Contains(subscribeRes.Body.String(), `"ok":true`) {
		t.Fatalf("subscribe status=%d body=%s", subscribeRes.Code, subscribeRes.Body.String())
	}
	dispatchReq := httptest.NewRequest(http.MethodPost, "/api/push/dispatch", strings.NewReader(`{"recipients":["alice"],"title":"T","body":"B","kind":"test"}`))
	dispatchReq.Header.Set("X-JClaw-Service-Token", "unit-dispatch")
	dispatchRes := httptest.NewRecorder()
	handler.ServeHTTP(dispatchRes, dispatchReq)
	if dispatchRes.Code != http.StatusOK || !strings.Contains(dispatchRes.Body.String(), `"delivered":1`) || pushHits != 1 {
		t.Fatalf("dispatch status=%d hits=%d body=%s", dispatchRes.Code, pushHits, dispatchRes.Body.String())
	}
}

func TestWebPushInvalidSubscriptionIsRemoved(t *testing.T) {
	pushHits := 0
	pushGateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pushHits++
		w.WriteHeader(http.StatusGone)
	}))
	defer pushGateway.Close()

	browserKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate browser key: %v", err)
	}
	authSecret := make([]byte, 16)
	if _, err := rand.Read(authSecret); err != nil {
		t.Fatalf("auth secret: %v", err)
	}
	dir := t.TempDir()
	svc, err := New(Config{
		PushDevicesFile:   filepath.Join(dir, "push-devices.json"),
		TasksFile:         filepath.Join(dir, "tasks.json"),
		PushDispatchToken: "unit-dispatch",
		VAPIDKeysFile:     filepath.Join(dir, ".vapid-keys.json"),
		VAPIDSubject:      "mailto:test@jclaw.local",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	subscribeReq := httptest.NewRequest(http.MethodPost, "/api/push/subscribe", strings.NewReader(jsonBody(map[string]any{
		"endpoint": pushGateway.URL + "/subscription/gone",
		"keys": map[string]any{
			"p256dh": base64.RawURLEncoding.EncodeToString(browserKey.PublicKey().Bytes()),
			"auth":   base64.RawURLEncoding.EncodeToString(authSecret),
		},
	})))
	subscribeReq.Header.Set("X-JClaw-Username", "alice")
	subscribeRes := httptest.NewRecorder()
	handler.ServeHTTP(subscribeRes, subscribeReq)
	if subscribeRes.Code != http.StatusOK {
		t.Fatalf("subscribe status=%d body=%s", subscribeRes.Code, subscribeRes.Body.String())
	}

	dispatchReq := httptest.NewRequest(http.MethodPost, "/api/push/dispatch", strings.NewReader(`{"recipients":["alice"],"title":"T","body":"B","kind":"test"}`))
	dispatchReq.Header.Set("X-JClaw-Service-Token", "unit-dispatch")
	dispatchRes := httptest.NewRecorder()
	handler.ServeHTTP(dispatchRes, dispatchReq)
	body := dispatchRes.Body.String()
	if dispatchRes.Code != http.StatusOK || !strings.Contains(body, `"invalidated":true`) || pushHits != 1 {
		t.Fatalf("dispatch status=%d hits=%d body=%s", dispatchRes.Code, pushHits, body)
	}

	dispatchAgainReq := httptest.NewRequest(http.MethodPost, "/api/push/dispatch", strings.NewReader(`{"recipients":["alice"],"title":"T","body":"B","kind":"test"}`))
	dispatchAgainReq.Header.Set("X-JClaw-Service-Token", "unit-dispatch")
	dispatchAgainRes := httptest.NewRecorder()
	handler.ServeHTTP(dispatchAgainRes, dispatchAgainReq)
	if dispatchAgainRes.Code != http.StatusOK || pushHits != 1 || !strings.Contains(dispatchAgainRes.Body.String(), "no registered push token") {
		t.Fatalf("dispatch again status=%d hits=%d body=%s", dispatchAgainRes.Code, pushHits, dispatchAgainRes.Body.String())
	}
}

func TestWebPushSubscriptionHandledInGo(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(dir, "push-devices.json"),
		TasksFile:       filepath.Join(dir, "tasks.json"),
		VAPIDPublicKey:  "test-public-key",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	configRes := httptest.NewRecorder()
	handler.ServeHTTP(configRes, httptest.NewRequest(http.MethodGet, "/api/push/config", nil))
	if configRes.Code != http.StatusOK || !strings.Contains(configRes.Body.String(), `"publicKey":"test-public-key"`) {
		t.Fatalf("config status=%d body=%s", configRes.Code, configRes.Body.String())
	}

	subscribeReq := httptest.NewRequest(http.MethodPost, "/api/push/subscribe", strings.NewReader(`{
		"endpoint":"https://push.example.test/subscription/1",
		"keys":{"p256dh":"p256dh-key","auth":"auth-key"}
	}`))
	subscribeReq.Header.Set("X-JClaw-Username", "alice")
	subscribeRes := httptest.NewRecorder()
	handler.ServeHTTP(subscribeRes, subscribeReq)
	if subscribeRes.Code != http.StatusOK || !strings.Contains(subscribeRes.Body.String(), `"ok":true`) || !strings.Contains(subscribeRes.Body.String(), `"created_at"`) || strings.Contains(subscribeRes.Body.String(), "push-api") {
		t.Fatalf("subscribe status=%d body=%s", subscribeRes.Code, subscribeRes.Body.String())
	}

	unsubscribeReq := httptest.NewRequest(http.MethodPost, "/api/push/unsubscribe", strings.NewReader(`{
		"endpoint":"https://push.example.test/subscription/1"
	}`))
	unsubscribeReq.Header.Set("X-JClaw-Username", "alice")
	unsubscribeRes := httptest.NewRecorder()
	handler.ServeHTTP(unsubscribeRes, unsubscribeReq)
	if unsubscribeRes.Code != http.StatusOK || !strings.Contains(unsubscribeRes.Body.String(), `"ok":true`) || !strings.Contains(unsubscribeRes.Body.String(), `"removed":true`) {
		t.Fatalf("unsubscribe status=%d body=%s", unsubscribeRes.Code, unsubscribeRes.Body.String())
	}
}

func TestPushLogReturnsHistoryStatsAndFilters(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		PushDevicesFile:   filepath.Join(dir, "push-devices.json"),
		PushHistoryFile:   filepath.Join(dir, "push-history.jsonl"),
		TasksFile:         filepath.Join(dir, "tasks.json"),
		PushDispatchToken: "unit-dispatch",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	registerReq := httptest.NewRequest(http.MethodPost, "/api/push/register", strings.NewReader(`{"device_token":"fcm-token-that-is-long-enough-for-android","platform":"android"}`))
	registerReq.Header.Set("X-JClaw-Username", "bob")
	registerRes := httptest.NewRecorder()
	handler.ServeHTTP(registerRes, registerReq)
	if registerRes.Code != http.StatusOK {
		t.Fatalf("register status=%d body=%s", registerRes.Code, registerRes.Body.String())
	}
	dispatchReq := httptest.NewRequest(http.MethodPost, "/api/push/dispatch", strings.NewReader(`{"recipients":["bob"],"title":"Ping","body":"Hello","kind":"test"}`))
	dispatchReq.Header.Set("X-JClaw-Service-Token", "unit-dispatch")
	dispatchRes := httptest.NewRecorder()
	handler.ServeHTTP(dispatchRes, dispatchReq)
	if dispatchRes.Code != http.StatusOK {
		t.Fatalf("dispatch status=%d body=%s", dispatchRes.Code, dispatchRes.Body.String())
	}

	logReq := httptest.NewRequest(http.MethodGet, "/api/push/log?limit=10", nil)
	logReq.Header.Set("X-JClaw-Username", "admin")
	logReq.Header.Set("X-JClaw-Roles", "system_admin")
	logRes := httptest.NewRecorder()
	handler.ServeHTTP(logRes, logReq)
	body := logRes.Body.String()
	if logRes.Code != http.StatusOK ||
		!strings.Contains(body, `"entries"`) ||
		!strings.Contains(body, `"event":"dispatch"`) ||
		!strings.Contains(body, `"active_subscriptions":1`) ||
		!strings.Contains(body, `"active_users":1`) ||
		!strings.Contains(body, `"filters"`) {
		t.Fatalf("push log status=%d body=%s", logRes.Code, body)
	}
}

func TestMobileBundleManifestHandledInGo(t *testing.T) {
	dir := t.TempDir()
	bundlesFile := filepath.Join(dir, "m-bundles.json")
	svc, err := New(Config{
		PushDevicesFile:   filepath.Join(dir, "push-devices.json"),
		TasksFile:         filepath.Join(dir, "tasks.json"),
		MobileBundlesFile: bundlesFile,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/m-bundles/manifest", nil))
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"ota_enabled":false`) || !strings.Contains(res.Body.String(), `"channel":"production"`) {
		t.Fatalf("default manifest status=%d body=%s", res.Code, res.Body.String())
	}
	if err := os.WriteFile(bundlesFile, []byte(`{"latest_version":"1.2.3","channel":"staging","bundle_url":"https://cdn.example.com/1.2.3.zip","min_native_version":"1.0.0","sha256":"abc","note":"ready"}`), 0o600); err != nil {
		t.Fatalf("write bundles: %v", err)
	}
	enabledRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(enabledRes, httptest.NewRequest(http.MethodGet, "/api/m-bundles/manifest", nil))
	if enabledRes.Code != http.StatusOK ||
		!strings.Contains(enabledRes.Body.String(), `"ota_enabled":true`) ||
		!strings.Contains(enabledRes.Body.String(), `"latest_version":"1.2.3"`) ||
		!strings.Contains(enabledRes.Body.String(), `"channel":"staging"`) ||
		!strings.Contains(enabledRes.Body.String(), `"sha256":"abc"`) {
		t.Fatalf("enabled manifest status=%d body=%s", enabledRes.Code, enabledRes.Body.String())
	}
}

func TestDailyPlannerRunValidatesLegacyContract(t *testing.T) {
	dir := t.TempDir()
	harnessData := filepath.Join(dir, "data")
	if err := os.MkdirAll(harnessData, 0o700); err != nil {
		t.Fatalf("mkdir harness data: %v", err)
	}
	if err := os.WriteFile(filepath.Join(harnessData, "employees.json"), []byte(`{
		"alice":{"display_name":"Alice","active":true},
		"bob":{"display_name":"Bob","active":false},
		"botty":{"display_name":"Bot","active":true,"role":"bot"}
	}`), 0o600); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	legacyTasksFile := filepath.Join(dir, "tasks.jsonl")
	if err := os.WriteFile(legacyTasksFile, []byte(`{"id":"task-1","message":"Today task","status":"open","assignees":["alice"],"due_at":"2026-06-10T09:00:00Z"}`+"\n"), 0o600); err != nil {
		t.Fatalf("write tasks: %v", err)
	}
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(dir, "push-devices.json"),
		TasksFile:       filepath.Join(dir, "tasks.json"),
		LegacyTasksFile: legacyTasksFile,
		HarnessDir:      dir,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	emptyRes := httptest.NewRecorder()
	handler.ServeHTTP(emptyRes, httptest.NewRequest(http.MethodPost, "/api/admin/daily-planner/run", strings.NewReader(`{}`)))
	if emptyRes.Code != http.StatusOK || !strings.Contains(emptyRes.Body.String(), "username required, or pass all=true") {
		t.Fatalf("empty status=%d body=%s", emptyRes.Code, emptyRes.Body.String())
	}
	badNowRes := httptest.NewRecorder()
	handler.ServeHTTP(badNowRes, httptest.NewRequest(http.MethodPost, "/api/admin/daily-planner/run", strings.NewReader(`{"now":"bad-date"}`)))
	if badNowRes.Code != http.StatusOK || !strings.Contains(badNowRes.Body.String(), "invalid now") {
		t.Fatalf("bad now status=%d body=%s", badNowRes.Code, badNowRes.Body.String())
	}
	allReq := httptest.NewRequest(http.MethodPost, "/api/admin/daily-planner/run", strings.NewReader(`{"all":true,"summary_only":true,"now":"2026-06-10T00:00:00Z"}`))
	allRes := httptest.NewRecorder()
	handler.ServeHTTP(allRes, allReq)
	body := allRes.Body.String()
	if allRes.Code != http.StatusOK ||
		!strings.Contains(body, `"summary_only":true`) ||
		!strings.Contains(body, `"usernames":["alice"]`) ||
		!strings.Contains(body, `"task-1"`) {
		t.Fatalf("all run status=%d body=%s", allRes.Code, body)
	}
}

func TestMyDailyPlanReturnsLegacyPlannerStatusFields(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	legacyTasksFile := filepath.Join(dir, "tasks.jsonl")
	rows := strings.Join([]string{
		`{"id":"ms-1","message":"Milestone","status":"open","is_milestone":true,"assignees":["alice"],"start_at":"` + now.Add(-time.Hour).Format(time.RFC3339) + `","end_at":"` + now.Add(time.Hour).Format(time.RFC3339) + `"}`,
		`{"id":"task-overdue","message":"Overdue task","status":"open","assignees":["alice"],"due_at":"` + now.Add(-time.Hour).Format(time.RFC3339) + `"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(legacyTasksFile, []byte(rows), 0o600); err != nil {
		t.Fatalf("write tasks: %v", err)
	}
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(dir, "push-devices.json"),
		TasksFile:       filepath.Join(dir, "tasks.json"),
		LegacyTasksFile: legacyTasksFile,
		SessionSecret:   "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/me/daily-plan", nil)
	addWorkerWebSession(t, req, "alice", "")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	body := res.Body.String()
	if res.Code != http.StatusOK ||
		!strings.Contains(body, `"eligible_milestones"`) ||
		!strings.Contains(body, `"blocked_milestones"`) ||
		!strings.Contains(body, `"already_planned_milestones"`) ||
		!strings.Contains(body, `"schedulable_tasks"`) ||
		!strings.Contains(body, `"overdue_tasks_count":1`) ||
		!strings.Contains(body, `"planner_status":"pending"`) ||
		!strings.Contains(body, `"skip_reason":""`) {
		t.Fatalf("daily plan status=%d body=%s", res.Code, body)
	}
}

func TestTasksHandledInGo(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(dir, "push-devices.json"),
		TasksFile:       filepath.Join(dir, "tasks.json"),
		SessionSecret:   "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	createReq := httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{"id":"task-1","title":"Follow up","assignee":"alice","priority":"high"}`))
	addWorkerWebSession(t, createReq, "manager", "manager")
	createRes := httptest.NewRecorder()
	handler.ServeHTTP(createRes, createReq)
	if createRes.Code != http.StatusCreated || !strings.Contains(createRes.Body.String(), `"task-1"`) {
		t.Fatalf("create status=%d body=%s", createRes.Code, createRes.Body.String())
	}
	doneRes := httptest.NewRecorder()
	doneReq := httptest.NewRequest(http.MethodPost, "/api/tasks/task-1/done", nil)
	addWorkerWebSession(t, doneReq, "alice", "")
	handler.ServeHTTP(doneRes, doneReq)
	if doneRes.Code != http.StatusOK || !strings.Contains(doneRes.Body.String(), `"status":"done"`) {
		t.Fatalf("done status=%d body=%s", doneRes.Code, doneRes.Body.String())
	}
	listRes := httptest.NewRecorder()
	listReq := httptest.NewRequest(http.MethodGet, "/api/tasks?status=done", nil)
	addWorkerWebSession(t, listReq, "alice", "")
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK || !strings.Contains(listRes.Body.String(), `"count":1`) {
		t.Fatalf("list status=%d body=%s", listRes.Code, listRes.Body.String())
	}
}

func TestTaskRepeatRuleCreatePatchAndCancelSyncRecurringTemplate(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		TasksFile:     filepath.Join(dir, "tasks.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	createReq := httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{"id":"task-repeat-1","title":"Repeat task","details":"daily follow-up","assignees":["alice"],"repeat_rule":"daily"}`))
	addWorkerWebSession(t, createReq, "manager", "manager")
	createRes := httptest.NewRecorder()
	handler.ServeHTTP(createRes, createReq)
	if createRes.Code != http.StatusCreated || !strings.Contains(createRes.Body.String(), `"deduped":false`) {
		t.Fatalf("create status=%d body=%s", createRes.Code, createRes.Body.String())
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	addWorkerWebSession(t, listReq, "manager", "manager")
	listRes := httptest.NewRecorder()
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK || !strings.Contains(listRes.Body.String(), `"repeat_rule":"daily"`) {
		t.Fatalf("list status=%d body=%s", listRes.Code, listRes.Body.String())
	}

	recurringReq := httptest.NewRequest(http.MethodGet, "/api/tasks/recurring", nil)
	addWorkerWebSession(t, recurringReq, "manager", "manager")
	recurringRes := httptest.NewRecorder()
	handler.ServeHTTP(recurringRes, recurringReq)
	if recurringRes.Code != http.StatusOK || !strings.Contains(recurringRes.Body.String(), `"recurrence":"daily"`) || !strings.Contains(recurringRes.Body.String(), `"id":"task-repeat-1"`) {
		t.Fatalf("recurring create status=%d body=%s", recurringRes.Code, recurringRes.Body.String())
	}

	patchReq := httptest.NewRequest(http.MethodPut, "/api/tasks/task-repeat-1/patch", strings.NewReader(`{"assignees":["bob"],"repeat_rule":"weekdays","note":"update repeat"}`))
	addWorkerWebSession(t, patchReq, "manager", "manager")
	patchRes := httptest.NewRecorder()
	handler.ServeHTTP(patchRes, patchReq)
	if patchRes.Code != http.StatusOK || !strings.Contains(patchRes.Body.String(), `"ok":true`) || !strings.Contains(patchRes.Body.String(), `"repeat_rule":"weekdays"`) {
		t.Fatalf("patch status=%d body=%s", patchRes.Code, patchRes.Body.String())
	}

	recurringPatchedReq := httptest.NewRequest(http.MethodGet, "/api/tasks/recurring", nil)
	addWorkerWebSession(t, recurringPatchedReq, "manager", "manager")
	recurringPatchedRes := httptest.NewRecorder()
	handler.ServeHTTP(recurringPatchedRes, recurringPatchedReq)
	if recurringPatchedRes.Code != http.StatusOK || !strings.Contains(recurringPatchedRes.Body.String(), `"recurrence":"weekdays"`) || !strings.Contains(recurringPatchedRes.Body.String(), `"assignees":["bob"]`) {
		t.Fatalf("recurring patched status=%d body=%s", recurringPatchedRes.Code, recurringPatchedRes.Body.String())
	}

	cancelReq := httptest.NewRequest(http.MethodPut, "/api/tasks/task-repeat-1/patch", strings.NewReader(`{"status":"cancelled","repeat_rule":null,"note":"cancel repeat"}`))
	addWorkerWebSession(t, cancelReq, "manager", "manager")
	cancelRes := httptest.NewRecorder()
	handler.ServeHTTP(cancelRes, cancelReq)
	if cancelRes.Code != http.StatusOK || !strings.Contains(cancelRes.Body.String(), `"status":"cancelled"`) {
		t.Fatalf("cancel status=%d body=%s", cancelRes.Code, cancelRes.Body.String())
	}

	recurringCancelledReq := httptest.NewRequest(http.MethodGet, "/api/tasks/recurring", nil)
	addWorkerWebSession(t, recurringCancelledReq, "manager", "manager")
	recurringCancelledRes := httptest.NewRecorder()
	handler.ServeHTTP(recurringCancelledRes, recurringCancelledReq)
	if recurringCancelledRes.Code != http.StatusOK || strings.Contains(recurringCancelledRes.Body.String(), `"id":"task-repeat-1"`) {
		t.Fatalf("recurring cancelled status=%d body=%s", recurringCancelledRes.Code, recurringCancelledRes.Body.String())
	}
}

func TestTaskWorkflowCompatibilityRoutesReturnJSON(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		TasksFile:          filepath.Join(dir, "tasks.json"),
		LegacyTasksFile:    filepath.Join(dir, "tasks.jsonl"),
		TaskAttachmentsDir: filepath.Join(dir, "task-attachments"),
		SessionSecret:      "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	probes := []struct {
		method       string
		path         string
		body         string
		wantStatus   int
		wantFragment string
	}{
		{http.MethodPost, "/api/tasks/__missing__/receive", `{}`, http.StatusOK, `"action must be accept or reschedule"`},
		{http.MethodPost, "/api/tasks/__missing__/start", `{}`, http.StatusOK, `"task not found"`},
		{http.MethodPost, "/api/tasks/__missing__/progress", `{}`, http.StatusOK, `"state must be delayed, blocked, or normal"`},
		{http.MethodPost, "/api/tasks/__missing__/upload-attachment", `hello`, http.StatusOK, `"task not found"`},
		{http.MethodGet, "/api/tasks/__missing__/attachments/__file__", ``, http.StatusNotFound, `"not found"`},
	}
	for _, probe := range probes {
		req := httptest.NewRequest(probe.method, probe.path, strings.NewReader(probe.body))
		addWorkerWebSession(t, req, "manager", "system_admin")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != probe.wantStatus || !strings.Contains(res.Body.String(), probe.wantFragment) || strings.Contains(res.Body.String(), "404 page not found") {
			t.Fatalf("%s %s status=%d body=%s, want status=%d fragment=%s", probe.method, probe.path, res.Code, res.Body.String(), probe.wantStatus, probe.wantFragment)
		}
	}
}

func TestTaskWorkflowRoutesHandleRealTaskActions(t *testing.T) {
	dir := t.TempDir()
	legacyTasksFile := filepath.Join(dir, "tasks.jsonl")
	commentsFile := filepath.Join(dir, "task-comments.jsonl")
	if err := os.WriteFile(legacyTasksFile, []byte(`{"id":"task-1","message":"Follow up","status":"open","assignees":["alice"],"created_by":"manager","created_at":"2026-06-05T01:00:00Z"}`+"\n"), 0o600); err != nil {
		t.Fatalf("write tasks jsonl: %v", err)
	}
	svc, err := New(Config{
		TasksFile:          filepath.Join(dir, "tasks.json"),
		LegacyTasksFile:    legacyTasksFile,
		TaskCommentsFile:   commentsFile,
		TaskAttachmentsDir: filepath.Join(dir, "task-attachments"),
		SessionSecret:      "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	acceptReq := httptest.NewRequest(http.MethodPost, "/api/tasks/task-1/receive", strings.NewReader(`{"action":"accept"}`))
	addWorkerWebSession(t, acceptReq, "alice", "")
	acceptRes := httptest.NewRecorder()
	handler.ServeHTTP(acceptRes, acceptReq)
	if acceptRes.Code != http.StatusOK || !strings.Contains(acceptRes.Body.String(), `"mode":"accept"`) {
		t.Fatalf("accept status=%d body=%s", acceptRes.Code, acceptRes.Body.String())
	}

	startReq := httptest.NewRequest(http.MethodPost, "/api/tasks/task-1/start", nil)
	addWorkerWebSession(t, startReq, "alice", "")
	startRes := httptest.NewRecorder()
	handler.ServeHTTP(startRes, startReq)
	if startRes.Code != http.StatusOK || !strings.Contains(startRes.Body.String(), `"started_at"`) {
		t.Fatalf("start status=%d body=%s", startRes.Code, startRes.Body.String())
	}

	progressReq := httptest.NewRequest(http.MethodPost, "/api/tasks/task-1/progress", strings.NewReader(`{"state":"normal"}`))
	addWorkerWebSession(t, progressReq, "alice", "")
	progressRes := httptest.NewRecorder()
	handler.ServeHTTP(progressRes, progressReq)
	if progressRes.Code != http.StatusOK || !strings.Contains(progressRes.Body.String(), `"progress_state":"normal"`) {
		t.Fatalf("progress status=%d body=%s", progressRes.Code, progressRes.Body.String())
	}

	uploadReq := httptest.NewRequest(http.MethodPost, "/api/tasks/task-1/upload-attachment", strings.NewReader("hello task attachment"))
	uploadReq.Header.Set("Content-Type", "text/plain")
	uploadReq.Header.Set("X-File-Name", "hello.txt")
	addWorkerWebSession(t, uploadReq, "alice", "")
	uploadRes := httptest.NewRecorder()
	handler.ServeHTTP(uploadRes, uploadReq)
	if uploadRes.Code != http.StatusOK || !strings.Contains(uploadRes.Body.String(), `"ok":true`) || !strings.Contains(uploadRes.Body.String(), `"url":"/api/tasks/task-1/attachments/`) {
		t.Fatalf("upload status=%d body=%s", uploadRes.Code, uploadRes.Body.String())
	}
	var uploadBody map[string]any
	if err := json.Unmarshal(uploadRes.Body.Bytes(), &uploadBody); err != nil {
		t.Fatalf("decode upload body: %v", err)
	}
	attachmentID := stringFromAny(uploadBody["id"])
	if attachmentID == "" {
		t.Fatalf("upload did not return id: %s", uploadRes.Body.String())
	}

	downloadReq := httptest.NewRequest(http.MethodGet, "/api/tasks/task-1/attachments/"+attachmentID, nil)
	addWorkerWebSession(t, downloadReq, "alice", "")
	downloadRes := httptest.NewRecorder()
	handler.ServeHTTP(downloadRes, downloadReq)
	if downloadRes.Code != http.StatusOK || downloadRes.Body.String() != "hello task attachment" || !strings.Contains(downloadRes.Header().Get("Content-Disposition"), "hello.txt") {
		t.Fatalf("download status=%d disposition=%q body=%q", downloadRes.Code, downloadRes.Header().Get("Content-Disposition"), downloadRes.Body.String())
	}

	rescheduleReq := httptest.NewRequest(http.MethodPost, "/api/tasks/task-1/receive", strings.NewReader(jsonBody(map[string]any{
		"action":      "reschedule",
		"reason":      "客户时间调整需要改期",
		"target_date": "2026-06-10T09:30:00Z",
	})))
	addWorkerWebSession(t, rescheduleReq, "alice", "")
	rescheduleRes := httptest.NewRecorder()
	handler.ServeHTTP(rescheduleRes, rescheduleReq)
	if rescheduleRes.Code != http.StatusOK || !strings.Contains(rescheduleRes.Body.String(), `"mode":"reschedule"`) || !strings.Contains(rescheduleRes.Body.String(), `"applied":true`) {
		t.Fatalf("reschedule status=%d body=%s", rescheduleRes.Code, rescheduleRes.Body.String())
	}

	taskAfterApprove, found, err := svc.findLegacyTask("task-1")
	if err != nil || !found {
		t.Fatalf("find task after reschedule found=%v err=%v", found, err)
	}
	if stringFromAny(taskAfterApprove["due_at"]) != "2026-06-10T09:30:00Z" {
		t.Fatalf("due_at=%#v, want rescheduled deadline", taskAfterApprove["due_at"])
	}
}

func TestWorkerWebDataRoutesRejectAnonymousAndSpoofedHeaders(t *testing.T) {
	dir := t.TempDir()
	legacyTasksFile := filepath.Join(dir, "tasks.jsonl")
	if err := os.WriteFile(legacyTasksFile, []byte(
		`{"id":"task-1","message":"Task","status":"open","assignees":["alice"],"created_at":"2026-06-05T01:00:00Z"}`+"\n"+
			`{"id":"project-1","message":"Project","status":"open","is_project":true,"assignees":["alice"],"created_at":"2026-06-05T02:00:00Z"}`+"\n",
	), 0o600); err != nil {
		t.Fatalf("write legacy tasks: %v", err)
	}
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(dir, "push-devices.json"),
		TasksFile:       filepath.Join(dir, "tasks.json"),
		LegacyTasksFile: legacyTasksFile,
		SessionSecret:   "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	for _, path := range []string{"/api/tasks", "/api/projects?scope=viewer"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("X-JClaw-Username", "alice")
			req.Header.Set("X-JClaw-Roles", "system_admin")
			res := httptest.NewRecorder()
			svc.Routes().ServeHTTP(res, req)
			if res.Code != http.StatusUnauthorized || !strings.Contains(res.Body.String(), "not authenticated") {
				t.Fatalf("status=%d body=%s, want 401 not authenticated", res.Code, res.Body.String())
			}
			if strings.Contains(res.Body.String(), "task-1") || strings.Contains(res.Body.String(), "project-1") {
				t.Fatalf("anonymous response leaked business data: %s", res.Body.String())
			}
		})
	}
}

func TestTaskCreateRequiresAssignRole(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(dir, "push-devices.json"),
		TasksFile:       filepath.Join(dir, "tasks.json"),
		SessionSecret:   "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	body := `{"title":"派给 alice 的任务","assignees":["alice"]}`

	memReq := httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(body))
	addWorkerWebSession(t, memReq, "han", "member")
	memRes := httptest.NewRecorder()
	handler.ServeHTTP(memRes, memReq)
	if memRes.Code != http.StatusForbidden {
		t.Fatalf("member create should be 403, got %d body=%s", memRes.Code, memRes.Body.String())
	}

	mgrReq := httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(body))
	addWorkerWebSession(t, mgrReq, "zhouwen", "manager")
	mgrRes := httptest.NewRecorder()
	handler.ServeHTTP(mgrRes, mgrReq)
	if mgrRes.Code != http.StatusCreated {
		t.Fatalf("manager create should be 201, got %d body=%s", mgrRes.Code, mgrRes.Body.String())
	}

	bossReq := httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{"title":"社长派的任务","assignees":["alice"],"due_at":"2026-09-12T18:00:00+09:00"}`))
	addWorkerWebSession(t, bossReq, "aki", "boss")
	bossRes := httptest.NewRecorder()
	handler.ServeHTTP(bossRes, bossReq)
	if bossRes.Code != http.StatusCreated {
		t.Fatalf("boss create should be 201, got %d body=%s", bossRes.Code, bossRes.Body.String())
	}
	var bossBody struct {
		Task TaskRecord `json:"task"`
	}
	if err := json.Unmarshal(bossRes.Body.Bytes(), &bossBody); err != nil {
		t.Fatal(err)
	}
	if got := stringFromAny(bossBody.Task.Metadata["plan_kind"]); got != "initiative" {
		t.Fatalf("boss assignment plan_kind=%q, want initiative", got)
	}
	if got := stringFromAny(bossBody.Task.Metadata["plan_status"]); got != "approved" {
		t.Fatalf("boss assignment plan_status=%q, want approved", got)
	}
	if got := stringFromAny(bossBody.Task.Metadata["plan_date"]); got != "2026-09-12" {
		t.Fatalf("boss assignment plan_date=%q, want due date", got)
	}
	if got := stringFromAny(bossBody.Task.Metadata["source"]); got != "assigned" {
		t.Fatalf("boss assignment source=%q, want assigned", got)
	}
	if got := stringFromAny(bossBody.Task.Metadata["assignment_origin_source"]); got != "jclaw-worker-go" {
		t.Fatalf("boss assignment origin=%q, want jclaw-worker-go", got)
	}
}

func TestTaskCreateAuthorizationUsesRBACPermissions(t *testing.T) {
	db := newWorkerAuthzTestDB(t)
	mustExecWorkerAuthzTest(t, db, `INSERT INTO users (id, username, status) VALUES ('u-member', 'member1', 'active'), ('u-grant', 'grant1', 'active')`)
	mustExecWorkerAuthzTest(t, db, `INSERT INTO employee_profiles (user_id, active) VALUES ('u-member', true), ('u-grant', true)`)
	mustExecWorkerAuthzTest(t, db, `INSERT INTO roles (id, key) VALUES ('r-member', 'member')`)
	mustExecWorkerAuthzTest(t, db, `INSERT INTO permissions (id, key) VALUES ('p-own', 'tasks.manage.own'), ('p-create', 'tasks.create'), ('p-self', 'tasks.assign.self')`)
	mustExecWorkerAuthzTest(t, db, `INSERT INTO user_roles (user_id, role_id) VALUES ('u-member', 'r-member'), ('u-grant', 'r-member')`)
	mustExecWorkerAuthzTest(t, db, `INSERT INTO role_permissions (role_id, permission_id) VALUES ('r-member', 'p-own')`)
	mustExecWorkerAuthzTest(t, db, `INSERT INTO user_permission_overrides (user_id, permission_id, effect) VALUES ('u-grant', 'p-create', 'grant'), ('u-grant', 'p-self', 'grant')`)

	svc := &Service{config: Config{SessionSecret: "test-secret"}, db: db}
	memberAuthz, err := svc.taskCreateAuthorization(context.Background(), requestauth.Identity{Username: "member1", Roles: "member"}, httptest.NewRequest(http.MethodPost, "/api/tasks", nil))
	if err != nil {
		t.Fatalf("member taskCreateAuthorization returned error: %v", err)
	}
	if memberAuthz.CanCreate || memberAuthz.CanAssignSelf || memberAuthz.CanAssignTeam || memberAuthz.CanAssignAll {
		t.Fatalf("member authz = %#v, want no create/assign permissions", memberAuthz)
	}

	grantAuthz, err := svc.taskCreateAuthorization(context.Background(), requestauth.Identity{Username: "grant1", Roles: "member"}, httptest.NewRequest(http.MethodPost, "/api/tasks", nil))
	if err != nil {
		t.Fatalf("grant taskCreateAuthorization returned error: %v", err)
	}
	if !grantAuthz.CanCreate || !grantAuthz.CanAssignSelf || grantAuthz.CanAssignTeam || grantAuthz.CanAssignAll {
		t.Fatalf("grant authz = %#v, want create+self only", grantAuthz)
	}
	if ok, err := svc.taskCreateTargetsAllowed(context.Background(), grantAuthz, "grant1", []string{"grant1"}); err != nil || !ok {
		t.Fatalf("self target allowed = %v err=%v, want true nil", ok, err)
	}
	if ok, err := svc.taskCreateTargetsAllowed(context.Background(), grantAuthz, "grant1", []string{"member1"}); err != nil || ok {
		t.Fatalf("other target allowed = %v err=%v, want false nil", ok, err)
	}
}

func TestTaskCreateDedupesRecentDuplicate(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(dir, "push-devices.json"),
		TasksFile:       filepath.Join(dir, "tasks.json"),
		SessionSecret:   "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	body := `{"original_text":"@jclaw 给 @alice 核对 9 项资料","ai_summary":"核对资料","assignees":["alice"]}`
	firstReq := httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(body))
	addWorkerWebSession(t, firstReq, "manager", "manager")
	firstRes := httptest.NewRecorder()
	handler.ServeHTTP(firstRes, firstReq)
	if firstRes.Code != http.StatusCreated || !strings.Contains(firstRes.Body.String(), `"deduped":false`) {
		t.Fatalf("first create status=%d body=%s", firstRes.Code, firstRes.Body.String())
	}
	secondReq := httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(body))
	addWorkerWebSession(t, secondReq, "manager", "manager")
	secondRes := httptest.NewRecorder()
	handler.ServeHTTP(secondRes, secondReq)
	if secondRes.Code != http.StatusOK || !strings.Contains(secondRes.Body.String(), `"deduped":true`) {
		t.Fatalf("second create status=%d body=%s", secondRes.Code, secondRes.Body.String())
	}
	listRes := httptest.NewRecorder()
	listReq := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	addWorkerWebSession(t, listReq, "manager", "manager")
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK || !strings.Contains(listRes.Body.String(), `"count":1`) {
		t.Fatalf("list status=%d body=%s", listRes.Code, listRes.Body.String())
	}
}

func TestLegacyTaskSnapshotMergesSQLTasks(t *testing.T) {
	dir := t.TempDir()
	legacyTasksFile := filepath.Join(dir, "tasks.jsonl")
	if err := os.WriteFile(legacyTasksFile, []byte(`{"id":"legacy-1","message":"Legacy task","status":"open","assignees":["alice"],"created_at":"2026-06-05T01:00:00Z"}`+"\n"), 0o600); err != nil {
		t.Fatalf("write legacy tasks: %v", err)
	}
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(dir, "push-devices.json"),
		TasksFile:       filepath.Join(dir, "tasks.json"),
		LegacyTasksFile: legacyTasksFile,
		SessionSecret:   "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	if _, err := svc.tasks.Create(context.Background(), TaskRecord{
		ID:       "go-1",
		Title:    "Go task",
		Status:   "open",
		Assignee: "bob",
		Creator:  "alice",
	}); err != nil {
		t.Fatalf("create go task: %v", err)
	}
	tasks, err := svc.legacyTaskSnapshot()
	if err != nil {
		t.Fatalf("legacyTaskSnapshot: %v", err)
	}
	body := jsonBody(map[string]any{"tasks": tasks})
	if !strings.Contains(body, "legacy-1") || !strings.Contains(body, "go-1") {
		t.Fatalf("merged tasks = %s", body)
	}
}

func TestTaskSnapshotKeepsTasksBeyond500(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(dir, "push-devices.json"),
		TasksFile:       filepath.Join(dir, "tasks.json"),
		LegacyTasksFile: filepath.Join(dir, "missing-legacy.jsonl"),
		SessionSecret:   "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	const total = 600
	for i := 0; i < total; i++ {
		if _, err := svc.tasks.Create(context.Background(), TaskRecord{
			ID:        fmt.Sprintf("task-%03d", i),
			Title:     fmt.Sprintf("Task %d", i),
			Status:    "open",
			Creator:   "manager",
			CreatedAt: base.Add(time.Duration(i) * time.Minute),
		}); err != nil {
			t.Fatalf("create task %d: %v", i, err)
		}
	}
	tasks, err := svc.legacyTaskSnapshot()
	if err != nil {
		t.Fatalf("legacyTaskSnapshot: %v", err)
	}
	if len(tasks) != total {
		t.Fatalf("snapshot dropped tasks (LIMIT regression): got %d want %d", len(tasks), total)
	}

	oldest := false
	for _, tk := range tasks {
		if stringFromAny(tk["id"]) == "task-000" {
			oldest = true
			break
		}
	}
	if !oldest {
		t.Fatalf("oldest task task-000 was dropped by the snapshot limit")
	}
}

func TestTaskRecordAsLegacyPreservesWorkflowMetadata(t *testing.T) {
	now := time.Date(2026, 6, 5, 1, 2, 3, 0, time.UTC)
	task := TaskRecord{
		ID:        "task-1",
		Title:     "Slot task",
		Status:    "open",
		Priority:  "high",
		Assignee:  "alice",
		Creator:   "manager",
		CreatedAt: now,
		UpdatedAt: now,
		Metadata: map[string]any{
			"assignees":        []string{"alice", "bob"},
			"slot_start":       "2026-06-05T10:00:00Z",
			"reason":           "replanner-rescheduled",
			"rescheduled_from": "slot-0",
		},
	}
	legacy := taskRecordAsLegacy(task)
	body := jsonBody(legacy)
	for _, want := range []string{"alice", "bob", "slot_start", "replanner-rescheduled", "rescheduled_from"} {
		if !strings.Contains(body, want) {
			t.Fatalf("legacy task missing %q: %s", want, body)
		}
	}
}

func TestTasksListHidesHardDeletedLegacyTasks(t *testing.T) {
	dir := t.TempDir()
	legacyTasksFile := filepath.Join(dir, "tasks.jsonl")
	rows := strings.Join([]string{
		`{"id":"task-visible","message":"Visible task","status":"open","assignees":["alice"],"created_at":"2026-06-05T01:00:00Z"}`,
		`{"id":"task-hard-flag","message":"Hard deleted by flag","status":"open","hard_deleted":true,"assignees":["alice"],"created_at":"2026-06-05T02:00:00Z"}`,
		`{"id":"task-hard-mode","message":"Hard deleted by mode","status":"done","deleted_mode":"hard","assignees":["alice"],"created_at":"2026-06-05T03:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(legacyTasksFile, []byte(rows), 0o600); err != nil {
		t.Fatalf("write legacy tasks: %v", err)
	}
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(dir, "push-devices.json"),
		TasksFile:       filepath.Join(dir, "tasks.json"),
		LegacyTasksFile: legacyTasksFile,
		SessionSecret:   "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	addWorkerWebSession(t, req, "alice", "")
	svc.Routes().ServeHTTP(res, req)
	body := res.Body.String()
	if res.Code != http.StatusOK || !strings.Contains(body, `"count":1`) || !strings.Contains(body, `"task-visible"`) || strings.Contains(body, "task-hard-") {
		t.Fatalf("list status=%d body=%s", res.Code, body)
	}
}

func TestTaskCompleteMatchesLegacyWorkflow(t *testing.T) {
	dir := t.TempDir()
	legacyTasksFile := filepath.Join(dir, "tasks.jsonl")
	commentsFile := filepath.Join(dir, "task-comments.jsonl")
	rows := strings.Join([]string{
		`{"id":"task-1","message":"Prepare closing docs","status":"open","assignees":["alice"],"created_by":"manager","created_at":"2026-06-05T01:00:00Z","source_channel_id":"channel-1","source_post_id":"post-1"}`,
		`{"id":"task-1-rescheduled","message":"Prepare closing docs tomorrow","status":"open","assignees":["alice"],"rescheduled_from":"task-1","reason":"replanner-rescheduled","created_at":"2026-06-05T02:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(legacyTasksFile, []byte(rows), 0o600); err != nil {
		t.Fatalf("write legacy tasks: %v", err)
	}
	svc, err := New(Config{
		PushDevicesFile:  filepath.Join(dir, "push-devices.json"),
		TasksFile:        filepath.Join(dir, "tasks.json"),
		LegacyTasksFile:  legacyTasksFile,
		TaskCommentsFile: commentsFile,
		SessionSecret:    "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/tasks/task-1/complete", strings.NewReader(jsonBody(map[string]any{
		"completion_note": "资料已经核对完成",
		"files": []map[string]any{
			{"id": "file-1", "name": "closing.pdf", "url": "https://example.test/closing.pdf"},
		},
	})))
	addWorkerWebSession(t, req, "alice", "")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	body := res.Body.String()
	if res.Code != http.StatusOK || !strings.Contains(body, `"ok":true`) || !strings.Contains(body, `"collapsed_count":1`) {
		t.Fatalf("complete status=%d body=%s", res.Code, body)
	}
	task, found, err := svc.findLegacyTask("task-1")
	if err != nil || !found {
		t.Fatalf("find completed task found=%v err=%v", found, err)
	}
	if stringFromAny(task["status"]) != "done" || stringFromAny(task["completed_by"]) != "alice" || stringFromAny(task["completion_note"]) == "" {
		t.Fatalf("task not completed correctly: %s", jsonBody(task))
	}
	descendant, found, err := svc.findLegacyTask("task-1-rescheduled")
	if err != nil || !found {
		t.Fatalf("find descendant found=%v err=%v", found, err)
	}
	if stringFromAny(descendant["status"]) != "done" || stringFromAny(descendant["completed_via_task_id"]) != "task-1" {
		t.Fatalf("descendant not collapsed correctly: %s", jsonBody(descendant))
	}
	comments, err := os.ReadFile(commentsFile)
	if err != nil {
		t.Fatalf("read comments: %v", err)
	}
	if !strings.Contains(string(comments), "【任务完成】") || !strings.Contains(string(comments), "closing.pdf") {
		t.Fatalf("completion comment missing: %s", string(comments))
	}
}

func TestTaskCompleteRejectsNonAssigneeWithoutMutation(t *testing.T) {
	dir := t.TempDir()
	legacyTasksFile := filepath.Join(dir, "tasks.jsonl")
	row := `{"id":"acl-task-non-member","message":"Protected task","status":"open","assignees":["alice"],"created_by":"manager","created_at":"2026-06-05T01:00:00Z"}` + "\n"
	if err := os.WriteFile(legacyTasksFile, []byte(row), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(dir, "push-devices.json"), TasksFile: filepath.Join(dir, "tasks.json"),
		LegacyTasksFile: legacyTasksFile, TaskCommentsFile: filepath.Join(dir, "task-comments.jsonl"), SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/tasks/acl-task-non-member/complete", strings.NewReader(`{"completion_note":"尝试完成他人任务"}`))
	addWorkerWebSession(t, req, "bob", "")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "只有负责人可以完成任务") {
		t.Fatalf("complete status=%d body=%s", res.Code, res.Body.String())
	}
	task, found, err := svc.findLegacyTask("acl-task-non-member")
	if err != nil || !found || stringFromAny(task["status"]) != "open" || stringFromAny(task["completed_by"]) != "" {
		t.Fatalf("denied completion mutated task found=%v err=%v task=%s", found, err, jsonBody(task))
	}
}

func TestProjectsHandledInGo(t *testing.T) {
	dir := t.TempDir()
	legacyTasksFile := filepath.Join(dir, "tasks.jsonl")
	rows := strings.Join([]string{
		`{"id":"project-1","message":"Project 1","status":"open","is_project":true,"assignees":["alice"],"created_at":"2026-06-05T01:00:00Z"}`,
		`{"id":"project-2","message":"Project 2","status":"open","is_parent":true,"assignees":["bob"],"created_at":"2026-06-05T02:00:00Z"}`,
		`{"id":"task-1","message":"child","status":"open","parent_id":"project-2","assignees":["charlie"],"created_at":"2026-06-05T03:00:00Z"}`,
		`{"id":"project-done","message":"Done","status":"done","is_project":true,"assignees":["alice"],"created_at":"2026-06-05T04:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(legacyTasksFile, []byte(rows), 0o600); err != nil {
		t.Fatalf("write tasks jsonl: %v", err)
	}
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(dir, "push-devices.json"),
		TasksFile:       filepath.Join(dir, "tasks.json"),
		LegacyTasksFile: legacyTasksFile,
		SessionSecret:   "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	listRes := httptest.NewRecorder()
	listReq := httptest.NewRequest(http.MethodGet, "/api/projects", nil)
	addWorkerWebSession(t, listReq, "admin", "system_admin")
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK ||
		!strings.Contains(listRes.Body.String(), `"total":2`) ||
		!strings.Contains(listRes.Body.String(), `"project-1"`) ||
		!strings.Contains(listRes.Body.String(), `"project-2"`) ||
		strings.Contains(listRes.Body.String(), `"project-done"`) {
		t.Fatalf("projects status=%d body=%s", listRes.Code, listRes.Body.String())
	}

	scopeReq := httptest.NewRequest(http.MethodGet, "/api/projects?scope=viewer", nil)
	addWorkerWebSession(t, scopeReq, "charlie", "")
	scopeRes := httptest.NewRecorder()
	handler.ServeHTTP(scopeRes, scopeReq)
	if scopeRes.Code != http.StatusOK ||
		!strings.Contains(scopeRes.Body.String(), `"total":1`) ||
		!strings.Contains(scopeRes.Body.String(), `"project-2"`) ||
		strings.Contains(scopeRes.Body.String(), `"project-1"`) {
		t.Fatalf("scoped projects status=%d body=%s", scopeRes.Code, scopeRes.Body.String())
	}
}

func TestTaskCommentsHandledInGo(t *testing.T) {
	dir := t.TempDir()
	legacyTasksFile := filepath.Join(dir, "tasks.jsonl")
	commentsFile := filepath.Join(dir, "task-comments.jsonl")
	if err := os.WriteFile(legacyTasksFile, []byte(`{"id":"task-1","message":"Task","status":"open","assignees":["alice"],"created_by":"manager","created_at":"2026-06-05T01:00:00Z"}`+"\n"), 0o600); err != nil {
		t.Fatalf("write tasks jsonl: %v", err)
	}
	svc, err := New(Config{
		PushDevicesFile:  filepath.Join(dir, "push-devices.json"),
		TasksFile:        filepath.Join(dir, "tasks.json"),
		LegacyTasksFile:  legacyTasksFile,
		TaskCommentsFile: commentsFile,
		SessionSecret:    "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	createReq := httptest.NewRequest(http.MethodPost, "/api/tasks/task-1/comments", strings.NewReader(`{"body":" hello comment ","attachments":[{"file_id":"f1","name":"shot.png","mime":"image/png","url":"/api/resources/files/f1"}]}`))
	addWorkerWebSession(t, createReq, "alice", "")
	createRes := httptest.NewRecorder()
	handler.ServeHTTP(createRes, createReq)
	if createRes.Code != http.StatusOK ||
		!strings.Contains(createRes.Body.String(), `"ok":true`) ||
		!strings.Contains(createRes.Body.String(), `"body":"hello comment"`) ||
		!strings.Contains(createRes.Body.String(), `"shot.png"`) ||
		!strings.Contains(createRes.Body.String(), `"mm_sync_status":"skipped"`) {
		t.Fatalf("create comment status=%d body=%s", createRes.Code, createRes.Body.String())
	}

	chaseBody := `{"body":"【催办回复】\n卡点：等待资料","source":"task-chase","source_post_id":"user-post-1"}`
	chaseReq := httptest.NewRequest(http.MethodPost, "/api/tasks/task-1/comments", strings.NewReader(chaseBody))
	addWorkerWebSession(t, chaseReq, "alice", "")
	chaseRes := httptest.NewRecorder()
	handler.ServeHTTP(chaseRes, chaseReq)
	if chaseRes.Code != http.StatusOK ||
		!strings.Contains(chaseRes.Body.String(), `"ok":true`) ||
		!strings.Contains(chaseRes.Body.String(), `"deduped":false`) ||
		!strings.Contains(chaseRes.Body.String(), `"source":"task-chase"`) {
		t.Fatalf("create chase comment status=%d body=%s", chaseRes.Code, chaseRes.Body.String())
	}

	retryReq := httptest.NewRequest(http.MethodPost, "/api/tasks/task-1/comments", strings.NewReader(chaseBody))
	addWorkerWebSession(t, retryReq, "alice", "")
	retryRes := httptest.NewRecorder()
	handler.ServeHTTP(retryRes, retryReq)
	if retryRes.Code != http.StatusOK ||
		!strings.Contains(retryRes.Body.String(), `"ok":true`) ||
		!strings.Contains(retryRes.Body.String(), `"deduped":true`) {
		t.Fatalf("retry chase comment status=%d body=%s", retryRes.Code, retryRes.Body.String())
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/tasks/task-1/comments", nil)
	addWorkerWebSession(t, listReq, "manager", "manager")
	listRes := httptest.NewRecorder()
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK ||
		!strings.Contains(listRes.Body.String(), `"total":2`) ||
		!strings.Contains(listRes.Body.String(), `"author_username":"alice"`) ||
		!strings.Contains(listRes.Body.String(), "卡点：等待资料") ||
		!strings.Contains(listRes.Body.String(), `"shot.png"`) {
		t.Fatalf("list comments status=%d body=%s", listRes.Code, listRes.Body.String())
	}
	task, found, err := svc.findLegacyTask("task-1")
	if err != nil || !found || stringFromAny(task["status"]) != "open" {
		t.Fatalf("chase comments must not change task status: task=%#v found=%v err=%v", task, found, err)
	}

	deniedReq := httptest.NewRequest(http.MethodGet, "/api/tasks/task-1/comments", nil)
	addWorkerWebSession(t, deniedReq, "bob", "")
	deniedRes := httptest.NewRecorder()
	handler.ServeHTTP(deniedRes, deniedReq)
	if deniedRes.Code != http.StatusOK || !strings.Contains(deniedRes.Body.String(), "task comments require task visibility") {
		t.Fatalf("denied comments status=%d body=%s", deniedRes.Code, deniedRes.Body.String())
	}
}

func TestRemindersHandledInGo(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(dir, "push-devices.json"),
		TasksFile:       filepath.Join(dir, "tasks.json"),
		RemindersFile:   filepath.Join(dir, "reminders.json"),
		PreferencesFile: filepath.Join(dir, "preferences.json"),
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	createReq := httptest.NewRequest(http.MethodPost, "/api/reminders", strings.NewReader(`{"when_iso":"2026-06-05T10:00:00Z","content":"call client"}`))
	createReq.Header.Set("X-JClaw-Username", "alice")
	createRes := httptest.NewRecorder()
	handler.ServeHTTP(createRes, createReq)
	if createRes.Code != http.StatusOK || !strings.Contains(createRes.Body.String(), `"ok":true`) {
		t.Fatalf("create status=%d body=%s", createRes.Code, createRes.Body.String())
	}
	body := createRes.Body.String()
	start := strings.Index(body, `"id":"`)
	start += len(`"id":"`)
	end := strings.Index(body[start:], `"`)
	id := body[start : start+end]

	for _, path := range []string{"/api/reminders/" + id, "/api/reminders/" + id + "/done"} {
		method := http.MethodDelete
		if strings.HasSuffix(path, "/done") {
			method = http.MethodPost
		}
		deniedReq := httptest.NewRequest(method, path, nil)
		deniedReq.Header.Set("X-JClaw-Username", "bob")
		deniedRes := httptest.NewRecorder()
		handler.ServeHTTP(deniedRes, deniedReq)
		if deniedRes.Code != http.StatusOK || !strings.Contains(deniedRes.Body.String(), `"ok":false`) ||
			!strings.Contains(deniedRes.Body.String(), "无权操作该提醒") {
			t.Fatalf("cross-owner reminder mutation path=%s status=%d body=%s", path, deniedRes.Code, deniedRes.Body.String())
		}
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/reminders?status=pending&limit=10", nil)
	listReq.Header.Set("X-JClaw-Username", "alice")
	listRes := httptest.NewRecorder()
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK || !strings.Contains(listRes.Body.String(), `"total":1`) {
		t.Fatalf("list status=%d body=%s", listRes.Code, listRes.Body.String())
	}

	delegateReq := httptest.NewRequest(http.MethodPost, "/api/reminders", strings.NewReader(`{"target":"bob","when_iso":"2026-06-05T10:30:00Z","content":"follow up bob"}`))
	delegateReq.Header.Set("X-JClaw-Username", "alice")
	delegateReq.Header.Set("X-JClaw-Roles", "manager")
	delegateRes := httptest.NewRecorder()
	handler.ServeHTTP(delegateRes, delegateReq)
	if delegateRes.Code != http.StatusOK || !strings.Contains(delegateRes.Body.String(), `"ok":true`) {
		t.Fatalf("delegate create status=%d body=%s", delegateRes.Code, delegateRes.Body.String())
	}

	mineReq := httptest.NewRequest(http.MethodGet, "/api/reminders?status=pending&limit=10&target=charlie&mine=1", nil)
	mineReq.Header.Set("X-JClaw-Username", "alice")
	mineRes := httptest.NewRecorder()
	handler.ServeHTTP(mineRes, mineReq)
	if mineRes.Code != http.StatusOK ||
		!strings.Contains(mineRes.Body.String(), `"total":2`) ||
		!strings.Contains(mineRes.Body.String(), `"target":"alice"`) ||
		!strings.Contains(mineRes.Body.String(), `"target":"bob"`) {
		t.Fatalf("mine list status=%d body=%s", mineRes.Code, mineRes.Body.String())
	}

	for i := 0; i < 120; i++ {
		if _, err := svc.remind.Create(context.Background(), ReminderRecord{
			Creator: "alice",
			Target:  "alice",
			WhenISO: "2026-06-05T11:00:00Z",
			Content: fmt.Sprintf("bulk reminder %03d", i),
		}); err != nil {
			t.Fatalf("bulk create reminder %d: %v", i, err)
		}
	}
	limitReq := httptest.NewRequest(http.MethodGet, "/api/reminders?status=pending&limit=120&mine=1", nil)
	limitReq.Header.Set("X-JClaw-Username", "alice")
	limitRes := httptest.NewRecorder()
	handler.ServeHTTP(limitRes, limitReq)
	if limitRes.Code != http.StatusOK || !strings.Contains(limitRes.Body.String(), `"total":120`) {
		t.Fatalf("limit list status=%d body=%s", limitRes.Code, limitRes.Body.String())
	}

	cancelReq := httptest.NewRequest(http.MethodDelete, "/api/reminders/"+id, nil)
	cancelReq.Header.Set("X-JClaw-Username", "alice")
	cancelRes := httptest.NewRecorder()
	handler.ServeHTTP(cancelRes, cancelReq)
	if cancelRes.Code != http.StatusOK || !strings.Contains(cancelRes.Body.String(), `"ok":true`) {
		t.Fatalf("cancel status=%d body=%s", cancelRes.Code, cancelRes.Body.String())
	}
}

func TestNotificationPreferencesHandledInGo(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(dir, "push-devices.json"),
		TasksFile:       filepath.Join(dir, "tasks.json"),
		RemindersFile:   filepath.Join(dir, "reminders.json"),
		PreferencesFile: filepath.Join(dir, "preferences.json"),
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	expectedPreferenceKeys := []string{
		"incoming_call",
		"chat_dm",
		"chat_mentions",
		"task_assigned",
		"task_reminder",
		"task_due_soon",
		"task_overdue",
		"action_required",
		"resource_expiring",
	}
	assertPreferenceKeys := func(t *testing.T, prefs map[string]any) {
		t.Helper()
		if len(prefs) != len(expectedPreferenceKeys) {
			t.Fatalf("preference key count=%d want=%d keys=%v", len(prefs), len(expectedPreferenceKeys), prefs)
		}
		for _, key := range expectedPreferenceKeys {
			if _, ok := prefs[key]; !ok {
				t.Fatalf("missing preference key %q in %#v", key, prefs)
			}
		}
	}

	handler := svc.Routes()
	getReq := httptest.NewRequest(http.MethodGet, "/api/notification-preferences", nil)
	getReq.Header.Set("X-JClaw-Username", "alice")
	getRes := httptest.NewRecorder()
	handler.ServeHTTP(getRes, getReq)
	if getRes.Code != http.StatusOK {
		t.Fatalf("get prefs status=%d body=%s", getRes.Code, getRes.Body.String())
	}
	var getBody map[string]any
	if err := json.Unmarshal(getRes.Body.Bytes(), &getBody); err != nil {
		t.Fatalf("decode get prefs: %v body=%s", err, getRes.Body.String())
	}
	assertPreferenceKeys(t, mapFromAny(getBody["preferences"]))
	assertPreferenceKeys(t, mapFromAny(getBody["defaults"]))

	putReq := httptest.NewRequest(http.MethodPut, "/api/notification-preferences", strings.NewReader(`{"preferences":{"chat_dm":false,"chat_mentions":false,"task_due_soon":false,"incoming_call":false,"chat_message":false}}`))
	putReq.Header.Set("X-JClaw-Username", "alice")
	putRes := httptest.NewRecorder()
	handler.ServeHTTP(putRes, putReq)
	if putRes.Code != http.StatusOK {
		t.Fatalf("put prefs status=%d body=%s", putRes.Code, putRes.Body.String())
	}
	var putBody map[string]any
	if err := json.Unmarshal(putRes.Body.Bytes(), &putBody); err != nil {
		t.Fatalf("decode put prefs: %v body=%s", err, putRes.Body.String())
	}
	putPrefs := mapFromAny(putBody["preferences"])
	assertPreferenceKeys(t, putPrefs)
	if putPrefs["incoming_call"] != true {
		t.Fatalf("incoming_call=%v want true", putPrefs["incoming_call"])
	}
	for _, key := range []string{"chat_dm", "chat_mentions", "task_due_soon"} {
		if putPrefs[key] != false {
			t.Fatalf("%s=%v want false", key, putPrefs[key])
		}
	}
	if _, ok := putPrefs["chat_message"]; ok {
		t.Fatalf("next-only chat_message leaked into Web/PWA preferences: %#v", putPrefs)
	}
}

func TestBackgroundDispatchesDueReminderToMattermost(t *testing.T) {
	dir := t.TempDir()
	harnessDir := filepath.Join(dir, "harness")
	if err := os.MkdirAll(filepath.Join(harnessDir, "data"), 0o700); err != nil {
		t.Fatalf("mkdir harness: %v", err)
	}
	if err := os.WriteFile(filepath.Join(harnessDir, "data", "employees.json"), []byte(`{"alice":{"mm_user_id":"mm-alice","active":true}}`), 0o600); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	posted := make(chan string, 1)
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer bot-token" {
			t.Fatalf("mattermost auth = %q", r.Header.Get("Authorization"))
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/channels/direct":
			if !strings.Contains(string(body), "bot-mm") || !strings.Contains(string(body), "mm-alice") {
				t.Fatalf("direct body = %s", string(body))
			}
			_, _ = w.Write([]byte(`{"id":"dm-1"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/posts":
			posted <- string(body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"post-1","channel_id":"dm-1"}`))
		default:
			t.Fatalf("unexpected mattermost request %s %s body=%s", r.Method, r.URL.Path, string(body))
		}
	}))
	defer mm.Close()

	svc, err := New(Config{
		PushDevicesFile:     filepath.Join(dir, "push-devices.json"),
		TasksFile:           filepath.Join(dir, "tasks.json"),
		RemindersFile:       filepath.Join(dir, "reminders.json"),
		PreferencesFile:     filepath.Join(dir, "preferences.json"),
		HarnessDir:          harnessDir,
		MattermostAPIURL:    mm.URL,
		MattermostBotToken:  "bot-token",
		MattermostBotUserID: "bot-mm",
		BackgroundEnabled:   false,
		SlotReminderEnabled: true,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	reminder, err := svc.remind.Create(context.Background(), ReminderRecord{
		Creator: "alice",
		Target:  "alice",
		WhenISO: time.Now().Add(-time.Minute).UTC().Format(time.RFC3339),
		Content: "call client",
	})
	if err != nil {
		t.Fatalf("create reminder: %v", err)
	}
	svc.runBackgroundOnce(context.Background())
	select {
	case body := <-posted:
		if !strings.Contains(body, "call client") || !strings.Contains(body, reminder.ID) {
			t.Fatalf("post body = %s", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("mattermost reminder was not posted")
	}
	sent, err := svc.remind.List(context.Background(), ReminderFilter{Requester: "alice", Target: "alice", Status: "sent", Limit: 10})
	if err != nil {
		t.Fatalf("list sent reminders: %v", err)
	}
	if len(sent) != 1 || sent[0].ID != reminder.ID {
		t.Fatalf("sent reminders = %#v", sent)
	}
}

func TestLookupMattermostUserIDFromEmployeesIgnoresMetadata(t *testing.T) {
	dir := t.TempDir()
	harnessDir := filepath.Join(dir, "harness")
	dataDir := filepath.Join(harnessDir, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatalf("mkdir harness data: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "employees.json"), []byte(`{
		"_comment": "metadata is not an employee",
		"alice": {"active": true, "mm_user_id": "mm-alice"},
		"observer": {"active": true, "receives_tasks": false}
	}`), 0o600); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	svc, err := New(Config{
		TasksFile:         filepath.Join(dir, "tasks.json"),
		LegacyTasksFile:   filepath.Join(dataDir, "tasks.jsonl"),
		HarnessDir:        harnessDir,
		BackgroundEnabled: false,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	id, err := svc.lookupMattermostUserIDFromEmployees("alice")
	if err != nil || id != "mm-alice" {
		t.Fatalf("alice lookup id=%q err=%v", id, err)
	}
	id, err = svc.lookupMattermostUserIDFromEmployees("测试中心")
	if err != nil || id != "" {
		t.Fatalf("unknown lookup id=%q err=%v", id, err)
	}
}

func TestTaskChaserSkipsUnknownAssigneeWithoutMattermostRequest(t *testing.T) {
	dir := t.TempDir()
	harnessDir := filepath.Join(dir, "harness")
	dataDir := filepath.Join(harnessDir, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatalf("mkdir harness data: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "employees.json"), []byte(`{"_comment":"metadata only"}`), 0o600); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	now := time.Date(2026, 6, 10, 4, 30, 0, 0, time.UTC)
	legacyTasksFile := filepath.Join(dataDir, "tasks.jsonl")
	rows := []string{
		jsonBody(map[string]any{
			"id":          "task-unknown",
			"message":     "Follow up invalid owner",
			"status":      "open",
			"assignees":   []string{"测试中心"},
			"slot_end":    now.Add(-time.Hour).Format(time.RFC3339),
			"created_at":  now.Add(-2 * time.Hour).Format(time.RFC3339),
			"plan_kind":   "execute",
			"plan_status": "approved",
		}),
		jsonBody(map[string]any{
			"id":         "task-legacy",
			"message":    "Legacy task should not be chased",
			"status":     "open",
			"assignees":  []string{"测试中心"},
			"slot_end":   now.Add(-time.Hour).Format(time.RFC3339),
			"created_at": now.Add(-2 * time.Hour).Format(time.RFC3339),
		}),
	}
	if err := os.WriteFile(legacyTasksFile, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write tasks jsonl: %v", err)
	}
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected mattermost request %s %s", r.Method, r.URL.Path)
	}))
	defer mm.Close()

	svc, err := New(Config{
		TasksFile:           filepath.Join(dir, "tasks.json"),
		LegacyTasksFile:     legacyTasksFile,
		HarnessDir:          harnessDir,
		MattermostAPIURL:    mm.URL,
		MattermostBotToken:  "bot-token",
		MattermostBotUserID: "bot-mm",
		BackgroundEnabled:   false,
		ChaserCooldown:      time.Hour,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	if err := svc.chaseOpenTasks(context.Background(), now); err != nil {
		t.Fatalf("chaseOpenTasks: %v", err)
	}
	body, err := os.ReadFile(legacyTasksFile)
	if err != nil {
		t.Fatalf("read tasks: %v", err)
	}
	if !strings.Contains(string(body), `"last_chase_skip_reason":"no-mattermost-dm-target"`) ||
		!strings.Contains(string(body), `"last_chase_skip_assignees":["测试中心"]`) {
		t.Fatalf("skip update missing: %s", string(body))
	}
	if err := svc.chaseOpenTasks(context.Background(), now.Add(time.Minute)); err != nil {
		t.Fatalf("second chaseOpenTasks: %v", err)
	}
	body, _ = os.ReadFile(legacyTasksFile)
	if strings.Count(string(body), `"last_chase_skip_reason":"no-mattermost-dm-target"`) != 1 {
		t.Fatalf("skip cooldown not respected: %s", string(body))
	}
}

func TestBackgroundDispatchesSlotReminderToProjectChannel(t *testing.T) {
	dir := t.TempDir()
	harnessDir := filepath.Join(dir, "harness")
	dataDir := filepath.Join(harnessDir, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatalf("mkdir harness data: %v", err)
	}
	settingsFile := filepath.Join(dataDir, "settings.json")
	if err := os.WriteFile(settingsFile, []byte(`{"channels":{"projects":"project-channel"}}`), 0o600); err != nil {
		t.Fatalf("write settings: %v", err)
	}
	now := time.Date(2026, 6, 10, 3, 30, 0, 0, time.UTC)
	legacyTasksFile := filepath.Join(dataDir, "tasks.jsonl")
	rows := []string{
		jsonBody(map[string]any{
			"id":         "project-1",
			"message":    "JClaw 后端替换",
			"status":     "open",
			"is_project": true,
			"created_at": now.Add(-2 * time.Hour).Format(time.RFC3339),
		}),
		jsonBody(map[string]any{
			"id":                "slot-1",
			"message":           "[开发] 完成自动推送对齐",
			"status":            "open",
			"is_grandchild":     true,
			"parent_id":         "project-1",
			"assignees":         []string{"alice"},
			"slot_start":        now.Add(-10 * time.Minute).Format(time.RFC3339),
			"slot_end":          now.Add(50 * time.Minute).Format(time.RFC3339),
			"source_channel_id": "source-channel",
			"created_at":        now.Add(-90 * time.Minute).Format(time.RFC3339),
		}),
	}
	if err := os.WriteFile(legacyTasksFile, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write tasks jsonl: %v", err)
	}

	posted := make(chan string, 1)
	reactions := make(chan string, 8)
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer bot-token" {
			t.Fatalf("mattermost auth = %q", r.Header.Get("Authorization"))
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/posts":
			posted <- string(body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"post-1","channel_id":"project-channel"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/reactions":
			reactions <- string(body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			t.Fatalf("unexpected mattermost request %s %s body=%s", r.Method, r.URL.Path, string(body))
		}
	}))
	defer mm.Close()

	svc, err := New(Config{
		TasksFile:           filepath.Join(dir, "tasks.json"),
		LegacyTasksFile:     legacyTasksFile,
		HarnessDir:          harnessDir,
		SettingsFile:        settingsFile,
		NotificationsFile:   filepath.Join(dataDir, "notifications.jsonl"),
		MattermostAPIURL:    mm.URL,
		MattermostBotToken:  "bot-token",
		MattermostBotUserID: "bot-mm",
		BackgroundEnabled:   false,
		SlotReminderEnabled: true,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	if err := svc.dispatchSlotReminders(context.Background(), now); err != nil {
		t.Fatalf("dispatchSlotReminders: %v", err)
	}
	select {
	case body := <-posted:
		if !strings.Contains(body, `"channel_id":"project-channel"`) ||
			!strings.Contains(body, "@alice") ||
			!strings.Contains(body, "计划进度确认") ||
			!strings.Contains(body, "完成自动推送对齐") {
			t.Fatalf("post body = %s", body)
		}

		if hasClockTime(body) {
			t.Fatalf("slot 卡文案含钟点: %s", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("slot reminder was not posted")
	}
	select {
	case body := <-reactions:
		if !strings.Contains(body, `"post_id":"post-1"`) {
			t.Fatalf("reaction body = %s", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("slot reminder reactions were not seeded")
	}
	notifications, err := os.ReadFile(filepath.Join(dataDir, "notifications.jsonl"))
	if err != nil {
		t.Fatalf("read notifications: %v", err)
	}
	if !strings.Contains(string(notifications), `"kind":"slot-start"`) || !strings.Contains(string(notifications), `"source":"go-worker-slot-reminder"`) {
		t.Fatalf("notification row missing: %s", string(notifications))
	}
	tasks, err := svc.legacyTaskSnapshot()
	if err != nil {
		t.Fatalf("legacyTaskSnapshot: %v", err)
	}
	var slot map[string]any
	for _, task := range tasks {
		if stringFromAny(task["id"]) == "slot-1" {
			slot = task
			break
		}
	}
	if slot == nil || stringFromAny(slot["slot_card_post_id"]) != "post-1" || stringFromAny(slot["slot_card_channel_id"]) != "project-channel" {
		t.Fatalf("slot card fields missing: %#v", slot)
	}
}

func TestReplannerReschedulesStaleSlotAndPostsReport(t *testing.T) {
	dir := t.TempDir()
	harnessDir := filepath.Join(dir, "harness")
	dataDir := filepath.Join(harnessDir, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatalf("mkdir harness data: %v", err)
	}
	settingsFile := filepath.Join(dataDir, "settings.json")
	if err := os.WriteFile(settingsFile, []byte(`{"channels":{"projects":"project-channel"}}`), 0o600); err != nil {
		t.Fatalf("write settings: %v", err)
	}
	now := time.Date(2026, 6, 10, 5, 30, 0, 0, time.UTC)
	legacyTasksFile := filepath.Join(dataDir, "tasks.jsonl")
	rows := []string{
		jsonBody(map[string]any{
			"id":                "project-1",
			"message":           "小宇: 业务计划",
			"status":            "open",
			"is_project":        true,
			"source_channel_id": "source-channel",
			"created_at":        now.Add(-24 * time.Hour).Format(time.RFC3339),
		}),
		jsonBody(map[string]any{
			"id":                "parent-1",
			"message":           "修其他测试反馈的 bug",
			"status":            "open",
			"parent_id":         "project-1",
			"root_id":           "project-1",
			"assignees":         []string{"sunqinxue"},
			"due_at":            now.Add(48 * time.Hour).Format(time.RFC3339),
			"source_channel_id": "source-channel",
			"created_at":        now.Add(-23 * time.Hour).Format(time.RFC3339),
		}),
		jsonBody(map[string]any{
			"id":                "slot-1",
			"message":           "[6/10 10:00-12:00] 修其他测试反馈的 bug",
			"status":            "open",
			"is_grandchild":     true,
			"parent_id":         "parent-1",
			"root_id":           "project-1",
			"assignees":         []string{"sunqinxue"},
			"slot_start":        now.Add(-4 * time.Hour).Format(time.RFC3339),
			"slot_end":          now.Add(-2 * time.Hour).Format(time.RFC3339),
			"due_at":            now.Add(48 * time.Hour).Format(time.RFC3339),
			"source_channel_id": "source-channel",
			"created_at":        now.Add(-5 * time.Hour).Format(time.RFC3339),
		}),
	}
	if err := os.WriteFile(legacyTasksFile, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write tasks jsonl: %v", err)
	}

	posted := make(chan string, 1)
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer bot-token" {
			t.Fatalf("mattermost auth = %q", r.Header.Get("Authorization"))
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/v4/posts" {
			t.Fatalf("unexpected mattermost request %s %s body=%s", r.Method, r.URL.Path, string(body))
		}
		posted <- string(body)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"post-1","channel_id":"project-channel"}`))
	}))
	defer mm.Close()

	svc, err := New(Config{
		TasksFile:            filepath.Join(dir, "tasks.json"),
		LegacyTasksFile:      legacyTasksFile,
		HarnessDir:           harnessDir,
		SettingsFile:         settingsFile,
		MattermostAPIURL:     mm.URL,
		MattermostBotToken:   "bot-token",
		MattermostBotUserID:  "bot-mm",
		BackgroundEnabled:    false,
		ReplannerEnabled:     true,
		ReplannerSkipWeekend: false,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	if err := svc.dispatchReplanner(context.Background(), now); err != nil {
		t.Fatalf("dispatchReplanner: %v", err)
	}
	select {
	case body := <-posted:
		if !strings.Contains(body, `"channel_id":"project-channel"`) ||
			!strings.Contains(body, "计划重排") ||
			!strings.Contains(body, "系统已自动调整") ||
			!strings.Contains(body, "顺延") {
			t.Fatalf("post body = %s", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("replanner report was not posted")
	}
	tasks, err := svc.legacyTaskSnapshot()
	if err != nil {
		t.Fatalf("legacyTaskSnapshot: %v", err)
	}
	var original map[string]any
	rescheduled := []map[string]any{}
	for _, task := range tasks {
		if stringFromAny(task["id"]) == "slot-1" {
			original = task
		}
		if stringFromAny(task["rescheduled_from"]) == "slot-1" && stringFromAny(task["reason"]) == "replanner-rescheduled" {
			rescheduled = append(rescheduled, task)
		}
	}
	if original == nil || stringFromAny(original["status"]) != "rescheduled" {
		t.Fatalf("original slot not rescheduled: %#v", original)
	}
	if len(rescheduled) != 1 || stringFromAny(rescheduled[0]["status"]) != "open" || stringFromAny(rescheduled[0]["slot_start"]) == "" {
		t.Fatalf("rescheduled slots = %#v", rescheduled)
	}
}

func TestMattermostTaskActionsHandledInGo(t *testing.T) {
	dir := t.TempDir()
	legacyTasksFile := filepath.Join(dir, "tasks.jsonl")
	if err := os.WriteFile(legacyTasksFile, []byte(`{"id":"task-1","message":"Prepare report","status":"open","assignees":["alice"],"acceptance_status":"pending","created_at":"2026-06-05T01:00:00Z"}`+"\n"), 0o600); err != nil {
		t.Fatalf("write tasks: %v", err)
	}
	svc, err := New(Config{
		TasksFile:        filepath.Join(dir, "tasks.json"),
		LegacyTasksFile:  legacyTasksFile,
		TaskActionSecret: "unit-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	statusCtx := signedTaskAction("unit-secret", map[string]any{
		"action": "complete", "action_id": "status-card", "expected_user": "alice", "task_id": "task-1",
	})
	statusReq := httptest.NewRequest(http.MethodPost, "/api/mattermost/task-status-action", strings.NewReader(jsonBody(map[string]any{
		"context":   statusCtx,
		"user_name": "alice",
	})))
	statusRes := httptest.NewRecorder()
	handler.ServeHTTP(statusRes, statusReq)
	if statusRes.Code != http.StatusOK || !strings.Contains(statusRes.Body.String(), "已标记完成") {
		t.Fatalf("status action status=%d body=%s", statusRes.Code, statusRes.Body.String())
	}
	body, err := os.ReadFile(legacyTasksFile)
	if err != nil {
		t.Fatalf("read tasks: %v", err)
	}
	if !strings.Contains(string(body), `"_update_for":"task-1"`) || !strings.Contains(string(body), `"status":"done"`) {
		t.Fatalf("task status update missing: %s", string(body))
	}

	acceptCtx := signedTaskAction("unit-secret", map[string]any{
		"action": "accept", "action_id": "assignment-card", "expected_user": "alice", "task_id": "task-1",
	})
	acceptReq := httptest.NewRequest(http.MethodPost, "/api/mattermost/task-decomposer/action", strings.NewReader(jsonBody(map[string]any{
		"context":   acceptCtx,
		"user_name": "alice",
	})))
	acceptRes := httptest.NewRecorder()
	handler.ServeHTTP(acceptRes, acceptReq)
	if acceptRes.Code != http.StatusOK || !strings.Contains(acceptRes.Body.String(), "已接受任务") {
		t.Fatalf("accept action status=%d body=%s", acceptRes.Code, acceptRes.Body.String())
	}
	body, _ = os.ReadFile(legacyTasksFile)
	if !strings.Contains(string(body), `"acceptance_status":"accepted"`) || !strings.Contains(string(body), `"accepted_by":"alice"`) {
		t.Fatalf("accept update missing: %s", string(body))
	}
}

func TestMattermostTaskIntakeActionHandledInGo(t *testing.T) {
	dir := t.TempDir()
	pendingFile := filepath.Join(dir, "pending-intakes.json")
	if err := os.WriteFile(pendingFile, []byte(`{"pending:alice":{"message":"Need project"}}`), 0o600); err != nil {
		t.Fatalf("write pending: %v", err)
	}
	svc, err := New(Config{
		TasksFile:          filepath.Join(dir, "tasks.json"),
		PendingIntakesFile: pendingFile,
		TaskActionSecret:   "unit-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	intakeCtx := signedTaskAction("unit-secret", map[string]any{
		"action": "new", "action_id": "intake-card", "expected_user": "", "task_id": "", "pending_key": "pending:alice",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/mattermost/task-intake-action", strings.NewReader(jsonBody(map[string]any{
		"context":   intakeCtx,
		"user_name": "alice",
	})))
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "新建项目") {
		t.Fatalf("intake action status=%d body=%s", res.Code, res.Body.String())
	}
	body, err := os.ReadFile(pendingFile)
	if err != nil {
		t.Fatalf("read pending: %v", err)
	}
	if !strings.Contains(string(body), `"pending_click_action"`) || !strings.Contains(string(body), `"actor":"alice"`) {
		t.Fatalf("pending action missing: %s", string(body))
	}
}

func TestTaskSnapshotIncludesDetails(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{TasksFile: filepath.Join(dir, "tasks.json"), TaskActionSecret: "unit-secret"})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	if _, _, err := svc.createTaskDeduped(context.Background(), TaskRecord{
		Title: "派单标题", Description: "这是派单描述", Status: "open", Priority: "normal", Creator: "bai",
	}); err != nil {
		t.Fatalf("createTaskDeduped: %v", err)
	}
	tasks, err := svc.legacyTaskSnapshot()
	if err != nil {
		t.Fatalf("legacyTaskSnapshot: %v", err)
	}
	found := false
	for _, tk := range tasks {
		if stringFromAny(tk["message"]) == "派单标题" {
			found = true
			if got := stringFromAny(tk["details"]); got != "这是派单描述" {
				t.Fatalf("snapshot details = %q, want 这是派单描述（description→details 漏映射）", got)
			}
		}
	}
	if !found {
		t.Fatalf("created task missing from snapshot: %#v", tasks)
	}
}

func TestTaskIntakeKeepsOriginalTextAuthoritative(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		TasksFile:        filepath.Join(dir, "tasks.json"),
		TaskActionSecret: "unit-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/tasks/intake", strings.NewReader(jsonBody(map[string]any{
		"original_text":     "@jclaw 给 @alice 核对 9 项资料，今天下班前给我结果",
		"ai_summary":        "核对资料",
		"source_channel_id": "channel-1",
		"source_post_id":    "post-1",
	})))
	req.Header.Set("X-JClaw-Service-Token", "unit-secret")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusCreated || !strings.Contains(res.Body.String(), `"description":"核对资料"`) {
		t.Fatalf("intake status=%d body=%s", res.Code, res.Body.String())
	}
	body := res.Body.String()
	if !strings.Contains(body, `"title":"给 @alice 核对 9 项资料，今天下班前给我结果"`) ||
		!strings.Contains(body, `"original_text":"给 @alice 核对 9 项资料，今天下班前给我结果"`) ||
		!strings.Contains(body, `"authoritative_body":"给 @alice 核对 9 项资料，今天下班前给我结果"`) ||
		!strings.Contains(body, `"assignee":"alice"`) {
		t.Fatalf("authoritative fields missing: %s", body)
	}

	secondReq := httptest.NewRequest(http.MethodPost, "/api/tasks/intake", strings.NewReader(jsonBody(map[string]any{
		"original_text":     "@jclaw 给 @alice 核对 9 项资料，今天下班前给我结果",
		"ai_summary":        "核对资料",
		"source_channel_id": "channel-1",
		"source_post_id":    "post-1",
	})))
	secondReq.Header.Set("X-JClaw-Service-Token", "unit-secret")
	secondRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(secondRes, secondReq)
	if secondRes.Code != http.StatusOK || !strings.Contains(secondRes.Body.String(), `"deduped":true`) {
		t.Fatalf("intake dedupe status=%d body=%s", secondRes.Code, secondRes.Body.String())
	}
}

func signedTaskAction(secret string, payload map[string]any) map[string]any {
	out := cloneMap(payload)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(taskActionCanonical(out)))
	out["sig"] = hex.EncodeToString(mac.Sum(nil))
	return out
}

func addWorkerWebSession(t *testing.T, r *http.Request, username string, roles string) {
	t.Helper()
	r.AddCookie(&http.Cookie{
		Name: requestauth.SessionCookieName,
		Value: signedWorkerWebSessionToken(t, "test-secret", map[string]any{
			"username": username,
			"roles":    roles,
			"exp":      time.Now().Add(time.Hour).UnixMilli(),
		}),
	})
}

func signedWorkerWebSessionToken(t *testing.T, secret string, payload map[string]any) string {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	encodedBody := base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(encodedBody))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encodedBody + "." + sig
}

func newWorkerAuthzTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, stmt := range []string{
		`CREATE TABLE users (id text PRIMARY KEY, username text NOT NULL, status text NOT NULL DEFAULT 'active', mattermost_user_id text, principal_type text NOT NULL DEFAULT 'employee', metadata text NOT NULL DEFAULT '{}')`,
		`CREATE TABLE employee_profiles (user_id text PRIMARY KEY, active boolean NOT NULL DEFAULT true)`,
		`CREATE TABLE roles (id text PRIMARY KEY, key text NOT NULL)`,
		`CREATE TABLE permissions (id text PRIMARY KEY, key text NOT NULL)`,
		`CREATE TABLE user_roles (user_id text NOT NULL, role_id text NOT NULL)`,
		`CREATE TABLE role_permissions (role_id text NOT NULL, permission_id text NOT NULL)`,
		`CREATE TABLE user_permission_overrides (user_id text NOT NULL, permission_id text NOT NULL, effect text NOT NULL)`,
	} {
		mustExecWorkerAuthzTest(t, db, stmt)
	}
	return db
}

func mustExecWorkerAuthzTest(t *testing.T, db *sql.DB, stmt string) {
	t.Helper()
	if _, err := db.Exec(stmt); err != nil {
		t.Fatalf("exec %q: %v", stmt, err)
	}
}

func jsonBody(value any) string {
	body, _ := json.Marshal(value)
	return string(body)
}

func TestChaseKindEscalatesThroughTiers(t *testing.T) {

	svc := &Service{config: Config{
		ChaserDueSoon:    10 * time.Minute,
		ChaserStaleAfter: 24 * time.Hour,
		ChaserCooldown:   24 * time.Hour,
	}}
	now := time.Date(2026, 10, 14, 7, 6, 0, 0, time.UTC)

	sameDay := map[string]any{"plan_date": "2026-10-14", "slot_end": now.Add(-5 * time.Hour).Format(time.RFC3339),
		"created_at": now.Add(-time.Minute).Format(time.RFC3339)}
	if k, ok := svc.chaseKindForTask(sameDay, now); ok {
		t.Fatalf("当天计划下班前不算逾期(slot_end 已过也不算): got %q", k)
	}

	if k, ok := svc.chaseKindForTask(sameDay, time.Date(2026, 10, 14, 10, 1, 0, 0, time.UTC)); !ok || k != "overdue" {
		t.Fatalf("下班后应逾期: got %q,%v", k, ok)
	}
	if k, ok := svc.chaseKindForTask(sameDay, time.Date(2026, 10, 14, 9, 55, 0, 0, time.UTC)); !ok || k != "due-soon" {
		t.Fatalf("下班前 10 分钟内应临期: got %q,%v", k, ok)
	}

	yesterday := map[string]any{"plan_date": "2026-10-13"}
	if k, ok := svc.chaseKindForTask(yesterday, now); !ok || k != "overdue" {
		t.Fatalf("前一天的计划应逾期: got %q,%v", k, ok)
	}

	dueAtOverdue := map[string]any{"plan_date": "2026-10-14", "due_at": now.Add(-time.Hour).Format(time.RFC3339)}
	if k, ok := svc.chaseKindForTask(dueAtOverdue, now); !ok || k != "overdue" {
		t.Fatalf("due_at 已过应逾期: got %q,%v", k, ok)
	}
	dueAtSoon := map[string]any{"due_at": now.Add(5 * time.Minute).Format(time.RFC3339), "created_at": now.Add(-time.Hour).Format(time.RFC3339)}
	if k, ok := svc.chaseKindForTask(dueAtSoon, now); !ok || k != "due-soon" {
		t.Fatalf("due_at 临近应临期: got %q,%v", k, ok)
	}

	stageDue := map[string]any{"plan_date": "2026-10-13", "workbench_task": map[string]any{"id": "ws-1", "due_at": "2026-10-16"}}
	if k, ok := svc.chaseKindForTask(stageDue, now); !ok || k != "overdue" {
		t.Fatalf("日计划按 plan_date 判,不被阶段任务截止推迟: got %q,%v", k, ok)
	}

	slotOnly := map[string]any{"slot_end": now.Add(-time.Hour).Format(time.RFC3339), "created_at": now.Add(-time.Hour).Format(time.RFC3339)}
	if _, ok := svc.chaseKindForTask(slotOnly, now); ok {
		t.Fatalf("slot_end 不是截止")
	}

	stale := map[string]any{"last_update_at": now.Add(-30 * time.Hour).Format(time.RFC3339)}
	if k, ok := svc.chaseKindForTask(stale, now); !ok || k != "stale" {
		t.Fatalf("stale: got %q,%v want stale,true", k, ok)
	}

	escalate := map[string]any{
		"plan_date":       "2026-10-13",
		"last_chase_kind": "due-soon",
		"last_chased_at":  now.Add(-time.Hour).Format(time.RFC3339),
	}
	if k, ok := svc.chaseKindForTask(escalate, now); !ok || k != "overdue" {
		t.Fatalf("escalate: got %q,%v want overdue,true", k, ok)
	}

	cooled := map[string]any{
		"plan_date":       "2026-10-13",
		"last_chase_kind": "overdue",
		"last_chased_at":  now.Add(-time.Hour).Format(time.RFC3339),
	}
	if _, ok := svc.chaseKindForTask(cooled, now); ok {
		t.Fatalf("cooled: expected suppressed within cooldown")
	}

	shanghai := planTimelineLocation("CN")
	cnTask := map[string]any{"plan_date": "2026-10-14", "assignee": "cn_user"}
	deadline, ok := planChaseDeadline(cnTask, func(string) *time.Location { return shanghai })
	if !ok || !deadline.Equal(time.Date(2026, 10, 14, 18, 0, 0, 0, shanghai)) {
		t.Fatalf("中国员工截止应为当天 18:00 上海: %v %v", deadline, ok)
	}
}

func TestTaskDeleteRequiresCreatorOrAdmin(t *testing.T) {
	dir := t.TempDir()
	legacyTasksFile := filepath.Join(dir, "tasks.jsonl")
	if err := os.WriteFile(legacyTasksFile, []byte(`{"id":"task-1","message":"Follow up","status":"open","assignees":["alice"],"created_by":"manager","created_at":"2026-06-05T01:00:00Z"}`+"\n"), 0o600); err != nil {
		t.Fatalf("write tasks jsonl: %v", err)
	}
	svc, err := New(Config{
		TasksFile:        filepath.Join(dir, "tasks.json"),
		LegacyTasksFile:  legacyTasksFile,
		TaskCommentsFile: filepath.Join(dir, "task-comments.jsonl"),
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	denyReq := httptest.NewRequest(http.MethodDelete, "/api/tasks/task-1", nil)
	denyReq.Header.Set("X-JClaw-Username", "bob")
	denyRes := httptest.NewRecorder()
	handler.ServeHTTP(denyRes, denyReq)
	if !strings.Contains(denyRes.Body.String(), "管理员可以删除任务") {
		t.Fatalf("non-creator delete should be rejected, status=%d body=%s", denyRes.Code, denyRes.Body.String())
	}
	if task, found, _ := svc.findLegacyTask("task-1"); !found || stringFromAny(task["deleted_at"]) != "" || stringFromAny(task["status"]) == "cancelled" {
		t.Fatalf("task must remain untouched after rejected delete: found=%v task=%#v", found, task)
	}

	selfReq := httptest.NewRequest(http.MethodDelete, "/api/tasks/task-1", nil)
	selfReq.Header.Set("X-JClaw-Username", "alice")
	selfRes := httptest.NewRecorder()
	handler.ServeHTTP(selfRes, selfReq)
	if selfRes.Code != http.StatusOK || strings.Contains(selfRes.Body.String(), "error") {
		t.Fatalf("assignee self-delete should succeed: status=%d body=%s", selfRes.Code, selfRes.Body.String())
	}
	if task, found, _ := svc.findLegacyTask("task-1"); !found || stringFromAny(task["status"]) != "cancelled" {
		t.Fatalf("task should be soft-deleted by assignee: found=%v task=%#v", found, task)
	}

	okReq := httptest.NewRequest(http.MethodDelete, "/api/tasks/task-1", nil)
	okReq.Header.Set("X-JClaw-Username", "manager")
	okRes := httptest.NewRecorder()
	handler.ServeHTTP(okRes, okReq)
	if okRes.Code != http.StatusOK || !strings.Contains(okRes.Body.String(), `"ok":true`) {
		t.Fatalf("creator delete status=%d body=%s", okRes.Code, okRes.Body.String())
	}
	task, found, err := svc.findLegacyTask("task-1")
	if err != nil || !found {
		t.Fatalf("find task after delete found=%v err=%v", found, err)
	}
	if stringFromAny(task["status"]) != "cancelled" || stringFromAny(task["deleted_at"]) == "" || normalizeUsername(stringFromAny(task["deleted_by"])) != "manager" {
		t.Fatalf("creator soft delete not applied: %#v", task)
	}
}

func TestTaskSupervisorRatingFlow(t *testing.T) {
	dir := t.TempDir()
	legacyTasksFile := filepath.Join(dir, "tasks.jsonl")

	if err := os.WriteFile(legacyTasksFile, []byte(
		`{"id":"task-1","message":"Done thing","status":"done","assignees":["alice"],"created_by":"manager","created_at":"2026-06-01T00:00:00Z","completed_at":"2026-06-02T00:00:00Z"}`+"\n"+
			`{"id":"task-2","message":"Open thing","status":"open","assignees":["alice"],"created_by":"manager","created_at":"2026-06-01T00:00:00Z"}`+"\n",
	), 0o600); err != nil {
		t.Fatalf("write tasks jsonl: %v", err)
	}
	svc, err := New(Config{
		TasksFile:        filepath.Join(dir, "tasks.json"),
		LegacyTasksFile:  legacyTasksFile,
		TaskCommentsFile: filepath.Join(dir, "task-comments.jsonl"),
		SessionSecret:    "test-secret",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	handler := svc.Routes()

	rate := func(user, role, taskID, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/tasks/"+taskID+"/rate", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		addWorkerWebSession(t, req, user, role)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}

	if res := rate("alice", "", "task-1", `{"rating":5,"note":"自评"}`); res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "只有任务发起人或主管") {
		t.Fatalf("assignee rate: status=%d body=%s", res.Code, res.Body.String())
	}

	if res := rate("manager", "", "task-2", `{"rating":4}`); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "只有已完成任务") {
		t.Fatalf("open task rate: status=%d body=%s", res.Code, res.Body.String())
	}

	if res := rate("manager", "", "task-1", `{"rating":7}`); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "rating must be 1-5") {
		t.Fatalf("out-of-range rate: status=%d body=%s", res.Code, res.Body.String())
	}
	if res := rate("manager", "", "task-1", `{}`); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "rating required") {
		t.Fatalf("missing rating: status=%d body=%s", res.Code, res.Body.String())
	}

	res := rate("manager", "", "task-1", `{"rating":4,"note":"按时交付，质量过关"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("creator rate: status=%d body=%s", res.Code, res.Body.String())
	}
	var ok struct {
		OK     bool   `json:"ok"`
		Rating int    `json:"supervisor_rating"`
		Note   string `json:"supervisor_rating_note"`
		RaterB string `json:"supervisor_rated_by"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &ok); err != nil {
		t.Fatalf("decode rate body: %v", err)
	}
	if !ok.OK || ok.Rating != 4 || ok.Note != "按时交付，质量过关" || ok.RaterB != "manager" {
		t.Fatalf("rate response unexpected: %+v body=%s", ok, res.Body.String())
	}

	if res := rate("manager", "", "task-1", `{"rating":5,"note":""}`); res.Code != http.StatusOK {
		t.Fatalf("creator re-rate: status=%d body=%s", res.Code, res.Body.String())
	}

	if res := rate("boss", "system_admin", "task-1", `{"rating":3,"note":"复评"}`); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"supervisor_rated_by":"boss"`) {
		t.Fatalf("admin rate: status=%d body=%s", res.Code, res.Body.String())
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	addWorkerWebSession(t, listReq, "alice", "")
	listRes := httptest.NewRecorder()
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK {
		t.Fatalf("alice list status=%d body=%s", listRes.Code, listRes.Body.String())
	}
	if strings.Contains(listRes.Body.String(), "supervisor_rating") || strings.Contains(listRes.Body.String(), "supervisor_rated_by") {
		t.Fatalf("assignee saw supervisor rating fields: %s", listRes.Body.String())
	}

	listReq = httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	addWorkerWebSession(t, listReq, "manager", "")
	listRes = httptest.NewRecorder()
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK || !strings.Contains(listRes.Body.String(), `"supervisor_rating":3`) || !strings.Contains(listRes.Body.String(), `"supervisor_rated_by":"boss"`) {
		t.Fatalf("creator did not see rating: status=%d body=%s", listRes.Code, listRes.Body.String())
	}

	listReq = httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	addWorkerWebSession(t, listReq, "boss", "system_admin")
	listRes = httptest.NewRecorder()
	handler.ServeHTTP(listRes, listReq)
	if !strings.Contains(listRes.Body.String(), `"supervisor_rating":3`) {
		t.Fatalf("admin did not see rating: %s", listRes.Body.String())
	}
}

func TestTasksListHidesSoftDeletedTask(t *testing.T) {
	dir := t.TempDir()
	legacyTasksFile := filepath.Join(dir, "tasks.jsonl")
	lines := `{"id":"task-keep","message":"Keep","status":"open","assignees":["alice"],"created_by":"manager","created_at":"2026-06-05T01:00:00Z"}` + "\n" +
		`{"id":"task-del","message":"Deleted","status":"cancelled","assignees":["alice"],"created_by":"manager","created_at":"2026-06-05T02:00:00Z","deleted_at":"2026-06-06T00:00:00Z","deleted_by":"manager","deleted_mode":"soft","hard_deleted":false}` + "\n"
	if err := os.WriteFile(legacyTasksFile, []byte(lines), 0o600); err != nil {
		t.Fatalf("write tasks jsonl: %v", err)
	}
	svc, err := New(Config{TasksFile: filepath.Join(dir, "tasks.json"), LegacyTasksFile: legacyTasksFile})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	req := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	req.Header.Set("X-JClaw-Username", "manager")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", res.Code, res.Body.String())
	}
	body := res.Body.String()

	if strings.Contains(body, "task-del") {
		t.Fatalf("soft-deleted task must be hidden from list, body=%s", body)
	}
	if !strings.Contains(body, "task-keep") {
		t.Fatalf("normal task must remain in list, body=%s", body)
	}
}

func pushBySourceKind(t *testing.T, history []map[string]any, sourceKind string) map[string]any {
	t.Helper()
	var found map[string]any
	for _, entry := range history {
		if stringFromAny(mapFromAny(mapFromAny(entry["payload"])["data"])["source_kind"]) == sourceKind {
			if found != nil {
				t.Fatalf("source_kind=%s 出现了不止一条推送: %#v", sourceKind, history)
			}
			found = entry
		}
	}
	if found == nil {
		t.Fatalf("推送历史里没有 source_kind=%s: %#v", sourceKind, history)
	}
	return found
}

func waitPushHistory(t *testing.T, path string, want int) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var history []map[string]any
	for {
		var err error
		history, err = readPushHistoryFile(path)
		if err != nil {
			t.Fatalf("read push history: %v", err)
		}
		if len(history) >= want {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("push history length=%d want %d(等 3 秒仍未到): %#v", len(history), want, history)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(history) != want {
		t.Fatalf("push history length=%d want %d(多发了?): %#v", len(history), want, history)
	}
	return history
}
