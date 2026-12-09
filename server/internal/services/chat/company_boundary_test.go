package chat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

const companyTestSubX = "11111111-1111-4111-8111-111111111111"

var companyTestSubsidiaryMembers = []string{"sam"}

func newCompanyBoundaryChatService(t *testing.T) (*Service, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	employeesFile := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesFile, []byte(`{
		"alice":{"display_name":"Alice","role":"member","mm_user_id":"mm-alice","active":true},
		"bob":{"display_name":"Bob","role":"member","mm_user_id":"mm-bob","active":true},
		"sam":{"display_name":"Sam","role":"ceo","mm_user_id":"mm-sam","active":true},
		"boss":{"display_name":"Boss","role":"boss","mm_user_id":"mm-boss","active":true}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{
		Environment: "development", SessionSecret: "test-secret", InternalEventToken: "internal-test-token",
		ChatFile: filepath.Join(dir, "chat.json"), EmployeesFile: employeesFile,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	userCompany := map[string]string{"alice": orgboundary.HQCompanyID, "bob": orgboundary.HQCompanyID, "boss": orgboundary.HQCompanyID, "sam": orgboundary.HQCompanyID}
	for _, username := range companyTestSubsidiaryMembers {
		userCompany[username] = companyTestSubX
	}
	svc.boundary = orgboundary.NewStatic(userCompany,
		[]orgboundary.Company{{ID: companyTestSubX, Code: "subx", Name: "子公司X", Kind: "subsidiary"}},
		func(v orgboundary.Viewer) bool { return v.Username == "boss" })
	return svc, svc.Routes()
}

func companyTestCall(t *testing.T, handler http.Handler, user, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	addChatSession(t, req, user, "system_user")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	return res
}

func isCrossCompanyForbidden(res *httptest.ResponseRecorder) bool {
	return res.Code == http.StatusForbidden && strings.Contains(res.Body.String(), `"error":"cross_company_forbidden"`)
}

func TestCompanyBoundaryTeamAndColleagues(t *testing.T) {
	_, handler := newCompanyBoundaryChatService(t)
	for _, path := range []string{"/api/team", "/api/colleagues"} {
		alice := companyTestCall(t, handler, "alice", http.MethodGet, path, "").Body.String()
		if !strings.Contains(alice, `"bob"`) || strings.Contains(alice, `"sam"`) {
			t.Fatalf("%s 本部员工应看到 bob、看不到子公司的 sam: %s", path, alice)
		}
		sam := companyTestCall(t, handler, "sam", http.MethodGet, path, "").Body.String()
		if strings.Contains(sam, `"bob"`) || strings.Contains(sam, `"alice"`) {
			t.Fatalf("%s 子公司社长(ceo 角色)不应看到本部的普通员工: %s", path, sam)
		}

		if !strings.Contains(sam, `"boss"`) {
			t.Fatalf("%s 子公司的人应看到持 view_all 的 boss: %s", path, sam)
		}
		boss := companyTestCall(t, handler, "boss", http.MethodGet, path, "").Body.String()
		if !strings.Contains(boss, `"sam"`) || !strings.Contains(boss, `"bob"`) {
			t.Fatalf("%s 对照组:view_all 应看到两家的人: %s", path, boss)
		}
	}
}

func TestCompanyBoundaryDirectAndGroupCreation(t *testing.T) {
	_, handler := newCompanyBoundaryChatService(t)
	if res := companyTestCall(t, handler, "alice", http.MethodPost, "/api/chat/dm-with", `{"username":"bob"}`); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"ok":true`) {
		t.Fatalf("同公司开私聊应成功: %d %s", res.Code, res.Body.String())
	}
	if res := companyTestCall(t, handler, "alice", http.MethodPost, "/api/chat/dm-with", `{"username":"sam"}`); !isCrossCompanyForbidden(res) {
		t.Fatalf("跨公司开私聊应 403 cross_company_forbidden: %d %s", res.Code, res.Body.String())
	}
	if res := companyTestCall(t, handler, "boss", http.MethodPost, "/api/chat/dm-with", `{"username":"sam"}`); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"ok":true`) {
		t.Fatalf("view_all 可跨公司开私聊: %d %s", res.Code, res.Body.String())
	}

	if res := companyTestCall(t, handler, "alice", http.MethodPost, "/api/chat/group", `{"usernames":["bob","sam"]}`); !isCrossCompanyForbidden(res) {
		t.Fatalf("建群拉别家的人应 403: %d %s", res.Code, res.Body.String())
	}
	group := companyTestCall(t, handler, "alice", http.MethodPost, "/api/chat/group", `{"usernames":["bob","boss"]}`)
	if group.Code != http.StatusOK || !strings.Contains(group.Body.String(), `"channel_id"`) {
		t.Fatalf("同公司建群应成功: %d %s", group.Code, group.Body.String())
	}
	channelID := jsonField(t, group.Body.String(), "channel_id")
	if res := companyTestCall(t, handler, "alice", http.MethodPost, "/api/chat/group/members", `{"channel_id":"`+channelID+`","action":"add","usernames":["sam"]}`); !isCrossCompanyForbidden(res) {
		t.Fatalf("往群里加别家的人应 403: %d %s", res.Code, res.Body.String())
	}
	if res := companyTestCall(t, handler, "boss", http.MethodPost, "/api/chat/group/members", `{"channel_id":"`+channelID+`","action":"add","usernames":["sam"]}`); isCrossCompanyForbidden(res) {
		t.Fatalf("对照组:view_all 加别家的人不应被公司闸拦: %d %s", res.Code, res.Body.String())
	}
}

func TestCompanyBoundaryExistingCrossCompanyDirectReadableButNotSendable(t *testing.T) {
	svc, handler := newCompanyBoundaryChatService(t)
	ctx := context.Background()

	cross, err := svc.store.EnsureDirect(ctx, "alice", "sam")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.store.Send(ctx, MessageRecord{ChannelID: cross.ID, UserID: "sam", Username: "sam", Message: "拆分前的消息"}); err != nil {
		t.Fatal(err)
	}
	same, err := svc.store.EnsureDirect(ctx, "alice", "bob")
	if err != nil {
		t.Fatal(err)
	}

	read := companyTestCall(t, handler, "alice", http.MethodGet, "/api/chat/messages?channel_id="+cross.ID, "")
	if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), "拆分前的消息") {
		t.Fatalf("已有跨公司私聊应照常可读: %d %s", read.Code, read.Body.String())
	}
	if res := companyTestCall(t, handler, "alice", http.MethodPost, "/api/chat/send", `{"channel_id":"`+cross.ID+`","message":"hi"}`); !isCrossCompanyForbidden(res) {
		t.Fatalf("往跨公司私聊发送应 403: %d %s", res.Code, res.Body.String())
	}
	if res := companyTestCall(t, handler, "alice", http.MethodPost, "/api/chat/send", `{"channel_id":"`+same.ID+`","message":"hi"}`); res.Code != http.StatusOK || strings.Contains(res.Body.String(), `"error"`) {
		t.Fatalf("对照组:同公司私聊应能发送: %d %s", res.Code, res.Body.String())
	}
}

func jsonField(t *testing.T, body, key string) string {
	t.Helper()
	marker := `"` + key + `":"`
	i := strings.Index(body, marker)
	if i < 0 {
		t.Fatalf("no %s in %s", key, body)
	}
	rest := body[i+len(marker):]
	return rest[:strings.Index(rest, `"`)]
}
