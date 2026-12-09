package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReplyToSnippet(t *testing.T) {

	long := strings.Repeat("字", 100)
	if got := replyToSnippet(mattermostPost{Message: long}); len([]rune(got)) != 83 || !strings.HasSuffix(got, "...") {
		t.Fatalf("正文应截断到 80 字+「...」(共83),得 %d 字 %q", len([]rune(got)), got)
	}

	if got := replyToSnippet(mattermostPost{Message: "  你好  "}); got != "你好" {
		t.Fatalf("短正文应 trim 后原样,得 %q", got)
	}

	img := mattermostPost{Message: zeroWidthSpace, Props: map[string]any{"jclaw_files": []any{map[string]any{"mime_type": "image/png"}}}}
	if got := replyToSnippet(img); got != "[图片]" {
		t.Fatalf("图片应 [图片],得 %q", got)
	}

	cases := []struct {
		mime, want string
	}{
		{"audio/mp4", "[语音]"},
		{"video/mp4", "[视频]"},
		{"application/pdf", "[文件]"},
	}
	for _, c := range cases {
		p := mattermostPost{Props: map[string]any{"jclaw_files": []any{map[string]any{"mime_type": c.mime}}}}
		if got := replyToSnippet(p); got != c.want {
			t.Errorf("mime %s 应 %s,得 %q", c.mime, c.want, got)
		}
	}

	if got := replyToSnippet(mattermostPost{FileIDs: []string{"f1"}}); got != "[文件]" {
		t.Fatalf("legacy 附件应 [文件],得 %q", got)
	}

	if got := replyToSnippet(mattermostPost{}); got != "" {
		t.Fatalf("全空应空串,得 %q", got)
	}
}

func TestAttachReplyToFreezesAuthorName(t *testing.T) {
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/posts/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "src-1", "channel_id": "chan-1", "user_id": "uid-zhou", "message": "你 10 号和 12 号会请假休息么",
			})
		case strings.HasPrefix(r.URL.Path, "/users/ids"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "uid-zhou", "username": "zhouwen", "display_name": "周文"},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mm.Close()
	svc := &Service{}
	client := mattermostUserClient{apiBase: mm.URL, client: mm.Client()}

	props := map[string]any{}
	svc.attachReplyTo(context.Background(), client, "chan-1", "src-1", props)
	rep, _ := props["jclaw_reply_to"].(map[string]any)
	if rep == nil {
		t.Fatalf("未附 jclaw_reply_to: %v", props)
	}
	if rep["author_name"] != "周文" || rep["author_username"] != "zhouwen" {
		t.Fatalf("作者名未冻结: %v", rep)
	}
	if rep["author_id"] != "uid-zhou" || !strings.Contains(rep["snippet"].(string), "请假") {
		t.Fatalf("原有字段被破坏: %v", rep)
	}

	mm2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/posts/") {
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "src-2", "channel_id": "chan-1", "user_id": "uid-gone", "message": "hi"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mm2.Close()
	props2 := map[string]any{}
	svc.attachReplyTo(context.Background(), mattermostUserClient{apiBase: mm2.URL, client: mm2.Client()}, "chan-1", "src-2", props2)
	rep2, _ := props2["jclaw_reply_to"].(map[string]any)
	if rep2 == nil || rep2["author_id"] != "uid-gone" {
		t.Fatalf("兜底路径破坏: %v", props2)
	}
	if _, has := rep2["author_name"]; has {
		t.Fatalf("反查失败不该写 author_name: %v", rep2)
	}
}
