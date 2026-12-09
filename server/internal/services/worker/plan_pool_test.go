package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newPoolTestService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	emp := `{
	  "tanaka": {"role":"Manager","department":"AI部门","active":true},
	  "kimura": {"role":"member","department":"AI部门","reports_to":"tanaka","active":true},
	  "dora":  {"role":"member","department":"AI部门","reports_to":"tanaka","active":true},
	  "carol": {"role":"member","department":"营业部","active":true}
	}`
	if err := os.WriteFile(filepath.Join(dataDir, "employees.json"), []byte(emp), 0o644); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	svc, err := New(Config{HarnessDir: dir, TasksFile: filepath.Join(dir, "tasks.json")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return svc
}

func poolCreatePlanItem(t *testing.T, svc *Service, owner, title, planStatus string) TaskRecord {
	t.Helper()
	rec, err := svc.tasks.Create(context.Background(), TaskRecord{
		Title:    title,
		Status:   "open",
		Priority: "normal",
		Creator:  owner,
		Assignee: owner,
		Metadata: map[string]any{
			"source":               "self",
			"assignees":            []any{owner},
			"plan_kind":            "routine",
			"value_level":          "normal",
			"estimate_hours":       2.0,
			"week_of":              "2026-W29",
			"plan_status":          planStatus,
			"deliverable_expected": "待补全",
		},
	})
	if err != nil {
		t.Fatalf("create plan item: %v", err)
	}
	return rec
}

func poolDo(t *testing.T, svc *Service, method, path, body, user, roles string) map[string]any {
	t.Helper()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	req.Header.Set("X-JClaw-Username", user)
	req.Header.Set("X-JClaw-Roles", roles)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	out := map[string]any{}
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s: bad json %q", method, path, res.Body.String())
	}
	return out
}

func poolItemTitles(t *testing.T, resp map[string]any) map[string]bool {
	t.Helper()
	items, _ := resp["items"].([]any)
	titles := map[string]bool{}
	for _, raw := range items {
		m, _ := raw.(map[string]any)
		titles[stringFromAny(m["title"])] = true
	}
	return titles
}

func TestPlanPoolDeptScoping(t *testing.T) {
	svc := newPoolTestService(t)
	poolCreatePlanItem(t, svc, "kimura", "AI部门条目", "draft")
	poolCreatePlanItem(t, svc, "carol", "营业部条目", "draft")

	resp := poolDo(t, svc, http.MethodGet, "/api/plan/pool", "", "dora", "member")
	if resp["scope"] != "dept" {
		t.Fatalf("member scope=%v want dept", resp["scope"])
	}
	if resp["viewer_dept"] != "AI部门" {
		t.Fatalf("viewer_dept=%v want AI部门", resp["viewer_dept"])
	}
	titles := poolItemTitles(t, resp)
	if !titles["AI部门条目"] {
		t.Fatalf("member should see same-dept item; got %v", titles)
	}
	if titles["营业部条目"] {
		t.Fatalf("member must NOT see other-dept item; got %v", titles)
	}

	resp = poolDo(t, svc, http.MethodGet, "/api/plan/pool", "", "tanaka", "manager")
	if resp["scope"] != "all" {
		t.Fatalf("manager scope=%v want all", resp["scope"])
	}
	titles = poolItemTitles(t, resp)
	if !titles["AI部门条目"] || !titles["营业部条目"] {
		t.Fatalf("manager should see all items; got %v", titles)
	}
}

func TestPlanReviewKeepsManagerOrganizationScope(t *testing.T) {
	svc := newPoolTestService(t)
	poolCreatePlanItem(t, svc, "kimura", "AI待审计划", "plan_pending")
	poolCreatePlanItem(t, svc, "carol", "营业部待审计划", "plan_pending")

	manager := poolDo(t, svc, http.MethodGet, "/api/plan/review?week_of=2026-W29", "", "tanaka", "manager")
	encoded, _ := json.Marshal(manager["subordinates"])
	if !strings.Contains(string(encoded), "AI待审计划") || strings.Contains(string(encoded), "营业部待审计划") {
		t.Fatalf("manager plan review scope=%s", encoded)
	}

	member := poolDo(t, svc, http.MethodGet, "/api/plan/review?week_of=2026-W29", "", "dora", "member")
	memberEncoded, _ := json.Marshal(member["subordinates"])
	if strings.Contains(string(memberEncoded), "AI待审计划") || strings.Contains(string(memberEncoded), "营业部待审计划") {
		t.Fatalf("member plan review leaked subordinate plans=%s", memberEncoded)
	}
}

type countingPlanReviewTaskStore struct {
	TaskStore
	listCalls int
}

func (s *countingPlanReviewTaskStore) List(ctx context.Context, filter TaskFilter) ([]TaskRecord, error) {
	s.listCalls++
	return s.TaskStore.List(ctx, filter)
}

func TestPlanReviewBatchesLargeVisibleScope(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	employees := map[string]map[string]any{
		"boss": {"role": "CEO", "department": "HQ", "active": true},
	}
	for index := 0; index < 500; index++ {
		username := fmt.Sprintf("employee-%03d", index)
		employees[username] = map[string]any{
			"role": "member", "department": "D", "reports_to": "boss", "active": true,
		}
	}
	body, err := json.Marshal(employees)
	if err != nil {
		t.Fatalf("marshal employees: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "employees.json"), body, 0o644); err != nil {
		t.Fatalf("write employees: %v", err)
	}
	svc, err := New(Config{HarnessDir: dir, TasksFile: filepath.Join(dir, "tasks.json")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	poolCreatePlanItem(t, svc, "employee-007", "待审 A", "plan_pending")
	poolCreatePlanItem(t, svc, "employee-411", "待审 B", "plan_pending")
	poolCreatePlanItem(t, svc, "employee-205", "已批准", "approved")
	countingStore := &countingPlanReviewTaskStore{TaskStore: svc.tasks}
	svc.tasks = countingStore

	response := poolDo(t, svc, http.MethodGet, "/api/plan/review?week_of=2026-W29", "", "boss", "CEO")
	if countingStore.listCalls != 1 {
		t.Fatalf("task list calls=%d want 1 for 500 visible employees", countingStore.listCalls)
	}
	subordinates, ok := response["subordinates"].([]any)
	if !ok || len(subordinates) != 2 {
		t.Fatalf("subordinates=%#v want only two users with pending plans", response["subordinates"])
	}
	first, _ := subordinates[0].(map[string]any)
	second, _ := subordinates[1].(map[string]any)
	if first["user"] != "employee-007" || second["user"] != "employee-411" {
		t.Fatalf("pending users are not stable and complete: %#v", subordinates)
	}
}

func TestPlanPoolClaimAtomic(t *testing.T) {
	svc := newPoolTestService(t)
	item := poolCreatePlanItem(t, svc, "kimura", "可领取条目", "draft")

	resp := poolDo(t, svc, http.MethodPost, "/api/plan/pool/claim",
		`{"id":"`+item.ID+`","plan_date":"2026-07-15"}`, "dora", "member")
	if resp["ok"] != true {
		t.Fatalf("claim failed: %v", resp)
	}
	got, _ := resp["item"].(map[string]any)
	if stringFromAny(got["owner"]) != "dora" {
		t.Fatalf("new item owner=%v want dora", got["owner"])
	}
	if stringFromAny(got["plan_status"]) != "approved" {
		t.Fatalf("new item plan_status=%v want approved", got["plan_status"])
	}
	if stringFromAny(got["week_of"]) != "2026-W29" {
		t.Fatalf("new item week_of=%v want 2026-W29 (from plan_date)", got["week_of"])
	}
	if stringFromAny(resp["removed_id"]) != item.ID {
		t.Fatalf("removed_id=%v want %s", resp["removed_id"], item.ID)
	}

	orig, found, err := svc.tasks.Get(context.Background(), item.ID)
	if err != nil || !found {
		t.Fatalf("get original: %v found=%v", err, found)
	}
	if !strings.EqualFold(orig.Status, "cancelled") {
		t.Fatalf("original status=%q want cancelled", orig.Status)
	}

	approved := poolCreatePlanItem(t, svc, "kimura", "已批条目", "approved")
	resp = poolDo(t, svc, http.MethodPost, "/api/plan/pool/claim", `{"id":"`+approved.ID+`"}`, "dora", "member")
	if stringFromAny(resp["error"]) == "" {
		t.Fatalf("claiming approved item should fail: %v", resp)
	}

	aiItem := poolCreatePlanItem(t, svc, "kimura", "AI条目", "draft")
	resp = poolDo(t, svc, http.MethodPost, "/api/plan/pool/claim", `{"id":"`+aiItem.ID+`"}`, "carol", "member")
	if stringFromAny(resp["error"]) == "" {
		t.Fatalf("cross-dept claim should fail: %v", resp)
	}
}

func TestPlanPoolDispatchPermission(t *testing.T) {
	svc := newPoolTestService(t)
	item := poolCreatePlanItem(t, svc, "kimura", "待分派条目", "draft")

	resp := poolDo(t, svc, http.MethodPost, "/api/plan/pool/dispatch",
		`{"id":"`+item.ID+`","target_user":"dora"}`, "carol", "member")
	if stringFromAny(resp["error"]) == "" {
		t.Fatalf("member dispatch should be denied: %v", resp)
	}

	resp = poolDo(t, svc, http.MethodPost, "/api/plan/pool/dispatch",
		`{"id":"`+item.ID+`","target_user":"dora"}`, "tanaka", "manager")
	if resp["ok"] != true {
		t.Fatalf("manager dispatch failed: %v", resp)
	}
	got, _ := resp["item"].(map[string]any)
	if stringFromAny(got["owner"]) != "dora" {
		t.Fatalf("dispatched item owner=%v want dora", got["owner"])
	}
	if stringFromAny(got["source"]) != "assigned" {
		t.Fatalf("dispatched item source=%v want assigned", got["source"])
	}
	orig, _, _ := svc.tasks.Get(context.Background(), item.ID)
	if !strings.EqualFold(orig.Status, "cancelled") {
		t.Fatalf("original status=%q want cancelled", orig.Status)
	}
}

func TestTasksPoolAvailableDeptFilter(t *testing.T) {
	svc := newPoolTestService(t)
	ctx := context.Background()
	mk := func(creator, title string) {
		if _, err := svc.tasks.Create(ctx, TaskRecord{
			Title: title, Status: "open", Priority: "normal", Creator: creator,
			Metadata: map[string]any{"pool_status": "available"},
		}); err != nil {
			t.Fatalf("create pool task: %v", err)
		}
	}
	mk("kimura", "AI池任务")
	mk("carol", "营业池任务")
	mk("ghost", "无名册池任务")

	titlesOf := func(resp map[string]any) map[string]bool {
		tasks, _ := resp["tasks"].([]any)
		titles := map[string]bool{}
		for _, raw := range tasks {
			m, _ := raw.(map[string]any)
			titles[stringFromAny(m["message"])] = true
		}
		return titles
	}

	resp := poolDo(t, svc, http.MethodGet, "/api/tasks?pool=available", "", "dora", "member")
	titles := titlesOf(resp)
	if !titles["AI池任务"] || !titles["无名册池任务"] {
		t.Fatalf("member should see same-dept + unknown-dept pool tasks; got %v", titles)
	}
	if titles["营业池任务"] {
		t.Fatalf("member must NOT see other-dept pool task; got %v", titles)
	}

	resp = poolDo(t, svc, http.MethodGet, "/api/tasks?pool=available", "", "tanaka", "manager")
	titles = titlesOf(resp)
	if !titles["AI池任务"] || !titles["营业池任务"] || !titles["无名册池任务"] {
		t.Fatalf("manager should see all pool tasks; got %v", titles)
	}
}

func createPoolTask(t *testing.T, svc *Service, creator, title string) TaskRecord {
	t.Helper()
	rec, err := svc.tasks.Create(context.Background(), TaskRecord{
		Title: title, Status: "open", Priority: "normal", Creator: creator,
		Description: "会议纪要摘出的待办",
		Metadata:    map[string]any{"pool_status": "available", "source_summary": "sum-001"},
	})
	if err != nil {
		t.Fatalf("create pool task: %v", err)
	}
	return rec
}

func TestTaskReceiveClaimAdoptsIntoPlan(t *testing.T) {
	svc := newPoolTestService(t)
	pool := createPoolTask(t, svc, "tanaka", "池任务A")

	resp := poolDo(t, svc, http.MethodPost, "/api/tasks/"+pool.ID+"/receive", "", "dora", "member")
	if resp["ok"] != true {
		t.Fatalf("receive claim failed: %v", resp)
	}
	rec, found, err := svc.tasks.Get(context.Background(), pool.ID)
	if err != nil || !found {
		t.Fatalf("get claimed task: %v found=%v", err, found)
	}
	today := workerLocalToday(time.Now())
	if got := stringFromAny(rec.Metadata["plan_status"]); got != "approved" {
		t.Fatalf("plan_status=%q want approved", got)
	}
	if got := stringFromAny(rec.Metadata["plan_date"]); got != today {
		t.Fatalf("plan_date=%q want %s", got, today)
	}
	if hours := numFromAny(rec.Metadata["estimate_hours"]); hours <= 0 {
		t.Fatalf("estimate_hours=%v want >0", hours)
	}
	if got := stringFromAny(rec.Metadata["pool_origin"]); got == "" {
		t.Fatalf("pool_origin empty, want self id")
	}
	if got := stringFromAny(rec.Metadata["pool_status"]); got != "claimed" {
		t.Fatalf("pool_status=%q want claimed", got)
	}
	if rec.Assignee != "dora" {
		t.Fatalf("assignee=%q want dora", rec.Assignee)
	}

	if got := stringFromAny(rec.Metadata["source_summary"]); got != "sum-001" {
		t.Fatalf("source_summary=%q want sum-001", got)
	}

	week := isoWeekOf(time.Now().In(workerLocation()))
	items, err := svc.planItemsForUserWeek(context.Background(), "dora", week)
	if err != nil {
		t.Fatalf("planItemsForUserWeek: %v", err)
	}
	seen := false
	for _, it := range items {
		if it.ID == pool.ID {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("claimed pool task %s not in dora's week %s plan (%d items)", pool.ID, week, len(items))
	}
}

func TestPlanPoolDispatchPoolTaskInPlace(t *testing.T) {
	svc := newPoolTestService(t)
	ctx := context.Background()
	pool := createPoolTask(t, svc, "tanaka", "池任务B")
	before, err := svc.tasks.List(ctx, TaskFilter{Limit: 1000})
	if err != nil {
		t.Fatalf("list before: %v", err)
	}

	resp := poolDo(t, svc, http.MethodPost, "/api/plan/pool/dispatch",
		`{"id":"`+pool.ID+`","target_user":"dora","plan_date":"2026-07-16","estimate_hours":3}`, "tanaka", "manager")
	if resp["ok"] != true {
		t.Fatalf("dispatch pool task failed: %v", resp)
	}
	got, _ := resp["item"].(map[string]any)
	if stringFromAny(got["id"]) != pool.ID {
		t.Fatalf("item id=%v want same id %s (in-place, no copy)", got["id"], pool.ID)
	}
	if stringFromAny(got["owner"]) != "dora" {
		t.Fatalf("owner=%v want dora", got["owner"])
	}
	if stringFromAny(got["plan_status"]) != "approved" {
		t.Fatalf("plan_status=%v want approved", got["plan_status"])
	}
	if stringFromAny(got["source"]) != "assigned" {
		t.Fatalf("source=%v want assigned", got["source"])
	}
	if stringFromAny(got["pool_origin"]) != pool.ID {
		t.Fatalf("pool_origin=%v want %s", got["pool_origin"], pool.ID)
	}
	if stringFromAny(resp["removed_id"]) != "" {
		t.Fatalf("removed_id=%v want empty (in-place)", resp["removed_id"])
	}
	after, err := svc.tasks.List(ctx, TaskFilter{Limit: 1000})
	if err != nil {
		t.Fatalf("list after: %v", err)
	}
	if len(after) != len(before) {
		t.Fatalf("task count changed %d→%d, in-place transform must not create a copy", len(before), len(after))
	}

	items, err := svc.planItemsForUserWeek(ctx, "dora", "2026-07-16")
	if err != nil {
		t.Fatalf("planItemsForUserWeek: %v", err)
	}
	seen := false
	for _, it := range items {
		if it.ID == pool.ID {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("dispatched pool task not in dora's week plan")
	}
	rec, _, _ := svc.tasks.Get(ctx, pool.ID)
	if numFromAny(rec.Metadata["estimate_hours"]) != 3 {
		t.Fatalf("estimate_hours=%v want 3 (入参优先)", rec.Metadata["estimate_hours"])
	}
	if stringFromAny(rec.Metadata["inserted_by"]) != "tanaka" {
		t.Fatalf("inserted_by=%v want tanaka", rec.Metadata["inserted_by"])
	}
}

func TestPlanPoolClaimPoolTaskInPlace(t *testing.T) {
	svc := newPoolTestService(t)
	pool := createPoolTask(t, svc, "tanaka", "池任务C")
	resp := poolDo(t, svc, http.MethodPost, "/api/plan/pool/claim", `{"id":"`+pool.ID+`"}`, "dora", "member")
	if resp["ok"] != true {
		t.Fatalf("claim pool task failed: %v", resp)
	}
	got, _ := resp["item"].(map[string]any)
	if stringFromAny(got["id"]) != pool.ID || stringFromAny(got["owner"]) != "dora" {
		t.Fatalf("in-place claim got id=%v owner=%v", got["id"], got["owner"])
	}
	if stringFromAny(resp["removed_id"]) != "" {
		t.Fatalf("removed_id=%v want empty", resp["removed_id"])
	}

	resp = poolDo(t, svc, http.MethodPost, "/api/plan/pool/claim", `{"id":"`+pool.ID+`"}`, "kimura", "member")
	if stringFromAny(resp["error"]) == "" {
		t.Fatalf("claiming already-claimed pool task should fail: %v", resp)
	}
}

func TestPlanItemCreateDepartment(t *testing.T) {
	svc := newPoolTestService(t)

	resp := poolDo(t, svc, http.MethodPost, "/api/plan/items",
		`{"title":"社员条目","week_of":"2026-W29","deliverable_expected":"待补全","department":"营业部"}`, "kimura", "member")
	if resp["ok"] != true {
		t.Fatalf("member create failed: %v", resp)
	}
	got, _ := resp["item"].(map[string]any)
	if stringFromAny(got["department"]) != "AI部门" {
		t.Fatalf("member department=%v want AI部门 (入参必须被忽略)", got["department"])
	}

	resp = poolDo(t, svc, http.MethodPost, "/api/plan/items",
		`{"title":"部长指定条目","week_of":"2026-W29","deliverable_expected":"待补全","department":" 营业部 "}`, "tanaka", "manager")
	if resp["ok"] != true {
		t.Fatalf("manager create failed: %v", resp)
	}
	got, _ = resp["item"].(map[string]any)
	if stringFromAny(got["department"]) != "营业部" {
		t.Fatalf("manager department=%v want 营业部", got["department"])
	}

	resp = poolDo(t, svc, http.MethodPost, "/api/plan/items",
		`{"title":"部长默认条目","week_of":"2026-W29","deliverable_expected":"待补全"}`, "tanaka", "manager")
	if resp["ok"] != true {
		t.Fatalf("manager default create failed: %v", resp)
	}
	got, _ = resp["item"].(map[string]any)
	if stringFromAny(got["department"]) != "AI部门" {
		t.Fatalf("manager default department=%v want AI部门", got["department"])
	}
}

func TestPlanPoolDeptFieldScoping(t *testing.T) {
	svc := newPoolTestService(t)
	ctx := context.Background()

	if _, err := svc.tasks.Create(ctx, TaskRecord{
		Title: "挂营业部的条目", Status: "open", Priority: "normal", Creator: "tanaka", Assignee: "kimura",
		Metadata: map[string]any{
			"source": "self", "assignees": []any{"kimura"}, "plan_kind": "routine",
			"plan_status": "draft", "deliverable_expected": "待补全", "department": "营业部",
		},
	}); err != nil {
		t.Fatalf("create dept item: %v", err)
	}

	poolCreatePlanItem(t, svc, "kimura", "AI老条目", "draft")

	resp := poolDo(t, svc, http.MethodGet, "/api/plan/pool", "", "dora", "member")
	titles := poolItemTitles(t, resp)
	if titles["挂营业部的条目"] {
		t.Fatalf("member must NOT see item with department=other dept; got %v", titles)
	}
	if !titles["AI老条目"] {
		t.Fatalf("member should see legacy item (no department, owner same dept); got %v", titles)
	}
	if deps := anyStrings(resp["departments"]); len(deps) != 1 || deps[0] != "AI部门" {
		t.Fatalf("member departments=%v want [AI部门]", resp["departments"])
	}

	resp = poolDo(t, svc, http.MethodGet, "/api/plan/pool", "", "carol", "member")
	titles = poolItemTitles(t, resp)
	if !titles["挂营业部的条目"] {
		t.Fatalf("member should see item tagged with own department; got %v", titles)
	}
	if titles["AI老条目"] {
		t.Fatalf("member must NOT see other-dept legacy item; got %v", titles)
	}

	resp = poolDo(t, svc, http.MethodGet, "/api/plan/pool", "", "tanaka", "manager")
	titles = poolItemTitles(t, resp)
	if !titles["挂营业部的条目"] || !titles["AI老条目"] {
		t.Fatalf("manager should see all items; got %v", titles)
	}
	deps := anyStrings(resp["departments"])
	if len(deps) != 2 || deps[0] != "AI部门" || deps[1] != "营业部" {
		t.Fatalf("manager departments=%v want [AI部门 营业部] (去重排序)", resp["departments"])
	}
}

func TestPoolTakeInheritsDepartment(t *testing.T) {
	svc := newPoolTestService(t)
	ctx := context.Background()

	rec, err := svc.tasks.Create(ctx, TaskRecord{
		Title: "带部门的待分派条目", Status: "open", Priority: "normal", Creator: "carol", Assignee: "carol",
		Metadata: map[string]any{
			"source": "self", "assignees": []any{"carol"}, "plan_kind": "routine",
			"week_of": "2026-W29", "plan_status": "draft", "deliverable_expected": "待补全",
			"department": "营业部",
		},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	resp := poolDo(t, svc, http.MethodPost, "/api/plan/pool/dispatch",
		`{"id":"`+rec.ID+`","target_user":"dora"}`, "tanaka", "manager")
	if resp["ok"] != true {
		t.Fatalf("dispatch failed: %v", resp)
	}
	got, _ := resp["item"].(map[string]any)
	if stringFromAny(got["department"]) != "营业部" {
		t.Fatalf("moved item department=%v want 营业部 (继承原条目现值)", got["department"])
	}

	old := poolCreatePlanItem(t, svc, "kimura", "无部门老条目", "draft")
	resp = poolDo(t, svc, http.MethodPost, "/api/plan/pool/claim", `{"id":"`+old.ID+`"}`, "dora", "member")
	if resp["ok"] != true {
		t.Fatalf("claim failed: %v", resp)
	}
	got, _ = resp["item"].(map[string]any)
	if stringFromAny(got["department"]) != "AI部门" {
		t.Fatalf("claimed item department=%v want AI部门 (目标人部门)", got["department"])
	}

	pool := createPoolTask(t, svc, "tanaka", "池任务D")
	resp = poolDo(t, svc, http.MethodPost, "/api/plan/pool/dispatch",
		`{"id":"`+pool.ID+`","target_user":"carol"}`, "tanaka", "manager")
	if resp["ok"] != true {
		t.Fatalf("dispatch pool task failed: %v", resp)
	}
	got, _ = resp["item"].(map[string]any)
	if stringFromAny(got["department"]) != "营业部" {
		t.Fatalf("adopted pool task department=%v want 营业部 (目标人部门)", got["department"])
	}
}

func TestTasksPoolAvailableDeptField(t *testing.T) {
	svc := newPoolTestService(t)
	ctx := context.Background()

	if _, err := svc.tasks.Create(ctx, TaskRecord{
		Title: "挂营业部的池任务", Status: "open", Priority: "normal", Creator: "kimura",
		Metadata: map[string]any{"pool_status": "available", "department": "营业部"},
	}); err != nil {
		t.Fatalf("create pool task: %v", err)
	}

	titlesOf := func(resp map[string]any) map[string]bool {
		tasks, _ := resp["tasks"].([]any)
		titles := map[string]bool{}
		for _, raw := range tasks {
			m, _ := raw.(map[string]any)
			titles[stringFromAny(m["message"])] = true
		}
		return titles
	}

	resp := poolDo(t, svc, http.MethodGet, "/api/tasks?pool=available", "", "dora", "member")
	if titles := titlesOf(resp); titles["挂营业部的池任务"] {
		t.Fatalf("member must NOT see pool task tagged other dept; got %v", titles)
	}
	resp = poolDo(t, svc, http.MethodGet, "/api/tasks?pool=available", "", "carol", "member")
	if titles := titlesOf(resp); !titles["挂营业部的池任务"] {
		t.Fatalf("member should see pool task tagged own dept (creator 不同部门也可见); got %v", titles)
	}
}

func TestPoolRelevantItemPoolOrigin(t *testing.T) {
	rec := TaskRecord{
		ID: "t1", Title: "无来源行条目", Status: "open",
		Metadata: map[string]any{"plan_kind": "initiative", "plan_status": "approved", "pool_origin": "t1"},
	}
	if !poolRelevantItem(rec) {
		t.Fatalf("approved item with pool_origin should be pool-relevant")
	}

	rec.Metadata = map[string]any{"plan_kind": "initiative", "plan_status": "approved"}
	if poolRelevantItem(rec) {
		t.Fatalf("approved item without pool_origin/source line must NOT be pool-relevant")
	}
}
