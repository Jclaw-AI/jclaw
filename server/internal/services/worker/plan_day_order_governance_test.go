package worker

import (
	"context"
	"fmt"
	"testing"
)

func dayOrderPlanItem(t *testing.T, svc *Service, owner, title, date string) TaskRecord {
	t.Helper()
	rec := poolCreatePlanItem(t, svc, owner, title, "approved")
	updated, found, err := svc.tasks.Update(context.Background(), rec.ID, map[string]any{"metadata": map[string]any{"plan_date": date}})
	if err != nil || !found {
		t.Fatalf("set plan date: found=%v err=%v", found, err)
	}
	return updated
}

func TestPlanDayOrderValidatesAllObjectsBeforeWriting(t *testing.T) {
	svc := newPoolTestService(t)
	first := dayOrderPlanItem(t, svc, "dora", "第一项", "2026-07-15")
	otherOwner := dayOrderPlanItem(t, svc, "kimura", "其他员工", "2026-07-15")
	otherDate := dayOrderPlanItem(t, svc, "dora", "其他日期", "2026-07-16")

	cases := []string{
		fmt.Sprintf(`{"date":"2026-07-15","ids":[%q,%q]}`, first.ID, "missing"),
		fmt.Sprintf(`{"date":"2026-07-15","ids":[%q,%q]}`, first.ID, otherOwner.ID),
		fmt.Sprintf(`{"date":"2026-07-15","ids":[%q,%q]}`, first.ID, otherDate.ID),
		fmt.Sprintf(`{"date":"2026-07-15","ids":[%q,%q]}`, first.ID, first.ID),
	}
	for _, body := range cases {
		resp := poolDo(t, svc, "POST", "/api/plan/day-order", body, "dora", "member")
		if stringFromAny(resp["error"]) == "" {
			t.Fatalf("invalid order accepted: body=%s response=%v", body, resp)
		}
		stored, _, _ := svc.tasks.Get(context.Background(), first.ID)
		if _, changed := stored.Metadata["day_order"]; changed {
			t.Fatalf("invalid request partially changed first item: body=%s item=%+v", body, stored)
		}
	}
}

func TestPlanDayOrderEnforcesOrganizationScope(t *testing.T) {
	svc := newPoolTestService(t)
	item := dayOrderPlanItem(t, svc, "dora", "下属计划", "2026-07-15")
	body := fmt.Sprintf(`{"date":"2026-07-15","ids":[%q]}`, item.ID)

	member := poolDo(t, svc, "POST", "/api/plan/day-order", body, "carol", "member")
	if stringFromAny(member["error"]) == "" {
		t.Fatalf("cross-department member reordered plan: %v", member)
	}
	manager := poolDo(t, svc, "POST", "/api/plan/day-order", body, "tanaka", "manager")
	if manager["ok"] != true {
		t.Fatalf("in-scope manager could not reorder plan: %v", manager)
	}
}

func TestPlanDayOrderReplayIsIdempotentAndAuditedOnce(t *testing.T) {
	svc := newPoolTestService(t)
	first := dayOrderPlanItem(t, svc, "dora", "第一项", "2026-07-15")
	second := dayOrderPlanItem(t, svc, "dora", "第二项", "2026-07-15")
	body := fmt.Sprintf(`{"date":"2026-07-15","ids":[%q,%q]}`, second.ID, first.ID)

	for attempt := 0; attempt < 2; attempt++ {
		resp := poolDo(t, svc, "POST", "/api/plan/day-order", body, "dora", "member")
		if resp["ok"] != true {
			t.Fatalf("attempt %d failed: %v", attempt+1, resp)
		}
	}
	for id, wantOrder := range map[string]int{second.ID: 0, first.ID: 1} {
		stored, _, _ := svc.tasks.Get(context.Background(), id)
		if got := intFromAny(stored.Metadata["day_order"], -1); got != wantOrder {
			t.Fatalf("item %s day_order=%d want=%d", id, got, wantOrder)
		}
		transitions, _ := stored.Metadata["transitions"].([]any)
		if len(transitions) != 1 || stringFromAny(transitions[0].(map[string]any)["action"]) != "day_order" {
			t.Fatalf("item %s transitions=%+v want one day_order audit", id, transitions)
		}
	}
}

func TestPlanApproveWeekReplayIsIdempotentAndAuditedOnce(t *testing.T) {
	svc := newPoolTestService(t)
	item := poolCreatePlanItem(t, svc, "dora", "待审批计划", "plan_pending")
	body := `{"target_user":"dora","week_of":"2026-W29"}`

	first := poolDo(t, svc, "POST", "/api/plan/approve-week", body, "tanaka", "manager")
	if got := intFromAny(first["approved"], -1); got != 1 {
		t.Fatalf("first approval count=%d response=%v", got, first)
	}
	second := poolDo(t, svc, "POST", "/api/plan/approve-week", body, "tanaka", "manager")
	if got := intFromAny(second["approved"], -1); got != 0 {
		t.Fatalf("replayed approval count=%d response=%v", got, second)
	}
	stored, _, _ := svc.tasks.Get(context.Background(), item.ID)
	if stringFromAny(stored.Metadata["plan_status"]) != "approved" {
		t.Fatalf("plan status=%v want approved", stored.Metadata["plan_status"])
	}
	transitions, _ := stored.Metadata["transitions"].([]any)
	if len(transitions) != 1 || stringFromAny(transitions[0].(map[string]any)["action"]) != "approve" {
		t.Fatalf("transitions=%+v want one approve audit", transitions)
	}
}
