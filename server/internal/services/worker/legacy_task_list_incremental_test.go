package worker

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

var incrBase = time.Date(2026, 10, 26, 1, 0, 0, 0, time.UTC)

type incrTask struct {
	id, status, creator string
	assignees           []string
	updated             time.Time
	meta                map[string]any
}

func newIncrService(t *testing.T, tasks []incrTask, comments []map[string]any) *Service {
	t.Helper()
	dir := t.TempDir()
	db := map[string]TaskRecord{}
	for i, tk := range tasks {
		meta := map[string]any{"assignees": tk.assignees}
		for k, v := range tk.meta {
			meta[k] = v
		}
		assignee := ""
		if len(tk.assignees) > 0 {
			assignee = tk.assignees[0]
		}
		db[tk.id] = TaskRecord{ID: tk.id, Title: "任务 " + tk.id, Status: tk.status, Priority: "normal", Creator: tk.creator, Assignee: assignee,
			CreatedAt: incrBase.Add(time.Duration(i) * time.Second), UpdatedAt: tk.updated, Metadata: meta}
	}
	body, _ := json.Marshal(db)
	taskFile := filepath.Join(dir, "tasks.json")
	if err := os.WriteFile(taskFile, body, 0o600); err != nil {
		t.Fatal(err)
	}
	commentFile := filepath.Join(dir, "task-comments.jsonl")
	var lines []string
	for _, c := range comments {
		b, _ := json.Marshal(c)
		lines = append(lines, string(b))
	}
	if err := os.WriteFile(commentFile, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &Service{config: Config{SessionSecret: "test-secret", TaskCommentsFile: commentFile, HarnessDir: dir}, tasks: NewFileTaskStore(taskFile)}
}

func withTaskSyncNow(t *testing.T, now time.Time) {
	t.Helper()
	prev := taskSyncNow
	taskSyncNow = func() time.Time { return now }
	t.Cleanup(func() { taskSyncNow = prev })
}

func incrGet(t *testing.T, svc *Service, user, roles, target string) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, target, nil)
	addWorkerWebSession(t, r, user, roles)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, r)
	out := map[string]any{}
	_ = json.Unmarshal(res.Body.Bytes(), &out)
	return res.Code, out
}

func incrIDs(payload map[string]any, key, field string) []string {
	out := []string{}
	for _, item := range anySlice(payload[key]) {
		if field == "" {
			out = append(out, stringFromAny(item))
			continue
		}
		out = append(out, stringFromAny(item.(map[string]any)[field]))
	}
	return out
}

func TestTasksIncrementalOnlyChangedAndBoundaries(t *testing.T) {
	at := func(sec int) time.Time { return incrBase.Add(time.Duration(sec) * time.Second) }
	svc := newIncrService(t, []incrTask{
		{id: "t-old", status: "open", creator: "boss", assignees: []string{"alice"}, updated: at(0)},
		{id: "t-edge", status: "open", creator: "boss", assignees: []string{"alice"}, updated: at(100)},
		{id: "t-mid", status: "open", creator: "boss", assignees: []string{"alice"}, updated: at(150)},
		{id: "t-late", status: "open", creator: "boss", assignees: []string{"alice"}, updated: at(400)},
	}, nil)

	withTaskSyncNow(t, at(430))
	since := url.QueryEscape(at(100).Format(time.RFC3339))
	code, first := incrGet(t, svc, "boss", "admin", "/api/tasks?limit=500&updated_since="+since)
	if code != http.StatusOK || first["incremental"] != true {
		t.Fatalf("first round: %d %v", code, first)
	}
	if got := incrIDs(first, "tasks", "id"); strings.Join(got, ",") != "t-edge,t-mid" {
		t.Fatalf("第一轮应只有 since(含)到 window_end(不含)之间变化的任务, got %v", got)
	}
	if first["has_more"] != false || first["window_end"] != at(400).Format(time.RFC3339Nano) {
		t.Fatalf("first round meta: %v", first)
	}

	code, same := incrGet(t, svc, "boss", "admin", "/api/tasks?sync_cursor="+stringFromAny(first["next_cursor"]))
	if code != http.StatusOK || len(incrIDs(same, "tasks", "id")) != 0 || same["next_cursor"] != first["next_cursor"] {
		t.Fatalf("同一时刻重复拉应为空且游标不动: %d %v", code, same)
	}
	withTaskSyncNow(t, at(490))
	_, second := incrGet(t, svc, "boss", "admin", "/api/tasks?sync_cursor="+stringFromAny(first["next_cursor"]))
	if got := incrIDs(second, "tasks", "id"); strings.Join(got, ",") != "t-late" {
		t.Fatalf("第二轮应只有 window_end 边界上的 t-late(不漏),且不重复第一轮, got %v", got)
	}
	_, third := incrGet(t, svc, "boss", "admin", "/api/tasks?sync_cursor="+stringFromAny(second["next_cursor"]))
	if got := incrIDs(third, "tasks", "id"); len(got) != 0 {
		t.Fatalf("没有新变化时应为空, got %v", got)
	}

	item := anySlice(second["tasks"])[0].(map[string]any)
	if item["sync_updated_at"] != at(400).Format(time.RFC3339Nano) {
		t.Fatalf("sync_updated_at = %v", item["sync_updated_at"])
	}

	if code, raw := incrGet(t, svc, "boss", "admin", "/api/tasks?updated_since="+strings.Replace(at(100).In(time.FixedZone("JST", 9*3600)).Format(time.RFC3339), "+", "%20", 1)); code != http.StatusOK || len(incrIDs(raw, "tasks", "id")) != 3 {
		t.Fatalf("unescaped +09:00: %d %v", code, raw)
	}
}

func TestTasksIncrementalPaginationWithTiesNoDupNoMiss(t *testing.T) {
	same := incrBase.Add(time.Minute)
	tasks := []incrTask{}
	want := []string{}
	for i := 0; i < 7; i++ {
		id := fmt.Sprintf("tie-%02d", i)
		tasks = append(tasks, incrTask{id: id, status: "open", creator: "boss", assignees: []string{"alice"}, updated: same})
		want = append(want, id)
	}
	tasks = append(tasks, incrTask{id: "after", status: "done", creator: "boss", assignees: []string{"alice"}, updated: same.Add(time.Microsecond)})
	want = append(want, "after")
	svc := newIncrService(t, tasks, nil)
	withTaskSyncNow(t, same.Add(time.Hour))
	got := []string{}
	target := "/api/tasks?limit=3&updated_since=" + url.QueryEscape(incrBase.Format(time.RFC3339))
	for page := 0; ; page++ {
		if page > 10 {
			t.Fatal("翻页不收敛")
		}
		_, payload := incrGet(t, svc, "boss", "admin", target)
		ids := incrIDs(payload, "tasks", "id")
		if len(ids) > 3 {
			t.Fatalf("单页超过 limit: %v", ids)
		}
		got = append(got, ids...)
		target = "/api/tasks?limit=3&sync_cursor=" + stringFromAny(payload["next_cursor"])
		if payload["has_more"] != true {
			break
		}
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("并列 updated_at 翻页应不重不漏、按 (updated_at, id) 升序:\n got %v\nwant %v", got, want)
	}
}

func TestTasksIncrementalRemovedIDsAndFilters(t *testing.T) {
	at := func(sec int) time.Time { return incrBase.Add(time.Duration(sec) * time.Second) }
	svc := newIncrService(t, []incrTask{
		{id: "still-open", status: "open", creator: "boss", assignees: []string{"alice"}, updated: at(10)},
		{id: "now-done", status: "done", creator: "boss", assignees: []string{"alice"}, updated: at(20)},
		{id: "now-cancelled", status: "cancelled", creator: "boss", assignees: []string{"alice"}, updated: at(25)},
		{id: "soft-deleted", status: "cancelled", creator: "boss", assignees: []string{"alice"}, updated: at(30), meta: map[string]any{"deleted_at": at(30).Format(time.RFC3339), "deleted_by": "boss"}},
		{id: "draft-plan", status: "open", creator: "alice", assignees: []string{"alice"}, updated: at(40), meta: map[string]any{"plan_kind": "work", "plan_status": "draft"}},
		{id: "unchanged", status: "open", creator: "boss", assignees: []string{"alice"}, updated: at(-100)},
	}, nil)
	withTaskSyncNow(t, at(1000))
	since := url.QueryEscape(at(0).Format(time.RFC3339))
	_, open := incrGet(t, svc, "boss", "admin", "/api/tasks?status=open&updated_since="+since)
	if got := incrIDs(open, "tasks", "id"); strings.Join(got, ",") != "still-open" {
		t.Fatalf("status=open 增量: %v", got)
	}
	if got := incrIDs(open, "removed_ids", ""); strings.Join(got, ",") != "now-done,now-cancelled,soft-deleted,draft-plan" {
		t.Fatalf("status=open 的 removed_ids 应是窗口内变化但已不属于本查询的任务: %v", got)
	}
	_, done := incrGet(t, svc, "boss", "admin", "/api/tasks?status=done&updated_since="+since)
	if got := incrIDs(done, "tasks", "id"); strings.Join(got, ",") != "now-done" {
		t.Fatalf("status=done 增量(完成会被看到): %v", got)
	}
	_, cancelled := incrGet(t, svc, "boss", "admin", "/api/tasks?status=cancelled&updated_since="+since)
	if got := incrIDs(cancelled, "tasks", "id"); strings.Join(got, ",") != "now-cancelled" {
		t.Fatalf("status=cancelled 增量(取消会被看到,软删不算): %v", got)
	}

	for _, status := range []string{"", "open", "done", "cancelled"} {
		_, full := incrGet(t, svc, "boss", "admin", "/api/tasks?limit=500&status="+status)
		_, incr := incrGet(t, svc, "boss", "admin", "/api/tasks?limit=500&status="+status+"&updated_since="+url.QueryEscape(at(-1000).Format(time.RFC3339)))
		a, b := incrIDs(full, "tasks", "id"), incrIDs(incr, "tasks", "id")
		sort.Strings(a)
		sort.Strings(b)
		if strings.Join(a, ",") != strings.Join(b, ",") {
			t.Fatalf("status=%q 从零增量 != 全量:\nfull %v\nincr %v", status, a, b)
		}
	}

	for _, target := range []string{"/api/tasks?updated_since=yesterday", "/api/tasks?sync_cursor=garbage", "/api/tasks?updated_since=" + since + "&sync_cursor=v1.x", "/api/tasks?updated_since=" + since + "&pool=mine"} {
		if code, _ := incrGet(t, svc, "boss", "admin", target); code != http.StatusBadRequest {
			t.Errorf("%s 应 400, got %d", target, code)
		}
	}
}

func TestTasksLegacyResponseUnchangedWithoutSyncParams(t *testing.T) {
	svc := newIncrService(t, []incrTask{
		{id: "a", status: "open", creator: "boss", assignees: []string{"alice"}, updated: incrBase},
		{id: "b", status: "done", creator: "boss", assignees: []string{"alice"}, updated: incrBase},
	}, nil)
	get := func(target string) (int, string, http.Header) {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		addWorkerWebSession(t, r, "alice", "member")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		return res.Code, res.Body.String(), res.Header()
	}
	for _, status := range []string{"open", "done", "cancelled"} {
		code, base, header := get("/api/tasks?limit=500&status=" + status)
		if code != http.StatusOK || strings.Contains(base, "incremental") || strings.Contains(base, "next_cursor") || header.Get("Deprecation") != "true" {
			t.Fatalf("老行为: %d %s", code, base)
		}
		_, empty, _ := get("/api/tasks?limit=500&status=" + status + "&updated_since=&sync_cursor=")
		if empty != base {
			t.Fatalf("空的新参数应等同没带:\n%s\n%s", base, empty)
		}
	}
}

func TestTaskCommentsBatchMatchesSingleEndpoint(t *testing.T) {
	at := func(sec int) string { return incrBase.Add(time.Duration(sec) * time.Second).Format(time.RFC3339) }
	svc := newIncrService(t, []incrTask{
		{id: "mine", status: "open", creator: "boss", assignees: []string{"alice"}, updated: incrBase},
		{id: "others", status: "open", creator: "boss", assignees: []string{"bob"}, updated: incrBase},
		{id: "quiet", status: "open", creator: "boss", assignees: []string{"alice"}, updated: incrBase},
	}, []map[string]any{
		{"id": "c1", "task_id": "mine", "body": "一", "author_username": "boss", "created_at": at(10), "updated_at": at(10)},
		{"id": "c2", "task_id": "others", "body": "二", "author_username": "boss", "created_at": at(20), "updated_at": at(20)},
		{"id": "c3", "task_id": "mine", "body": "三", "author_username": "alice", "created_at": at(30), "updated_at": at(30)},
		{"id": "c4", "task_id": "others", "body": "四", "author_username": "bob", "created_at": at(400), "updated_at": at(400)},
	})
	withTaskSyncNow(t, incrBase.Add(430*time.Second))
	ids := []string{"mine", "others", "quiet", "missing"}
	for _, viewer := range []struct{ user, roles string }{{"alice", "member"}, {"bob", "member"}, {"boss", "admin"}} {
		want := map[string][]string{}
		wantSkipped := map[string]string{}
		for _, id := range ids {
			_, single := incrGet(t, svc, viewer.user, viewer.roles, "/api/tasks/"+id+"/comments")
			if errText := stringFromAny(single["error"]); errText != "" {
				wantSkipped[id] = errText
				continue
			}
			want[id] = incrIDs(single, "comments", "id")
		}
		code, batch := incrGet(t, svc, viewer.user, viewer.roles, "/api/tasks/comments?task_ids="+strings.Join(ids, ","))
		if code != http.StatusOK {
			t.Fatalf("%s batch: %d %v", viewer.user, code, batch)
		}
		got := map[string][]string{}
		for _, id := range ids {
			if _, skipped := wantSkipped[id]; !skipped {
				got[id] = []string{}
			}
		}
		for _, c := range anySlice(batch["comments"]) {
			m := c.(map[string]any)
			got[stringFromAny(m["task_id"])] = append(got[stringFromAny(m["task_id"])], stringFromAny(m["id"]))
		}
		gotSkipped := map[string]string{}
		for _, s := range anySlice(batch["skipped"]) {
			m := s.(map[string]any)
			gotSkipped[stringFromAny(m["task_id"])] = stringFromAny(m["error"])
		}
		if fmt.Sprint(got) != fmt.Sprint(want) || fmt.Sprint(gotSkipped) != fmt.Sprint(wantSkipped) {
			t.Fatalf("%s: 批量与单任务接口不一致\n got %v skipped %v\nwant %v skipped %v", viewer.user, got, gotSkipped, want, wantSkipped)
		}

		_, incr := incrGet(t, svc, viewer.user, viewer.roles, "/api/tasks/comments?updated_since="+url.QueryEscape(at(15)))
		wantIncr := []string{}
		for _, c := range []struct{ id, task string }{{"c2", "others"}, {"c3", "mine"}} {
			if _, skipped := wantSkipped[c.task]; !skipped {
				wantIncr = append(wantIncr, c.id)
			}
		}
		if got := incrIDs(incr, "comments", "id"); strings.Join(got, ",") != strings.Join(wantIncr, ",") {
			t.Fatalf("%s 评论增量: got %v want %v", viewer.user, got, wantIncr)
		}
	}

	_, first := incrGet(t, svc, "boss", "admin", "/api/tasks/comments?updated_since="+url.QueryEscape(at(15)))
	withTaskSyncNow(t, incrBase.Add(500*time.Second))
	_, second := incrGet(t, svc, "boss", "admin", "/api/tasks/comments?sync_cursor="+stringFromAny(first["next_cursor"]))
	if got := incrIDs(second, "comments", "id"); strings.Join(got, ",") != "c4" {
		t.Fatalf("评论第二轮: %v", got)
	}

	if code, _ := incrGet(t, svc, "boss", "admin", "/api/tasks/comments"); code != http.StatusBadRequest {
		t.Errorf("无参数应 400, got %d", code)
	}
	many := make([]string, taskCommentBatchMaxTasks+1)
	for i := range many {
		many[i] = fmt.Sprintf("t%d", i)
	}
	if code, _ := incrGet(t, svc, "boss", "admin", "/api/tasks/comments?task_ids="+strings.Join(many, ",")); code != http.StatusBadRequest {
		t.Errorf("超过上限应 400, got %d", code)
	}

	_, none := incrGet(t, svc, "alice", "member", "/api/tasks/comments?task_ids=others&updated_since="+url.QueryEscape(at(0)))
	if got := incrIDs(none, "comments", "id"); len(got) != 0 {
		t.Fatalf("越权:alice 点名别人的任务拿到了评论 %v", got)
	}
}
