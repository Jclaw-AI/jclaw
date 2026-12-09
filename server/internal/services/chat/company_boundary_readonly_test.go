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
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

func readOnlyByChannel(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var payload struct {
		Channels []map[string]any `json:"channels"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("channels payload: %v %s", err, body)
	}
	out := map[string]any{}
	for _, channel := range payload.Channels {
		value, ok := channel["cross_company_read_only"]
		if !ok {
			t.Errorf("每个频道都应带 cross_company_read_only 字段: %v", channel)
		}
		out[anyString(channel["id"])] = value
	}
	return out
}

func messagesReadOnly(t *testing.T, res *httptest.ResponseRecorder) any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatalf("messages payload: %v %s", err, res.Body.String())
	}
	value, ok := payload["cross_company_read_only"]
	if !ok {
		t.Errorf("messages 响应应带 cross_company_read_only: %s", res.Body.String())
	}
	return value
}

func TestCompanyBoundaryChannelReadOnlyFlagLocal(t *testing.T) {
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
	dmSam, err := svc.store.EnsureDirect(ctx, "alice", "sam")
	if err != nil {
		t.Fatal(err)
	}
	dmBob, err := svc.store.EnsureDirect(ctx, "alice", "bob")
	if err != nil {
		t.Fatal(err)
	}
	vipMixed, err := svc.store.EnsureGroup(ctx, "vip", []string{"bob", "sam"})
	if err != nil {
		t.Fatal(err)
	}

	res := companyTestCall(t, handler, "alice", http.MethodGet, "/api/channels", "")
	if res.Code != http.StatusOK {
		t.Fatalf("channels: %d %s", res.Code, res.Body.String())
	}
	flags := readOnlyByChannel(t, res.Body.Bytes())
	want := map[string]bool{same.ID: false, cross.ID: true, vip.ID: false, dmSam.ID: true, dmBob.ID: false}
	for id, expected := range want {
		if flags[id] != expected {
			t.Errorf("频道 %s: cross_company_read_only=%v,应为 %v (全部: %v)", id, flags[id], expected, flags)
		}
	}

	for id, expected := range want {
		res := companyTestCall(t, handler, "alice", http.MethodGet, "/api/chat/messages?channel_id="+id, "")
		if res.Code != http.StatusOK {
			t.Errorf("messages %s: %d %s", id, res.Code, res.Body.String())
			continue
		}
		if got := messagesReadOnly(t, res); got != expected {
			t.Errorf("messages %s: cross_company_read_only=%v,应为 %v", id, got, expected)
		}
	}

	res = companyTestCall(t, handler, "vip", http.MethodGet, "/api/channels", "")
	if flags := readOnlyByChannel(t, res.Body.Bytes()); flags[vipMixed.ID] != false {
		t.Errorf("view_all 发帖人看混合群应为 false: %v", flags)
	}
}

func TestCompanyBoundaryChannelReadOnlyFlagMattermost(t *testing.T) {
	members := map[string][]string{
		"gm-same":  {"mm-alice", "mm-bob"},
		"gm-cross": {"mm-alice", "mm-bob", "mm-sam"},
		"gm-vip":   {"mm-alice", "mm-vip"},
	}
	names := map[string]string{"mm-alice": "alice", "mm-bob": "bob", "mm-sam": "sam", "mm-vip": "vip"}
	channels := []map[string]any{
		{"id": "gm-same", "type": "G", "name": "hash-same", "display_name": "same"},
		{"id": "gm-cross", "type": "G", "name": "hash-cross", "display_name": "cross"},
		{"id": "gm-vip", "type": "G", "name": "hash-vip", "display_name": "vip"},
		{"id": "dm-sam", "type": "D", "name": "mm-alice__mm-sam", "display_name": ""},
		{"id": "dm-bob", "type": "D", "name": "mm-alice__mm-bob", "display_name": ""},
	}
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case r.Method == http.MethodGet && path == "/api/v4/users/me/teams":
			writeJSON(w, http.StatusOK, []map[string]any{{"id": "team-1"}})
		case r.Method == http.MethodGet && path == "/api/v4/users/me/teams/team-1/channels":
			writeJSON(w, http.StatusOK, channels)
		case r.Method == http.MethodGet && path == "/api/v4/users/me/teams/team-1/channels/members":
			writeJSON(w, http.StatusOK, []map[string]any{})
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/posts"):
			writeJSON(w, http.StatusOK, map[string]any{"order": []string{}, "posts": map[string]any{}})
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/v4/channels/") && strings.HasSuffix(path, "/members/mm-alice"):
			writeJSON(w, http.StatusOK, map[string]any{"user_id": "mm-alice"})
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/v4/channels/") && strings.HasSuffix(path, "/members"):
			id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/v4/channels/"), "/members")
			out := []map[string]any{}
			if r.URL.Query().Get("page") == "0" || r.URL.Query().Get("page") == "" {
				for _, uid := range members[id] {
					out = append(out, map[string]any{"user_id": uid})
				}
			}
			writeJSON(w, http.StatusOK, out)
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/v4/channels/"):
			id := strings.TrimPrefix(path, "/api/v4/channels/")
			for _, channel := range channels {
				if channel["id"] == id {
					writeJSON(w, http.StatusOK, channel)
					return
				}
			}
			http.NotFound(w, r)
		case r.Method == http.MethodPost && path == "/api/v4/users/ids":
			var ids []string
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &ids)
			out := []map[string]any{}
			for _, id := range ids {
				out = append(out, map[string]any{"id": id, "username": names[id]})
			}
			writeJSON(w, http.StatusOK, out)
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
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		addChatSessionPayload(t, req, map[string]any{"username": "alice", "uid": "mm-alice"})
		req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}

	res := get("/api/channels")
	if res.Code != http.StatusOK {
		t.Fatalf("channels: %d %s", res.Code, res.Body.String())
	}
	flags := readOnlyByChannel(t, res.Body.Bytes())
	want := map[string]bool{"gm-same": false, "gm-cross": true, "gm-vip": false, "dm-sam": true, "dm-bob": false}
	for id, expected := range want {
		if flags[id] != expected {
			t.Errorf("MM 频道 %s: cross_company_read_only=%v,应为 %v (全部: %v)", id, flags[id], expected, flags)
		}
	}
	for id, expected := range want {
		res := get("/api/chat/messages?channel_id=" + id)
		if res.Code != http.StatusOK {
			t.Errorf("MM messages %s: %d %s", id, res.Code, res.Body.String())
			continue
		}
		if got := messagesReadOnly(t, res); got != expected {
			t.Errorf("MM messages %s: cross_company_read_only=%v,应为 %v", id, got, expected)
		}
	}
}

func TestCompanyBoundaryContactCompanyFields(t *testing.T) {
	_, handler := newCompanyBoundaryChatService(t)
	for _, path := range []string{"/api/colleagues", "/api/team"} {
		for _, viewer := range []string{"boss", "alice"} {
			res := companyTestCall(t, handler, viewer, http.MethodGet, path, "")
			var payload struct {
				Members []map[string]any `json:"members"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil || len(payload.Members) == 0 {
				t.Fatalf("%s as %s: %v %s", path, viewer, err, res.Body.String())
			}
			sawSam := false
			for _, member := range payload.Members {
				id, hasID := member["company_id"]
				_, hasName := member["company_name"]
				if !hasID || !hasName {
					t.Errorf("%s as %s: 人员项缺 company 字段: %v", path, viewer, member)
					continue
				}
				wantID := orgboundary.HQCompanyID
				if member["username"] == "sam" {
					sawSam = true
					wantID = companyTestSubX
					if member["company_name"] != "子公司X" {
						t.Errorf("%s as %s: sam 的 company_name 应为 子公司X: %v", path, viewer, member)
					}
				}
				if id != wantID {
					t.Errorf("%s as %s: %v 的 company_id=%v,应为 %v", path, viewer, member["username"], id, wantID)
				}
			}

			if sawSam != (viewer == "boss") {
				t.Errorf("%s as %s: 是否看到 sam=%v", path, viewer, sawSam)
			}
		}
	}
}
