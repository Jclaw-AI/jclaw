package worker

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestRoundUp5(t *testing.T) {
	base := time.Date(2026, 7, 14, 10, 0, 0, 0, time.UTC)
	cases := []struct{ in, want int }{
		{0, 0}, {1, 5}, {5, 5}, {6, 10}, {13, 15}, {59, 60},
	}
	for _, c := range cases {
		got := roundUp5(base.Add(time.Duration(c.in) * time.Minute))
		if got.Sub(base) != time.Duration(c.want)*time.Minute {
			t.Fatalf("roundUp5(+%dm)=%v want +%dm", c.in, got.Sub(base), c.want)
		}
	}
}

func TestPlanTimelineLocation(t *testing.T) {
	if got := planTimelineLocation("CN").String(); got != "Asia/Shanghai" {
		t.Fatalf("CN loc=%q want Asia/Shanghai", got)
	}

	for _, c := range []string{"JP", "", "us"} {
		if got := planTimelineLocation(c).String(); got != "Asia/Tokyo" {
			t.Fatalf("loc(%q)=%q want Asia/Tokyo", c, got)
		}
	}
}

func TestPlanTimelineItemsForDay(t *testing.T) {
	today := "2026-07-14"
	mk := func(id, user, date, status, planStatus string, hours any, order any) TaskRecord {
		m := map[string]any{"plan_date": date, "plan_status": planStatus, "plan_kind": "routine"}
		if hours != nil {
			m["estimate_hours"] = hours
		}
		if order != nil {
			m["day_order"] = order
		}
		return TaskRecord{ID: id, Assignee: user, Status: status, Metadata: m}
	}
	recs := []TaskRecord{
		mk("a", "lin", today, "open", "approved", 2.0, 1),
		mk("b", "lin", today, "open", "approved", nil, nil),
		mk("c", "lin", today, "open", "approved", 0.0, nil),
		mk("p", "lin", today, "in_progress", "approved", 1.0, nil),
		mk("x", "lin", today, "done", "approved", 1.0, nil),
		mk("q", "lin", today, "cancelled", "approved", 1.0, nil),
		mk("y", "lin", today, "open", "plan_pending", 1.0, nil),
		mk("z", "lin", "2026-07-15", "open", "approved", 1.0, nil),
		mk("w", "other", today, "open", "approved", 1.0, nil),
	}
	items := planTimelineItemsForDay(recs, "lin", today)
	if len(items) != 4 {
		t.Fatalf("got %d items want 4: %+v", len(items), items)
	}
	byID := map[string]planTimelineItem{}
	for _, it := range items {
		byID[it.rec.ID] = it
	}
	if it := byID["a"]; it.hours != 2.0 || !it.hasOrder || it.dayOrder != 1 {
		t.Fatalf("a: hours=%v hasOrder=%v order=%d", it.hours, it.hasOrder, it.dayOrder)
	}
	if it := byID["b"]; it.hours != planTimelineDefaultHours || it.hasOrder {
		t.Fatalf("b: hours=%v hasOrder=%v (want 1H, no order)", it.hours, it.hasOrder)
	}
	if it := byID["c"]; it.hours != planTimelineDefaultHours {
		t.Fatalf("c: hours=%v want 1H", it.hours)
	}
	if _, ok := byID["p"]; !ok {
		t.Fatal("p(进行中) 应参与排期")
	}
	if _, ok := byID["x"]; ok {
		t.Fatal("x(已完成) 不应进入可改写的排期项")
	}
	if _, ok := byID["q"]; ok {
		t.Fatalf("q(已取消) 不该占时间")
	}
}

func TestPlanTimelineAnchorsForDay(t *testing.T) {
	loc := planTimelineLocation("CN")
	today := "2026-07-14"
	mk := func(id, user, date, status, planStatus, start, end string, overflow bool) TaskRecord {
		return TaskRecord{ID: id, Assignee: user, Status: status, Metadata: map[string]any{
			"plan_kind": "routine", "plan_date": date, "plan_status": planStatus,
			"slot_start": start, "slot_end": end, "slot_overflow": overflow,
		}}
	}
	recs := []TaskRecord{
		mk("later", "lin", today, "done", "approved", "2026-07-14T14:00:00+08:00", "2026-07-14T15:00:00+08:00", false),
		mk("earlier", "lin", today, "completed", "approved", "2026-07-14T10:00:00+08:00", "2026-07-14T11:00:00+08:00", false),
		mk("no-slot", "lin", today, "done", "approved", "", "", false),
		mk("overflow", "lin", today, "done", "approved", "2026-07-14T15:00:00+08:00", "2026-07-14T16:00:00+08:00", true),
		mk("wrong-day", "lin", today, "done", "approved", "2026-07-15T10:00:00+08:00", "2026-07-15T11:00:00+08:00", false),
		mk("open", "lin", today, "open", "approved", "2026-07-14T09:00:00+08:00", "2026-07-14T10:00:00+08:00", false),
		mk("other", "other", today, "done", "approved", "2026-07-14T09:00:00+08:00", "2026-07-14T10:00:00+08:00", false),
	}

	anchors := planTimelineAnchorsForDay(recs, "lin", today, loc)
	if len(anchors) != 2 {
		t.Fatalf("got %d anchors want 2: %+v", len(anchors), anchors)
	}
	if got := anchors[0].start.In(loc).Format("15:04"); got != "10:00" {
		t.Fatalf("first anchor starts %s want 10:00", got)
	}
	if got := anchors[1].start.In(loc).Format("15:04"); got != "14:00" {
		t.Fatalf("second anchor starts %s want 14:00", got)
	}
}

func TestNextPlanTimelineSlotAvoidsAnchorsAndLunch(t *testing.T) {
	loc := planTimelineLocation("CN")
	at := func(hour, minute int) time.Time {
		return time.Date(2026, 7, 14, hour, minute, 0, 0, loc)
	}
	anchors := []planTimelineAnchor{{start: at(11, 0), end: at(14, 0)}}

	cases := []struct {
		name       string
		cursor     time.Time
		duration   time.Duration
		wantStart  string
		wantEnd    string
		useAnchors bool
	}{
		{name: "fits before anchor", cursor: at(9, 0), duration: 90 * time.Minute, wantStart: "09:00", wantEnd: "10:30", useAnchors: true},
		{name: "moves after anchor", cursor: at(10, 30), duration: time.Hour, wantStart: "14:00", wantEnd: "15:00", useAnchors: true},
		{name: "crosses lunch", cursor: at(11, 30), duration: time.Hour, wantStart: "11:30", wantEnd: "13:30"},
		{name: "starts after lunch", cursor: at(12, 15), duration: time.Hour, wantStart: "13:00", wantEnd: "14:00"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			blocks := []planTimelineAnchor(nil)
			if tc.useAnchors {
				blocks = anchors
			}
			start, end := nextPlanTimelineSlot(tc.cursor, tc.duration, at(12, 0), at(13, 0), blocks)
			if got := start.In(loc).Format("15:04"); got != tc.wantStart {
				t.Fatalf("start=%s want %s", got, tc.wantStart)
			}
			if got := end.In(loc).Format("15:04"); got != tc.wantEnd {
				t.Fatalf("end=%s want %s", got, tc.wantEnd)
			}
		})
	}
}

func TestRecomputePlanTimelineKeepsCompletedSlots(t *testing.T) {
	ctx := context.Background()
	loc := planTimelineLocation("CN")
	now := time.Date(2026, 7, 14, 15, 0, 0, 0, loc)
	store := NewFileTaskStore(filepath.Join(t.TempDir(), "tasks.json"))
	svc := &Service{tasks: store}
	mk := func(id, status string, hours float64, order int, start, end string) TaskRecord {
		return TaskRecord{ID: id, Title: id, Assignee: "lin", Status: status, Metadata: map[string]any{
			"plan_kind": "routine", "plan_date": "2026-07-14", "plan_status": "approved",
			"estimate_hours": hours, "day_order": order, "slot_start": start, "slot_end": end,
		}}
	}
	for _, rec := range []TaskRecord{
		mk("open-1", "open", 1.5, 0, "", ""),
		mk("open-2", "open", 0.5, 1, "", ""),
		mk("done-anchor", "done", 2, 2, "2026-07-14T11:00:00+08:00", "2026-07-14T14:00:00+08:00"),
		mk("done-no-slot", "done", 1, 3, "", ""),
	} {
		if _, err := store.Create(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	recs, err := store.List(ctx, TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	svc.recomputePlanTimeline(ctx, "lin", now, recs)

	assertSlot := func(id, wantStart, wantEnd string) {
		t.Helper()
		rec, found, err := store.Get(ctx, id)
		if err != nil || !found {
			t.Fatalf("get %s: found=%v err=%v", id, found, err)
		}
		if got := stringFromAny(rec.Metadata["slot_start"]); got != wantStart {
			t.Fatalf("%s slot_start=%q want %q", id, got, wantStart)
		}
		if got := stringFromAny(rec.Metadata["slot_end"]); got != wantEnd {
			t.Fatalf("%s slot_end=%q want %q", id, got, wantEnd)
		}
	}
	assertSlot("open-1", "2026-07-14T09:00:00+08:00", "2026-07-14T10:30:00+08:00")
	assertSlot("open-2", "2026-07-14T10:30:00+08:00", "2026-07-14T11:00:00+08:00")
	assertSlot("done-anchor", "2026-07-14T11:00:00+08:00", "2026-07-14T14:00:00+08:00")
	assertSlot("done-no-slot", "", "")
}

func TestRecomputePlanTimelineReopenedTaskIsSchedulable(t *testing.T) {
	ctx := context.Background()
	loc := planTimelineLocation("CN")
	store := NewFileTaskStore(filepath.Join(t.TempDir(), "tasks.json"))
	svc := &Service{tasks: store}
	rec, err := store.Create(ctx, TaskRecord{
		ID: "reopened", Title: "reopened", Assignee: "lin", Status: "done", Metadata: map[string]any{
			"plan_kind": "routine", "plan_date": "2026-07-14", "plan_status": "approved",
			"estimate_hours": 1.0, "day_order": 0,
			"slot_start": "2026-07-14T14:00:00+08:00", "slot_end": "2026-07-14T15:00:00+08:00",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.Update(ctx, rec.ID, map[string]any{"status": "open"}); err != nil || !found {
		t.Fatalf("reopen: found=%v err=%v", found, err)
	}
	svc.recomputePlanTimeline(ctx, "lin", time.Date(2026, 7, 14, 15, 0, 0, 0, loc), nil)

	got, found, err := store.Get(ctx, rec.ID)
	if err != nil || !found {
		t.Fatalf("get reopened: found=%v err=%v", found, err)
	}
	if start := stringFromAny(got.Metadata["slot_start"]); start != "2026-07-14T09:00:00+08:00" {
		t.Fatalf("reopened slot_start=%q want 09:00", start)
	}
	if end := stringFromAny(got.Metadata["slot_end"]); end != "2026-07-14T10:00:00+08:00" {
		t.Fatalf("reopened slot_end=%q want 10:00", end)
	}
}

func TestRecomputePlanTimelineKeepsOverflowAndOvertimeRules(t *testing.T) {
	ctx := context.Background()
	loc := planTimelineLocation("CN")
	store := NewFileTaskStore(filepath.Join(t.TempDir(), "tasks.json"))
	svc := &Service{tasks: store}
	base := map[string]any{
		"plan_kind": "routine", "plan_date": "2026-07-14", "plan_status": "approved",
	}
	meta := func(values map[string]any) map[string]any {
		out := cloneMap(base)
		for key, value := range values {
			out[key] = value
		}
		return out
	}
	for _, rec := range []TaskRecord{
		{ID: "done-anchor", Title: "done-anchor", Assignee: "lin", Status: "done", Metadata: meta(map[string]any{
			"slot_start": "2026-07-14T09:00:00+08:00", "slot_end": "2026-07-14T10:00:00+08:00",
		})},
		{ID: "overflow", Title: "overflow", Assignee: "lin", Status: "open", Metadata: meta(map[string]any{
			"estimate_hours": 8.0, "day_order": 0,
		})},
		{ID: "overtime", Title: "overtime", Assignee: "lin", Status: "open", Metadata: meta(map[string]any{
			"estimate_hours": 8.0, "day_order": 1, "slot_allow_overtime": true,
		})},
	} {
		if _, err := store.Create(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	svc.recomputePlanTimeline(ctx, "lin", time.Date(2026, 7, 14, 15, 0, 0, 0, loc), nil)

	overflow, found, err := store.Get(ctx, "overflow")
	if err != nil || !found {
		t.Fatalf("get overflow: found=%v err=%v", found, err)
	}
	if !boolFromAny(overflow.Metadata["slot_overflow"]) || stringFromAny(overflow.Metadata["slot_start"]) != "" || stringFromAny(overflow.Metadata["slot_end"]) != "" {
		t.Fatalf("overflow slot metadata=%+v", overflow.Metadata)
	}
	overtime, found, err := store.Get(ctx, "overtime")
	if err != nil || !found {
		t.Fatalf("get overtime: found=%v err=%v", found, err)
	}
	if got := stringFromAny(overtime.Metadata["slot_start"]); got != "2026-07-14T10:00:00+08:00" {
		t.Fatalf("overtime slot_start=%q want 10:00", got)
	}
	if got := stringFromAny(overtime.Metadata["slot_end"]); got != "2026-07-14T19:00:00+08:00" {
		t.Fatalf("overtime slot_end=%q want 19:00", got)
	}
	if boolFromAny(overtime.Metadata["slot_overflow"]) {
		t.Fatal("overtime task should not be marked overflow")
	}
}
