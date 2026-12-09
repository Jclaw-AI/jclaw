package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

type fakeRestrictionStore struct {
	rows   map[string]chatRestriction
	known  map[string]bool
	getErr error
}

func (f *fakeRestrictionStore) Get(_ context.Context, username string) (chatRestriction, error) {
	if f.getErr != nil {
		return chatRestriction{}, f.getErr
	}
	return f.rows[username], nil
}

func TestChatRestrictionsAgentReadFailsClosedOnStoreError(t *testing.T) {
	svc := restrictionTestService(&fakeRestrictionStore{getErr: errors.New("store unavailable")})
	req := withSession(httptest.NewRequest(http.MethodGet, "/api/chat/restrictions/me", nil), "current-user", "system_user")
	res := httptest.NewRecorder()
	svc.handleChatRestrictionsMe(res, req)
	if res.Code != http.StatusInternalServerError || !strings.Contains(res.Body.String(), `"error":"restrictions unavailable"`) ||
		strings.Contains(res.Body.String(), `"username"`) || strings.Contains(res.Body.String(), `"task_only"`) {
		t.Fatalf("restriction store failure exposed a success shape: status=%d body=%s", res.Code, res.Body.String())
	}
}

func (f *fakeRestrictionStore) List(_ context.Context) (map[string]chatRestriction, error) {
	return f.rows, nil
}
func (f *fakeRestrictionStore) Upsert(_ context.Context, username string, r chatRestriction, _ string) error {
	if f.rows == nil {
		f.rows = map[string]chatRestriction{}
	}
	if r.empty() {
		delete(f.rows, username)
	} else {
		f.rows[username] = r
	}
	return nil
}
func (f *fakeRestrictionStore) KnownUser(_ context.Context, username string) (bool, error) {
	if f.known == nil {
		return true, nil
	}
	return f.known[username], nil
}

func restrictionTestService(store chatRestrictionStore) *Service {
	return &Service{config: Config{SessionSecret: "session-secret"}, restrictions: store}
}

func withSession(r *http.Request, username, roles string) *http.Request {
	token := requestauth.SignIdentityToken("session-secret", requestauth.Identity{UID: "uid-" + username, Username: username, Roles: roles}, time.Hour)
	r.AddCookie(&http.Cookie{Name: requestauth.SessionCookieName, Value: token})
	return r
}

func TestGroupPostBlocked(t *testing.T) {
	on := chatRestriction{NoGroupPost: true}
	if groupPostBlocked(on, "D") || groupPostBlocked(on, "d") {
		t.Fatal("一对一私聊(D)不该拦")
	}
	for _, typ := range []string{"G", "O", "P", ""} {
		if !groupPostBlocked(on, typ) {
			t.Fatalf("type=%q 应拦(群聊/频道/未知都算群)", typ)
		}
	}
	if groupPostBlocked(chatRestriction{}, "O") {
		t.Fatal("未开限制不该拦")
	}
}

func TestHandleGroupBlockedByRestriction(t *testing.T) {
	s := restrictionTestService(&fakeRestrictionStore{rows: map[string]chatRestriction{
		"spammer": {NoCreateGroup: true},
	}})
	req := withSession(httptest.NewRequest(http.MethodPost, "/api/chat/group", strings.NewReader(`{"usernames":["a","b"]}`)), "spammer", "system_user")
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	s.handleGroup(rr, req)
	if !strings.Contains(rr.Body.String(), "限制你创建群聊") {
		t.Fatalf("被限制者建群应拒: %s", rr.Body.String())
	}

	req2 := withSession(httptest.NewRequest(http.MethodPost, "/api/chat/group", strings.NewReader(`{"usernames":["a"]}`)), "normal", "system_user")
	req2.Header.Set("Content-Type", "application/json")
	rr2 := httptest.NewRecorder()
	s.handleGroup(rr2, req2)
	if strings.Contains(rr2.Body.String(), "限制你创建群聊") {
		t.Fatalf("未限制者不该被门禁拦: %s", rr2.Body.String())
	}
}

func TestChatRestrictionsAdminAPI(t *testing.T) {
	store := &fakeRestrictionStore{known: map[string]bool{"bob": true}}
	s := restrictionTestService(store)

	rr := httptest.NewRecorder()
	s.handleChatRestrictionsList(rr, withSession(httptest.NewRequest(http.MethodGet, "/api/chat/admin/restrictions", nil), "alice", "system_user"))
	if rr.Code != http.StatusForbidden {
		t.Fatalf("非管理员应 403, got %d", rr.Code)
	}

	admin := func(method, path, body string) *httptest.ResponseRecorder {
		var rd *strings.Reader
		if body == "" {
			rd = strings.NewReader("")
		} else {
			rd = strings.NewReader(body)
		}
		req := withSession(httptest.NewRequest(method, path, rd), "boss", "system_admin system_user")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		if strings.HasSuffix(path, "/restrictions") {
			s.handleChatRestrictionsList(w, req)
		} else {
			s.handleChatRestrictionsUser(w, req)
		}
		return w
	}

	if w := admin(http.MethodPut, "/api/chat/admin/restrictions/Bob", `{"no_create_group":true}`); !strings.Contains(w.Body.String(), `"no_create_group":true`) {
		t.Fatalf("upsert 失败: %s", w.Body.String())
	}
	if !store.rows["bob"].NoCreateGroup {
		t.Fatal("应写入归一化小写 bob")
	}

	admin(http.MethodPut, "/api/chat/admin/restrictions/bob", `{"no_group_post":true}`)
	if r := store.rows["bob"]; !r.NoCreateGroup || !r.NoGroupPost {
		t.Fatalf("部分更新应保留原开关: %+v", r)
	}

	var listResp struct {
		Restrictions map[string]chatRestriction `json:"restrictions"`
	}
	w := admin(http.MethodGet, "/api/chat/admin/restrictions", "")
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil || len(listResp.Restrictions) != 1 {
		t.Fatalf("list = %s err=%v", w.Body.String(), err)
	}

	if w := admin(http.MethodPut, "/api/chat/admin/restrictions/nobody", `{"no_create_group":true}`); w.Code != http.StatusBadRequest {
		t.Fatalf("未知用户应 400, got %d body=%s", w.Code, w.Body.String())
	}

	admin(http.MethodPut, "/api/chat/admin/restrictions/bob", `{"no_create_group":false,"no_group_post":false}`)
	if _, exists := store.rows["bob"]; exists {
		t.Fatal("全关应删行解除限制")
	}
}

func TestTaskOnlyGateAndMe(t *testing.T) {
	store := &fakeRestrictionStore{known: map[string]bool{"han": true},
		rows: map[string]chatRestriction{"han": {TaskOnly: true}}}
	s := restrictionTestService(store)

	blocked := []string{"send", "dm", "dm-with", "group", "group/members", "group/disband",
		"upload", "forward", "delete-post", "translate", "transcribe", "stream"}
	for _, action := range blocked {
		req := withSession(httptest.NewRequest(http.MethodPost, "/api/chat/"+action, strings.NewReader(`{}`)), "han", "system_user")
		if !s.chatActionBlockedForTaskOnly(req, action) {
			t.Fatalf("仅任务模式应拦 %q", action)
		}
	}
	allowed := []string{"messages", "unread-summary", "mark-read", "task-action", "members", "compat"}
	for _, action := range allowed {
		req := withSession(httptest.NewRequest(http.MethodPost, "/api/chat/"+action, strings.NewReader(`{}`)), "han", "system_user")
		if s.chatActionBlockedForTaskOnly(req, action) {
			t.Fatalf("仅任务模式不该拦 %q(任务/读态要保留)", action)
		}
	}

	req := withSession(httptest.NewRequest(http.MethodPost, "/api/chat/send", strings.NewReader(`{}`)), "alice", "system_user")
	if s.chatActionBlockedForTaskOnly(req, "send") {
		t.Fatal("未受限用户不该被拦")
	}

	rr := httptest.NewRecorder()
	s.handleChatRestrictionsMe(rr, withSession(httptest.NewRequest(http.MethodGet, "/api/chat/restrictions/me", nil), "han", "system_user"))
	if b := rr.Body.String(); !strings.Contains(b, `"task_only":true`) {
		t.Fatalf("me = %s", b)
	}

	store2 := &fakeRestrictionStore{known: map[string]bool{"han": true}}
	s2 := restrictionTestService(store2)
	req2 := withSession(httptest.NewRequest(http.MethodPut, "/api/chat/admin/restrictions/han", strings.NewReader(`{"task_only":true}`)), "boss", "system_admin system_user")
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	s2.handleChatRestrictionsUser(w2, req2)
	if !store2.rows["han"].TaskOnly {
		t.Fatalf("task_only 未写入: %s", w2.Body.String())
	}
}
