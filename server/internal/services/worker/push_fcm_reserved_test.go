package worker

import "testing"

func TestFCMMessageDropsReservedDataKeys(t *testing.T) {
	payload := PushPayload{
		Title: "tanaka", Body: "hi", Kind: "chat-message",
		Data: map[string]any{"from": "tanaka", "google.x": "1", "gcm.y": "2", "notification": "n", "message_type": "m", "channel_id": "c1"},
	}
	msg := fcmMessage("token", payload)
	data, ok := msg["message"].(map[string]any)["data"].(map[string]string)
	if !ok {
		t.Fatalf("fcm message data 结构不对: %#v", msg)
	}
	for _, reserved := range []string{"from", "google.x", "gcm.y", "notification", "message_type"} {
		if _, present := data[reserved]; present {
			t.Errorf("FCM 保留键 %q 不能下发", reserved)
		}
	}
	if data["sender"] != "tanaka" {
		t.Errorf("from 应改名 sender 保留信息, got %q", data["sender"])
	}
	if data["channel_id"] != "c1" {
		t.Error("普通键必须保留（阳性对照）")
	}
}

func TestFCMSafeDataKeepsExplicitSender(t *testing.T) {
	out := fcmSafeData(map[string]string{"from": "a", "sender": "b"})
	if out["sender"] != "b" {
		t.Fatalf("已有 sender 不能被 from 覆盖, got %q", out["sender"])
	}
}
