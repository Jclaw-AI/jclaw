package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMobileChatPushUsesPushDispatchTokenAndSurfacesRejection(t *testing.T) {
	const want = "push-dispatch-secret"
	var got string
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("X-Push-Dispatch-Token")
		if got != want {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer worker.Close()

	s := &Service{config: Config{WorkerURL: worker.URL, PushDispatchToken: want}}
	if err := s.dispatchMobileChatPush(context.Background(), map[string]any{"recipients": []string{"tanaka"}}); err != nil {
		t.Fatalf("正确令牌应推送成功, err=%v", err)
	}
	if got != want {
		t.Fatalf("必须带 JCLAW_PUSH_DISPATCH_TOKEN, got %q", got)
	}

	s.config.PushDispatchToken = "wrong"
	err := s.dispatchMobileChatPush(context.Background(), map[string]any{"recipients": []string{"tanaka"}})
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("worker 拒绝时必须返回带状态码的错误, err=%v", err)
	}

	s.config.PushDispatchToken = ""
	if err := s.dispatchMobileChatPush(context.Background(), map[string]any{}); err == nil {
		t.Fatal("未配置推送令牌必须报错")
	}
}

func TestChatPushDataUsesSenderNotReservedFrom(t *testing.T) {
	var body map[string]any
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(http.StatusOK)
	}))
	defer worker.Close()
	s := &Service{config: Config{WorkerURL: worker.URL, PushDispatchToken: "tok", MessagePushEnabled: true}}
	s.fanoutChatMessageToRecipients(context.Background(), []string{"kimura"}, "ch1", "tanaka", "hello", false, "p1", 0, "")
	data, _ := body["data"].(map[string]any)
	if data == nil {
		t.Fatalf("推送请求里没有 data: %#v", body)
	}
	if _, bad := data["from"]; bad {
		t.Fatal("data 不能带 FCM 保留键 from")
	}
	if data["sender"] != "tanaka" {
		t.Fatalf("发送人应放在 data.sender, got %#v", data["sender"])
	}
}
