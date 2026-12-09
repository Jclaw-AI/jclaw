package call

import (
	"bytes"
	"io"
	"net/http"
	"testing"
	"time"
)

func signLiveKitWebhookRequest(t *testing.T, svc *Service, req *http.Request) *http.Request {
	t.Helper()
	if svc.config.LiveKitAPIKey == "" {
		svc.config.LiveKitAPIKey = "test-livekit-key"
	}
	if svc.config.LiveKitAPISecret == "" {
		svc.config.LiveKitAPISecret = "test-livekit-secret"
	}
	body, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("read webhook body: %v", err)
	}
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.Header.Set("Authorization", signLiveKitWebhookToken(svc.config.LiveKitAPIKey, svc.config.LiveKitAPISecret, body, time.Now()))
	return req
}
