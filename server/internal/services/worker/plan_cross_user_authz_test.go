package worker

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestPlanInsertRejectsCrossUserByNonManager(t *testing.T) {
	svc := newPoolTestService(t)

	body := func(target string) string {
		return fmt.Sprintf(`{"target_user":%q,"title":"越权插单测试","week_of":"2026-W30","plan_date":"2026-07-20"}`, target)
	}

	resp := poolDo(t, svc, "POST", "/api/plan/insert", body("dora"), "kimura", "member")
	if stringFromAny(resp["error"]) == "" {
		t.Fatalf("社员给同事插单应被拒, got %#v", resp)
	}

	resp = poolDo(t, svc, "POST", "/api/plan/insert", body("tanaka"), "kimura", "member")
	if stringFromAny(resp["error"]) == "" {
		t.Fatalf("社员给上级插单应被拒, got %#v", resp)
	}

	resp = poolDo(t, svc, "POST", "/api/plan/insert", body("kimura"), "kimura", "member")
	if stringFromAny(resp["error"]) != "" {
		t.Fatalf("给自己排计划应放行, got %#v", resp)
	}

	resp = poolDo(t, svc, "POST", "/api/plan/insert", body("kimura"), "tanaka", "manager")
	if stringFromAny(resp["error"]) != "" {
		t.Fatalf("部长给本部门下属插单应放行, got %#v", resp)
	}
}

func TestGovernedPlanInsertEnforcesObjectScopeBeforeDatabaseWrite(t *testing.T) {
	svc := newPoolTestService(t)
	body := `{"target_user":"dora","title":"越权插单测试","week_of":"2026-07-20","plan_date":"2026-07-20","reason":"安排客户工作","idempotency_key":"agent-plan-cross-scope"}`
	resp := poolDo(t, svc, "POST", "/api/plan/insert", body, "kimura", "member")
	if got := stringFromAny(resp["error"]); !strings.Contains(got, "管辖范围") {
		t.Fatalf("governed cross-user insert did not fail at object ACL: %#v", resp)
	}
	items, err := svc.tasks.List(context.Background(), TaskFilter{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("object-denied insert persisted tasks: %+v", items)
	}
}

func TestPlanApproveWeekRejectsCrossUserByNonManager(t *testing.T) {
	svc := newPoolTestService(t)
	poolCreatePlanItem(t, svc, "dora", "待审计划", "plan_pending")

	body := `{"user":"dora","week_of":"2026-W29"}`

	resp := poolDo(t, svc, "POST", "/api/plan/approve-week", body, "kimura", "member")
	if stringFromAny(resp["error"]) == "" {
		t.Fatalf("社员批他人整周计划应被拒, got %#v", resp)
	}
	if intFromAny(resp["approved"], 0) != 0 {
		t.Fatalf("被拒时不应有任何审批生效, got %#v", resp)
	}

	resp = poolDo(t, svc, "POST", "/api/plan/approve-week", body, "tanaka", "manager")
	if stringFromAny(resp["error"]) != "" {
		t.Fatalf("部长批本部门下属整周计划应放行, got %#v", resp)
	}
}

func TestPlanWritesRejectCrossDepartmentManager(t *testing.T) {
	svc := newPoolTestService(t)

	insert := `{"target_user":"carol","title":"跨部门插单","week_of":"2026-W30","plan_date":"2026-07-20"}`
	resp := poolDo(t, svc, "POST", "/api/plan/insert", insert, "tanaka", "manager")
	if stringFromAny(resp["error"]) == "" {
		t.Fatalf("部长跨部门插单应被拒, got %#v", resp)
	}

	resp = poolDo(t, svc, "POST", "/api/plan/approve-week", `{"user":"carol","week_of":"2026-W29"}`, "tanaka", "manager")
	if stringFromAny(resp["error"]) == "" {
		t.Fatalf("部长跨部门批周计划应被拒, got %#v", resp)
	}
}

func TestPlanWritesAllowAdminAcrossDepartments(t *testing.T) {
	svc := newPoolTestService(t)

	insert := `{"target_user":"carol","title":"社长跨部门插单","week_of":"2026-W30","plan_date":"2026-07-20"}`
	resp := poolDo(t, svc, "POST", "/api/plan/insert", insert, "aki", "system_admin")
	if stringFromAny(resp["error"]) != "" {
		t.Fatalf("系统管理员跨部门插单应放行, got %#v", resp)
	}
}
