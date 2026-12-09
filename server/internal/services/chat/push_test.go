package chat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type memChatPushStore struct {
	mu         sync.Mutex
	rows       map[string]chatPushSubscription
	deliveries []chatPushDelivery
	nextID     int64
}

func newMemChatPushStore() *memChatPushStore {
	return &memChatPushStore{rows: map[string]chatPushSubscription{}}
}

func (m *memChatPushStore) Get(_ context.Context, username string) (chatPushSubscription, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sub, ok := m.rows[username]
	if !ok {
		return chatPushSubscription{Username: username}, false, nil
	}
	return sub, true, nil
}

func (m *memChatPushStore) SetEnabled(_ context.Context, username string, enabled bool) (chatPushSubscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sub := m.rows[username]
	sub.Username, sub.Enabled = username, enabled
	m.rows[username] = sub
	return sub, nil
}

func (m *memChatPushStore) SetToken(_ context.Context, username, hash, hint string, issued time.Time) (chatPushSubscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sub := m.rows[username]
	sub.Username, sub.TokenHash, sub.TokenHint, sub.TokenIssuedAt = username, hash, hint, issued
	m.rows[username] = sub
	return sub, nil
}

func (m *memChatPushStore) ClearToken(_ context.Context, username string) (chatPushSubscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sub := m.rows[username]
	sub.Username, sub.TokenHash, sub.TokenHint, sub.TokenIssuedAt = username, "", "", time.Time{}
	m.rows[username] = sub
	return sub, nil
}

func (m *memChatPushStore) ByTokenHash(_ context.Context, hash string) (chatPushSubscription, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, sub := range m.rows {
		if sub.TokenHash != "" && sub.TokenHash == hash {
			return sub, true, nil
		}
	}
	return chatPushSubscription{}, false, nil
}

type pushTestContacts []ContactRecord

func (c pushTestContacts) List(context.Context) ([]ContactRecord, error) { return c, nil }
func (c pushTestContacts) Get(_ context.Context, username string) (ContactRecord, bool, error) {
	for _, r := range c {
		if r.Username == username {
			return r, true, nil
		}
	}
	return ContactRecord{}, false, nil
}

type pushNamesStore struct {
	ChatStore
	names map[string]string
}

func (p pushNamesStore) ChannelDisplayNames(context.Context) (map[string]string, error) {
	return p.names, nil
}

const (
	pushTestBoss       = "president"
	pushTestBossMMID   = "mm-president"
	pushTestBossMMPAT  = "president-mm-pat"
	pushTestAliceMMID  = "mm-alice"
	pushTestBobMMID    = "mm-bob"
	pushTestGroupID    = "ch-group"
	pushTestDirectChan = "ch-dm"
)

var pushTestRBACBossRole = "boss"

type pushTestEnv struct {
	rbac   map[string][]string
	svc    *Service
	store  *memChatPushStore
	server *httptest.Server
	mm     *fakeMattermostWebSocket
	mmErr  error
}

func newPushTestEnv(t *testing.T, mmEvents []map[string]any) *pushTestEnv {
	t.Helper()
	env := &pushTestEnv{store: newMemChatPushStore(), rbac: map[string][]string{
		pushTestBoss: {pushTestRBACBossRole}, "alice": {"member"}, "bob": {"manager"},
	}}
	env.mm = newFakeMattermostWebSocket(t, mmEvents, false)
	env.svc = &Service{
		config: Config{SessionSecret: "test-secret", MattermostAPIURL: env.mm.server.URL + "/api/v4"},
		people: pushTestContacts{
			{Username: pushTestBoss, DisplayName: "社长", MattermostUserID: pushTestBossMMID, Active: true},
			{Username: "alice", DisplayName: "爱丽丝", MattermostUserID: pushTestAliceMMID, Active: true},
			{Username: "bob", DisplayName: "鲍勃", MattermostUserID: pushTestBobMMID, Active: true},
		},
		store:     pushNamesStore{names: map[string]string{pushTestGroupID: "营业二部"}},
		push:      newChatPushRuntime(),
		pushStore: env.store,
	}
	env.svc.pushCredentialFunc = func(_ context.Context, username string) (string, string, error) {
		if env.mmErr != nil {
			return "", "", env.mmErr
		}
		if username != pushTestBoss {
			return "", "", errors.New("no credential")
		}
		return pushTestBossMMPAT, pushTestBossMMID, nil
	}
	env.svc.pushRolesFunc = func(_ context.Context, username string) ([]string, error) {
		return env.rbac[username], nil
	}
	env.server = httptest.NewServer(env.svc.Routes())
	t.Cleanup(env.server.Close)
	return env
}

func (e *pushTestEnv) do(t *testing.T, method, path, body, user, roles string) (*http.Response, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, e.server.URL+path, strings.NewReader(body))
	if user != "" {
		addChatSessionPayload(t, req, map[string]any{"username": user, "roles": roles})
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res, out
}

func (e *pushTestEnv) enable(t *testing.T) string {
	t.Helper()
	if res, out := e.do(t, http.MethodPut, "/api/chat/push/settings", `{"enabled":true}`, pushTestBoss, "boss"); res.StatusCode != http.StatusOK {
		t.Fatalf("开启推送失败 %d %v", res.StatusCode, out)
	}
	res, out := e.do(t, http.MethodPost, "/api/chat/push/token", "", pushTestBoss, "boss")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("生成令牌失败 %d %v", res.StatusCode, out)
	}
	return anyString(out["token"])
}

func (e *pushTestEnv) wsURL(query string) string {
	return "ws" + strings.TrimPrefix(e.server.URL, "http") + "/api/chat/push/ws" + query
}

func (e *pushTestEnv) dial(t *testing.T, token, query string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	header := http.Header{}
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
	}
	return websocket.DefaultDialer.Dial(e.wsURL(query), header)
}

func readPushFrame(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var frame map[string]any
	if err := conn.ReadJSON(&frame); err != nil {
		t.Fatalf("读帧失败: %v", err)
	}
	return frame
}

func expectPushClose(t *testing.T, conn *websocket.Conn, code int) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		_, _, err := conn.ReadMessage()
		if err == nil {
			continue
		}
		var closeErr *websocket.CloseError
		if !errors.As(err, &closeErr) || closeErr.Code != code {
			t.Fatalf("期望以 close code %d 断开,实际 %v", code, err)
		}
		return
	}
}

func TestChatPushFilterTypeFilesAndTime(t *testing.T) {
	if chatPushShouldPush(mattermostPost{UserID: pushTestBossMMID}, pushTestBossMMID) {
		t.Error("订阅人自己发的不该推")
	}
	if chatPushShouldPush(mattermostPost{UserID: pushTestAliceMMID, Type: "system_join_channel"}, pushTestBossMMID) {
		t.Error("系统消息(post.type 非空)不该推")
	}
	if !chatPushShouldPush(mattermostPost{UserID: pushTestAliceMMID}, pushTestBossMMID) {
		t.Error("别人发的普通消息应推")
	}
	for in, want := range map[string]string{"D": "direct", "d": "direct", "G": "group", "O": "group", "P": "group", "": "group"} {
		if got := chatPushChannelType(in); got != want {
			t.Errorf("channel_type %q → %q, want %q", in, got, want)
		}
	}
	post := mattermostPost{
		FileIDs: []string{"f1", "f2", " ", "f1"},
		Props:   map[string]any{"jclaw_files": []any{map[string]any{"id": "f2"}, map[string]any{"id": "j3"}, map[string]any{"name": "no-id"}}},
	}
	if got := chatPushFileIDs(post); strings.Join(got, ",") != "f1,f2,j3" {
		t.Errorf("file_ids 应为 post.file_ids ∪ jclaw_files、去重保序,实际 %v", got)
	}
	if got := chatPushFileIDs(mattermostPost{}); got == nil || len(got) != 0 {
		t.Errorf("没有附件时应是空数组(JSON [] 不是 null),实际 %#v", got)
	}

	createAt := time.Date(2026, 10, 6, 5, 3, 21, 0, time.UTC).UnixMilli()
	if got := chatPushSentAt(createAt, time.Now()); got != "2026-10-06T14:03:21+09:00" {
		t.Errorf("sent_at = %q, want 2026-10-06T14:03:21+09:00", got)
	}
}

func TestChatPushSettingsRequireBossRole(t *testing.T) {
	env := newPushTestEnv(t, nil)
	cases := []struct{ method, path, body string }{
		{http.MethodGet, "/api/chat/push/settings", ""},
		{http.MethodPut, "/api/chat/push/settings", `{"enabled":true}`},
		{http.MethodPost, "/api/chat/push/token", ""},
		{http.MethodDelete, "/api/chat/push/token", ""},
	}
	for _, c := range cases {
		if res, _ := env.do(t, c.method, c.path, c.body, "alice", "member"); res.StatusCode != http.StatusForbidden {
			t.Errorf("非社长 %s %s 应 403,实际 %d", c.method, c.path, res.StatusCode)
		}
		if res, _ := env.do(t, c.method, c.path, c.body, "", ""); res.StatusCode != http.StatusUnauthorized {
			t.Errorf("未登录 %s %s 应 401,实际 %d", c.method, c.path, res.StatusCode)
		}
	}

	env.rbac[pushTestBoss] = []string{"ceo"}
	if res, out := env.do(t, http.MethodGet, "/api/chat/push/settings", "", pushTestBoss, "member"); res.StatusCode != http.StatusOK {
		t.Fatalf("ceo 应能查看设置: %d %v", res.StatusCode, out)
	}
	env.rbac[pushTestBoss] = []string{pushTestRBACBossRole}
	if len(env.store.rows) != 0 {
		t.Fatalf("被拒的请求不该写任何订阅行: %v", env.store.rows)
	}
}

func TestChatPushSettingsShapeAndMMNotReady(t *testing.T) {
	env := newPushTestEnv(t, nil)
	res, out := env.do(t, http.MethodGet, "/api/chat/push/settings", "", pushTestBoss, "boss")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d %v", res.StatusCode, out)
	}
	for _, key := range []string{"enabled", "token_hint", "token_issued_at", "mm_token_ready", "ws_url", "active_connections"} {
		if _, ok := out[key]; !ok {
			t.Errorf("设置响应缺字段 %s: %v", key, out)
		}
	}
	if !strings.HasSuffix(anyString(out["ws_url"]), "/api/chat/push/ws") {
		t.Errorf("ws_url = %v", out["ws_url"])
	}

	env.mmErr = errors.New("PAT expired")
	res, out = env.do(t, http.MethodPut, "/api/chat/push/settings", `{"enabled":true}`, pushTestBoss, "boss")
	if res.StatusCode != http.StatusConflict || out["mm_token_ready"] != false {
		t.Fatalf("MM 令牌不可用时开启应 409,实际 %d %v", res.StatusCode, out)
	}
	if sub, _, _ := env.store.Get(context.Background(), pushTestBoss); sub.Enabled {
		t.Fatal("409 后订阅不应被开启")
	}
	_, out = env.do(t, http.MethodGet, "/api/chat/push/settings", "", pushTestBoss, "boss")
	if out["mm_token_ready"] != false || !strings.Contains(anyString(out["mm_token_error"]), "PAT expired") {
		t.Fatalf("设置里应如实显示 MM 令牌不可用及原因: %v", out)
	}

	if res, _ := env.do(t, http.MethodPut, "/api/chat/push/settings", `{"enabled":false}`, pushTestBoss, "boss"); res.StatusCode != http.StatusOK {
		t.Fatalf("关闭推送不该依赖 MM 令牌: %d", res.StatusCode)
	}
	if res, _ := env.do(t, http.MethodPut, "/api/chat/push/settings", `{}`, pushTestBoss, "boss"); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("缺 enabled 应 400,实际 %d", res.StatusCode)
	}
}

func TestChatPushTokenStoredHashedAndShownOnce(t *testing.T) {
	env := newPushTestEnv(t, nil)
	req, _ := http.NewRequest(http.MethodPost, env.server.URL+"/api/chat/push/token", nil)
	addChatSessionPayload(t, req, map[string]any{"username": pushTestBoss, "roles": "boss"})
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	res.Body.Close()
	token := anyString(out["token"])
	if !strings.HasPrefix(token, "cpush_") || len(token) < 40 {
		t.Fatalf("令牌应为 cpush_ 前缀的随机串,实际 %q", token)
	}
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("含明文令牌的响应必须 no-store,实际 %q", res.Header.Get("Cache-Control"))
	}
	sub, _, _ := env.store.Get(context.Background(), pushTestBoss)
	sum := sha256.Sum256([]byte(token))
	if sub.TokenHash != hex.EncodeToString(sum[:]) {
		t.Fatalf("库里应只存 sha256,实际 %q", sub.TokenHash)
	}
	if strings.Contains(sub.TokenHash+sub.TokenHint, token[len("cpush_"):len("cpush_")+20]) {
		t.Fatal("库里不许出现令牌明文")
	}
	if !strings.HasSuffix(sub.TokenHint, token[len(token)-4:]) {
		t.Errorf("hint 应显示末 4 位: %q", sub.TokenHint)
	}

	_, settings := env.do(t, http.MethodGet, "/api/chat/push/settings", "", pushTestBoss, "boss")
	if raw, _ := json.Marshal(settings); strings.Contains(string(raw), token) {
		t.Fatal("设置接口不许再返回令牌明文")
	}

	_, again := env.do(t, http.MethodPost, "/api/chat/push/token", "", pushTestBoss, "boss")
	if anyString(again["token"]) == token {
		t.Fatal("重置应生成新令牌")
	}
}

func TestChatPushWebSocketAuth(t *testing.T) {
	env := newPushTestEnv(t, nil)
	token := env.enable(t)

	for _, q := range []string{"?token=" + token, "?access_token=" + token} {
		_, res, err := env.dial(t, token, q)
		if err == nil || res == nil || res.StatusCode != http.StatusBadRequest {
			t.Fatalf("带 %s 应 400 且不升级,实际 err=%v res=%v", q[:6], err, res)
		}
	}
	if _, res, err := env.dial(t, "", ""); err == nil || res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无令牌应 401: %v %v", err, res)
	}
	if _, res, err := env.dial(t, "cpush_not-a-real-token", ""); err == nil || res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("错令牌应 401: %v %v", err, res)
	}
	if _, res, err := env.dial(t, "mm-session-token", ""); err == nil || res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("非 cpush_ 令牌应 401: %v %v", err, res)
	}

	env.do(t, http.MethodPut, "/api/chat/push/settings", `{"enabled":false}`, pushTestBoss, "boss")
	if _, res, err := env.dial(t, token, ""); err == nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("推送关闭时应 403: %v %v", err, res)
	}

	env.do(t, http.MethodPut, "/api/chat/push/settings", `{"enabled":true}`, pushTestBoss, "boss")
	conn, _, err := env.dial(t, token, "")
	if err != nil {
		t.Fatalf("应能连上: %v", err)
	}
	defer conn.Close()
	hello := readPushFrame(t, conn)
	if hello["type"] != "hello" || hello["username"] != pushTestBoss || !strings.HasSuffix(anyString(hello["server_time"]), "+09:00") {
		t.Fatalf("hello 帧 = %v", hello)
	}
}

func TestChatPushEndToEndFromMattermost(t *testing.T) {
	createAt := time.Date(2026, 10, 6, 5, 3, 21, 0, time.UTC).UnixMilli()
	withType := func(e map[string]any, channelType, displayName, senderName string) map[string]any {
		data := e["data"].(map[string]any)
		data["channel_type"], data["channel_display_name"], data["sender_name"] = channelType, displayName, senderName
		return e
	}
	events := []map[string]any{
		withType(postedEvent("p-self", pushTestDirectChan, pushTestBossMMID, "我自己发的", map[string]any{"create_at": createAt}), "D", "", "@president"),
		withType(postedEvent("p-sys", pushTestGroupID, pushTestAliceMMID, "alice 加入了频道", map[string]any{"type": "system_join_channel"}), "O", "town", "@alice"),
		withType(postedEvent("p-dm", pushTestDirectChan, pushTestAliceMMID, "社长,合同已签", map[string]any{
			"create_at": createAt, "file_ids": []string{"f1"},
			"props": map[string]any{"jclaw_files": []any{map[string]any{"id": "j2"}}},
		}), "D", "president__alice", "@alice"),
		withType(postedEvent("p-group", pushTestGroupID, pushTestBobMMID, "本周目标已更新", map[string]any{"create_at": createAt, "root_id": "p-root"}), "P", "sales-2", "@bob"),
	}
	env := newPushTestEnv(t, events)
	token := env.enable(t)
	conn, _, err := env.dial(t, token, "")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	readPushFrame(t, conn)

	dm := readPushFrame(t, conn)
	want := map[string]any{
		"type": "message", "event_id": "chat:p-dm", "message_id": "p-dm", "channel_id": pushTestDirectChan,
		"channel_name": "爱丽丝", "channel_type": "direct", "sent_at": "2026-10-06T14:03:21+09:00",
		"text": "社长,合同已签", "root_id": "",
	}
	for k, v := range want {
		if dm[k] != v {
			t.Errorf("私聊帧 %s = %v, want %v(整帧 %v)", k, dm[k], v, dm)
		}
	}
	if sender, _ := dm["sender"].(map[string]any); sender["username"] != "alice" || sender["display_name"] != "爱丽丝" {
		t.Errorf("sender = %v", dm["sender"])
	}
	if files, _ := json.Marshal(dm["file_ids"]); string(files) != `["f1","j2"]` {
		t.Errorf("file_ids = %s", files)
	}

	group := readPushFrame(t, conn)
	if group["message_id"] != "p-group" || group["channel_type"] != "group" || group["channel_name"] != "营业二部" || group["root_id"] != "p-root" {
		t.Errorf("群帧 = %v(群名应优先用 JClaw 自定义名)", group)
	}

	_ = conn.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
	var extra map[string]any
	if err := conn.ReadJSON(&extra); err == nil {
		t.Fatalf("不该再有帧(自发 / 系统消息应被过滤): %v", extra)
	}

	if tokens := env.mm.tokens(); len(tokens) == 0 || tokens[0] != pushTestBossMMPAT {
		t.Fatalf("MM 监听应以订阅人本人的令牌鉴权,实际 %v", tokens)
	}
}

func TestChatPushRevocationClosesWith4401(t *testing.T) {
	steps := []struct {
		name         string
		method, path string
		body         string
		reconnect    int
	}{
		{"重置令牌", http.MethodPost, "/api/chat/push/token", "", http.StatusUnauthorized},
		{"吊销令牌", http.MethodDelete, "/api/chat/push/token", "", http.StatusUnauthorized},
		{"关闭推送", http.MethodPut, "/api/chat/push/settings", `{"enabled":false}`, http.StatusForbidden},
	}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			env := newPushTestEnv(t, nil)
			token := env.enable(t)
			conn, _, err := env.dial(t, token, "")
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			readPushFrame(t, conn)
			if res, out := env.do(t, step.method, step.path, step.body, pushTestBoss, "boss"); res.StatusCode != http.StatusOK {
				t.Fatalf("%d %v", res.StatusCode, out)
			}
			expectPushClose(t, conn, chatPushCloseRevoked)
			if _, res, err := env.dial(t, token, ""); err == nil || res.StatusCode != step.reconnect {
				t.Fatalf("旧令牌重连应 %d,实际 err=%v res=%v", step.reconnect, err, res)
			}
		})
	}
}

func TestChatPushListenerFollowsConnections(t *testing.T) {
	env := newPushTestEnv(t, nil)
	token := env.enable(t)
	if env.svc.push.listening(pushTestBoss) {
		t.Fatal("没有连接时不该监听")
	}
	conn, _, err := env.dial(t, token, "")
	if err != nil {
		t.Fatal(err)
	}
	readPushFrame(t, conn)
	deadline := time.Now().Add(2 * time.Second)
	for !env.svc.push.listening(pushTestBoss) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !env.svc.push.listening(pushTestBoss) {
		t.Fatal("有连接时应开始监听")
	}
	_ = conn.Close()
	deadline = time.Now().Add(3 * time.Second)
	for env.svc.push.listening(pushTestBoss) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if env.svc.push.listening(pushTestBoss) {
		t.Fatal("最后一个连接断开后应停止监听")
	}
}

func TestChatPushReconcilePicksUpChangesFromOtherReplicas(t *testing.T) {
	env := newPushTestEnv(t, nil)
	token := env.enable(t)
	conn, _, err := env.dial(t, token, "")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	readPushFrame(t, conn)

	if _, err := env.store.SetToken(context.Background(), pushTestBoss, strings.Repeat("a", 64), "cpush_…zzzz", time.Now()); err != nil {
		t.Fatal(err)
	}
	env.svc.reconcileChatPush(context.Background(), pushTestBoss)
	expectPushClose(t, conn, chatPushCloseRevoked)
}

func TestChatPushSettingsUseDBRoleNotSessionRole(t *testing.T) {
	env := newPushTestEnv(t, nil)

	if res, out := env.do(t, http.MethodPut, "/api/chat/push/settings", `{"enabled":true}`, pushTestBoss, "system_user member"); res.StatusCode != http.StatusOK {
		t.Fatalf("库里是社长、会话只有 member 时应能开通: %d %v", res.StatusCode, out)
	}

	if res, _ := env.do(t, http.MethodPut, "/api/chat/push/settings", `{"enabled":true}`, "alice", "system_user member"); res.StatusCode != http.StatusForbidden {
		t.Errorf("普通员工应 403: %d", res.StatusCode)
	}

	if res, _ := env.do(t, http.MethodPut, "/api/chat/push/settings", `{"enabled":true}`, "bob", "system_user member"); res.StatusCode != http.StatusForbidden {
		t.Errorf("部长应 403: %d", res.StatusCode)
	}

	if res, _ := env.do(t, http.MethodPut, "/api/chat/push/settings", `{"enabled":true}`, "alice", "boss"); res.StatusCode != http.StatusForbidden {
		t.Errorf("会话 roles 里的 boss 不应被信任: %d", res.StatusCode)
	}
	if len(env.store.rows) != 1 {
		t.Errorf("只应有社长那一行订阅: %v", env.store.rows)
	}
}
