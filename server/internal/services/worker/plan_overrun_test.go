package worker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func overrunBlock(id, owner, seriesID, continuesFrom, status, weekOf string, estimate, actual float64) TaskRecord {
	m := map[string]any{"plan_kind": "routine", "plan_status": "approved", "estimate_hours": estimate,
		"series_id": seriesID, "week_of": weekOf}
	if continuesFrom != "" {
		m["continues_from"] = continuesFrom
	}
	if actual > 0 {
		m["actual_hours"] = actual
	}
	return TaskRecord{ID: id, Title: "任务" + id, Status: status, Assignee: owner, Metadata: m}
}

func TestComputePlanOverrun(t *testing.T) {
	items := []TaskRecord{

		overrunBlock("a", "kimura", "a", "", "done", "2026-W32", 2.0, 2.0),
		overrunBlock("a2", "kimura", "a", "a", "done", "2026-W33", 2.0, 2.0),

		overrunBlock("b", "kimura", "b", "", "done", "2026-W32", 1.0, 1.0),

		overrunBlock("c", "dora", "c", "", "done", "2026-W32", 2.0, 2.0),

		overrunBlock("d", "kimura", "d", "", "done", "2026-W31", 3.0, 3.0),
	}
	users := computePlanOverrun(items, "2026-W32")
	if len(users) != 2 {
		t.Fatalf("users=%d want 2", len(users))
	}

	sa := users[0]
	if sa.Username != "kimura" {
		t.Fatalf("第一名应是 kimura: %+v", users)
	}
	if sa.Chains != 2 || sa.Rollovers != 1 || sa.EstTotal != 3 || sa.ActualTotal != 5 {
		t.Fatalf("kimura 聚合错: %+v", sa)
	}
	if sa.OverrunRatio < 1.66 || sa.OverrunRatio > 1.67 {
		t.Fatalf("超支率=%v want ~1.67", sa.OverrunRatio)
	}
	if sa.RolloverRate != 0.5 {
		t.Fatalf("续做率=%v want 0.5", sa.RolloverRate)
	}
	if len(sa.Top) != 1 || sa.Top[0].Ratio != 2.0 || !sa.Top[0].RolledOver {
		t.Fatalf("榜单错(应只有超支那条,200%%): %+v", sa.Top)
	}

	if users[1].Username != "dora" || len(users[1].Top) != 0 {
		t.Fatalf("dora 应干净: %+v", users[1])
	}
}

func TestShouldSendWeeklyOverrun(t *testing.T) {
	loc := workerLocation()
	monday9 := time.Date(2026, 8, 10, 9, 30, 0, 0, loc)
	if !shouldSendWeeklyOverrun(monday9) {
		t.Fatal("周一 09:30 应发送")
	}
	if shouldSendWeeklyOverrun(time.Date(2026, 8, 10, 10, 0, 0, 0, loc)) {
		t.Fatal("周一 10:00 不该发送")
	}
	if shouldSendWeeklyOverrun(time.Date(2026, 8, 11, 9, 30, 0, 0, loc)) {
		t.Fatal("周二不该发送")
	}
}

func TestPlanOverrunEndpoint(t *testing.T) {
	svc := newPoolTestService(t)
	week := isoWeekOf(time.Now().In(workerLocation()))

	rec := overrunBlock("x1", "kimura", "x1", "", "done", week, 2.0, 3.0)
	if _, err := svc.tasks.Create(context.Background(), rec); err != nil {
		t.Fatal(err)
	}

	resp := poolDo(t, svc, "GET", "/api/plan/overrun?week_of="+week, "", "kimura", "member")
	if e := stringFromAny(resp["error"]); !strings.Contains(e, "仅部长/社长") {
		t.Fatalf("社员应拒: %v", resp)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/plan/overrun?week_of="+week, nil)
	req.Header.Set("X-JClaw-Username", "kimura")
	req.Header.Set("X-JClaw-Roles", "member")
	recorder := httptest.NewRecorder()
	svc.Routes().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("社员拒绝状态=%d want %d", recorder.Code, http.StatusForbidden)
	}

	resp2 := poolDo(t, svc, "GET", "/api/plan/overrun?week_of="+week, "", "tanaka", "manager")
	users, _ := resp2["users"].([]any)
	found := false
	for _, u := range users {
		m, _ := u.(map[string]any)
		if stringFromAny(m["username"]) == "kimura" {
			found = true
			if r := numFromAny(m["overrun_ratio"]); r != 1.5 {
				t.Fatalf("kimura 超支率=%v want 1.5", r)
			}
		}
	}
	if !found {
		t.Fatalf("部长应看到 kimura: %v", resp2)
	}
}
