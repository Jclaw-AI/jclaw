package chat

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

var groupTestSamCompany = companyTestSubX

func groupTestBoundary() *orgboundary.Resolver {
	return orgboundary.NewStatic(
		map[string]string{"alice": orgboundary.HQCompanyID, "bob": orgboundary.HQCompanyID, "sam": groupTestSamCompany, "vip": companyTestSubX},
		[]orgboundary.Company{{ID: companyTestSubX, Code: "subx", Name: "子公司X", Kind: "subsidiary"}},
		func(v orgboundary.Viewer) bool { return v.Username == "vip" })
}

func TestCompanyBoundaryGroupMessageReadOnlyLocal(t *testing.T) {
	svc, handler := newCompanyBoundaryChatService(t)
	svc.boundary = groupTestBoundary()
	ctx := context.Background()
	same, err := svc.store.EnsureGroup(ctx, "alice", []string{"bob", "boss"})
	if err != nil {
		t.Fatal(err)
	}
	cross, err := svc.store.EnsureGroup(ctx, "alice", []string{"bob", "sam"})
	if err != nil {
		t.Fatal(err)
	}
	vip, err := svc.store.EnsureGroup(ctx, "alice", []string{"bob", "vip"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.store.Send(ctx, MessageRecord{ChannelID: cross.ID, UserID: "sam", Username: "sam", Message: "拆分前的群消息"}); err != nil {
		t.Fatal(err)
	}
	send := func(channelID string) (int, string) {
		res := companyTestCall(t, handler, "alice", http.MethodPost, "/api/chat/send", `{"channel_id":"`+channelID+`","message":"hi"}`)
		return res.Code, res.Body.String()
	}
	if code, body := send(same.ID); code != http.StatusOK || strings.Contains(body, `"error"`) {
		t.Errorf("对照:同公司小群照常能发: %d %s", code, body)
	}
	if code, body := send(cross.ID); code != http.StatusForbidden || !strings.Contains(body, "cross_company_forbidden") {
		t.Errorf("跨公司小群发帖应 403: %d %s", code, body)
	}
	if res := companyTestCall(t, handler, "alice", http.MethodGet, "/api/chat/messages?channel_id="+cross.ID, ""); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "拆分前的群消息") {
		t.Errorf("跨公司小群的历史照常可读: %d %s", res.Code, res.Body.String())
	}
	if code, body := send(vip.ID); code != http.StatusOK || strings.Contains(body, `"error"`) {
		t.Errorf("view_all 成员(在别家公司)不触发只读: %d %s", code, body)
	}
}

func TestCompanyBoundaryGroupMessageReadOnlyMattermost(t *testing.T) {
	var mu sync.Mutex
	posted := []string{}
	members := map[string][]string{
		"gm-same":  {"mm-alice", "mm-bob"},
		"gm-cross": {"mm-alice", "mm-bob", "mm-sam"},
		"gm-vip":   {"mm-alice", "mm-vip"},
	}
	names := map[string]string{"mm-alice": "alice", "mm-bob": "bob", "mm-sam": "sam", "mm-vip": "vip"}
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case r.Method == http.MethodGet && path == "/api/v4/posts/post-src":
			writeJSON(w, http.StatusOK, map[string]any{"id": "post-src", "channel_id": "channel-src", "user_id": "mm-alice", "message": "原始消息"})

		case r.Method == http.MethodGet && path == "/api/v4/channels/channel-src":
			writeJSON(w, http.StatusOK, map[string]any{"id": "channel-src", "type": "P", "team_id": "team-hq", "name": "src"})
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/v4/channels/gm-") && strings.HasSuffix(path, "/members/mm-alice"):
			writeJSON(w, http.StatusOK, map[string]any{"user_id": "mm-alice"})
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/v4/channels/gm-") && strings.HasSuffix(path, "/members"):
			id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/v4/channels/"), "/members")
			out := []map[string]any{}
			if r.URL.Query().Get("page") == "0" || r.URL.Query().Get("page") == "" {
				for _, uid := range members[id] {
					out = append(out, map[string]any{"user_id": uid})
				}
			}
			writeJSON(w, http.StatusOK, out)
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/v4/channels/gm-"):
			id := strings.TrimPrefix(path, "/api/v4/channels/")
			writeJSON(w, http.StatusOK, map[string]any{"id": id, "type": "G", "name": "hash-" + id, "display_name": id})
		case r.Method == http.MethodPost && path == "/api/v4/users/ids":
			var ids []string
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &ids)
			out := []map[string]any{}
			for _, id := range ids {
				out = append(out, map[string]any{"id": id, "username": names[id]})
			}
			writeJSON(w, http.StatusOK, out)
		case r.Method == http.MethodPost && path == "/api/v4/posts":
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			mu.Lock()
			posted = append(posted, anyString(body["channel_id"]))
			mu.Unlock()
			writeJSON(w, http.StatusCreated, map[string]any{"id": "post-new", "channel_id": body["channel_id"], "create_at": 1780000000000})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()

	dir := t.TempDir()
	employees := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employees, []byte(`{
		"alice":{"mm_user_id":"mm-alice","active":true},"bob":{"mm_user_id":"mm-bob","active":true},
		"sam":{"mm_user_id":"mm-sam","active":true},"vip":{"mm_user_id":"mm-vip","active":true}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{ChatFile: filepath.Join(dir, "chat.json"), EmployeesFile: employees, SessionSecret: "test-secret", MattermostAPIURL: mm.URL})
	if err != nil {
		t.Fatal(err)
	}
	svc.boundary = groupTestBoundary()
	handler := svc.Routes()
	call := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		addChatSessionPayload(t, req, map[string]any{"username": "alice", "uid": "mm-alice"})
		req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	if res := call("/api/chat/send", `{"channel_id":"gm-cross","message":"hi"}`); !isCrossCompanyForbidden(res) {
		t.Errorf("MM 跨公司小群发帖应 403: %d %s", res.Code, res.Body.String())
	}
	if res := call("/api/chat/forward", `{"source_post_id":"post-src","target_channel_id":"gm-cross"}`); !isCrossCompanyForbidden(res) {
		t.Errorf("转发进跨公司小群应 403: %d %s", res.Code, res.Body.String())
	}
	if res := call("/api/chat/send", `{"channel_id":"gm-same","message":"hi"}`); isCrossCompanyForbidden(res) {
		t.Errorf("对照:同公司小群不应被公司闸拦: %d %s", res.Code, res.Body.String())
	}
	if res := call("/api/chat/send", `{"channel_id":"gm-vip","message":"hi"}`); isCrossCompanyForbidden(res) {
		t.Errorf("view_all 成员不触发只读: %d %s", res.Code, res.Body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	for _, channel := range posted {
		if channel == "gm-cross" {
			t.Errorf("跨公司小群不应发出任何帖子: %v", posted)
		}
	}
}
