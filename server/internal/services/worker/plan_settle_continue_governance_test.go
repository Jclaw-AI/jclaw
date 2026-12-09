package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func settleContinueBody(rec TaskRecord, key string, actual, continuation float64) string {
	return fmt.Sprintf(`{"id":%q,"continue_date":"2099-01-04","continue_hours":%v,"actual_hours":%v,"allow_rest_day":true,"expected_version":%q,"idempotency_key":%q}`,
		rec.ID, continuation, actual, rec.UpdatedAt.UTC().Format(time.RFC3339Nano), key)
}

func taskTransitionCount(t *testing.T, rec TaskRecord, action string) int {
	t.Helper()
	count := 0
	for _, raw := range anySlice(rec.Metadata["transitions"]) {
		if stringFromAny(mapFromAny(raw)["action"]) == action {
			count++
		}
	}
	return count
}

func TestPlanSettleContinueDurableReplayIsExactlyOnce(t *testing.T) {
	svc := newPoolTestService(t)
	rec := poolCreatePlanItem(t, svc, "kimura", "整理合同", "approved")
	body := settleContinueBody(rec, "settle-replay-1", 1, 1)

	first := poolDo(t, svc, http.MethodPost, "/api/plan/settle-continue", body, "kimura", "member")
	if first["ok"] != true || first["replayed"] != false {
		t.Fatalf("first settle=%+v", first)
	}
	second := poolDo(t, svc, http.MethodPost, "/api/plan/settle-continue", body, "kimura", "member")
	if second["ok"] != true || second["replayed"] != true {
		t.Fatalf("replay settle=%+v", second)
	}
	firstNext := mapFromAny(first["next"])
	secondNext := mapFromAny(second["next"])
	if firstNext["id"] != secondNext["id"] {
		t.Fatalf("replay created a different continuation: first=%v second=%v", firstNext["id"], secondNext["id"])
	}

	rows, err := svc.tasks.List(context.Background(), TaskFilter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("task count=%d want source+one continuation", len(rows))
	}
	settled, _, _ := svc.tasks.Get(context.Background(), rec.ID)
	next, _, _ := svc.tasks.Get(context.Background(), stringFromAny(firstNext["id"]))
	if taskTransitionCount(t, settled, "settle") != 1 || taskTransitionCount(t, next, "continue") != 1 {
		t.Fatalf("audit duplicated or missing: settled=%+v next=%+v", settled.Metadata["transitions"], next.Metadata["transitions"])
	}
	receipt := planSettleReceipt(settled)
	if receipt["actor"] != "kimura" || receipt["idempotency_key"] != "settle-replay-1" || receipt["next_task_id"] != next.ID {
		t.Fatalf("receipt=%+v", receipt)
	}
}

func TestPlanSettleContinueRejectsStaleVersionAndKeyReuse(t *testing.T) {
	t.Run("stale version leaves source open", func(t *testing.T) {
		svc := newPoolTestService(t)
		rec := poolCreatePlanItem(t, svc, "kimura", "版本冲突", "approved")
		if _, _, err := svc.tasks.Update(context.Background(), rec.ID, map[string]any{"review_note": "concurrent edit"}); err != nil {
			t.Fatal(err)
		}
		resp := poolDo(t, svc, http.MethodPost, "/api/plan/settle-continue", settleContinueBody(rec, "stale-1", 1, 1), "kimura", "member")
		if !strings.Contains(stringFromAny(resp["error"]), "已被更新") {
			t.Fatalf("stale response=%+v", resp)
		}
		after, _, _ := svc.tasks.Get(context.Background(), rec.ID)
		rows, _ := svc.tasks.List(context.Background(), TaskFilter{Limit: 100})
		if after.Status != "open" || len(rows) != 1 || taskTransitionCount(t, after, "settle") != 0 {
			t.Fatalf("stale request mutated state: after=%+v count=%d", after, len(rows))
		}
	})

	t.Run("cancelled task cannot use stale approved metadata", func(t *testing.T) {
		svc := newPoolTestService(t)
		rec := poolCreatePlanItem(t, svc, "kimura", "已取消计划", "approved")
		cancelled, _, err := svc.tasks.Update(context.Background(), rec.ID, map[string]any{"status": "cancelled"})
		if err != nil {
			t.Fatal(err)
		}
		resp := poolDo(t, svc, http.MethodPost, "/api/plan/settle-continue", settleContinueBody(cancelled, "cancelled-1", 1, 1), "kimura", "member")
		if !strings.Contains(stringFromAny(resp["error"]), "进行中") {
			t.Fatalf("cancelled response=%+v", resp)
		}
		after, _, _ := svc.tasks.Get(context.Background(), rec.ID)
		rows, _ := svc.tasks.List(context.Background(), TaskFilter{Limit: 100})
		if after.Status != "cancelled" || len(rows) != 1 || taskTransitionCount(t, after, "settle") != 0 {
			t.Fatalf("cancelled request mutated state: after=%+v count=%d", after, len(rows))
		}
	})

	t.Run("same actor key cannot bind another payload", func(t *testing.T) {
		svc := newPoolTestService(t)
		rec := poolCreatePlanItem(t, svc, "kimura", "幂等键绑定", "approved")
		first := poolDo(t, svc, http.MethodPost, "/api/plan/settle-continue", settleContinueBody(rec, "bound-key", 1, 1), "kimura", "member")
		if first["ok"] != true {
			t.Fatalf("first=%+v", first)
		}
		conflictBody := strings.Replace(settleContinueBody(rec, "bound-key", 1, 1), `"continue_hours":1`, `"continue_hours":0.5`, 1)
		conflict := poolDo(t, svc, http.MethodPost, "/api/plan/settle-continue", conflictBody, "kimura", "member")
		if !strings.Contains(stringFromAny(conflict["error"]), "idempotency_key") {
			t.Fatalf("key conflict=%+v", conflict)
		}
		rows, _ := svc.tasks.List(context.Background(), TaskFilter{Limit: 100})
		if len(rows) != 2 {
			t.Fatalf("key conflict created another task: %d", len(rows))
		}
	})
}

func TestPlanSettleContinueEnforcesOrganizationObjectScope(t *testing.T) {
	svc := newPoolTestService(t)
	crossDept := poolCreatePlanItem(t, svc, "carol", "营业部计划", "approved")
	denied := poolDo(t, svc, http.MethodPost, "/api/plan/settle-continue", settleContinueBody(crossDept, "cross-dept", 1, 1), "tanaka", "manager")
	if !strings.Contains(stringFromAny(denied["error"]), "无权结算") {
		t.Fatalf("cross-department manager was not denied: %+v", denied)
	}
	after, _, _ := svc.tasks.Get(context.Background(), crossDept.ID)
	if after.Status != "open" {
		t.Fatalf("denied object was mutated: %+v", after)
	}

	subordinate := poolCreatePlanItem(t, svc, "kimura", "本部门下属计划", "approved")
	allowed := poolDo(t, svc, http.MethodPost, "/api/plan/settle-continue", settleContinueBody(subordinate, "managed", 1, 1), "tanaka", "manager")
	if allowed["ok"] != true {
		t.Fatalf("managed subordinate should be allowed: %+v", allowed)
	}
}

func TestPlanSettleContinueFileCommitFailureRollsBackBothRecords(t *testing.T) {
	svc := newPoolTestService(t)
	rec := poolCreatePlanItem(t, svc, "kimura", "原子回滚", "approved")
	store := unwrapFileTaskStore(svc.tasks)
	if store == nil {
		t.Fatal("expected file store")
	}
	if err := os.Chmod(store.path, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(store.path, 0o600) })
	resp := poolDo(t, svc, http.MethodPost, "/api/plan/settle-continue", settleContinueBody(rec, "rollback", 1, 1), "kimura", "member")
	if resp["error"] == nil {
		t.Fatalf("write failure unexpectedly succeeded: %+v", resp)
	}
	if err := os.Chmod(store.path, 0o600); err != nil {
		t.Fatal(err)
	}
	after, _, err := svc.tasks.Get(context.Background(), rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := svc.tasks.List(context.Background(), TaskFilter{Limit: 100})
	if after.Status != "open" || len(rows) != 1 || taskTransitionCount(t, after, "settle") != 0 {
		t.Fatalf("failed commit persisted partial state: after=%+v count=%d", after, len(rows))
	}
}

func TestPlanSettleContinueConcurrentReplayCreatesOneContinuation(t *testing.T) {
	svc := newPoolTestService(t)
	rec := poolCreatePlanItem(t, svc, "kimura", "并发续做", "approved")
	body := settleContinueBody(rec, "concurrent-replay", 1, 1)
	start := make(chan struct{})
	responses := make([]map[string]any, 2)
	var wg sync.WaitGroup
	for i := range responses {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodPost, "/api/plan/settle-continue", strings.NewReader(body))
			req.Header.Set("X-JClaw-Username", "kimura")
			req.Header.Set("X-JClaw-Roles", "member")
			res := httptest.NewRecorder()
			svc.Routes().ServeHTTP(res, req)
			_ = json.Unmarshal(res.Body.Bytes(), &responses[index])
		}(i)
	}
	close(start)
	wg.Wait()
	for i, response := range responses {
		if response["ok"] != true {
			t.Fatalf("response %d=%+v", i, response)
		}
	}
	rows, _ := svc.tasks.List(context.Background(), TaskFilter{Limit: 100})
	if len(rows) != 2 {
		t.Fatalf("concurrent replay created %d tasks, want 2", len(rows))
	}
}
