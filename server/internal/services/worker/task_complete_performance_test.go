package worker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

type completionPathStore struct {
	tasks           map[string]TaskRecord
	descendants     []TaskRecord
	getCalls        int
	listCalls       int
	descendantCalls int
	updateCalls     int
}

func (s *completionPathStore) List(context.Context, TaskFilter) ([]TaskRecord, error) {
	s.listCalls++
	return nil, nil
}

func (s *completionPathStore) Get(_ context.Context, id string) (TaskRecord, bool, error) {
	s.getCalls++
	record, ok := s.tasks[id]
	return record, ok, nil
}

func (s *completionPathStore) Create(_ context.Context, task TaskRecord) (TaskRecord, error) {
	s.tasks[task.ID] = task
	return task, nil
}

func (s *completionPathStore) ClaimAvailable(context.Context, string, string) (TaskRecord, bool, error) {
	return TaskRecord{}, false, nil
}

func (s *completionPathStore) Update(_ context.Context, id string, patch map[string]any) (TaskRecord, bool, error) {
	s.updateCalls++
	record, ok := s.tasks[id]
	if !ok {
		return TaskRecord{}, false, nil
	}
	record = applyTaskPatch(record, patch)
	s.tasks[id] = record
	return record, true, nil
}

func (s *completionPathStore) MarkDone(ctx context.Context, id string) (TaskRecord, bool, error) {
	return s.Update(ctx, id, map[string]any{"status": "done"})
}

func (s *completionPathStore) ListOpenRescheduleDescendants(context.Context, string) ([]TaskRecord, error) {
	s.descendantCalls++
	return s.descendants, nil
}

type completionCommentStore struct{ appended int }

func (*completionCommentStore) List(context.Context, string) ([]map[string]any, error) {
	return nil, nil
}

func (s *completionCommentStore) Append(context.Context, map[string]any) error {
	s.appended++
	return nil
}

func TestTaskCompleteUsesTaskScopedReadsAndSingleMainUpdate(t *testing.T) {
	now := time.Now().UTC()
	store := &completionPathStore{tasks: map[string]TaskRecord{
		"task-1": {
			ID: "task-1", Title: "Prepare closing docs", Status: "open", Creator: "manager", Assignee: "alice",
			Metadata: map[string]any{"assignees": []string{"alice"}, "transitions": []any{}}, CreatedAt: now, UpdatedAt: now,
		},
		"task-1-rescheduled": {
			ID: "task-1-rescheduled", Title: "Prepare closing docs tomorrow", Status: "open", Assignee: "alice",
			Metadata: map[string]any{"assignees": []string{"alice"}, "rescheduled_from": "task-1", "reason": "replanner-rescheduled"}, CreatedAt: now, UpdatedAt: now,
		},
	}}
	store.descendants = []TaskRecord{store.tasks["task-1-rescheduled"]}
	comments := &completionCommentStore{}
	svc := &Service{config: Config{SessionSecret: "test-secret"}, tasks: store, taskComments: comments}
	req := httptest.NewRequest(http.MethodPost, "/api/tasks/task-1/complete", strings.NewReader(`{"completion_note":"资料已经核对完成"}`))
	addWorkerWebSession(t, req, "alice", "")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"ok":true`) {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	if store.listCalls != 0 || store.getCalls != 1 || store.descendantCalls != 1 {
		t.Fatalf("unexpected reads list=%d get=%d descendants=%d", store.listCalls, store.getCalls, store.descendantCalls)
	}
	if store.updateCalls != 2 {
		t.Fatalf("updates=%d want main+one descendant", store.updateCalls)
	}
	if comments.appended != 1 {
		t.Fatalf("comments=%d", comments.appended)
	}
	if transitions := anySlice(store.tasks["task-1"].Metadata["transitions"]); len(transitions) != 1 {
		t.Fatalf("completion transition was not folded into the main update: %#v", transitions)
	}
	if timing := res.Header().Get("Server-Timing"); !strings.Contains(timing, "lookup;dur=") || !strings.Contains(timing, "total;dur=") {
		t.Fatalf("Server-Timing=%q", timing)
	}
}

func TestSQLTaskStoreListsOnlyRescheduleDescendants(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	columns := []string{"legacy_id", "title", "description", "status", "priority", "assignee", "creator", "due_at", "metadata", "created_at", "updated_at", "completed_at"}
	now := time.Now().UTC()
	mock.ExpectQuery(regexp.QuoteMeta("WITH RECURSIVE descendants(id, task_id, path) AS (")).
		WithArgs("task-1").
		WillReturnRows(sqlmock.NewRows(columns).AddRow(
			"task-2", "Tomorrow", "", "open", "normal", "alice", "manager", "",
			`{"rescheduled_from":"task-1","reason":"replanner-rescheduled"}`, now, now, "",
		))
	rows, err := NewSQLTaskStore(db).ListOpenRescheduleDescendants(context.Background(), "task-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != "task-2" {
		t.Fatalf("rows=%#v", rows)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
