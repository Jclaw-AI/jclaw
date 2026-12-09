package call

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLiveKitWebhookRoutesRejectUnsignedAndForgedEvents(t *testing.T) {
	const key, secret = "lk-key", "lk-secret"
	body := `{"event":"room_finished","room":{"name":"jclaw-channel1"}}`
	now := time.Now()
	cases := []struct {
		name string
		auth string
		send string
	}{
		{"missing token", "", body},
		{"wrong secret", signLiveKitWebhookToken(key, "other-secret", []byte(body), now), body},
		{"wrong issuer", signLiveKitWebhookToken("other-key", secret, []byte(body), now), body},
		{"body swapped after signing", signLiveKitWebhookToken(key, secret, []byte(`{"event":"room_started"}`), now), body},
		{"expired", signLiveKitWebhookToken(key, secret, []byte(body), now.Add(-time.Hour)), body},
		{"garbage", "not-a-jwt", body},
	}
	for _, path := range []string{"/api/livekit/webhook", "/api/livekit/calls-bridge-webhook"} {
		for _, tc := range cases {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				svc := &Service{config: Config{LiveKitAPIKey: key, LiveKitAPISecret: secret}}
				req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(tc.send))
				if tc.auth != "" {
					req.Header.Set("Authorization", tc.auth)
				}
				res := httptest.NewRecorder()
				svc.Routes().ServeHTTP(res, req)
				if res.Code != http.StatusUnauthorized {
					t.Fatalf("status = %d, want 401; body=%s", res.Code, res.Body.String())
				}
			})
		}
	}
}

func TestLiveKitWebhookAcceptsLiveKitSignedEvent(t *testing.T) {
	const key, secret = "lk-key", "lk-secret"
	body := `{"event":"room_started","room":{"name":"room-nobody-tracks"}}`
	for _, prefix := range []string{"", "Bearer "} {
		svc := &Service{config: Config{LiveKitAPIKey: key, LiveKitAPISecret: secret}}
		req := httptest.NewRequest(http.MethodPost, "/api/livekit/webhook", strings.NewReader(body))
		req.Header.Set("Authorization", prefix+signLiveKitWebhookToken(key, secret, []byte(body), time.Now()))
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "unknown-room") {
			t.Fatalf("prefix %q: status=%d body=%s", prefix, res.Code, res.Body.String())
		}
	}
}

func TestLiveKitWebhookFailsClosedWithoutCredentials(t *testing.T) {
	svc := &Service{config: Config{}}
	body := `{"event":"room_finished","room":{"name":"jclaw-channel1"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/livekit/webhook", strings.NewReader(body))
	req.Header.Set("Authorization", signLiveKitWebhookToken("", "", []byte(body), time.Now()))
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", res.Code)
	}
}
