package worker

import "testing"

func TestOverlayTodoWithFeedKeepsOnlyLiveItems(t *testing.T) {
	feed := []NotificationFeedItem{
		{ID: "f1", Kind: feedPlanSubmitted, Payload: map[string]any{"task_id": "task_1"}, CreatedAt: "2026-09-20T01:00:00Z"},
		{ID: "f2", Kind: feedPlanSubmitted, Payload: map[string]any{"task_id": "task_1"}, CreatedAt: "2026-09-21T01:00:00Z"},
		{ID: "f3", Kind: feedPlanSubmitted, Payload: map[string]any{"task_id": "task_done"}, CreatedAt: "2026-09-23T01:00:00Z"},
	}
	virtual := []NotificationFeedItem{
		{ID: "todo:plan:task_1", Kind: feedPlanSubmitted, Payload: map[string]any{"task_id": "task_1"}, CreatedAt: "2026-09-22T01:00:00Z"},
		{ID: "todo:plan:task_2", Kind: feedPlanSubmitted, Payload: map[string]any{"task_id": "task_2"}, CreatedAt: "2026-09-18T01:00:00Z"},
	}
	got := overlayTodoWithFeed(virtual, feed)
	ids := []string{}
	for _, it := range got {
		ids = append(ids, it.ID)
	}
	want := []string{"f2", "todo:plan:task_2"}
	if len(ids) != len(want) {
		t.Fatalf("得到 %v，期望 %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("得到 %v，期望 %v", ids, want)
		}
	}
}

func TestNormalizeTodoTimeAcceptsCommonLayouts(t *testing.T) {
	if got := normalizeTodoTime("2026-09-22 09:30:00"); got != "2026-09-22T09:30:00Z" {
		t.Errorf("got %q", got)
	}
	if got := normalizeTodoTime("2026-09-22"); got != "2026-09-22T00:00:00Z" {
		t.Errorf("got %q", got)
	}
	if got := normalizeTodoTime("garbage"); got == "" {
		t.Error("解析不了也要给个时间，不能空")
	}
}
