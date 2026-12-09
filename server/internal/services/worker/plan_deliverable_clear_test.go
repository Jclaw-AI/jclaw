package worker

import (
	"context"
	"testing"
)

func TestPlanPatchDeliverableClearAndKeep(t *testing.T) {
	svc := newPoolTestService(t)
	created := poolDo(t, svc, "POST", "/api/plan/items", `{"title":"联调草稿","week_of":"2026-W42","plan_date":"2026-10-14","deliverable_expected":"原有交付物"}`, "kimura", "member")
	id := stringFromAny(mapFromAny(created["item"])["id"])
	if id == "" {
		t.Fatalf("建计划失败: %v", created)
	}
	stored := func() string {
		rec, _, _ := svc.tasks.Get(context.Background(), id)
		return stringFromAny(rec.Metadata["deliverable_expected"])
	}

	if r := poolDo(t, svc, "PATCH", "/api/plan/items/"+id, `{"title":"改个标题"}`, "kimura", "member"); r["error"] != nil || stored() != "原有交付物" {
		t.Fatalf("没传交付物应保留原值: %v / %q", r, stored())
	}

	if r := poolDo(t, svc, "PATCH", "/api/plan/items/"+id, `{"deliverable_expected":""}`, "kimura", "member"); r["error"] != nil || stored() != "" {
		t.Fatalf("传空串应清空交付物: %v / %q", r, stored())
	}
	if got := stringFromAny(mapFromAny(poolDo(t, svc, "PATCH", "/api/plan/items/"+id, `{"deliverable_expected":"  "}`, "kimura", "member")["item"])["deliverable_expected"]); got != "" {
		t.Fatalf("只有空白也算清空: %q", got)
	}
}
