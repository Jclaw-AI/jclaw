package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func rescheduleDo(t *testing.T, svc *Service, body, user, roles string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/plan/reschedule", strings.NewReader(body))
	req.Header.Set("X-JClaw-Username", user)
	req.Header.Set("X-JClaw-Roles", roles)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	out := map[string]any{}
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatalf("bad json %q", res.Body.String())
	}
	return res.Code, out
}

func rescheduleBody(id, date, reason string) string {
	b, _ := json.Marshal(map[string]any{"id": id, "plan_date": date, "reason": reason})
	return string(b)
}

func planItemOn(t *testing.T, svc *Service, owner, title, planDate, status string, dayOrder int) TaskRecord {
	t.Helper()
	meta := map[string]any{
		"source": "self", "assignees": []any{owner}, "plan_kind": "routine", "value_level": "normal",
		"estimate_hours": 2.0, "plan_date": planDate, "week_of": planWeekOfFromPlanDate(planDate),
		"plan_status": "approved", "deliverable_expected": "x",
	}
	if dayOrder > 0 {
		meta["day_order"] = dayOrder
	}
	rec, err := svc.tasks.Create(context.Background(), TaskRecord{
		Title: title, Status: status, Priority: "normal", Creator: owner, Assignee: owner, Metadata: meta,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	return rec
}

func mustGetTask(t *testing.T, svc *Service, id string) TaskRecord {
	t.Helper()
	rec, found, err := svc.tasks.Get(context.Background(), id)
	if err != nil || !found {
		t.Fatalf("get %s: found=%v err=%v", id, found, err)
	}
	return rec
}

func transitionsOf(rec TaskRecord) []map[string]any {
	out := []map[string]any{}
	list, _ := rec.Metadata["transitions"].([]any)
	for _, e := range list {
		if m, ok := e.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func TestPlanRescheduleAuthorization(t *testing.T) {
	cases := []struct {
		name, owner, actor, roles string
		want                      int
	}{
		{"本人改自己", "kimura", "kimura", "member", http.StatusOK},
		{"部长改本部门下属", "dora", "tanaka", "manager", http.StatusOK},
		{"部长改别部门", "carol", "tanaka", "manager", http.StatusForbidden},
		{"社员改同部门同事", "dora", "kimura", "member", http.StatusForbidden},
		{"社员改上级", "tanaka", "kimura", "member", http.StatusForbidden},
		{"社长改别部门", "carol", "aki", "boss", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newPoolTestService(t)
			rec := planItemOn(t, svc, tc.owner, "放错日期的工作", "2026-10-07", "open", 0)
			code, resp := rescheduleDo(t, svc, rescheduleBody(rec.ID, "2026-10-05", "员工误登在10/7"), tc.actor, tc.roles)
			if code != tc.want {
				t.Fatalf("status=%d want=%d resp=%v", code, tc.want, resp)
			}
			after := mustGetTask(t, svc, rec.ID)
			gotDate := stringFromAny(after.Metadata["plan_date"])
			if tc.want == http.StatusOK && gotDate != "2026-10-05" {
				t.Fatalf("放行后 plan_date 应为 2026-10-05,实际 %q", gotDate)
			}
			if tc.want == http.StatusForbidden {

				if gotDate != "2026-10-07" {
					t.Fatalf("越权被拒却改了日期: %q", gotDate)
				}
				if n := len(transitionsOf(after)); n != 0 {
					t.Fatalf("越权被拒却写了 %d 条 transition", n)
				}
			}
		})
	}
}

func TestPlanRescheduleWritesDateWeekAndTransition(t *testing.T) {
	svc := newPoolTestService(t)
	rec := planItemOn(t, svc, "dora", "客户回访", "2026-10-07", "open", 0)
	code, resp := rescheduleDo(t, svc, rescheduleBody(rec.ID, "2026-10-02", "员工误登在10/7"), "tanaka", "manager")
	if code != http.StatusOK || resp["unchanged"] != false {
		t.Fatalf("status=%d resp=%v", code, resp)
	}
	if resp["from"] != "2026-10-07" || resp["to"] != "2026-10-02" {
		t.Fatalf("from/to = %v/%v", resp["from"], resp["to"])
	}
	oldWeek, newWeek := stringFromAny(resp["old_week"]), stringFromAny(resp["new_week"])
	if oldWeek == "" || newWeek == "" || oldWeek == newWeek {
		t.Fatalf("前提:这次改期必须跨周,old_week=%q new_week=%q", oldWeek, newWeek)
	}
	after := mustGetTask(t, svc, rec.ID)
	if got := stringFromAny(after.Metadata["week_of"]); got != newWeek {
		t.Fatalf("week_of=%q want %q(跨周改期后必须跟随,否则新那周看不见)", got, newWeek)
	}
	tr := transitionsOf(after)
	if len(tr) != 1 {
		t.Fatalf("应恰好 1 条 transition,实际 %d: %v", len(tr), tr)
	}
	last := tr[0]
	if last["action"] != "reschedule" || last["actor"] != "tanaka" {
		t.Fatalf("transition action/actor = %v/%v", last["action"], last["actor"])
	}
	note := stringFromAny(last["note"])
	for _, want := range []string{"2026-10-07", "2026-10-02", "员工误登在10/7"} {
		if !strings.Contains(note, want) {
			t.Fatalf("transition note %q 缺 %q", note, want)
		}
	}

	capacity, _ := resp["capacity"].(map[string]any)
	if len(capacity) != 2 {
		t.Fatalf("应返回旧周、新周两份容量,实际 %v", capacity)
	}
	for _, week := range []string{oldWeek, newWeek} {
		if _, ok := capacity[week]; !ok {
			t.Fatalf("缺 %s 的容量: %v", week, capacity)
		}
	}
}

func TestPlanRescheduleWritesVisibleComment(t *testing.T) {
	svc := newPoolTestService(t)
	svc.config.TaskCommentsFile = filepath.Join(t.TempDir(), "task-comments.jsonl")
	rec := planItemOn(t, svc, "dora", "客户回访", "2026-10-07", "open", 0)
	body := rescheduleBody(rec.ID, "2026-10-05", "员工误登在10/7")
	if code, resp := rescheduleDo(t, svc, body, "tanaka", "manager"); code != http.StatusOK {
		t.Fatalf("%d %v", code, resp)
	}
	comments, err := svc.readTaskCommentsSnapshot(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 1 {
		t.Fatalf("应恰好 1 条评论,实际 %d: %v", len(comments), comments)
	}
	c := comments[0]
	text := stringFromAny(c["body"])
	if stringFromAny(c["author_username"]) != "tanaka" || !strings.HasPrefix(text, "【计划改期】") {
		t.Fatalf("评论 = %v", c)
	}
	for _, want := range []string{"2026-10-07", "2026-10-05", "员工误登在10/7"} {
		if !strings.Contains(text, want) {
			t.Fatalf("评论 %q 缺 %q", text, want)
		}
	}

	if code, _ := rescheduleDo(t, svc, body, "tanaka", "manager"); code != http.StatusOK {
		t.Fatal("second call failed")
	}
	if again, _ := svc.readTaskCommentsSnapshot(rec.ID); len(again) != 1 {
		t.Fatalf("同日期重复调用多写了评论: %d", len(again))
	}
}

func TestPlanRescheduleAllowsPastDateAndDoneTask(t *testing.T) {
	svc := newPoolTestService(t)
	past := planItemOn(t, svc, "kimura", "补录", "2026-10-07", "open", 0)
	if code, resp := rescheduleDo(t, svc, rescheduleBody(past.ID, "2020-01-06", "补录到当天"), "kimura", "member"); code != http.StatusOK {
		t.Fatalf("过去日期应放行: %d %v", code, resp)
	}
	done := planItemOn(t, svc, "kimura", "已完成的工作", "2026-10-07", "done", 0)
	if code, resp := rescheduleDo(t, svc, rescheduleBody(done.ID, "2026-10-05", "完成日记错了"), "kimura", "member"); code != http.StatusOK {
		t.Fatalf("已完成任务应放行: %d %v", code, resp)
	}
	if got := stringFromAny(mustGetTask(t, svc, done.ID).Metadata["plan_date"]); got != "2026-10-05" {
		t.Fatalf("已完成任务 plan_date=%q", got)
	}
}

func TestPlanRescheduleSameDateIsNoop(t *testing.T) {
	svc := newPoolTestService(t)
	rec := planItemOn(t, svc, "kimura", "幂等", "2026-10-07", "open", 0)
	body := rescheduleBody(rec.ID, "2026-10-05", "改期")
	if code, _ := rescheduleDo(t, svc, body, "kimura", "member"); code != http.StatusOK {
		t.Fatal("first call failed")
	}
	before := len(transitionsOf(mustGetTask(t, svc, rec.ID)))
	code, resp := rescheduleDo(t, svc, body, "kimura", "member")
	if code != http.StatusOK || resp["unchanged"] != true {
		t.Fatalf("重复调用应返回 unchanged=true: %d %v", code, resp)
	}
	if after := len(transitionsOf(mustGetTask(t, svc, rec.ID))); after != before {
		t.Fatalf("重复调用多写了 transition: %d → %d", before, after)
	}
}

func TestPlanRescheduleValidation(t *testing.T) {
	svc := newPoolTestService(t)
	rec := planItemOn(t, svc, "kimura", "x", "2026-10-07", "open", 0)
	plain, err := svc.tasks.Create(context.Background(), TaskRecord{Title: "普通任务", Status: "open", Creator: "kimura", Assignee: "kimura", Metadata: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, body string
		want       int
	}{
		{"缺 id", rescheduleBody("", "2026-10-05", "原因"), http.StatusBadRequest},
		{"日期格式错", rescheduleBody(rec.ID, "2026/10/05", "原因"), http.StatusBadRequest},
		{"日期不存在", rescheduleBody(rec.ID, "2026-02-30", "原因"), http.StatusBadRequest},
		{"原因只有 1 个字", rescheduleBody(rec.ID, "2026-10-05", "错"), http.StatusBadRequest},
		{"原因全是空格", rescheduleBody(rec.ID, "2026-10-05", "   "), http.StatusBadRequest},
		{"任务不存在", rescheduleBody("task-nope", "2026-10-05", "原因"), http.StatusNotFound},
		{"不是计划任务", rescheduleBody(plain.ID, "2026-10-05", "原因"), http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if code, resp := rescheduleDo(t, svc, tc.body, "kimura", "member"); code != tc.want {
				t.Fatalf("status=%d want=%d resp=%v", code, tc.want, resp)
			}
		})
	}
	req := httptest.NewRequest(http.MethodGet, "/api/plan/reschedule", nil)
	req.Header.Set("X-JClaw-Username", "kimura")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET 应 405,实际 %d", res.Code)
	}
}

func TestPlanRescheduleRecomputesBothDays(t *testing.T) {
	svc := newPoolTestService(t)
	ctx := context.Background()
	a := planItemOn(t, svc, "kimura", "A", "2026-10-07", "open", 1)
	b := planItemOn(t, svc, "kimura", "B", "2026-10-07", "open", 2)

	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	svc.recomputePlanTimeline(ctx, "kimura", time.Date(2026, 10, 7, 12, 0, 0, 0, shanghai), nil)
	dayStart := "2026-10-07T09:00:00+08:00"
	if got := stringFromAny(mustGetTask(t, svc, a.ID).Metadata["slot_start"]); got != dayStart {
		t.Fatalf("前提:A 应排在 10/7 开头,实际 %q", got)
	}
	bBefore := stringFromAny(mustGetTask(t, svc, b.ID).Metadata["slot_start"])
	if bBefore == "" || bBefore == dayStart {
		t.Fatalf("前提:B 应排在 A 之后,实际 %q", bBefore)
	}

	if code, resp := rescheduleDo(t, svc, rescheduleBody(a.ID, "2026-10-05", "放错日期"), "kimura", "member"); code != http.StatusOK {
		t.Fatalf("%d %v", code, resp)
	}

	if got := stringFromAny(mustGetTask(t, svc, b.ID).Metadata["slot_start"]); got != dayStart {
		t.Fatalf("10/7 少了一条后 B 应补到 %s,实际 %q(旧日没重算)", dayStart, got)
	}

	if got := stringFromAny(mustGetTask(t, svc, a.ID).Metadata["slot_start"]); got != "2026-10-05T09:00:00+08:00" {
		t.Fatalf("A 在 10/5 应重新推导为 09:00,实际 %q(新日没重算或旧 slot 残留)", got)
	}
}

func TestPlanRescheduleClearsSlotOfDoneTask(t *testing.T) {
	svc := newPoolTestService(t)
	ctx := context.Background()
	done := planItemOn(t, svc, "kimura", "已完成", "2026-10-07", "done", 0)
	if _, _, err := svc.tasks.Update(ctx, done.ID, map[string]any{"metadata": map[string]any{
		"slot_start": "2026-10-07T09:00:00+08:00", "slot_end": "2026-10-07T11:00:00+08:00", "slot_source": "derived",
	}}); err != nil {
		t.Fatal(err)
	}
	if code, resp := rescheduleDo(t, svc, rescheduleBody(done.ID, "2026-10-05", "完成日记错了"), "kimura", "member"); code != http.StatusOK {
		t.Fatalf("%d %v", code, resp)
	}
	after := mustGetTask(t, svc, done.ID)
	if s := stringFromAny(after.Metadata["slot_start"]); s != "" {
		t.Fatalf("已完成任务改期后旧 slot 残留: %q", s)
	}
	if s := stringFromAny(after.Metadata["slot_end"]); s != "" {
		t.Fatalf("已完成任务改期后旧 slot_end 残留: %q", s)
	}
}
