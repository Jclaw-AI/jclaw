package chat

import (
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

func TestCompanyBoundaryMattermostSendAndForward(t *testing.T) {
	var mu sync.Mutex
	posted := []string{}
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/posts/post-src":
			writeJSON(w, http.StatusOK, map[string]any{"id": "post-src", "channel_id": "channel-src", "user_id": "mm-alice", "message": "原始消息"})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-src":
			writeJSON(w, http.StatusOK, map[string]any{"id": "channel-src", "type": "P", "team_id": "team-hq", "name": "src"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/dm-cross":
			writeJSON(w, http.StatusOK, map[string]any{"id": "dm-cross", "type": "D", "name": "mm-alice__mm-sam"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/dm-same":
			writeJSON(w, http.StatusOK, map[string]any{"id": "dm-same", "type": "D", "name": "mm-alice__mm-bob"})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/members/mm-alice"):
			writeJSON(w, http.StatusOK, map[string]any{"user_id": "mm-alice"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/posts":
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			mu.Lock()
			posted = append(posted, anyString(body["channel_id"]))
			mu.Unlock()
			writeJSON(w, http.StatusCreated, map[string]any{"id": "post-new", "channel_id": body["channel_id"], "create_at": 1780000000000})
		default:
			t.Errorf("unexpected mm request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mm.Close()

	dir := t.TempDir()
	employeesFile := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesFile, []byte(`{
		"alice":{"display_name":"Alice","mm_user_id":"mm-alice","active":true},
		"bob":{"display_name":"Bob","mm_user_id":"mm-bob","active":true},
		"sam":{"display_name":"Sam","mm_user_id":"mm-sam","active":true}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{ChatFile: filepath.Join(dir, "chat.json"), EmployeesFile: employeesFile, SessionSecret: "test-secret", MattermostAPIURL: mm.URL})
	if err != nil {
		t.Fatal(err)
	}
	userCompany := map[string]string{"alice": orgboundary.HQCompanyID, "bob": orgboundary.HQCompanyID, "sam": orgboundary.HQCompanyID}
	for _, username := range companyTestSubsidiaryMembers {
		userCompany[username] = companyTestSubX
	}
	svc.boundary = orgboundary.NewStatic(userCompany, nil, nil)
	handler := svc.Routes()
	call := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		addChatSessionPayload(t, req, map[string]any{"username": "alice", "uid": "mm-alice"})
		req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}

	if res := call("/api/chat/send", `{"channel_id":"dm-cross","message":"hi"}`); !isCrossCompanyForbidden(res) {
		t.Fatalf("MM 形态往跨公司私聊发送应 403: %d %s", res.Code, res.Body.String())
	}
	if res := call("/api/chat/forward", `{"source_post_id":"post-src","target_channel_id":"dm-cross"}`); !isCrossCompanyForbidden(res) {
		t.Fatalf("转发进跨公司私聊应 403: %d %s", res.Code, res.Body.String())
	}

	dmReq := httptest.NewRequest(http.MethodGet, "/api/chat/dm?peer=sam", nil)
	addChatSessionPayload(t, dmReq, map[string]any{"username": "alice", "uid": "mm-alice"})
	dmReq.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	dmRes := httptest.NewRecorder()
	handler.ServeHTTP(dmRes, dmReq)
	if !isCrossCompanyForbidden(dmRes) {
		t.Fatalf("GET /api/chat/dm 跨公司应 403: %d %s", dmRes.Code, dmRes.Body.String())
	}
	mu.Lock()
	if len(posted) != 0 {
		t.Fatalf("被拒的请求不应发出任何帖子: %v", posted)
	}
	mu.Unlock()

	if res := call("/api/chat/send", `{"channel_id":"dm-same","message":"hi"}`); res.Code != http.StatusOK || strings.Contains(res.Body.String(), `"error"`) {
		t.Fatalf("同公司私聊应能发送: %d %s", res.Code, res.Body.String())
	}
	if res := call("/api/chat/forward", `{"source_post_id":"post-src","target_channel_id":"dm-same"}`); res.Code != http.StatusOK || strings.Contains(res.Body.String(), `"error"`) {
		t.Fatalf("同公司转发应成功: %d %s", res.Code, res.Body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(posted) != 2 || posted[0] != "dm-same" || posted[1] != "dm-same" {
		t.Fatalf("同公司两条应各发一帖到 dm-same: %v", posted)
	}
}
