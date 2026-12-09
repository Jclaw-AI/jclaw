package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

var reachTestViewAllHolder = "boss"

func TestCompanyBoundaryViewAllHolderReachable(t *testing.T) {
	svc, handler := newCompanyBoundaryChatService(t)
	userCompany := map[string]string{"alice": orgboundary.HQCompanyID, "bob": orgboundary.HQCompanyID, "boss": orgboundary.HQCompanyID, "sam": companyTestSubX}
	svc.boundary = orgboundary.NewStatic(userCompany,
		[]orgboundary.Company{{ID: companyTestSubX, Code: "subx", Name: "子公司X", Kind: "subsidiary"}},
		func(v orgboundary.Viewer) bool { return v.Username == reachTestViewAllHolder })

	for _, path := range []string{"/api/team", "/api/colleagues"} {
		body := companyTestCall(t, handler, "sam", http.MethodGet, path, "").Body.String()
		if !strings.Contains(body, `"boss"`) {
			t.Errorf("%s:子公司的人应看到持 view_all 的 boss: %s", path, body)
		}
		if strings.Contains(body, `"alice"`) || strings.Contains(body, `"bob"`) {
			t.Errorf("%s 对照:本部普通员工照旧不可见: %s", path, body)
		}
	}

	if res := companyTestCall(t, handler, "sam", http.MethodPost, "/api/chat/dm-with", `{"username":"boss"}`); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"ok":true`) {
		t.Errorf("子公司的人应能向持 view_all 的人发起私聊: %d %s", res.Code, res.Body.String())
	}
	if res := companyTestCall(t, handler, "sam", http.MethodPost, "/api/chat/dm-with", `{"username":"alice"}`); !isCrossCompanyForbidden(res) {
		t.Errorf("对照:向本部普通员工发起私聊仍应 403: %d %s", res.Code, res.Body.String())
	}

	ctx := context.Background()
	dm, err := svc.store.EnsureDirect(ctx, "sam", "boss")
	if err != nil {
		t.Fatal(err)
	}
	for _, sender := range []string{"sam", "boss"} {
		res := companyTestCall(t, handler, sender, http.MethodPost, "/api/chat/send", `{"channel_id":"`+dm.ID+`","message":"hi"}`)
		if res.Code != http.StatusOK || strings.Contains(res.Body.String(), `"error"`) {
			t.Errorf("%s 在与 view_all 持有人的私聊里应能发: %d %s", sender, res.Code, res.Body.String())
		}
	}
	var channels struct {
		Channels []map[string]any `json:"channels"`
	}
	_ = json.Unmarshal(companyTestCall(t, handler, "sam", http.MethodGet, "/api/channels", "").Body.Bytes(), &channels)
	found := false
	for _, c := range channels.Channels {
		if anyString(c["id"]) == dm.ID {
			found = true
			if c["cross_company_read_only"] != false {
				t.Errorf("与 view_all 持有人的私聊不应只读: %v", c)
			}
		}
	}
	if !found {
		t.Errorf("与 view_all 持有人的私聊应在频道列表里: %v", channels.Channels)
	}

	asked := companyTestCall(t, handler, "sam", http.MethodGet, "/api/presence?usernames=boss,alice", "").Body.String()
	if !strings.Contains(asked, `"boss"`) || strings.Contains(asked, `"alice"`) {
		t.Errorf("在线状态:boss 可见、alice 不可见: %s", asked)
	}
}
