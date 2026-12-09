package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func newQRTestService(t *testing.T) *Service {
	t.Helper()
	svc, err := New(Config{SessionSecret: "qr-test-secret", SessionTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	svc.qrLogin = newMemoryQRLoginStore()
	svc.identity = staticIdentityRepository{info: SessionInfo{UID: "u-alice", Username: "alice", DisplayName: "Alice", Email: "alice@example.com"}}
	return svc
}

func qrTestMobileToken(t *testing.T, svc *Service) string {
	t.Helper()
	token, _, err := svc.signAndRegisterSession(context.Background(), nil, SessionPayload{UID: "u-alice", Username: "alice", Email: "alice@example.com", Roles: "member", MattermostTokenEnc: "encrypted", AuthMethod: "password"}, loginClientFields{Platform: "ios", DeviceID: "iphone-1", ClientName: "JClaw iOS"})
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func performQRJSON(t *testing.T, handler http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func decodeQRBody(t *testing.T, rr *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %d %q: %v", rr.Code, rr.Body.String(), err)
	}
	return v
}

func createQRTestChallenge(t *testing.T, svc *Service) (string, string, string) {
	t.Helper()
	rr := performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges", `{"client_platform":"web","device_id":"browser-1","client_name":"Chrome"}`, nil)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create=%d %s", rr.Code, rr.Body.String())
	}
	body := decodeQRBody(t, rr)
	payload, _ := url.Parse(body["qr_payload"].(string))
	token := payload.Query().Get("token")
	return body["challenge_id"].(string), token, body["redeem_token"].(string)
}

func approveQRTestChallenge(t *testing.T, svc *Service) (string, string) {
	t.Helper()
	id, scanToken, verifier := createQRTestChallenge(t, svc)
	mobile := qrTestMobileToken(t, svc)
	headers := map[string]string{"X-JClaw-Session": mobile}
	rr := performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/scan", `{"scan_token":"`+scanToken+`"}`, headers)
	if rr.Code != http.StatusOK {
		t.Fatalf("scan=%d %s", rr.Code, rr.Body.String())
	}
	display := decodeQRBody(t, rr)["challenge"].(map[string]any)["display_code"].(string)
	rr = performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/approve", `{"scan_token":"`+scanToken+`","display_code":"`+display+`"}`, headers)
	if rr.Code != http.StatusOK {
		t.Fatalf("approve=%d %s", rr.Code, rr.Body.String())
	}
	return id, verifier
}

func TestQRLoginFullLifecycleAndReplayProtection(t *testing.T) {
	svc := newQRTestService(t)
	id, scanToken, verifier := createQRTestChallenge(t, svc)
	mobile := qrTestMobileToken(t, svc)
	headers := map[string]string{"X-JClaw-Session": mobile}
	rr := performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/scan", `{"scan_token":"`+scanToken+`"}`, headers)
	if rr.Code != http.StatusOK {
		t.Fatalf("scan=%d %s", rr.Code, rr.Body.String())
	}
	display := decodeQRBody(t, rr)["challenge"].(map[string]any)["display_code"].(string)
	rr = performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/approve", `{"scan_token":"`+scanToken+`","display_code":"`+display+`"}`, headers)
	if rr.Code != http.StatusOK {
		t.Fatalf("approve=%d %s", rr.Code, rr.Body.String())
	}
	rr = performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges/"+id+"/redeem", "", map[string]string{"X-JClaw-QR-Verifier": verifier})
	if rr.Code != http.StatusOK {
		t.Fatalf("redeem=%d %s", rr.Code, rr.Body.String())
	}
	body := decodeQRBody(t, rr)
	if body["status"] != qrStatusConsumed {
		t.Fatalf("status=%v", body["status"])
	}
	user := body["user"].(map[string]any)
	if user["username"] != "alice" || user["client_platform"] != "web" || user["device_id"] != "browser-1" {
		t.Fatalf("user=%v", user)
	}
	rr = performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges/"+id+"/redeem", "", map[string]string{"X-JClaw-QR-Verifier": verifier})
	if rr.Code != http.StatusConflict {
		t.Fatalf("replay=%d %s", rr.Code, rr.Body.String())
	}
}

func TestQRLoginRejectsWrongBindingAndRequiresMobileSession(t *testing.T) {
	svc := newQRTestService(t)
	id, scanToken, _ := createQRTestChallenge(t, svc)
	rr := performQRJSON(t, svc.Routes(), http.MethodGet, "/api/auth/qr/challenges/"+id+"/status", "", map[string]string{"X-JClaw-QR-Verifier": "wrong"})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status=%d", rr.Code)
	}
	rr = performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/scan", `{"scan_token":"`+scanToken+`"}`, nil)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("scan=%d", rr.Code)
	}
}

func TestQRLoginDenyPreventsApproval(t *testing.T) {
	svc := newQRTestService(t)
	_, scanToken, _ := createQRTestChallenge(t, svc)
	mobile := qrTestMobileToken(t, svc)
	h := map[string]string{"X-JClaw-Session": mobile}
	if rr := performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/scan", `{"scan_token":"`+scanToken+`"}`, h); rr.Code != 200 {
		t.Fatal(rr.Body.String())
	}
	if rr := performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/deny", `{"scan_token":"`+scanToken+`"}`, h); rr.Code != 200 {
		t.Fatal(rr.Body.String())
	}
	rr := performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/approve", `{"scan_token":"`+scanToken+`","display_code":"000000"}`, h)
	if rr.Code != http.StatusConflict {
		t.Fatalf("approve after deny=%d", rr.Code)
	}
}

func TestQRStoreExpiresAndAllowsOnlyOneConcurrentConsumer(t *testing.T) {
	store := newMemoryQRLoginStore()
	expired := qrLoginChallenge{ID: "expired", Status: qrStatusPending, ExpiresAt: time.Now().Add(-time.Second)}
	_ = store.Create(context.Background(), expired, "hash", time.Second, "ip", "device")
	if _, err := store.ByID(context.Background(), expired.ID); !errors.Is(err, errQRExpired) {
		t.Fatalf("expired err=%v", err)
	}
	c := qrLoginChallenge{ID: "race", Status: qrStatusApproved, ExpiresAt: time.Now().Add(time.Minute)}
	_ = store.Create(context.Background(), c, "race-hash", time.Minute, "ip", "device")
	var won atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := store.Transition(context.Background(), c.ID, []string{qrStatusApproved}, func(x *qrLoginChallenge) error { x.Status = qrStatusConsumed; return nil }); err == nil {
				won.Add(1)
			}
		}()
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("consumers=%d", won.Load())
	}
}

func TestQRCreateRejectsCrossSiteAndUnsupportedPlatform(t *testing.T) {
	svc := newQRTestService(t)
	rr := performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges", `{"client_platform":"web"}`, map[string]string{"Sec-Fetch-Site": "cross-site"})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("cross-site=%d", rr.Code)
	}
	rr = performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges", `{"client_platform":"ios"}`, nil)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("ios target=%d", rr.Code)
	}
}

func TestQRCreateAcceptsConfiguredPublicOriginBehindProxy(t *testing.T) {
	svc := newQRTestService(t)
	svc.config.PublicURL = "https://jclaw.example.com/"
	headers := map[string]string{
		"Origin":         "https://jclaw.example.com:443",
		"Sec-Fetch-Site": "same-origin",
	}
	rr := performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges", `{"client_platform":"web","device_id":"browser-1"}`, headers)
	if rr.Code != http.StatusCreated {
		t.Fatalf("configured public origin=%d %s", rr.Code, rr.Body.String())
	}
}

func TestQRCreateRejectsForgedPublicOrigins(t *testing.T) {
	tests := []struct {
		name      string
		origin    string
		fetchSite string
	}{
		{name: "lookalike host", origin: "https://jclaw.example.com.evil.example"},
		{name: "userinfo", origin: "https://jclaw.example.com@evil.example"},
		{name: "wrong scheme", origin: "http://jclaw.example.com"},
		{name: "wrong port", origin: "https://jclaw.example.com:444"},
		{name: "origin with path", origin: "https://jclaw.example.com/forged"},
		{name: "cross-site metadata overrides origin", origin: "https://jclaw.example.com", fetchSite: "cross-site"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := newQRTestService(t)
			svc.config.PublicURL = "https://jclaw.example.com"
			headers := map[string]string{"Origin": tc.origin}
			if tc.fetchSite != "" {
				headers["Sec-Fetch-Site"] = tc.fetchSite
			}
			rr := performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges", `{"client_platform":"web","device_id":"browser-1"}`, headers)
			if rr.Code != http.StatusForbidden {
				t.Fatalf("origin %q=%d %s", tc.origin, rr.Code, rr.Body.String())
			}
		})
	}
}

func TestSameSiteQRRequestAcceptsCurrentRequestOrigin(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "https://auth.example.test/api/auth/qr/challenges", nil)
	req.Header.Set("Origin", "https://AUTH.example.test:443")
	if !sameSiteQRRequest(req, "https://jclaw.example.com") {
		t.Fatal("same request origin was rejected")
	}
}

func TestQRCreateRateLimitAndCapacityFailBeforeAudit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(*memoryQRLoginStore)
		want    int
	}{
		{name: "device rate", want: http.StatusTooManyRequests, prepare: func(store *memoryQRLoginStore) {
			store.deviceLimit = 1
			store.createCounts["device:"+hashQRSecret("browser-1")] = memoryQRCreateWindow{started: time.Now(), count: 1}
		}},
		{name: "global capacity", want: http.StatusServiceUnavailable, prepare: func(store *memoryQRLoginStore) {
			store.capacity = 1
			store.items["existing"] = qrLoginChallenge{ID: "existing", ExpiresAt: time.Now().Add(time.Minute)}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := newQRTestService(t)
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			svc.db = db
			store := svc.qrLogin.(*memoryQRLoginStore)
			tc.prepare(store)
			rr := performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges", `{"client_platform":"web","device_id":"browser-1"}`, nil)
			if rr.Code != tc.want {
				t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
			}
			if tc.want == http.StatusTooManyRequests && rr.Header().Get("Retry-After") != "60" {
				t.Fatalf("retry-after=%q", rr.Header().Get("Retry-After"))
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatalf("rate/capacity rejection wrote audit DB: %v", err)
			}
		})
	}
}

func TestQRRedeemTemporaryIssuerFailureCanRetry(t *testing.T) {
	svc := newQRTestService(t)
	id, verifier := approveQRTestChallenge(t, svc)
	realIssuer := svc.signSessionOnly
	var calls atomic.Int32
	svc.qrSessionIssuer = func(ctx context.Context, r *http.Request, payload SessionPayload, fields loginClientFields) (string, SessionPayload, error) {
		if calls.Add(1) == 1 {
			return "", SessionPayload{}, errors.New("temporary signer failure")
		}
		return realIssuer(ctx, r, payload, fields)
	}
	headers := map[string]string{"X-JClaw-QR-Verifier": verifier}
	rr := performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges/"+id+"/redeem", "", headers)
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("first=%d %s", rr.Code, rr.Body.String())
	}
	c, err := svc.qrLogin.ByID(context.Background(), id)
	if err != nil || c.Status != qrStatusApproved {
		t.Fatalf("after failure status=%s err=%v", c.Status, err)
	}
	rr = performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges/"+id+"/redeem", "", headers)
	if rr.Code != http.StatusOK {
		t.Fatalf("retry=%d %s", rr.Code, rr.Body.String())
	}
	if calls.Load() != 2 {
		t.Fatalf("issuer calls=%d", calls.Load())
	}
}

func TestQRRedeemConcurrentRequestsIssueExactlyOneSession(t *testing.T) {
	svc := newQRTestService(t)
	id, verifier := approveQRTestChallenge(t, svc)
	realIssuer := svc.signSessionOnly
	var calls atomic.Int32
	svc.qrSessionIssuer = func(ctx context.Context, r *http.Request, payload SessionPayload, fields loginClientFields) (string, SessionPayload, error) {
		calls.Add(1)
		time.Sleep(20 * time.Millisecond)
		return realIssuer(ctx, r, payload, fields)
	}
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rr := performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges/"+id+"/redeem", "", map[string]string{"X-JClaw-QR-Verifier": verifier})
			if rr.Code == http.StatusOK {
				successes.Add(1)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 || calls.Load() != 1 {
		t.Fatalf("successes=%d issuer_calls=%d", successes.Load(), calls.Load())
	}
}

type failConsumeQRStore struct {
	*memoryQRLoginStore
	failed atomic.Bool
}

func (s *failConsumeQRStore) Transition(ctx context.Context, id string, expected []string, mutate func(*qrLoginChallenge) error) (qrLoginChallenge, error) {
	return s.memoryQRLoginStore.Transition(ctx, id, expected, func(challenge *qrLoginChallenge) error {
		if err := mutate(challenge); err != nil {
			return err
		}
		if challenge.Status == qrStatusConsumed && s.failed.CompareAndSwap(false, true) {
			return errors.New("redis completion failure")
		}
		return nil
	})
}

func TestQRRedeemRevokesIssuedSessionWhenFinalTransitionFails(t *testing.T) {
	svc := newQRTestService(t)
	id, verifier := approveQRTestChallenge(t, svc)
	svc.qrLogin = &failConsumeQRStore{memoryQRLoginStore: svc.qrLogin.(*memoryQRLoginStore)}
	var revoked atomic.Int32
	svc.qrSessionRevoker = func(_ context.Context, target SessionPayload) {
		if target.SessionID == "" {
			t.Error("issued target session id is empty")
		}
		revoked.Add(1)
	}
	rr := performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges/"+id+"/redeem", "", map[string]string{"X-JClaw-QR-Verifier": verifier})
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("redeem=%d %s", rr.Code, rr.Body.String())
	}
	if revoked.Load() != 1 {
		t.Fatalf("revocations=%d", revoked.Load())
	}
	challenge, err := svc.qrLogin.ByID(context.Background(), id)
	if err != nil || challenge.Status != qrStatusApproved {
		t.Fatalf("status after completion failure=%q err=%v", challenge.Status, err)
	}
	rr = performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges/"+id+"/redeem", "", map[string]string{"X-JClaw-QR-Verifier": verifier})
	if rr.Code != http.StatusOK {
		t.Fatalf("retry=%d %s", rr.Code, rr.Body.String())
	}
}

func TestQRRedeemRestoreSurvivesCancelledRequestContext(t *testing.T) {
	svc := newQRTestService(t)
	id, verifier := approveQRTestChallenge(t, svc)
	ctx, cancel := context.WithCancel(context.Background())
	svc.qrSessionIssuer = func(context.Context, *http.Request, SessionPayload, loginClientFields) (string, SessionPayload, error) {
		cancel()
		return "", SessionPayload{}, errors.New("request disconnected")
	}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/qr/challenges/"+id+"/redeem", nil).WithContext(ctx)
	req.Header.Set("X-JClaw-QR-Verifier", verifier)
	rr := httptest.NewRecorder()
	svc.Routes().ServeHTTP(rr, req)
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("redeem=%d %s", rr.Code, rr.Body.String())
	}
	challenge, err := svc.qrLogin.ByID(context.Background(), id)
	if err != nil || challenge.Status != qrStatusApproved {
		t.Fatalf("status=%q err=%v", challenge.Status, err)
	}
}

type failRestoreQRStore struct {
	*memoryQRLoginStore
	failed atomic.Bool
}

func (s *failRestoreQRStore) Transition(ctx context.Context, id string, expected []string, mutate func(*qrLoginChallenge) error) (qrLoginChallenge, error) {
	return s.memoryQRLoginStore.Transition(ctx, id, expected, func(challenge *qrLoginChallenge) error {
		if err := mutate(challenge); err != nil {
			return err
		}
		if challenge.Status == qrStatusApproved && containsQRStatus(expected, qrStatusRedeeming) && s.failed.CompareAndSwap(false, true) {
			return errors.New("redis restore unavailable")
		}
		return nil
	})
}

func TestQRRedeemStaleLeaseRecoversAfterRestoreFailure(t *testing.T) {
	svc := newQRTestService(t)
	id, verifier := approveQRTestChallenge(t, svc)
	store := &failRestoreQRStore{memoryQRLoginStore: svc.qrLogin.(*memoryQRLoginStore)}
	svc.qrLogin = store
	realIssuer := svc.signSessionOnly
	var calls atomic.Int32
	svc.qrSessionIssuer = func(ctx context.Context, r *http.Request, payload SessionPayload, fields loginClientFields) (string, SessionPayload, error) {
		if calls.Add(1) == 1 {
			return "", SessionPayload{}, errors.New("temporary issuer failure")
		}
		return realIssuer(ctx, r, payload, fields)
	}
	headers := map[string]string{"X-JClaw-QR-Verifier": verifier}
	rr := performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges/"+id+"/redeem", "", headers)
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("first=%d %s", rr.Code, rr.Body.String())
	}
	store.mu.Lock()
	challenge := store.items[id]
	if challenge.Status != qrStatusRedeeming {
		store.mu.Unlock()
		t.Fatalf("status=%q", challenge.Status)
	}
	challenge.ClaimedAt = time.Now().Add(-qrRedeemingLease - time.Millisecond)
	store.items[id] = challenge
	store.mu.Unlock()
	rr = performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges/"+id+"/redeem", "", headers)
	if rr.Code != http.StatusOK {
		t.Fatalf("retry=%d %s", rr.Code, rr.Body.String())
	}
	if calls.Load() != 2 {
		t.Fatalf("issuer calls=%d", calls.Load())
	}
}

func TestQRRedeemFencingRejectsOldOwnerAfterLeaseTakeover(t *testing.T) {
	svc := newQRTestService(t)
	id, verifier := approveQRTestChallenge(t, svc)
	realIssuer := svc.signSessionOnly
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var issuerCalls atomic.Int32
	svc.qrSessionIssuer = func(ctx context.Context, r *http.Request, payload SessionPayload, fields loginClientFields) (string, SessionPayload, error) {
		call := issuerCalls.Add(1)
		if call == 1 {
			close(firstStarted)
			<-releaseFirst
		}
		return realIssuer(ctx, r, payload, fields)
	}
	var registrations atomic.Int32
	svc.qrSessionRegistrar = func(context.Context, *http.Request, SessionPayload) error {
		registrations.Add(1)
		return nil
	}
	var revocations atomic.Int32
	svc.qrSessionRevoker = func(context.Context, SessionPayload) { revocations.Add(1) }
	headers := map[string]string{"X-JClaw-QR-Verifier": verifier}
	oldResult := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		oldResult <- performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges/"+id+"/redeem", "", headers)
	}()
	<-firstStarted
	store := svc.qrLogin.(*memoryQRLoginStore)
	store.mu.Lock()
	challenge := store.items[id]
	oldClaimID := challenge.ClaimID
	challenge.ClaimedAt = time.Now().Add(-qrRedeemingLease - time.Millisecond)
	store.items[id] = challenge
	store.mu.Unlock()
	newResult := performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges/"+id+"/redeem", "", headers)
	if newResult.Code != http.StatusOK {
		t.Fatalf("new owner=%d %s", newResult.Code, newResult.Body.String())
	}
	close(releaseFirst)
	oldResponse := <-oldResult
	if oldResponse.Code != http.StatusConflict {
		t.Fatalf("old owner=%d %s", oldResponse.Code, oldResponse.Body.String())
	}
	final, err := svc.qrLogin.ByID(context.Background(), id)
	if err != nil || final.Status != qrStatusConsumed {
		t.Fatalf("final=%q err=%v", final.Status, err)
	}
	if final.ClaimID == oldClaimID && oldClaimID != "" {
		t.Fatal("old claim retained ownership")
	}
	if registrations.Load() != 1 {
		t.Fatalf("valid session registrations=%d", registrations.Load())
	}
	if revocations.Load() != 0 {
		t.Fatalf("old owner revoked session count=%d", revocations.Load())
	}
}

func TestQRRedeemCommittingCannotBeTakenOverAfterRedeemingLease(t *testing.T) {
	svc := newQRTestService(t)
	id, verifier := approveQRTestChallenge(t, svc)
	registrarStarted := make(chan struct{})
	releaseRegistrar := make(chan struct{})
	var registrations atomic.Int32
	svc.qrSessionRegistrar = func(ctx context.Context, r *http.Request, target SessionPayload) error {
		registrations.Add(1)
		close(registrarStarted)
		<-releaseRegistrar
		return svc.registerSignedSession(ctx, r, target)
	}
	headers := map[string]string{"X-JClaw-QR-Verifier": verifier}
	ownerResult := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		ownerResult <- performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges/"+id+"/redeem", "", headers)
	}()
	<-registrarStarted
	time.Sleep(qrRedeemingLease + 100*time.Millisecond)
	contender := performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges/"+id+"/redeem", "", headers)
	if contender.Code != http.StatusConflict {
		t.Fatalf("contender=%d %s", contender.Code, contender.Body.String())
	}
	close(releaseRegistrar)
	owner := <-ownerResult
	if owner.Code != http.StatusOK {
		t.Fatalf("owner=%d %s", owner.Code, owner.Body.String())
	}
	body := decodeQRBody(t, owner)
	rawCookie, _ := body["session_cookie"].(string)
	token := strings.TrimPrefix(rawCookie, sessionCookieName+"=")
	payload, valid := svc.session.Verify(token)
	if !valid || payload.SessionID == "" {
		t.Fatalf("issued token invalid payload=%+v", payload)
	}
	if registrations.Load() != 1 {
		t.Fatalf("registrations=%d", registrations.Load())
	}
}

func TestQRStatusRequiresRestartWhenCommittingStalls(t *testing.T) {
	svc := newQRTestService(t)
	id, verifier := approveQRTestChallenge(t, svc)
	store := svc.qrLogin.(*memoryQRLoginStore)
	store.mu.Lock()
	challenge := store.items[id]
	challenge.Status = qrStatusCommitting
	challenge.ClaimID = "abandoned-owner"
	challenge.ClaimedAt = time.Now().Add(-qrCommittingClientTimeout - time.Second)
	store.items[id] = challenge
	store.mu.Unlock()
	headers := map[string]string{"X-JClaw-QR-Verifier": verifier}
	status := performQRJSON(t, svc.Routes(), http.MethodGet, "/api/auth/qr/challenges/"+id+"/status", "", headers)
	if status.Code != http.StatusOK {
		t.Fatalf("status=%d %s", status.Code, status.Body.String())
	}
	body := decodeQRBody(t, status)
	if body["status"] != qrStatusExpired || body["restart_required"] != true {
		t.Fatalf("body=%v", body)
	}
	redeem := performQRJSON(t, svc.Routes(), http.MethodPost, "/api/auth/qr/challenges/"+id+"/redeem", "", headers)
	if redeem.Code != http.StatusConflict {
		t.Fatalf("redeem=%d %s", redeem.Code, redeem.Body.String())
	}
	stored, err := svc.qrLogin.ByID(context.Background(), id)
	if err != nil || stored.Status != qrStatusCommitting {
		t.Fatalf("stored=%q err=%v", stored.Status, err)
	}
}
