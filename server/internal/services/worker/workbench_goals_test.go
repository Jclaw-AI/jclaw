package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

func TestWorkbenchGoalsDepartmentScopeAndTrustedSnapshot(t *testing.T) {
	svc := newPoolTestService(t)
	svc.config.WorkbenchDepartment = "AI部门"
	svc.config.WorkbenchTokenFile = filepath.Join(t.TempDir(), "token")
	const credential = "synthetic-test-only-credential-1234567890"
	if err := os.WriteFile(svc.config.WorkbenchTokenFile, []byte(credential), 0600); err != nil {
		t.Fatal(err)
	}
	count := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count++
		if r.Header.Get("Authorization") != "Bearer "+credential {
			w.WriteHeader(401)
			return
		}
		_ = json.NewEncoder(w).Encode(workbenchGoalFeed{SchemaVersion: 1, Version: 7, FetchedAt: "2026-10-08T23:00:00+09:00", Goals: []WorkbenchGoal{{ProjectID: "one", ProjectName: "项目一", CycleID: "cycle1", Title: "本期目标", Goal: "服务端真实目标", Criteria: "验收要求"}}})
	}))
	defer server.Close()
	transport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = transport }()
	svc.config.WorkbenchGoalsURL = server.URL
	for _, user := range []string{"carol", "unknown"} {
		got := poolDo(t, svc, "GET", "/api/plan/workbench-goals", "", user, "member")
		if got["enabled"] != false {
			t.Fatalf("%s should be disabled: %v", user, got)
		}
	}
	if count != 0 {
		t.Fatal("non-AI users must not contact the workbench")
	}
	got := poolDo(t, svc, "GET", "/api/plan/workbench-goals?target_user=kimura", "", "carol", "member")
	if got["error"] == nil || count != 0 {
		t.Fatal("cross-department member access was not denied")
	}
	got = poolDo(t, svc, "GET", "/api/plan/workbench-goals?target_user=kimura", "", "tanaka", "manager")
	if got["available"] != true || count != 1 {
		t.Fatalf("manager scope: %v", got)
	}
	created := poolDo(t, svc, "POST", "/api/plan/items", `{"title":"日任务","week_of":"2026-W41","deliverable_expected":"结果","workbench_goal":{"project_id":"one","cycle_id":"cycle1","goal":"客户端伪造目标"}}`, "kimura", "member")
	item := mapFromAny(created["item"])
	goal := mapFromAny(item["workbench_goal"])
	if goal["goal"] != "服务端真实目标" || goal["version"] != float64(7) {
		t.Fatalf("untrusted goal content or missing snapshot: %v", created)
	}
	id := stringFromAny(item["id"])
	assigned := poolDo(t, svc, "POST", "/api/plan/insert", `{"title":"必须执行的项目任务","target_user":"kimura","week_of":"2026-W41","workbench_goal":{"project_id":"one","cycle_id":"cycle1"}}`, "tanaka", "manager")
	assignedItem := mapFromAny(assigned["item"])
	assignedID := stringFromAny(assignedItem["id"])
	if assignedItem["plan_status"] != "approved" || assignedID == "" {
		t.Fatalf("assignment must enter execution directly: %v", assigned)
	}
	personal := poolDo(t, svc, "POST", "/api/plan/items", `{"title":"办公室整理","week_of":"2026-W41","deliverable_expected":"办公室整洁"}`, "kimura", "member")
	if personal["ok"] != true || mapFromAny(personal["item"])["workbench_goal"] != nil {
		t.Fatalf("AI employee must still be able to arrange unrelated work: %v", personal)
	}
	for _, body := range []string{`{"workbench_goal":null}`, `{"workbench_goal":{"project_id":"other","cycle_id":"other"}}`} {
		result := poolDo(t, svc, "PATCH", "/api/plan/items/"+assignedID, body, "kimura", "member")
		if result["error"] == nil {
			t.Fatalf("employee detached assigned work: %v", result)
		}
	}
	rec, found, err := svc.tasks.Get(context.Background(), assignedID)
	if err != nil || !found || rec.Status != "open" {
		t.Fatal("personal work must not close assigned task")
	}
	_, next, err := preparePlanSettleContinue(rec, []TaskRecord{rec}, planSettleContinueCommand{Actor: "kimura", ExpectedOwner: "kimura", ContinueDate: "2026-10-09", ContinueHours: 1, MaxRollovers: 10, CapRatio: 10}, time.Now())
	if err != nil || next.Metadata["workbench_goal"] == nil || next.Metadata["inserted_by"] != "tanaka" {
		t.Fatalf("next day lost goal/assignment: %v %v", next, err)
	}
	template := recurringTaskFromPlanItem(rec, "weekdays", "")
	if template.WorkbenchGoal == nil || template.WorkbenchAssignedBy != "tanaka" {
		t.Fatal("recurring template lost goal association")
	}
	template = recurringTaskFromPayload(RecurringTask{}, recurringTaskPayload(template))
	instance := taskRecordFromRecurring(template, time.Now())
	if instance.Metadata["workbench_goal"] == nil || instance.Metadata["inserted_by"] != "tanaka" {
		t.Fatal("stored recurring template lost association when materialized")
	}

	patched := poolDo(t, svc, "PATCH", "/api/tasks/"+assignedID, `{"recurrence":"weekdays"}`, "kimura", "member")
	if patched["ok"] != true {
		t.Fatalf("task detail recurrence edit failed: %v", patched)
	}
	templates, err := svc.recurringSnapshot(context.Background())
	if err != nil || len(templates) != 1 || templates[0].WorkbenchGoal == nil || templates[0].WorkbenchAssignedBy != "tanaka" || templates[0].Source != "assigned" {
		t.Fatalf("task detail recurrence edit lost project association: %+v %v", templates, err)
	}

	server.Close()
	for _, body := range []string{`{"title":"修改日任务"}`, `{"workbench_goal":{"project_id":"one","cycle_id":"cycle1","goal":"伪造覆盖"}}`} {
		updated := poolDo(t, svc, "PATCH", "/api/plan/items/"+id, body, "kimura", "member")
		if mapFromAny(mapFromAny(updated["item"])["workbench_goal"])["goal"] != "服务端真实目标" {
			t.Fatalf("history lost: %v", updated)
		}
	}
	denied := poolDo(t, svc, "POST", "/api/plan/items", `{"title":"非AI任务","week_of":"2026-W41","deliverable_expected":"结果","workbench_goal":{"project_id":"one","cycle_id":"cycle1"}}`, "carol", "member")
	if denied["error"] == nil {
		t.Fatal("non-AI goal write allowed")
	}
	legacy := poolDo(t, svc, "POST", "/api/plan/items", `{"title":"其他部门正常任务","week_of":"2026-W41","deliverable_expected":"结果"}`, "carol", "member")
	if legacy["ok"] != true {
		t.Fatalf("legacy task broken: %v", legacy)
	}
	missing := poolDo(t, svc, "GET", "/api/plan/workbench-goals", "", "kimura", "member")
	if missing["enabled"] != true || missing["available"] != false {
		t.Fatalf("outage should be explicit: %v", missing)
	}
	cleared := poolDo(t, svc, "PATCH", "/api/plan/items/"+id, `{"workbench_goal":null}`, "kimura", "member")
	if mapFromAny(cleared["item"])["workbench_goal"] != nil {
		t.Fatalf("clear failed: %v", cleared)
	}
}

func TestWorkbenchGoalReplayHashUsesSelectionNotFetchedText(t *testing.T) {
	goal := WorkbenchGoal{ProjectID: "one", CycleID: "cycle", Goal: "first snapshot", FetchedAt: "first"}
	task := TaskRecord{Title: "day task", Assignee: "kimura", Metadata: map[string]any{"workbench_goal": goal}}
	first, err := planInsertRequestHash(task)
	if err != nil {
		t.Fatal(err)
	}
	goal.Goal, goal.FetchedAt = "new text", "later"
	task.Metadata["workbench_goal"] = goal
	second, err := planInsertRequestHash(task)
	if err != nil || first != second {
		t.Fatal("derived workbench refresh must not duplicate/conflict with the same insertion")
	}
	goal.CycleID = "different-cycle"
	task.Metadata["workbench_goal"] = goal
	third, err := planInsertRequestHash(task)
	if err != nil || first == third {
		t.Fatal("different selection must not reuse original insertion")
	}
}

func TestWorkbenchGoalsCompanyAndTransportBoundary(t *testing.T) {
	svc := newPoolTestService(t)
	svc.config.WorkbenchDepartment = "AI部门"
	svc.boundary = orgboundary.NewStatic(map[string]string{"kimura": "subsidiary"}, []orgboundary.Company{{ID: "subsidiary", Name: "子公司"}}, nil)
	if allowed, err := svc.workbenchGoalEligible(context.Background(), "kimura"); err != nil || allowed {
		t.Fatalf("same department name in subsidiary must not enable: %v %v", allowed, err)
	}
	for _, address := range []string{"", "http://example.test/goals", "https://user:pass@example.test/goals", "https://example.test/goals?token=bad"} { // trufflehog:ignore (test fixture)
		svc.config.WorkbenchGoalsURL = address
		_, err := svc.fetchWorkbenchGoals(context.Background())
		if err == nil || strings.Contains(err.Error(), "pass") {
			t.Fatalf("invalid URL accepted or leaked: %s", address)
		}
	}
}
