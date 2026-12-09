package chat

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func (m *memChatPushStore) SetWebhook(_ context.Context, username string, enabled bool, url string) (chatPushSubscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sub := m.rows[username]
	sub.Username, sub.WebhookEnabled, sub.WebhookURL = username, enabled, url
	m.rows[username] = sub
	return sub, nil
}

func (m *memChatPushStore) SetWebhookSecret(_ context.Context, username, enc, hint string, issued time.Time) (chatPushSubscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sub := m.rows[username]
	sub.Username, sub.WebhookSecretEnc, sub.WebhookSecretHint, sub.WebhookSecretIssuedAt = username, enc, hint, issued
	m.rows[username] = sub
	return sub, nil
}

func (m *memChatPushStore) WebhookActiveUsernames(context.Context) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []string{}
	for u, sub := range m.rows {
		if sub.Enabled && sub.WebhookEnabled {
			out = append(out, u)
		}
	}
	sort.Strings(out)
	return out, nil
}

func (m *memChatPushStore) EnqueueDelivery(_ context.Context, d chatPushDelivery, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.deliveries {
		if existing.Username == d.Username && existing.MessageID == d.MessageID {
			return false, nil
		}
	}
	m.nextID++
	d.ID, d.Status, d.Attempts, d.NextAttemptAt, d.CreatedAt = m.nextID, "pending", 0, now, now
	m.deliveries = append(m.deliveries, d)
	return true, nil
}

func (m *memChatPushStore) ClaimDueDeliveries(_ context.Context, now, leaseUntil time.Time, limit int) ([]chatPushDelivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []chatPushDelivery{}
	for i := range m.deliveries {
		d := &m.deliveries[i]
		if len(out) >= limit {
			break
		}
		if d.Status == "pending" && !d.NextAttemptAt.After(now) {
			d.NextAttemptAt = leaseUntil
			out = append(out, *d)
		}
	}
	return out, nil
}

func (m *memChatPushStore) FinishDelivery(_ context.Context, d chatPushDelivery) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.deliveries {
		if m.deliveries[i].ID == d.ID {
			m.deliveries[i] = d
			return nil
		}
	}
	return errors.New("no such delivery")
}

func (m *memChatPushStore) ListDeliveries(_ context.Context, username, status string, limit int) ([]chatPushDelivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []chatPushDelivery{}
	for i := len(m.deliveries) - 1; i >= 0 && len(out) < limit; i-- {
		d := m.deliveries[i]
		if d.Username == username && (status == "" || d.Status == status) {
			out = append(out, d)
		}
	}
	return out, nil
}

func (m *memChatPushStore) DeliveryStats(_ context.Context, username string, now time.Time) (chatPushDeliveryStats, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var st chatPushDeliveryStats
	for _, d := range m.deliveries {
		if d.Username != username {
			continue
		}
		switch {
		case d.Status == "pending":
			st.Pending++
		case d.Status == "failed" && !d.CreatedAt.Before(now.Add(-24*time.Hour)):
			st.Failed24h++
		}
		if d.DeliveredAt.After(st.LastDeliveredAt) {
			st.LastDeliveredAt = d.DeliveredAt
		}
	}
	return st, nil
}

func (m *memChatPushStore) CleanupDeliveries(_ context.Context, before time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.deliveries[:0]
	var removed int64
	for _, d := range m.deliveries {
		if d.CreatedAt.Before(before) {
			removed++
			continue
		}
		kept = append(kept, d)
	}
	m.deliveries = kept
	return removed, nil
}

func (m *memChatPushStore) snapshot() []chatPushDelivery {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]chatPushDelivery(nil), m.deliveries...)
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time          { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *fakeClock) Advance(d time.Duration) { c.mu.Lock(); c.now = c.now.Add(d); c.mu.Unlock() }

type webhookReceiver struct {
	server   *httptest.Server
	hits     atomic.Int32
	mu       sync.Mutex
	requests []*capturedWebhook
	status   atomic.Int32
}

type capturedWebhook struct {
	header http.Header
	body   []byte
}

func newWebhookReceiver(t *testing.T) *webhookReceiver {
	t.Helper()
	rcv := &webhookReceiver{}
	rcv.status.Store(http.StatusOK)
	rcv.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rcv.hits.Add(1)
		rcv.mu.Lock()
		rcv.requests = append(rcv.requests, &capturedWebhook{header: r.Header.Clone(), body: body})
		rcv.mu.Unlock()
		w.WriteHeader(int(rcv.status.Load()))
	}))
	t.Cleanup(rcv.server.Close)
	return rcv
}

func (r *webhookReceiver) last(t *testing.T) *capturedWebhook {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.requests) == 0 {
		t.Fatal("接收方没收到任何请求")
	}
	return r.requests[len(r.requests)-1]
}

func testVaultKey(t *testing.T) string {
	t.Helper()
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(key[:])
}

type webhookEnv struct {
	*pushTestEnv
	rcv   *webhookReceiver
	clock *fakeClock
}

func newWebhookEnv(t *testing.T, mmEvents []map[string]any) *webhookEnv {
	t.Helper()
	base := newPushTestEnv(t, mmEvents)
	rcv := newWebhookReceiver(t)
	pool := x509.NewCertPool()
	pool.AddCert(rcv.server.Certificate())
	clock := &fakeClock{now: time.Date(2026, 10, 6, 5, 0, 0, 0, time.UTC)}
	base.svc.config.VaultKey = testVaultKey(t)
	base.svc.config.PushWebhookAllowedHosts = []string{"127.0.0.1"}
	base.svc.pushWebhookTLS = &tls.Config{RootCAs: pool}
	base.svc.pushNow = clock.Now
	return &webhookEnv{pushTestEnv: base, rcv: rcv, clock: clock}
}

func (e *webhookEnv) configure(t *testing.T) string {
	t.Helper()
	if res, out := e.do(t, http.MethodPut, "/api/chat/push/settings", `{"enabled":true}`, pushTestBoss, "boss"); res.StatusCode != http.StatusOK {
		t.Fatalf("开推送 %d %v", res.StatusCode, out)
	}
	res, out := e.do(t, http.MethodPost, "/api/chat/push/webhook/secret", "", pushTestBoss, "boss")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("生成密钥 %d %v", res.StatusCode, out)
	}
	secret := anyString(out["secret"])
	body, _ := json.Marshal(map[string]any{"enabled": true, "url": e.rcv.server.URL + "/jclaw/push"})
	if res, out := e.do(t, http.MethodPut, "/api/chat/push/webhook", string(body), pushTestBoss, "boss"); res.StatusCode != http.StatusOK {
		t.Fatalf("开 Webhook %d %v", res.StatusCode, out)
	}
	return secret
}

func (e *webhookEnv) enqueue(t *testing.T, messageID string) {
	t.Helper()
	frame := chatPushFrame{Type: "message", EventID: "chat:" + messageID, MessageID: messageID, Text: "hello", FileIDs: []string{}}
	body, _ := json.Marshal(frame)
	e.svc.enqueueChatPushWebhook(context.Background(), pushTestBoss, frame, body)
}

func (e *webhookEnv) only(t *testing.T) chatPushDelivery {
	t.Helper()
	rows := e.store.snapshot()
	if len(rows) != 1 {
		t.Fatalf("应恰好 1 条投递记录,实际 %d: %+v", len(rows), rows)
	}
	return rows[0]
}

func TestChatPushWebhookRetrySchedule(t *testing.T) {
	env := newWebhookEnv(t, nil)
	env.configure(t)
	env.rcv.status.Store(http.StatusInternalServerError)
	env.enqueue(t, "p-retry")
	ctx := context.Background()
	t0 := env.clock.Now()

	steps := []struct {
		advance      time.Duration
		wantHits     int32
		wantAttempts int
		wantStatus   string
		wantNext     time.Duration
	}{
		{0, 1, 1, "pending", 10 * time.Second},
		{10 * time.Second, 2, 2, "pending", 10*time.Second + time.Minute},
		{time.Minute, 3, 3, "pending", 10*time.Second + time.Minute + 5*time.Minute},
		{5 * time.Minute, 4, 4, "failed", 0},
	}
	for i, st := range steps {
		env.clock.Advance(st.advance)

		if i > 0 {
			env.clock.Advance(-time.Second)
			if n := env.svc.deliverDueChatPushWebhooks(ctx); n != 0 {
				t.Fatalf("第 %d 档未到期就发了", i+1)
			}
			env.clock.Advance(time.Second)
		}
		env.svc.deliverDueChatPushWebhooks(ctx)
		d := env.only(t)
		if got := env.rcv.hits.Load(); got != st.wantHits {
			t.Fatalf("第 %d 档后接收方应被打 %d 次,实际 %d", i+1, st.wantHits, got)
		}
		if d.Attempts != st.wantAttempts || d.Status != st.wantStatus {
			t.Fatalf("第 %d 档 attempts/status = %d/%s,want %d/%s", i+1, d.Attempts, d.Status, st.wantAttempts, st.wantStatus)
		}
		if st.wantStatus == "pending" && !d.NextAttemptAt.Equal(t0.Add(st.wantNext)) {
			t.Fatalf("第 %d 档下次时刻 = %s,want t0+%s", i+1, d.NextAttemptAt.Sub(t0), st.wantNext)
		}
	}
	d := env.only(t)
	if d.LastStatusCode != 500 || !strings.Contains(d.LastError, "500") {
		t.Fatalf("failed 记录应留最后的状态码与错误: %+v", d)
	}

	env.clock.Advance(24 * time.Hour)
	env.svc.deliverDueChatPushWebhooks(ctx)
	if got := env.rcv.hits.Load(); got != 4 {
		t.Fatalf("failed 后不该再发,接收方被打了 %d 次", got)
	}
}

func TestChatPushWebhookSuccessIsFinal(t *testing.T) {
	env := newWebhookEnv(t, nil)
	env.configure(t)
	env.enqueue(t, "p-ok")
	ctx := context.Background()
	env.svc.deliverDueChatPushWebhooks(ctx)
	d := env.only(t)
	if d.Status != "delivered" || d.Attempts != 1 || d.DeliveredAt.IsZero() || d.LastError != "" {
		t.Fatalf("成功后应 delivered: %+v", d)
	}
	env.clock.Advance(time.Hour)
	env.svc.deliverDueChatPushWebhooks(ctx)
	if got := env.rcv.hits.Load(); got != 1 {
		t.Fatalf("成功后不该重发,接收方被打了 %d 次", got)
	}
}

func TestChatPushWebhookMultiReplicaDeliversOnce(t *testing.T) {
	env := newWebhookEnv(t, nil)
	env.configure(t)
	replica := &Service{
		config: env.svc.config, push: newChatPushRuntime(), pushStore: env.store,
		pushNow: env.svc.pushNow, pushWebhookTLS: env.svc.pushWebhookTLS,
	}
	frame := chatPushFrame{Type: "message", EventID: "chat:p-dup", MessageID: "p-dup", FileIDs: []string{}}
	body, _ := json.Marshal(frame)
	env.svc.enqueueChatPushWebhook(context.Background(), pushTestBoss, frame, body)
	replica.enqueueChatPushWebhook(context.Background(), pushTestBoss, frame, body)
	env.only(t)

	var wg sync.WaitGroup
	for _, svc := range []*Service{env.svc, replica, env.svc, replica} {
		wg.Add(1)
		go func(svc *Service) { defer wg.Done(); svc.deliverDueChatPushWebhooks(context.Background()) }(svc)
	}
	wg.Wait()
	if got := env.rcv.hits.Load(); got != 1 {
		t.Fatalf("同一条消息应只发一次,接收方被打了 %d 次", got)
	}
}

func TestChatPushWebhookDoesNotFollowRedirect(t *testing.T) {
	env := newWebhookEnv(t, nil)
	var redirected atomic.Int32
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Add(1) }))
	defer target.Close()
	env.rcv.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.rcv.hits.Add(1)
		http.Redirect(w, r, target.URL+"/internal", http.StatusFound)
	})
	env.configure(t)
	env.enqueue(t, "p-302")
	env.svc.deliverDueChatPushWebhooks(context.Background())
	d := env.only(t)
	if d.Status != "pending" || d.LastStatusCode != http.StatusFound || !strings.Contains(d.LastError, "重定向") {
		t.Fatalf("302 应当失败并进重试: %+v", d)
	}
	if redirected.Load() != 0 {
		t.Fatal("重定向目标被访问了——不许跟随重定向")
	}
}

type stubResolver map[string][]string

func (r stubResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	ips, ok := r[host]
	if !ok {
		return nil, errors.New("no such host")
	}
	out := []net.IPAddr{}
	for _, ip := range ips {
		out = append(out, net.IPAddr{IP: net.ParseIP(ip)})
	}
	return out, nil
}

func TestChatPushWebhookSSRF(t *testing.T) {
	blocked := []string{"127.0.0.1", "::1", net.IPv4(10, 1, 2, 3).String(), net.IPv4(172, 16, 0, 1).String(), net.IPv4(192, 168, 1, 1).String(), "169.254.169.254",
		net.IPv4(100, 100, 100, 200).String(), "fe80::1", "fd00::1", "0.0.0.0", "224.0.0.1", "::ffff:127.0.0.1"}
	for _, ip := range blocked {
		if !chatPushBlockedIP(net.ParseIP(ip)) {
			t.Errorf("%s 应被拒", ip)
		}
	}
	for _, ip := range []string{"8.8.8.8", "93.184.216.34", "2606:4700:4700::1111"} {
		if chatPushBlockedIP(net.ParseIP(ip)) {
			t.Errorf("%s 是公网地址,不该被拒", ip)
		}
	}

	svc := &Service{pushWebhookResolver: stubResolver{
		"evil.example":  {net.IPv4(10, 0, 0, 5).String()},
		"meta.example":  {net.IPv4(100, 100, 100, 200).String()},
		"mixed.example": {"93.184.216.34", "127.0.0.1"},
		"good.example":  {"93.184.216.34"},
	}}
	ctx := context.Background()
	for _, raw := range []string{
		"http://good.example/hook",
		"https://user:pw@good.example/hook",
		"https://127.0.0.1/hook",
		"https://[::1]/hook",
		"https://evil.example/hook",
		"https://meta.example/hook",
		"https://mixed.example/hook",
		"https://unknown.example/hook",
		"not a url",
	} {
		if _, err := svc.validateChatPushWebhookURL(ctx, raw); !errors.Is(err, errChatPushWebhookURL) {
			t.Errorf("%s 应被拒,实际 err=%v", raw, err)
		}
	}
	if _, err := svc.validateChatPushWebhookURL(ctx, "https://good.example/hook"); err != nil {
		t.Errorf("公网 https 应放行: %v", err)
	}
	svc.config.PushWebhookAllowedHosts = []string{"127.0.0.1"}
	if _, err := svc.validateChatPushWebhookURL(ctx, "https://127.0.0.1/hook"); err != nil {
		t.Errorf("白名单主机应放行: %v", err)
	}
	if _, err := svc.validateChatPushWebhookURL(ctx, "http://127.0.0.1/hook"); err == nil {
		t.Error("白名单主机也必须是 https")
	}

	env := newWebhookEnv(t, nil)
	env.configure(t)
	env.svc.config.PushWebhookAllowedHosts = nil
	env.enqueue(t, "p-ssrf")
	env.svc.deliverDueChatPushWebhooks(context.Background())
	d := env.only(t)
	if env.rcv.hits.Load() != 0 || d.Status != "pending" || !strings.Contains(d.LastError, "拒绝连接") {
		t.Fatalf("发送时应按实际 IP 拒绝内网: hits=%d %+v", env.rcv.hits.Load(), d)
	}

	env2 := newWebhookEnv(t, nil)
	env2.do(t, http.MethodPut, "/api/chat/push/settings", `{"enabled":true}`, pushTestBoss, "boss")
	if res, _ := env2.do(t, http.MethodPut, "/api/chat/push/webhook", `{"enabled":false,"url":"http://example.com/x"}`, pushTestBoss, "boss"); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("非 https 应 422,实际 %d", res.StatusCode)
	}
	body, _ := json.Marshal(map[string]any{"enabled": true, "url": env2.rcv.server.URL})
	if res, _ := env2.do(t, http.MethodPut, "/api/chat/push/webhook", string(body), pushTestBoss, "boss"); res.StatusCode != http.StatusConflict {
		t.Fatalf("没有密钥时开启应 409,实际 %d", res.StatusCode)
	}
}

func TestChatPushWebhookSignatureVerifiableByReceiver(t *testing.T) {
	env := newWebhookEnv(t, nil)
	secret := env.configure(t)
	frame := chatPushFrame{
		Type: "message", EventID: "chat:p-sig", MessageID: "p-sig", ChannelID: "c1", ChannelName: "营业二部",
		ChannelType: "group", Sender: chatPushFrameUser{Username: "alice", DisplayName: "爱丽丝"},
		SentAt: "2026-10-06T14:03:21+09:00", Text: "签名测试", FileIDs: []string{"f1"}, RootID: "",
	}
	body, _ := json.Marshal(frame)
	env.svc.enqueueChatPushWebhook(context.Background(), pushTestBoss, frame, body)
	env.svc.deliverDueChatPushWebhooks(context.Background())
	req := env.rcv.last(t)

	if req.header.Get("X-JClaw-Push-Secret") != secret {
		t.Fatal("X-JClaw-Push-Secret 应为共享密钥")
	}
	if req.header.Get("X-JClaw-Event-Id") != "chat:p-sig" || req.header.Get("Content-Type") != "application/json" {
		t.Fatalf("请求头不对: %v", req.header)
	}
	ts := req.header.Get("X-JClaw-Timestamp")
	if !strings.HasSuffix(ts, "+09:00") {
		t.Fatalf("X-JClaw-Timestamp 应为 JST: %q", ts)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(req.body)
	if want := "sha256=" + hex.EncodeToString(mac.Sum(nil)); req.header.Get("X-JClaw-Signature") != want {
		t.Fatalf("签名对不上:收到 %q,接收方自己算出 %q", req.header.Get("X-JClaw-Signature"), want)
	}
	var got map[string]any
	if err := json.Unmarshal(req.body, &got); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"type", "event_id", "message_id", "channel_id", "channel_name", "channel_type", "sender", "sent_at", "text", "file_ids", "root_id"} {
		if _, ok := got[k]; !ok {
			t.Errorf("请求体缺 WS 帧字段 %s", k)
		}
	}
}

func TestChatPushWebhookSecretEncryptedAtRest(t *testing.T) {
	env := newWebhookEnv(t, nil)
	req, _ := http.NewRequest(http.MethodPost, env.server.URL+"/api/chat/push/webhook/secret", nil)
	addChatSessionPayload(t, req, map[string]any{"username": pushTestBoss, "roles": "boss"})
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	res.Body.Close()
	secret := anyString(out["secret"])
	if !strings.HasPrefix(secret, "whsec_") || len(secret) < 40 {
		t.Fatalf("密钥应为 whsec_ 前缀的随机串: %q", secret)
	}
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("含明文密钥的响应必须 no-store")
	}
	sub, _, _ := env.store.Get(context.Background(), pushTestBoss)
	if sub.WebhookSecretEnc == "" || strings.Contains(sub.WebhookSecretEnc, secret[len("whsec_"):len("whsec_")+16]) {
		t.Fatalf("库里不许出现密钥明文: %q", sub.WebhookSecretEnc)
	}
	if plain, err := env.svc.decryptVaultValue(sub.WebhookSecretEnc); err != nil || plain != secret {
		t.Fatalf("加密形态应能被现有 decryptVaultValue 解开: %v", err)
	}
	if !strings.HasSuffix(sub.WebhookSecretHint, secret[len(secret)-4:]) {
		t.Fatalf("hint = %q", sub.WebhookSecretHint)
	}
	_, settings := env.do(t, http.MethodGet, "/api/chat/push/settings", "", pushTestBoss, "boss")
	if raw, _ := json.Marshal(settings); strings.Contains(string(raw), secret) {
		t.Fatal("设置接口不许再返回密钥明文")
	}
	if settings["webhook_secret_hint"] != sub.WebhookSecretHint {
		t.Fatalf("设置接口应返回 hint: %v", settings)
	}
}

func TestChatPushWebhookKeepsListenerWithoutWebSocket(t *testing.T) {
	createAt := time.Date(2026, 10, 6, 5, 3, 21, 0, time.UTC).UnixMilli()
	event := postedEvent("p-hook", pushTestDirectChan, pushTestAliceMMID, "没人连 WS 也要送到", map[string]any{"create_at": createAt})
	event["data"].(map[string]any)["channel_type"] = "D"
	env := newWebhookEnv(t, []map[string]any{event})
	env.configure(t)
	if env.svc.push.count(pushTestBoss) != 0 {
		t.Fatal("前提:没有 WS 连接")
	}
	deadline := time.Now().Add(3 * time.Second)
	for !env.svc.push.listening(pushTestBoss) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !env.svc.push.listening(pushTestBoss) {
		t.Fatal("Webhook 开着时没有 WS 连接也应监听")
	}
	for len(env.store.snapshot()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	env.svc.deliverDueChatPushWebhooks(context.Background())
	d := env.only(t)
	if d.MessageID != "p-hook" || d.Status != "delivered" {
		t.Fatalf("端到端投递 = %+v", d)
	}
	var got map[string]any
	_ = json.Unmarshal(env.rcv.last(t).body, &got)
	if got["text"] != "没人连 WS 也要送到" || got["channel_type"] != "direct" || got["sent_at"] != "2026-10-06T14:03:21+09:00" {
		t.Fatalf("接收方收到的帧 = %v", got)
	}

	if res, _ := env.do(t, http.MethodPut, "/api/chat/push/webhook", `{"enabled":false}`, pushTestBoss, "boss"); res.StatusCode != http.StatusOK {
		t.Fatalf("关 Webhook 失败 %d", res.StatusCode)
	}
	deadline = time.Now().Add(3 * time.Second)
	for env.svc.push.listening(pushTestBoss) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if env.svc.push.listening(pushTestBoss) {
		t.Fatal("Webhook 和 WS 都关时应停止监听")
	}
}

func TestChatPushWebhookTestEndpointDoesNotEnqueue(t *testing.T) {
	env := newWebhookEnv(t, nil)
	secret := env.configure(t)
	res, out := env.do(t, http.MethodPost, "/api/chat/push/webhook/test", "", pushTestBoss, "boss")
	if res.StatusCode != http.StatusOK || out["ok"] != true || out["status_code"] != float64(200) {
		t.Fatalf("测试接口 = %d %v", res.StatusCode, out)
	}
	req := env.rcv.last(t)
	var got map[string]any
	_ = json.Unmarshal(req.body, &got)
	if got["type"] != "test" || req.header.Get("X-JClaw-Push-Secret") != secret {
		t.Fatalf("测试帧 = %v", got)
	}
	if rows := env.store.snapshot(); len(rows) != 0 {
		t.Fatalf("测试接口不该入投递表: %+v", rows)
	}

	env.rcv.status.Store(http.StatusUnauthorized)
	_, out = env.do(t, http.MethodPost, "/api/chat/push/webhook/test", "", pushTestBoss, "boss")
	if out["ok"] != false || out["status_code"] != float64(401) {
		t.Fatalf("接收方 401 时应如实返回: %v", out)
	}
}

func TestChatPushWebhookSettingsListAndHousekeeping(t *testing.T) {
	env := newWebhookEnv(t, nil)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPut, "/api/chat/push/webhook", `{"enabled":false}`},
		{http.MethodPost, "/api/chat/push/webhook/secret", ""},
		{http.MethodPost, "/api/chat/push/webhook/test", ""},
		{http.MethodGet, "/api/chat/push/webhook/deliveries", ""},
	} {
		if res, _ := env.do(t, c.method, c.path, c.body, "alice", "member"); res.StatusCode != http.StatusForbidden {
			t.Errorf("非社长 %s %s 应 403,实际 %d", c.method, c.path, res.StatusCode)
		}
	}
	env.configure(t)
	env.rcv.status.Store(http.StatusBadGateway)
	env.enqueue(t, "p-a")
	env.svc.deliverDueChatPushWebhooks(context.Background())

	_, settings := env.do(t, http.MethodGet, "/api/chat/push/settings", "", pushTestBoss, "boss")
	if settings["webhook_enabled"] != true || !strings.HasPrefix(anyString(settings["webhook_url"]), "https://127.0.0.1:") {
		t.Fatalf("设置里的 webhook 字段 = %v", settings)
	}
	if stats, _ := settings["webhook_stats"].(map[string]any); stats["pending"] != float64(1) {
		t.Fatalf("webhook_stats = %v", settings["webhook_stats"])
	}
	_, list := env.do(t, http.MethodGet, "/api/chat/push/webhook/deliveries?status=pending&limit=10", "", pushTestBoss, "boss")
	items, _ := list["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("投递列表 = %v", list)
	}
	item := items[0].(map[string]any)
	if item["attempts"] != float64(1) || item["last_status_code"] != float64(502) || !strings.HasSuffix(anyString(item["next_attempt_at"]), "+09:00") {
		t.Fatalf("投递条目 = %v", item)
	}
	if _, ok := item["payload"]; ok {
		t.Fatal("列表不返回 payload")
	}
	if res, _ := env.do(t, http.MethodGet, "/api/chat/push/webhook/deliveries?status=bogus", "", pushTestBoss, "boss"); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 status 应 400,实际 %d", res.StatusCode)
	}

	env.do(t, http.MethodPut, "/api/chat/push/webhook", `{"enabled":false}`, pushTestBoss, "boss")
	env.clock.Advance(time.Minute)
	hitsBefore := env.rcv.hits.Load()
	env.svc.deliverDueChatPushWebhooks(context.Background())
	if env.rcv.hits.Load() != hitsBefore || env.only(t).Status != "failed" {
		t.Fatalf("Webhook 关掉后不该再发: %+v", env.only(t))
	}

	env.clock.Advance(chatPushWebhookRetention + time.Hour)
	env.svc.cleanupChatPushWebhooks(context.Background())
	if rows := env.store.snapshot(); len(rows) != 0 {
		t.Fatalf("30 天前的记录应被清理: %+v", rows)
	}
}

func TestChatPushEncryptVaultRoundTrip(t *testing.T) {
	svc := &Service{config: Config{VaultKey: testVaultKey(t)}}
	enc, err := svc.encryptVaultValue("whsec_round-trip")
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := svc.decryptVaultValue(enc); err != nil || plain != "whsec_round-trip" {
		t.Fatalf("往返失败: %q %v", plain, err)
	}
	enc2, _ := svc.encryptVaultValue("whsec_round-trip")
	if enc == enc2 {
		t.Fatal("同一明文两次加密应不同(随机 IV)")
	}
}
