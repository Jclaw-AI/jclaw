package worker

import "testing"

func TestFeedTargetForMissedCalls(t *testing.T) {
	if got := feedCategory(feedCallMissed); got != notifCatCall {
		t.Errorf("call_missed 分类 = %q，期望 call", got)
	}
	human := NotificationFeedItem{Kind: feedCallMissed, RefType: "call", RefID: "cs_1",
		Payload: map[string]any{"caller": "alice", "room": "dm-alice-bob"}}
	if got := feedTarget(human); got.Type != "call" || got.ID != "alice" {
		t.Errorf("真人来电 target = %+v", got)
	}
	bot := NotificationFeedItem{Kind: feedCallMissed, RefType: "call", RefID: "cs_2",
		Payload: map[string]any{"caller": "jclaw", "room": "jclaw-vr-task-1"}}
	if got := feedTarget(bot); got.Type != "" && got.Type != "none" {
		t.Errorf("机器人来电不该有落点，得到 %+v", got)
	}
}
