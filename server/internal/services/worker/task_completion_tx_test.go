package worker

import (
	"context"
	"database/sql/driver"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

type jsonContaining string

func (want jsonContaining) Match(value driver.Value) bool {
	text, ok := value.(string)
	return ok && strings.Contains(text, string(want))
}

var taskCompletionColumns = []string{
	"legacy_id", "title", "description", "status", "priority", "assignee", "creator",
	"due_at", "metadata", "created_at", "updated_at", "completed_at",
}

func taskCompletionRow(status, completedAt string) *sqlmock.Rows {
	now := time.Now().UTC()
	return sqlmock.NewRows(taskCompletionColumns).AddRow(
		"task-1", "Prepare closing docs", "", status, "normal", "alice", "manager", "",
		`{"assignees":["alice"],"transitions":[]}`, now, now, completedAt,
	)
}

func taskCompletionCustomRow(id, status, completedAt, metadata string) *sqlmock.Rows {
	now := time.Now().UTC()
	return sqlmock.NewRows(taskCompletionColumns).AddRow(
		id, "Prepare closing docs", "", status, "normal", "alice", "manager", "",
		metadata, now, now, completedAt,
	)
}

func TestTaskCompletionRollsBackTaskWhenAuditCommentFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectBegin()
	mock.ExpectQuery("FOR UPDATE OF t").WithArgs("task-1").WillReturnRows(taskCompletionRow("open", ""))
	mock.ExpectQuery("WITH RECURSIVE descendants").WithArgs("task-1").WillReturnRows(sqlmock.NewRows(taskCompletionColumns))
	mock.ExpectQuery(regexp.QuoteMeta("UPDATE tasks")).WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now().UTC()))
	mock.ExpectQuery("SELECT id::text FROM tasks").WithArgs("task-1").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("00000000-0000-0000-0000-000000000010"))
	mock.ExpectQuery("INSERT INTO users").WithArgs("alice").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("00000000-0000-0000-0000-000000000001"))
	mock.ExpectExec("INSERT INTO task_comments").WillReturnError(errors.New("comment storage unavailable"))
	mock.ExpectRollback()

	svc := &Service{db: db, tasks: NewSQLTaskStore(db)}
	_, err = svc.completeTaskSQL(context.Background(), taskCompletionRequest{
		TaskID: "task-1", Actor: "alice", CompletionNote: "已经核对并完成任务",
	})
	if err == nil || err.Error() != "comment storage unavailable" {
		t.Fatalf("err=%v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestTaskCompletionMutationContextSurvivesRequestCancellation(t *testing.T) {
	requestCtx, cancelRequest := context.WithCancel(context.Background())
	cancelRequest()
	mutationCtx, cancelMutation := taskCompletionMutationContext(requestCtx)
	defer cancelMutation()
	if err := mutationCtx.Err(); err != nil {
		t.Fatalf("mutation context inherited request cancellation: %v", err)
	}
	if _, ok := mutationCtx.Deadline(); !ok {
		t.Fatal("mutation context must remain bounded")
	}
}

func TestTaskCompletionUUIDAliasCanonicalizesRecoveryAndChildReminders(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rootCompletedAt := "2026-08-30T03:04:05Z"
	rootUUID := "10000000-0000-0000-0000-000000000001"
	mock.ExpectBegin()
	mock.ExpectQuery("FOR UPDATE OF t").WithArgs(rootUUID).WillReturnRows(taskCompletionCustomRow(
		"task-1", "done", rootCompletedAt,
		`{"assignees":["alice"],"completion_generation":"original-generation","transitions":[{"action":"complete","task":"root"}]}`,
	))
	mock.ExpectQuery("WITH RECURSIVE descendants").WithArgs("task-1").WillReturnRows(taskCompletionCustomRow(
		"child-1", "open", "",
		`{"assignees":["alice"],"rescheduled_from":"task-1","reason":"replanner-rescheduled","transitions":[{"action":"reschedule","task":"child"}]}`,
	))
	mock.ExpectQuery(regexp.QuoteMeta("UPDATE tasks")).
		WithArgs("child-1", "done", sqlmock.AnyArg(), jsonContaining(`"completed_via_task_id":"task-1"`)).
		WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now().UTC()))
	completedIDs := `["task-1","child-1"]`
	mock.ExpectExec("UPDATE notification_push_intents").WithArgs(completedIDs).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec("UPDATE task_voice_reminders").WithArgs(completedIDs).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec("UPDATE reminders").WithArgs(completedIDs).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	svc := &Service{db: db, tasks: NewSQLTaskStore(db)}
	result, err := svc.completeTaskSQL(context.Background(), taskCompletionRequest{
		TaskID: rootUUID, Actor: "alice", CompletionNote: "恢复折叠延期任务",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Already || result.CollapsedCount != 1 || result.CompletedAt != rootCompletedAt {
		t.Fatalf("result=%#v", result)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestTaskCompletionUUIDAliasUsesCanonicalIDForCommentAndOutbox(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rootUUID := "10000000-0000-0000-0000-000000000002"
	mock.ExpectBegin()
	mock.ExpectQuery("FOR UPDATE OF t").WithArgs(rootUUID).WillReturnRows(taskCompletionRow("open", ""))
	mock.ExpectQuery("WITH RECURSIVE descendants").WithArgs("task-1").WillReturnRows(sqlmock.NewRows(taskCompletionColumns))
	mock.ExpectQuery(regexp.QuoteMeta("UPDATE tasks")).
		WithArgs("task-1", "done", sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now().UTC()))
	mock.ExpectQuery("SELECT id::text FROM tasks").WithArgs("task-1").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(rootUUID))
	mock.ExpectQuery("INSERT INTO users").WithArgs("alice").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("20000000-0000-0000-0000-000000000001"))
	mock.ExpectExec("INSERT INTO task_comments").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO task_effect_jobs").
		WithArgs("task:task-1:task_completed", "task-1", taskCompletedEffectType, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	completedIDs := `["task-1"]`
	mock.ExpectExec("UPDATE notification_push_intents").WithArgs(completedIDs).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE task_voice_reminders").WithArgs(completedIDs).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE reminders").WithArgs(completedIDs).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	svc := &Service{db: db, tasks: NewSQLTaskStore(db)}
	result, err := svc.completeTaskSQL(context.Background(), taskCompletionRequest{
		TaskID: rootUUID, Actor: "alice", CompletionNote: "通过 UUID 完成任务",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Already || !result.Found || result.CompletedAt == "" {
		t.Fatalf("result=%#v", result)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestTaskCompletionDescendantPatchPreservesChildTransitions(t *testing.T) {
	rootPatch := map[string]any{
		"status":      "done",
		"transitions": []any{map[string]any{"action": "complete", "task": "root"}},
	}
	childTransitions := []any{map[string]any{"action": "reschedule", "task": "child"}}
	child := TaskRecord{ID: "child-1", Status: "open", Metadata: map[string]any{"transitions": childTransitions}}

	patched := applyTaskPatch(child, taskCompletionDescendantPatch(rootPatch, "root-1", "alice"))
	got := anySlice(patched.Metadata["transitions"])
	if len(got) != 1 || stringFromAny(mapFromAny(got[0])["task"]) != "child" {
		t.Fatalf("child transitions were overwritten: %#v", got)
	}
	if _, exists := rootPatch["transitions"]; !exists {
		t.Fatal("building descendant patch mutated the root patch")
	}
	if gotRoot := stringFromAny(patched.Metadata["completed_via_task_id"]); gotRoot != "root-1" {
		t.Fatalf("completed_via_task_id=%q", gotRoot)
	}
}

func TestTaskCompletedEffectDedupeIncludesCompletionGeneration(t *testing.T) {
	task := TaskRecord{ID: "task-1", Title: "Done", Status: "done", Creator: "manager"}
	job := taskEffectJob{
		ID: "job", TaskID: task.ID, EventType: taskCompletedEffectType,
		Payload: map[string]any{"task": task, "actor": "alice", "completion_generation": "generation-2"},
	}
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectExec("INSERT INTO notifications").
		WithArgs("manager", feedTaskCompleted, feedTitleKey(feedTaskCompleted), "", "task", "task-1", "alice", sqlmock.AnyArg(), "task_completed:task-1:generation-2:manager").
		WillReturnResult(sqlmock.NewResult(1, 1))
	svc := &Service{db: db, feed: NewSQLNotificationFeedStore(db)}
	if err := svc.executeTaskEffectJob(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
