package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestPlanRetroEnforcesWeekPlanObjectScope(t *testing.T) {
	svc := newPoolTestService(t)
	poolCreatePlanItem(t, svc, "kimura", "AI成员计划", "approved")
	poolCreatePlanItem(t, svc, "carol", "营业部计划", "approved")

	self := poolDo(t, svc, http.MethodGet, "/api/plan/retro?week_of=2026-W29&user=kimura", "", "kimura", "member")
	if self["ok"] != true || stringFromAny(self["user"]) != "kimura" {
		t.Fatalf("self retro=%v", self)
	}

	manager := poolDo(t, svc, http.MethodGet, "/api/plan/retro?week_of=2026-W29&user=kimura", "", "tanaka", "manager")
	encoded, _ := json.Marshal(manager["deliverables"])
	if manager["ok"] != true || !strings.Contains(string(encoded), "AI成员计划") {
		t.Fatalf("manager retro=%v", manager)
	}

	for _, target := range []string{"dora", "tanaka", "carol"} {
		denied := poolDo(t, svc, http.MethodGet, "/api/plan/retro?week_of=2026-W29&user="+target, "", "kimura", "member")
		if stringFromAny(denied["error"]) == "" {
			t.Fatalf("member retro target %s should be denied: %v", target, denied)
		}
	}

	crossDepartment := poolDo(t, svc, http.MethodGet, "/api/plan/retro?week_of=2026-W29&user=carol", "", "tanaka", "manager")
	if stringFromAny(crossDepartment["error"]) == "" {
		t.Fatalf("manager cross-department retro should be denied: %v", crossDepartment)
	}
}

func TestGovernedPlanReadsDoNotMutateTasksOrTransitions(t *testing.T) {
	svc := newPoolTestService(t)
	poolCreatePlanItem(t, svc, "kimura", "只读审计样本", "approved")

	before, err := svc.tasks.List(context.Background(), TaskFilter{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	beforeJSON, _ := json.Marshal(before)

	retro := poolDo(t, svc, http.MethodGet, "/api/plan/retro?week_of=2026-W29&user=kimura", "", "tanaka", "manager")
	if retro["ok"] != true {
		t.Fatalf("retro=%v", retro)
	}
	overrun := poolDo(t, svc, http.MethodGet, "/api/plan/overrun?week_of=2026-W29", "", "tanaka", "manager")
	if overrun["ok"] != true {
		t.Fatalf("overrun=%v", overrun)
	}

	after, err := svc.tasks.List(context.Background(), TaskFilter{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	afterJSON, _ := json.Marshal(after)
	if string(afterJSON) != string(beforeJSON) {
		t.Fatalf("governed reads mutated task or transition audit state\nbefore=%s\nafter=%s", beforeJSON, afterJSON)
	}
}
