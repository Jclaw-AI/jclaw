package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func taskStatsFixture() []map[string]any {
	stamp := "2026-09-03T10:00:00Z"
	return []map[string]any{
		{
			"id": "proj-a", "status": "open", "is_project": true, "created_at": stamp, "last_update_at": stamp,
			"assignees": []any{"alice"},
		},
		{
			"id": "proj-b", "status": "open", "is_parent": true, "created_at": stamp, "last_update_at": stamp,
			"assignees": []any{"bob"},
		},
		{
			"id": "child-a1", "status": "done", "parent_id": "proj-a", "created_at": stamp,
			"completed_at": stamp, "assignees": []any{"alice"}, "postpone_count": 2,
		},
		{
			"id": "child-a2", "status": "open", "parent_id": "proj-a", "created_at": stamp,
			"last_update_at": stamp, "assignees": []any{"alice"}, "postpone_count": 3,
		},
		{

			"id": "child-b1", "status": "done", "root_id": "proj-b", "created_at": stamp,
			"completed_at": stamp, "assignees": []any{"bob"},
		},
		{

			"id": "loose", "status": "open", "created_at": stamp, "last_update_at": stamp,
			"assignees": []any{"bob"}, "postpone_count": 1,
		},
		{

			"id": "stuck", "status": "open", "created_at": stamp, "last_update_at": stamp,
			"assignees": []any{"bob"}, "progress_state": "blocked",
		},
		{

			"id": "stuck-but-done", "status": "done", "created_at": stamp, "completed_at": stamp,
			"assignees": []any{"bob"}, "progress_state": "blocked",
		},
	}
}

func TestAggregateTaskMapsSumsPostponePerPerson(t *testing.T) {
	got := aggregateTaskMaps(taskStatsFixture(), taskStatsFilter{
		Page: taskPageFilter{IncludeParents: true},
		Now:  time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC),
	})
	postpone := map[string]int{}
	for _, person := range got.People {
		postpone[person.Username] = person.Postpone
	}
	if postpone["alice"] != 5 {
		t.Fatalf("alice postpone = %d, want 5（%#v）", postpone["alice"], got.People)
	}
	if postpone["bob"] != 1 {
		t.Fatalf("bob postpone = %d, want 1（%#v）", postpone["bob"], got.People)
	}
}

func TestAggregateTaskMapsCountsBlockedOnlyWhileActive(t *testing.T) {
	got := aggregateTaskMaps(taskStatsFixture(), taskStatsFilter{
		Page: taskPageFilter{IncludeParents: true},
		Now:  time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC),
	})
	if got.Blocked != 1 {
		t.Fatalf("总 blocked = %d, want 1（stuck-but-done 已完成不算）", got.Blocked)
	}
	blocked := map[string]int{}
	for _, person := range got.People {
		blocked[person.Username] = person.Blocked
	}
	if blocked["bob"] != 1 {
		t.Fatalf("bob blocked = %d, want 1（%#v）", blocked["bob"], got.People)
	}
	if blocked["alice"] != 0 {
		t.Fatalf("alice blocked = %d, want 0", blocked["alice"])
	}
}

func TestAggregateTaskMapsGroupsByProjectOnlyWhenAsked(t *testing.T) {
	base := taskStatsFilter{
		Page: taskPageFilter{IncludeParents: true},
		Now:  time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC),
	}
	if got := aggregateTaskMaps(taskStatsFixture(), base); len(got.Projects) != 0 {
		t.Fatalf("未请求分组却算了 projects：%#v", got.Projects)
	}

	base.GroupByProject = true
	got := aggregateTaskMaps(taskStatsFixture(), base)
	byID := map[string]taskProjectStats{}
	for _, project := range got.Projects {
		byID[project.ProjectID] = project
	}
	if len(byID) != 2 {
		t.Fatalf("projects = %#v，want 只有 proj-a / proj-b（散任务不进）", got.Projects)
	}
	if p := byID["proj-a"]; p.Total != 2 || p.Done != 1 {
		t.Fatalf("proj-a = %#v，want total=2 done=1", p)
	}
	if p := byID["proj-b"]; p.Total != 1 || p.Done != 1 {
		t.Fatalf("proj-b = %#v，want total=1 done=1（走 root_id 回落）", p)
	}
}

func TestTaskPageOnlyParentsFilter(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/tasks/page?only_parents=1", nil)
	filter := taskPageFilterFromRequest(req)
	if !filter.OnlyParents {
		t.Fatal("only_parents 没解析出来")
	}
	if !filter.IncludeParents {
		t.Fatal("only_parents 应隐含 include_parents，否则结果必然为空")
	}

	stamp := time.Date(2026, 9, 3, 10, 0, 0, 0, time.UTC)
	records := []TaskRecord{
		{ID: "proj-a", Status: "open", UpdatedAt: stamp, Metadata: map[string]any{"is_project": true}},
		{ID: "proj-b", Status: "open", UpdatedAt: stamp, Metadata: map[string]any{"is_parent": true}},

		{ID: "bare-parent", Status: "open", UpdatedAt: stamp},
		{ID: "child-of-bare", Status: "open", UpdatedAt: stamp, Metadata: map[string]any{"parent_id": "bare-parent"}},

		{ID: "root-only-parent", Status: "open", UpdatedAt: stamp},
		{ID: "child-by-root", Status: "open", UpdatedAt: stamp, Metadata: map[string]any{"root_id": "root-only-parent"}},

		{ID: "ghost-parent", Status: "open", UpdatedAt: stamp},
		{ID: "deleted-child", Status: "open", UpdatedAt: stamp, Metadata: map[string]any{"parent_id": "ghost-parent", "deleted_at": stamp.Format(time.RFC3339)}},
	}
	store := seedFileTaskStore(t, records)

	page, err := store.ListPage(context.Background(), filter)
	if err != nil {
		t.Fatalf("ListPage: %v", err)
	}
	got := map[string]bool{}
	for _, record := range page.Records {
		got[record.ID] = true
	}
	for _, want := range []string{"proj-a", "proj-b", "bare-parent", "root-only-parent"} {
		if !got[want] {
			t.Fatalf("only_parents 漏掉父任务 %s：%v", want, got)
		}
	}
	for _, unwanted := range []string{"child-of-bare", "child-by-root", "deleted-child", "ghost-parent"} {
		if got[unwanted] {
			t.Fatalf("only_parents 放行了不该出现的 %s：%v", unwanted, got)
		}
	}

	plain := taskPageFilterFromRequest(httptest.NewRequest(http.MethodGet, "/api/tasks/page", nil))
	if plain.OnlyParents || plain.IncludeParents {
		t.Fatalf("默认值被改了：%#v", plain)
	}
	plainPage, err := store.ListPage(context.Background(), plain)
	if err != nil {
		t.Fatalf("ListPage(default): %v", err)
	}
	plainGot := map[string]bool{}
	for _, record := range plainPage.Records {
		plainGot[record.ID] = true
	}
	if plainGot["proj-a"] || plainGot["proj-b"] {
		t.Fatalf("默认分页不该出带标记的项目/父任务：%v", plainGot)
	}
	if !plainGot["child-of-bare"] {
		t.Fatalf("默认分页把子任务弄丢了：%v", plainGot)
	}
}

func TestTaskPageParentIDsFilter(t *testing.T) {
	stamp := time.Date(2026, 9, 3, 10, 0, 0, 0, time.UTC)
	records := []TaskRecord{
		{ID: "child-a1", Status: "open", UpdatedAt: stamp, Metadata: map[string]any{"parent_id": "proj-a"}},
		{ID: "child-a2", Status: "open", UpdatedAt: stamp, Metadata: map[string]any{"root_id": "proj-a"}},
		{ID: "child-b1", Status: "open", UpdatedAt: stamp, Metadata: map[string]any{"parent_id": "proj-b"}},
		{ID: "child-c1", Status: "open", UpdatedAt: stamp, Metadata: map[string]any{"parent_id": "proj-c"}},
		{ID: "loose", Status: "open", UpdatedAt: stamp},
	}
	store := seedFileTaskStore(t, records)

	filter := taskPageFilterFromRequest(httptest.NewRequest(http.MethodGet, "/api/tasks/page?parent_ids=proj-a,proj-b", nil))
	if len(filter.ParentIDs) != 2 {
		t.Fatalf("parent_ids 解析 = %#v", filter.ParentIDs)
	}
	page, err := store.ListPage(context.Background(), filter)
	if err != nil {
		t.Fatalf("ListPage: %v", err)
	}
	got := map[string]bool{}
	for _, record := range page.Records {
		got[record.ID] = true
	}
	if !got["child-a1"] || !got["child-a2"] || !got["child-b1"] {
		t.Fatalf("parent_ids 漏掉子任务（child-a2 走 root_id 回落）：%v", got)
	}
	if got["child-c1"] || got["loose"] {
		t.Fatalf("parent_ids 放行了别的父任务或散任务：%v", got)
	}

	plain, err := store.ListPage(context.Background(), taskPageFilterFromRequest(httptest.NewRequest(http.MethodGet, "/api/tasks/page", nil)))
	if err != nil {
		t.Fatalf("ListPage(default): %v", err)
	}
	if len(plain.Records) != len(records) {
		t.Fatalf("不传 parent_ids 时返回 %d 条，want %d", len(plain.Records), len(records))
	}
}

func TestNormalizedTaskParentIDsDedupesAndCaps(t *testing.T) {
	if got := normalizedTaskParentIDs(" a , b ,, a , c "); len(got) != 3 || got[0] != "a" || got[2] != "c" {
		t.Fatalf("去重/去空白失败：%#v", got)
	}
	many := make([]string, maxTaskParentIDs+50)
	for i := range many {
		many[i] = fmt.Sprintf("p%03d", i)
	}
	if got := normalizedTaskParentIDs(strings.Join(many, ",")); len(got) != maxTaskParentIDs {
		t.Fatalf("上限没生效：%d，want %d", len(got), maxTaskParentIDs)
	}
}

func seedFileTaskStore(t *testing.T, records []TaskRecord) *FileTaskStore {
	t.Helper()
	store := NewFileTaskStore(filepath.Join(t.TempDir(), "tasks.json"))
	for _, record := range records {
		if _, err := store.Create(context.Background(), record); err != nil {
			t.Fatalf("seed %s: %v", record.ID, err)
		}
	}
	return store
}

func TestTaskStatsGroupsByProjectQueryParsing(t *testing.T) {
	for _, value := range []string{"project", "PROJECT", "person,project", " project "} {
		if !taskStatsGroupsByProject(value) {
			t.Fatalf("group_by=%q 应识别为按项目分组", value)
		}
	}
	for _, value := range []string{"", "person", "projects_x"} {
		if taskStatsGroupsByProject(value) {
			t.Fatalf("group_by=%q 不该识别为按项目分组", value)
		}
	}
}

func TestTaskStatsResponseOmitsProjectsUnlessGrouped(t *testing.T) {
	result := aggregateTaskMaps(taskStatsFixture(), taskStatsFilter{
		Page:           taskPageFilter{IncludeParents: true},
		Now:            time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC),
		GroupByProject: true,
	})
	attention := attentionCounts{}

	plain := encodeTaskStatsPayload(t, taskStatsPayload(result, attention, false, false))
	if _, exists := plain["projects"]; exists {
		t.Fatalf("未请求分组却返回了 projects：%v", plain["projects"])
	}
	people, ok := plain["people"].([]any)
	if !ok || len(people) == 0 {
		t.Fatalf("people 缺失：%v", plain["people"])
	}
	first, _ := people[0].(map[string]any)
	if _, exists := first["postpone"]; !exists {
		t.Fatalf("people[] 缺 postpone 字段：%v", first)
	}

	grouped := encodeTaskStatsPayload(t, taskStatsPayload(result, attention, true, false))
	projects, ok := grouped["projects"].([]any)
	if !ok || len(projects) != 2 {
		t.Fatalf("group_by=project 的 projects = %v", grouped["projects"])
	}

	empty := encodeTaskStatsPayload(t, taskStatsPayload(taskStatsResult{}, attention, true, false))
	if list, ok := empty["projects"].([]any); !ok || len(list) != 0 {
		t.Fatalf("空结果的 projects = %v，want []", empty["projects"])
	}
}

func TestAggregateTaskMapsCountsUnassigned(t *testing.T) {
	tasks := append(taskStatsFixture(), map[string]any{

		"id": "orphan", "status": "open", "created_at": "2026-09-03T10:00:00Z", "last_update_at": "2026-09-03T10:00:00Z",
	})
	got := aggregateTaskMaps(tasks, taskStatsFilter{
		Page: taskPageFilter{IncludeParents: true},
		Now:  time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC),
	})
	if got.Unassigned != 1 {
		t.Fatalf("unassigned = %d, want 1", got.Unassigned)
	}
	for _, person := range got.People {
		if person.Username == "" || person.Username == "__unassigned__" {
			t.Fatalf("无主任务不该在 people[] 里伪造一个人：%#v", person)
		}
	}
}

func TestAggregateTaskMapsSplitsUnassignedByStatus(t *testing.T) {
	stamp := "2026-09-03T10:00:00Z"
	tasks := []map[string]any{
		{"id": "orphan-open", "status": "open", "created_at": stamp, "last_update_at": stamp},
		{"id": "orphan-done", "status": "done", "created_at": stamp, "completed_at": stamp},

		{"id": "orphan-cancelled", "status": "cancelled", "created_at": stamp, "last_update_at": stamp},
		{"id": "assigned-open", "status": "open", "created_at": stamp, "last_update_at": stamp, "assignees": []any{"alice"}},
	}
	got := aggregateTaskMaps(tasks, taskStatsFilter{
		Page: taskPageFilter{IncludeParents: true},
		Now:  time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC),
	})
	if got.Unassigned != 3 {
		t.Fatalf("unassigned = %d, want 3", got.Unassigned)
	}
	if got.UnassignedOpen != 1 {
		t.Fatalf("unassigned_open = %d, want 1", got.UnassignedOpen)
	}
	if got.UnassignedDone != 1 {
		t.Fatalf("unassigned_done = %d, want 1", got.UnassignedDone)
	}

	if got.UnassignedOpen+got.UnassignedDone == got.Unassigned {
		t.Fatalf("这批 fixture 里有 cancelled，open+done 不该等于 total：%#v", got)
	}
}

func TestTaskStatsPayloadKeepsUnassignedSplitTogether(t *testing.T) {
	result := taskStatsResult{Unassigned: 5, UnassignedOpen: 3, UnassignedDone: 1}
	attention := attentionCounts{}

	visible := encodeTaskStatsPayload(t, taskStatsPayload(result, attention, false, true))
	for _, key := range []string{"unassigned", "unassigned_open", "unassigned_done"} {
		if _, exists := visible[key]; !exists {
			t.Fatalf("可见范围内缺 %s：%v", key, visible)
		}
	}
	if intFromAny(visible["unassigned_open"], -1) != 3 || intFromAny(visible["unassigned_done"], -1) != 1 {
		t.Fatalf("拆分值不对：%v", visible)
	}

	hidden := encodeTaskStatsPayload(t, taskStatsPayload(result, attention, false, false))
	for _, key := range []string{"unassigned", "unassigned_open", "unassigned_done"} {
		if _, exists := hidden[key]; exists {
			t.Fatalf("无权时不该出现 %s（更不能是 0）：%v", key, hidden[key])
		}
	}
}

func TestTaskStatsPayloadHidesUnassignedOutsideOrgScope(t *testing.T) {
	result := taskStatsResult{Total: 9, Unassigned: 3}
	attention := attentionCounts{}

	member := encodeTaskStatsPayload(t, taskStatsPayload(result, attention, false, false))
	if _, exists := member["unassigned"]; exists {
		t.Fatalf("成员视角不该出现 unassigned 键（更不能是 0）：%v", member["unassigned"])
	}

	boss := encodeTaskStatsPayload(t, taskStatsPayload(result, attention, false, true))
	if got := intFromAny(boss["unassigned"], -1); got != 3 {
		t.Fatalf("全公司/本部门视角 unassigned = %v，want 3", boss["unassigned"])
	}

	zero := encodeTaskStatsPayload(t, taskStatsPayload(taskStatsResult{}, attention, false, true))
	if got, exists := zero["unassigned"]; !exists || intFromAny(got, -1) != 0 {
		t.Fatalf("可见但为零时应出 unassigned=0，得到 %v（exists=%v）", got, exists)
	}
}

func TestTaskStatsVisibilityScopeControlsUnassigned(t *testing.T) {
	cases := []struct {
		scope taskStatsScope
		want  bool
	}{
		{taskStatsScopeOrganization, true},
		{taskStatsScopeDepartment, true},
		{taskStatsScopeSelf, false},
	}
	for _, tc := range cases {
		visibility := newTaskStatsVisibility([]string{"alice"}, tc.scope)
		if got := visibility.maySeeUnassigned(); got != tc.want {
			t.Fatalf("scope=%s maySeeUnassigned=%v, want %v", tc.scope, got, tc.want)
		}
	}
}

func encodeTaskStatsPayload(t *testing.T, payload map[string]any) map[string]any {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	return decoded
}
