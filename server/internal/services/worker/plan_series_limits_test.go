package worker

import (
	"context"
	"strings"
	"testing"
)

func limitBlock(id, seriesID, continuesFrom, status string, estimate, actual float64) TaskRecord {
	m := map[string]any{"plan_kind": "routine", "plan_status": "approved", "estimate_hours": estimate, "series_id": seriesID}
	if continuesFrom != "" {
		m["continues_from"] = continuesFrom
	}
	if actual > 0 {
		m["actual_hours"] = actual
	}
	return TaskRecord{ID: id, Status: status, Assignee: "han", Metadata: m}
}

func TestPlanChainStats(t *testing.T) {
	blocks := []TaskRecord{
		limitBlock("a", "a", "", "done", 2.0, 1.5),
		limitBlock("b", "a", "a", "open", 0.5, 0),
	}
	original, spent, rollovers := planChainStats(blocks, "a")
	if original != 2.0 || spent != 1.5 || rollovers != 1 {
		t.Fatalf("stats=(%v,%v,%v) want (2,1.5,1)", original, spent, rollovers)
	}

	blocks2 := []TaskRecord{limitBlock("a", "a", "", "done", 2.0, 0)}
	if _, spent2, _ := planChainStats(blocks2, "a"); spent2 != 2.0 {
		t.Fatalf("缺实际应回退预估, spent=%v want 2", spent2)
	}
}

func TestSettleContinueLimitError(t *testing.T) {
	head := limitBlock("a", "a", "", "open", 2.0, 0)

	msg, _ := settleContinueLimitError([]TaskRecord{head}, head, "a", 2.0, 2.0, 1, 1.0)
	if !strings.Contains(msg, "已用完") {
		t.Fatalf("记满原估还续应拒: %q", msg)
	}

	msg, remaining := settleContinueLimitError([]TaskRecord{head}, head, "a", 1.5, 1.0, 1, 1.0)
	if !strings.Contains(msg, "最多可续 0.5H") || remaining != 0.5 {
		t.Fatalf("超剩余应拒且报余量: %q remaining=%v", msg, remaining)
	}

	if msg, _ = settleContinueLimitError([]TaskRecord{head}, head, "a", 1.5, 0.5, 1, 1.0); msg != "" {
		t.Fatalf("合规续做不该拒: %q", msg)
	}

	if msg, _ = settleContinueLimitError([]TaskRecord{head}, head, "a", 0, 0.5, 1, 1.0); !strings.Contains(msg, "已用完") {
		t.Fatalf("未报实际应按预估吃满: %q", msg)
	}

	settled := limitBlock("a", "a", "", "done", 2.0, 1.0)
	cont := limitBlock("b", "a", "a", "open", 0.5, 0)
	chain := []TaskRecord{settled, cont}
	if msg, _ = settleContinueLimitError(chain, cont, "a", 0.3, 0.2, 1, 1.0); !strings.Contains(msg, "已续做过一次") {
		t.Fatalf("第二次续做应拒: %q", msg)
	}

	noEst := limitBlock("x", "x", "", "open", 0, 0)
	if msg, _ = settleContinueLimitError([]TaskRecord{noEst}, noEst, "x", 3.0, 5.0, 1, 1.0); msg != "" {
		t.Fatalf("无原估不该按工时拒: %q", msg)
	}

	if msg, _ = settleContinueLimitError([]TaskRecord{head}, head, "a", 2.0, 1.0, 1, 1.5); msg != "" {
		t.Fatalf("放宽系数后应放行: %q", msg)
	}
}

func TestSettleContinueRejectedLeavesBlockOpen(t *testing.T) {
	svc := newPoolTestService(t)
	rec := poolCreatePlanItem(t, svc, "kimura", "写周报", "approved")

	resp := poolDo(t, svc, "POST", "/api/plan/settle-continue",
		`{"id":"`+rec.ID+`","continue_date":"2099-01-04","continue_hours":2,"actual_hours":2,"allow_rest_day":true}`,
		"kimura", "member")
	if e := stringFromAny(resp["error"]); !strings.Contains(e, "已用完") {
		t.Fatalf("应拒绝续做: %v", resp)
	}
	after, _, _ := svc.tasks.Get(context.Background(), rec.ID)
	if strings.EqualFold(after.Status, "done") {
		t.Fatal("拒绝时今天这块不该被结算(必须保持 open)")
	}

	resp2 := poolDo(t, svc, "POST", "/api/plan/settle-continue",
		`{"id":"`+rec.ID+`","continue_date":"2099-01-04","continue_hours":1,"actual_hours":1,"allow_rest_day":true}`,
		"kimura", "member")
	if e := stringFromAny(resp2["error"]); e != "" {
		t.Fatalf("合规续做失败: %v", resp2)
	}
	next, _ := resp2["next"].(map[string]any)
	nextID := stringFromAny(next["id"])
	if nextID == "" {
		t.Fatalf("未返回续做块: %v", resp2)
	}
	resp3 := poolDo(t, svc, "POST", "/api/plan/settle-continue",
		`{"id":"`+nextID+`","continue_date":"2099-01-05","continue_hours":0.5,"actual_hours":0.5,"allow_rest_day":true}`,
		"kimura", "member")
	if e := stringFromAny(resp3["error"]); !strings.Contains(e, "已续做过一次") {
		t.Fatalf("第二次续做应拒: %v", resp3)
	}
}
