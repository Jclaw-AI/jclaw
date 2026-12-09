package call

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIsMattermostID(t *testing.T) {

	if !isMattermostID("abcdefghijklmnopqrstuvwxyz") {
		t.Errorf("26-char base36 should be a MM id")
	}
	if !isMattermostID("a1b2c3d4e5f6g7h8i9j0k1l2m3") {
		t.Errorf("26-char alnum should be a MM id")
	}

	if isMattermostID("c7a62a25-1769-4855-b039-59e18d29d46f") {
		t.Errorf("UUID must NOT be treated as a MM id")
	}
	if isMattermostID("") || isMattermostID("short") {
		t.Errorf("empty/short must not be a MM id")
	}
	if isMattermostID("ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		t.Errorf("uppercase is not a valid MM id")
	}
}

func TestPostMattermostMessageAddsBotAndRetriesOn403(t *testing.T) {
	var posts int
	var memberAdds int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/posts":
			posts++
			if posts == 1 {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"您没有对应的权限。"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "summary-post-id"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/channels/channel-1/members":
			memberAdds++
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if payload["user_id"] != "bot-user-id" {
				t.Fatalf("member add payload = %#v", payload)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	s := &Service{config: Config{MattermostAPIURL: srv.URL, MattermostBotToken: "bot-token", MattermostBotUserID: "bot-user-id"}}
	postID, err := s.postMattermostMessage(context.Background(), "channel-1", "", "📞 call record", nil, "")
	if err != nil {
		t.Fatalf("postMattermostMessage() error = %v", err)
	}
	if postID != "summary-post-id" || posts != 2 || memberAdds != 1 {
		t.Fatalf("postID=%q posts=%d memberAdds=%d", postID, posts, memberAdds)
	}
}
