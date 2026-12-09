package worker

import (
	"fmt"
	"testing"
	"time"
)

func planWeekResp(t *testing.T, svc *Service, actor, actorRoles, target string) map[string]any {
	t.Helper()
	path := fmt.Sprintf("/api/plan/week?week_of=2026-W31&user=%s", target)
	return poolDo(t, svc, "GET", path, "", actor, actorRoles)
}

func TestPlanWeekAllowsSelf(t *testing.T) {
	svc := newPoolTestService(t)
	resp := planWeekResp(t, svc, "kimura", "member", "kimura")
	if stringFromAny(resp["error"]) != "" {
		t.Fatalf("读自己的周计划应放行, got %#v", resp)
	}

	resp = poolDo(t, svc, "GET", "/api/plan/week?week_of=2026-W31", "", "kimura", "member")
	if stringFromAny(resp["error"]) != "" {
		t.Fatalf("不带 user= 应默认本人并放行, got %#v", resp)
	}
}

func TestPlanWeekDefaultsOmittedWeekToCurrentISOWeek(t *testing.T) {
	svc := newPoolTestService(t)
	before := isoWeekOf(time.Now().In(workerLocation()))
	resp := poolDo(t, svc, "GET", "/api/plan/week", "", "kimura", "member")
	after := isoWeekOf(time.Now().In(workerLocation()))
	got := stringFromAny(resp["week_of"])
	if got == "" || (got != before && got != after) {
		t.Fatalf("omitted week_of=%q want current ISO week %q or %q; response=%#v", got, before, after, resp)
	}
}

func TestPlanWeekKeepsExplicitWeekOf(t *testing.T) {
	svc := newPoolTestService(t)
	resp := poolDo(t, svc, "GET", "/api/plan/week?week_of=2026-W31", "", "kimura", "member")
	if got := stringFromAny(resp["week_of"]); got != "2026-W31" {
		t.Fatalf("explicit week_of=%q want 2026-W31; response=%#v", got, resp)
	}
}

func TestPlanWeekRejectsPeerWithoutDeptView(t *testing.T) {
	svc := newPoolTestService(t)
	resp := planWeekResp(t, svc, "kimura", "member", "dora")
	if stringFromAny(resp["error"]) == "" {
		t.Fatalf("社员无 dept_view 读同部门同事应被拒, got %#v", resp)
	}
}

func TestPlanWeekRejectsManagerAndOtherDept(t *testing.T) {
	svc := newPoolTestService(t)

	if resp := planWeekResp(t, svc, "kimura", "member", "tanaka"); stringFromAny(resp["error"]) == "" {
		t.Fatalf("社员读部长的周计划应被拒, got %#v", resp)
	}
	if resp := planWeekResp(t, svc, "kimura", "member", "carol"); stringFromAny(resp["error"]) == "" {
		t.Fatalf("社员读别部门同事的周计划应被拒, got %#v", resp)
	}
}

func TestPlanWeekAllowsManagerOverOwnDept(t *testing.T) {
	svc := newPoolTestService(t)
	for _, target := range []string{"kimura", "dora"} {
		if resp := planWeekResp(t, svc, "tanaka", "manager", target); stringFromAny(resp["error"]) != "" {
			t.Fatalf("部长读本部门成员 %s 应放行, got %#v", target, resp)
		}
	}
}

func TestPlanWeekRejectsManagerAcrossDept(t *testing.T) {
	svc := newPoolTestService(t)
	if resp := planWeekResp(t, svc, "tanaka", "manager", "carol"); stringFromAny(resp["error"]) == "" {
		t.Fatalf("部长读别部门成员应被拒, got %#v", resp)
	}
}

func TestPlanWeekAllowsAdminRoles(t *testing.T) {
	svc := newPoolTestService(t)
	for _, role := range []string{"super_admin", "system_admin"} {
		if resp := planWeekResp(t, svc, "carol", role, "tanaka"); stringFromAny(resp["error"]) != "" {
			t.Fatalf("%s 应放行, got %#v", role, resp)
		}
	}
}

func TestPlanWeekAllScopeKeepsWorkerVisibilityBoundary(t *testing.T) {
	svc := newPoolTestService(t)
	poolCreatePlanItem(t, svc, "kimura", "本人计划", "approved")
	poolCreatePlanItem(t, svc, "dora", "同部门计划", "approved")
	poolCreatePlanItem(t, svc, "carol", "其他部门计划", "approved")

	member := poolDo(t, svc, "GET", "/api/plan/week?week_of=2026-W29&scope=all&user=*", "", "kimura", "member")
	memberTitles := poolItemTitles(t, member)
	if !memberTitles["本人计划"] || memberTitles["同部门计划"] || memberTitles["其他部门计划"] {
		t.Fatalf("member all-scope must remain self-only, got %v", memberTitles)
	}

	manager := poolDo(t, svc, "GET", "/api/plan/week?week_of=2026-W29&scope=all&user=*", "", "tanaka", "manager")
	managerTitles := poolItemTitles(t, manager)
	if !managerTitles["本人计划"] || !managerTitles["同部门计划"] || managerTitles["其他部门计划"] {
		t.Fatalf("manager all-scope must remain own-department only, got %v", managerTitles)
	}
}
