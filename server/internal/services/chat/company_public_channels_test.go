package chat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

var publicTestSamCompany = companyTestSubX

const companyTestSubY = "22222222-2222-4222-8222-222222222222"

func TestCompanyBoundaryPublicChannels(t *testing.T) {
	type channel = map[string]any
	hqSquare := channel{"id": "hq-square", "team_id": "team-hq", "type": "O", "name": "town-square", "display_name": "本部全员", "total_msg_count": 5}
	ySquare := channel{"id": "y-square", "team_id": "team-y", "type": "O", "name": "town-square", "display_name": "Y 全员"}
	samDM := channel{"id": "dm-sam-alice", "team_id": "", "type": "D", "name": "mm-alice__mm-sam", "display_name": ""}

	tinaDM := channel{"id": "dm-tina-alice", "team_id": "", "type": "D", "name": "mm-alice__mm-tina", "display_name": "", "total_msg_count": 3}
	byToken := map[string]map[string][]channel{
		"tok-alice": {"team-hq": {hqSquare}},
		"tok-sam":   {"team-hq": {hqSquare, samDM}},
		"tok-tina":  {"team-hq": {hqSquare, tinaDM}, "team-y": {ySquare, tinaDM}},
	}
	all := map[string]channel{"hq-square": hqSquare, "y-square": ySquare, "dm-sam-alice": samDM, "dm-tina-alice": tinaDM}
	var mu sync.Mutex
	posted := []string{}
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		teams := byToken[token]
		path := r.URL.Path
		switch {
		case r.Method == http.MethodGet && path == "/api/v4/users/me/teams":
			out := []map[string]any{}
			for id := range teams {
				out = append(out, map[string]any{"id": id})
			}
			writeJSON(w, http.StatusOK, out)
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/v4/users/me/teams/") && strings.HasSuffix(path, "/channels/members"):
			writeJSON(w, http.StatusOK, []map[string]any{})
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/v4/users/me/teams/") && strings.HasSuffix(path, "/channels"):
			id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/v4/users/me/teams/"), "/channels")
			writeJSON(w, http.StatusOK, teams[id])
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/posts"):
			writeJSON(w, http.StatusOK, map[string]any{"order": []string{}, "posts": map[string]any{}})
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/v4/channels/") && strings.Contains(path, "/members"):
			writeJSON(w, http.StatusOK, []map[string]any{})
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/v4/channels/"):
			if c, ok := all[strings.TrimPrefix(path, "/api/v4/channels/")]; ok {
				writeJSON(w, http.StatusOK, c)
				return
			}
			http.NotFound(w, r)
		case r.Method == http.MethodPost && path == "/api/v4/posts":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			posted = append(posted, anyString(body["channel_id"]))
			mu.Unlock()
			writeJSON(w, http.StatusCreated, map[string]any{"id": "p1", "channel_id": body["channel_id"], "create_at": 1780000000000})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()

	dir := t.TempDir()
	employees := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employees, []byte(`{
		"alice":{"mm_user_id":"mm-alice","active":true},"sam":{"mm_user_id":"mm-sam","active":true},"tina":{"mm_user_id":"mm-tina","active":true}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{ChatFile: filepath.Join(dir, "chat.json"), EmployeesFile: employees, SessionSecret: "test-secret", MattermostAPIURL: mm.URL, MattermostTeamID: "team-hq"})
	if err != nil {
		t.Fatal(err)
	}
	svc.boundary = orgboundary.NewStatic(
		map[string]string{"alice": orgboundary.HQCompanyID, "sam": publicTestSamCompany, "tina": companyTestSubY},
		[]orgboundary.Company{
			{ID: companyTestSubX, Code: "subx", Name: "子公司X", Kind: "branch"},
			{ID: companyTestSubY, Code: "suby", Name: "子公司Y", Kind: "subsidiary", MMTeamID: "team-y"},
		},
		func(orgboundary.Viewer) bool { return false })
	handler := svc.Routes()
	call := func(user, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		addChatSessionPayload(t, req, map[string]any{"username": user, "uid": "mm-" + user})
		req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "tok-" + user})
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	channelIDCounts := func(user string) map[string]int {
		res := call(user, http.MethodGet, "/api/channels", "")
		var payload struct {
			Channels []map[string]any `json:"channels"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
			t.Fatalf("channels %s: %d %s", user, res.Code, res.Body.String())
		}
		out := map[string]int{}
		for _, c := range payload.Channels {
			out[anyString(c["id"])]++
		}
		return out
	}
	channelIDs := func(user string) map[string]bool {
		out := map[string]bool{}
		for id := range channelIDCounts(user) {
			out[id] = true
		}
		return out
	}

	if got := channelIDs("alice"); !got["hq-square"] {
		t.Errorf("对照:本部的人看得到本部全员群: %v", got)
	}
	sam := channelIDs("sam")
	if sam["hq-square"] {
		t.Errorf("子公司(没配 team)的人不应在列表里看到本部全员群: %v", sam)
	}
	if !sam["dm-sam-alice"] {
		t.Errorf("私聊照常列出(不因此踢出 team): %v", sam)
	}
	if res := call("sam", http.MethodGet, "/api/chat/messages?channel_id=hq-square", ""); res.Code != http.StatusForbidden {
		t.Errorf("子公司的人读本部全员群应 403: %d %s", res.Code, res.Body.String())
	}
	if res := call("sam", http.MethodPost, "/api/chat/send", `{"channel_id":"hq-square","message":"hi"}`); res.Code == http.StatusOK && !strings.Contains(res.Body.String(), `"error"`) {
		t.Errorf("子公司的人往本部全员群发帖应被拒: %d %s", res.Code, res.Body.String())
	}
	unread := func(user string) float64 {
		res := call(user, http.MethodGet, "/api/chat/unread-summary", "")
		var payload map[string]any
		_ = json.Unmarshal(res.Body.Bytes(), &payload)
		n, _ := payload["total_unread"].(float64)
		return n
	}
	if got := unread("alice"); got != 5 {
		t.Errorf("对照:本部的人未读数含本部全员群 5 条: %v", got)
	}
	if got := unread("sam"); got != 0 {
		t.Errorf("子公司的人未读数不应算进本部全员群: %v", got)
	}
	tina := channelIDs("tina")
	if !tina["y-square"] || tina["hq-square"] {
		t.Errorf("配了 team 的子公司只看得到本公司全员群: %v", tina)
	}
	if got := channelIDCounts("tina")["dm-tina-alice"]; got != 1 {
		t.Errorf("人在两个 team 时同一私聊只能列一次,实际 %d 次", got)
	}
	if got := unread("tina"); got != 3 {
		t.Errorf("跨 team 重复返回的私聊未读只算一次(3),实际 %v", got)
	}
	if res := call("tina", http.MethodGet, "/api/chat/messages?channel_id=y-square", ""); res.Code != http.StatusOK {
		t.Errorf("对照:读本公司全员群照常: %d %s", res.Code, res.Body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	for _, ch := range posted {
		if ch == "hq-square" {
			t.Errorf("不应往本部全员群发出任何帖子: %v", posted)
		}
	}
}
