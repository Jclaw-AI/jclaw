package worker

import "testing"

func TestPlanPoolSourceAuthorizationFailsClosed(t *testing.T) {
	svc := newPoolTestService(t)
	inDepartment := TaskRecord{Assignee: "dora", Metadata: map[string]any{"department": "AI部门"}}
	allowed, err := svc.planPoolSourceAllowed("kimura", false, inDepartment)
	if err != nil || !allowed {
		t.Fatalf("same-department source denied: allowed=%v err=%v", allowed, err)
	}
	allowed, err = svc.planPoolSourceAllowed("carol", false, inDepartment)
	if err != nil || allowed {
		t.Fatalf("cross-department source allowed: allowed=%v err=%v", allowed, err)
	}
	unknown := TaskRecord{Metadata: map[string]any{}}
	allowed, err = svc.planPoolSourceAllowed("carol", false, unknown)
	if err != nil || allowed {
		t.Fatalf("unknown legacy source must fail closed: allowed=%v err=%v", allowed, err)
	}
	allowed, err = svc.planPoolSourceAllowed("carol", true, unknown)
	if err != nil || !allowed {
		t.Fatalf("company-scope manager source denied: allowed=%v err=%v", allowed, err)
	}
}

func TestPlanPoolActionRequestHashBindsMutableArguments(t *testing.T) {
	base := planPoolActionRequest{
		Action: "claim_from_pool", SourceID: "pool-1", Target: "lisi",
		PlanDate: "2026-08-28", EstimateHours: 2, AuditReason: "用户确认领取任务",
	}
	if planPoolRequestHash(base) != planPoolRequestHash(base) {
		t.Fatal("canonical request hash is unstable")
	}
	changed := base
	changed.Target = "wangwu"
	if planPoolRequestHash(base) == planPoolRequestHash(changed) {
		t.Fatal("request hash did not bind target")
	}
	changed = base
	changed.PlanDate = "2026-08-29"
	if planPoolRequestHash(base) == planPoolRequestHash(changed) {
		t.Fatal("request hash did not bind plan date")
	}
}
