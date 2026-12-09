package worker

import (
	"context"
	"testing"
	"time"
)

func TestIsoWeekOf(t *testing.T) {
	loc := workerLocation()
	cases := []struct{ date, want string }{
		{"2026-06-29", "2026-W27"},
		{"2026-07-01", "2026-W27"},
		{"2026-07-05", "2026-W27"},
		{"2026-07-06", "2026-W28"},
		{"2025-12-29", "2026-W01"},
	}
	for _, c := range cases {
		d, err := time.ParseInLocation("2006-01-02", c.date, loc)
		if err != nil {
			t.Fatalf("parse %s: %v", c.date, err)
		}
		if got := isoWeekOf(d); got != c.want {
			t.Errorf("isoWeekOf(%s)=%s want %s", c.date, got, c.want)
		}
	}
}

func TestPlanSeriesID(t *testing.T) {
	if got := planSeriesID(TaskRecord{ID: "b", Metadata: map[string]any{"series_id": "a"}}); got != "a" {
		t.Fatalf("有 series_id 应取它:got %q want a", got)
	}
	if got := planSeriesID(TaskRecord{ID: "b", Metadata: map[string]any{}}); got != "b" {
		t.Fatalf("无 series_id 应回退自身:got %q want b", got)
	}
}

func TestPlanItemViewRolledOver(t *testing.T) {

	v := planItemView(TaskRecord{ID: "x", Status: "done", Metadata: map[string]any{"plan_kind": "routine", "rolled_over": true}})
	if v["rolled_over"] != true {
		t.Fatalf("rolled_over 应 true(阶段完成),得 %v", v["rolled_over"])
	}

	v2 := planItemView(TaskRecord{ID: "y", Status: "done", Metadata: map[string]any{"plan_kind": "routine"}})
	if v2["rolled_over"] != false {
		t.Fatalf("无 rolled_over 应 false(已完成),得 %v", v2["rolled_over"])
	}
}

func TestRolledOverBackfillTargets(t *testing.T) {
	items := []TaskRecord{
		{ID: "a", Status: "done", Metadata: map[string]any{"plan_kind": "routine"}},
		{ID: "b", Status: "open", Metadata: map[string]any{"plan_kind": "routine", "continues_from": "a"}},
		{ID: "c", Status: "done", Metadata: map[string]any{"plan_kind": "routine", "rolled_over": true}},
		{ID: "d", Status: "done", Metadata: map[string]any{"plan_kind": "routine"}},
		{ID: "e", Status: "open", Metadata: map[string]any{"plan_kind": "routine"}},
	}
	got := rolledOverBackfillTargets(items)
	if len(got) != 1 || got[0] != "a" {
		t.Fatalf("回填目标应只有 a(done+被指着+无标记),得 %v", got)
	}
}

func TestRestDayReasonWeekend(t *testing.T) {
	s := &Service{}
	loc := workerLocation()
	mustDay := func(d string) time.Time {
		tm, err := time.ParseInLocation("2006-01-02", d, loc)
		if err != nil {
			t.Fatalf("parse %s: %v", d, err)
		}
		return tm
	}
	if r := s.restDayReason(context.Background(), mustDay("2026-07-04"), "JP"); r != "周末" {
		t.Errorf("周六 restDayReason=%q want 周末", r)
	}
	if r := s.restDayReason(context.Background(), mustDay("2026-07-05"), "JP"); r != "周末" {
		t.Errorf("周日 restDayReason=%q want 周末", r)
	}
	if r := s.restDayReason(context.Background(), mustDay("2026-07-01"), "JP"); r != "" {
		t.Errorf("周三 restDayReason=%q want 空(工作日)", r)
	}
}
