package worker

import (
	"testing"
	"time"
)

func TestPlanCreateDeliverableOptional(t *testing.T) {
	svc := newPoolTestService(t)
	created := poolDo(t, svc, "POST", "/api/plan/items", `{"title":"今天排查登录报错","week_of":"2026-W42","plan_date":"2026-10-13"}`, "kimura", "member")
	if created["error"] != nil || created["item"] == nil {
		t.Fatalf("不填交付物也应能建计划(选填): %v", created)
	}
}

func TestWorkbenchHistoryLockedRule(t *testing.T) {
	now := time.Date(2026, 10, 10, 12, 0, 0, 0, workbenchDailyTokyo)
	rec := func(date, status string) TaskRecord {
		return TaskRecord{ID: "p1", Status: "open", Metadata: map[string]any{"plan_date": date, "plan_status": status}}
	}
	cases := []struct {
		name     string
		rec      TaskRecord
		exported bool
		want     bool
	}{
		{"没导出过的(下周草稿)不锁", rec("2026-10-13", "draft"), false, false},
		{"已导出、下周 → 锁", rec("2026-10-13", "draft"), true, true},
		{"已导出、上周 → 锁", rec("2026-10-02", "approved"), true, true},
		{"已导出、本周进行中 → 不锁", rec("2026-10-09", "approved"), true, false},
		{"已导出、没有日期 → 锁", rec("", "approved"), true, true},
	}
	for _, c := range cases {
		if got := workbenchHistoryLockedRule(c.rec, c.exported, now); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
	done := rec("2026-10-09", "approved")
	done.Status = "done"
	if !workbenchHistoryLockedRule(done, true, now) {
		t.Error("已导出、本周但已完成 → 锁")
	}
}
