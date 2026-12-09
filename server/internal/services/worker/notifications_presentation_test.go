package worker

import "testing"

func TestFeedCategoryCoversEveryKind(t *testing.T) {
	cases := map[string]string{
		feedPlanSubmitted:             notifCatPlan,
		feedPlanReturned:              notifCatPlan,
		feedPlanWorkbenchReview:       notifCatPlan,
		feedPlanWorkbenchGoalOpen:     notifCatPlan,
		feedPlanWorkbenchTaskAssigned: notifCatPlan,
		feedPlanApproved:              notifCatPlan,
		feedPlanSlotOverdue:           notifCatPlan,
		feedDailyPlan:                 notifCatDigest,
		feedDailySummary:              notifCatDigest,
		feedPlanOverrunReport:         notifCatDigest,
		feedAnnouncementPublished:     notifCatAnnouncement,
		feedFeedbackSubmitted:         notifCatOps,
		feedTaskAssigned:              notifCatTask,
		feedTaskOverdue:               notifCatTask,
	}
	for kind, want := range cases {
		if got := feedCategory(kind); got != want {
			t.Errorf("%s 应归类为 %s，实际 %s", kind, want, got)
		}
	}

	if feedCategory(feedPlanOverrunReport) == notifCatPlan {
		t.Error("超支周报是摘要不是待审计划，不该进「计划」筛选")
	}
}

func TestFeedPriorityKeepsDigestsQuiet(t *testing.T) {
	if feedPriority(feedTaskOverdue) != notifPriorityCritical {
		t.Error("任务已超期必须是 critical")
	}
	for _, kind := range []string{feedDailyPlan, feedDailySummary, feedPlanOverrunReport} {
		if feedPriority(kind) != notifPriorityLow {
			t.Errorf("%s 是摘要，应为 low", kind)
		}
	}

	if feedPriority("something_brand_new") != notifPriorityNormal {
		t.Error("未知 kind 应兜底 normal")
	}
}

func TestFeedTargetFallsBackToTask(t *testing.T) {

	plain := NotificationFeedItem{Kind: feedTaskComment, Payload: map[string]any{"task_id": "task_3"}}
	if got := feedTarget(plain); got.Type != "task" || got.ID != "task_3" {
		t.Fatalf("任务通知应跳任务，实际 %+v", got)
	}

	if got := feedTarget(NotificationFeedItem{Kind: feedDailySummary}); got.Type != "none" {
		t.Fatalf("无目标应为 none，实际 %+v", got)
	}
}

func TestFeedActionsPlanNeedsPendingAndAuthority(t *testing.T) {
	item := NotificationFeedItem{Kind: feedPlanSubmitted, RefID: "t1", Payload: map[string]any{"task_id": "t1"}}
	if feedCategory(item.Kind) != notifCatPlan {
		t.Fatal("计划提交必须归入计划类，而不是兜底成任务")
	}
	ok := &feedDecorationContext{
		viewer:   "kimura",
		planning: map[string]string{"t1": "plan_pending"},
		canPlan:  map[string]bool{"t1": true},
	}
	if got := ok.feedActions(item); len(got) != 2 {
		t.Fatalf("待审计划应给出通过/退回，实际 %+v", got)
	}
	approved := &feedDecorationContext{
		viewer:   "kimura",
		planning: map[string]string{"t1": "approved"},
		canPlan:  map[string]bool{"t1": true},
	}
	if got := approved.feedActions(item); len(got) != 0 {
		t.Fatalf("已通过的计划不该再有按钮，实际 %+v", got)
	}
	noRight := &feedDecorationContext{
		viewer:   "morita",
		planning: map[string]string{"t1": "plan_pending"},
		canPlan:  map[string]bool{"t1": false},
	}
	if got := noRight.feedActions(item); len(got) != 0 {
		t.Fatalf("管不着这个人的计划不得有按钮，实际 %+v", got)
	}
}
