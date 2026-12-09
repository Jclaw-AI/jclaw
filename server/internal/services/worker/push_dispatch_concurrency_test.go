package worker

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newPushDispatchTestService(t *testing.T) (*Service, *FilePushDeviceStore) {
	t.Helper()
	dir := t.TempDir()
	svc, err := New(Config{
		PushDevicesFile: filepath.Join(dir, "push-devices.json"),
		TasksFile:       filepath.Join(dir, "tasks.json"),
		RemindersFile:   filepath.Join(dir, "reminders.json"),
		PreferencesFile: filepath.Join(dir, "prefs.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	store, ok := svc.push.(*FilePushDeviceStore)
	if !ok {
		t.Fatalf("push store = %T, want file store", svc.push)
	}
	return svc, store
}

func registerTestVoIPToken(t *testing.T, store *FilePushDeviceStore, username, token, deviceID string) {
	t.Helper()
	if _, err := store.Register(context.Background(), PushRegistration{
		Username:       username,
		DeviceToken:    token,
		Platform:       "ios",
		Provider:       "apns-voip",
		Environment:    "production",
		InstallationID: deviceID,
		Metadata:       map[string]any{"device_id": deviceID, "push_type": "voip"},
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
}

func hexToken(i int) string { return fmt.Sprintf("%064x", i+1) }

func TestDispatchPushSendsTokensConcurrentlyWithPerTokenTimeout(t *testing.T) {
	prev := pushTokenSendTimeout
	pushTokenSendTimeout = 300 * time.Millisecond
	defer func() { pushTokenSendTimeout = prev }()

	svc, store := newPushDispatchTestService(t)
	stuck := hexToken(0)
	for i := 0; i < 10; i++ {
		registerTestVoIPToken(t, store, "tanaka", hexToken(i), fmt.Sprintf("device-%d", i))
	}
	var inFlight, maxInFlight atomic.Int32
	svc.pushTokenSender = func(ctx context.Context, token PushTokenRecord, _ PushPayload) error {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			old := maxInFlight.Load()
			if n <= old || maxInFlight.CompareAndSwap(old, n) {
				break
			}
		}
		if token.DeviceToken == stuck {
			<-ctx.Done()
			return ctx.Err()
		}
		time.Sleep(100 * time.Millisecond)
		return nil
	}

	start := time.Now()
	result := svc.dispatchPush(context.Background(), []string{"tanaka"}, PushPayload{Kind: "incoming-call", Title: "t", Body: "b"})
	elapsed := time.Since(start)

	if got := result["delivered"]; got != 9 {
		t.Fatalf("delivered = %v, want 9 (results=%v)", got, result["results"])
	}

	if elapsed > 800*time.Millisecond {
		t.Fatalf("dispatch took %s; tokens are not sent concurrently", elapsed)
	}
	if maxInFlight.Load() < 2 {
		t.Fatalf("max in-flight sends = %d, want concurrent sends", maxInFlight.Load())
	}
	results := result["results"].([]PushDeliveryResult)
	failed := 0
	for _, r := range results {
		if r.Username != "tanaka" {
			t.Fatalf("result username = %q, want tanaka", r.Username)
		}
		if r.Status == "failed" {
			failed++
			if r.Error != context.DeadlineExceeded.Error() {
				t.Fatalf("stuck token error = %q, want deadline exceeded", r.Error)
			}
		}
	}
	if failed != 1 {
		t.Fatalf("failed results = %d, want 1 (the stuck token)", failed)
	}
}

func TestDispatchPushInvalidatesRejectedTokenEvenAfterSendTimeoutBudget(t *testing.T) {
	svc, store := newPushDispatchTestService(t)
	registerTestVoIPToken(t, store, "aki", hexToken(1), "device-a")
	registerTestVoIPToken(t, store, "aki", hexToken(2), "device-b")
	var mu sync.Mutex
	sent := map[string]int{}
	svc.pushTokenSender = func(_ context.Context, token PushTokenRecord, _ PushPayload) error {
		mu.Lock()
		sent[token.DeviceToken]++
		mu.Unlock()
		if token.DeviceToken == hexToken(1) {
			return fmt.Errorf("%w: apns %d: %s", errPushTokenInvalid, http.StatusGone, `{"reason":"Unregistered"}`)
		}
		return nil
	}
	result := svc.dispatchPush(context.Background(), []string{"aki"}, PushPayload{Kind: "incoming-call"})
	if got := result["delivered"]; got != 1 {
		t.Fatalf("delivered = %v, want 1", got)
	}
	invalidated := false
	for _, r := range result["results"].([]PushDeliveryResult) {
		invalidated = invalidated || r.Invalidated
	}
	if !invalidated {
		t.Fatalf("410 token was not invalidated: %v", result["results"])
	}
	tokens, err := store.TokensForUser(context.Background(), "aki")
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 1 || tokens[0].DeviceToken != hexToken(2) {
		t.Fatalf("remaining tokens = %+v, want only the valid one", tokens)
	}
}

func TestDedupeSupersededPushTokensKeepsNewestPerDevice(t *testing.T) {
	tokens := []PushTokenRecord{
		{DeviceToken: "new-voip", Provider: "apns-voip", Environment: "production", InstallationID: "dev-1"},
		{DeviceToken: "old-voip", Provider: "apns-voip", Environment: "production", InstallationID: "dev-1"},
		{DeviceToken: "alert", Provider: "apns", Environment: "production", InstallationID: "dev-1"},
		{DeviceToken: "sandbox-voip", Provider: "apns-voip", Environment: "development", InstallationID: "dev-1"},
		{DeviceToken: "other-device", Provider: "apns-voip", Environment: "production", Metadata: map[string]any{"device_id": "dev-2"}},
		{DeviceToken: "no-device-a", Provider: "fcm"},
		{DeviceToken: "no-device-b", Provider: "fcm"},
	}
	got := []string{}
	for _, token := range dedupeSupersededPushTokens(tokens) {
		got = append(got, token.DeviceToken)
	}
	want := []string{"new-voip", "alert", "sandbox-voip", "other-device", "no-device-a", "no-device-b"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("deduped = %v, want %v", got, want)
	}
}

func TestFilePushStoreRegisterSupersedesOldTokenOnSameDevice(t *testing.T) {
	_, store := newPushDispatchTestService(t)
	registerTestVoIPToken(t, store, "tanaka", hexToken(1), "device-1")
	registerTestVoIPToken(t, store, "tanaka", hexToken(2), "device-1")
	registerTestVoIPToken(t, store, "tanaka", hexToken(3), "device-2")

	registerTestVoIPToken(t, store, "tanaka", hexToken(4), "voip:"+hexToken(4))
	registerTestVoIPToken(t, store, "tanaka", hexToken(5), "voip:"+hexToken(5))
	tokens, err := store.TokensForUser(context.Background(), "tanaka")
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, token := range tokens {
		got = append(got, token.DeviceToken)
	}
	want := []string{hexToken(5), hexToken(4), hexToken(3), hexToken(2)}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("tokens = %v, want %v (newest first, device-1 old token superseded)", got, want)
	}
}

func TestPushProviderHTTPClientHasHTTP2HealthCheck(t *testing.T) {
	transport, ok := pushProviderHTTPClient.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport = %T", pushProviderHTTPClient.Transport)
	}
	if transport.Protocols == nil || !transport.Protocols.HTTP2() || !transport.Protocols.HTTP1() {
		t.Fatalf("push provider transport protocols = %v, want HTTP/1 and HTTP/2", transport.Protocols)
	}
	if transport.HTTP2 == nil || transport.HTTP2.SendPingTimeout <= 0 || transport.HTTP2.PingTimeout <= 0 {
		t.Fatal("push provider transport is not configured for HTTP/2 with health checks")
	}
}
