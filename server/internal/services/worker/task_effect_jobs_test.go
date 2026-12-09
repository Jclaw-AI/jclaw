package worker

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestEnqueueTaskAssignedEffectTxUsesTaskTransaction(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectBegin()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	task := TaskRecord{ID: "task-1", Title: "确认客户", Status: "open", Assignee: "alice", Creator: "manager"}
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO task_effect_jobs")).
		WithArgs("task:task-1:task_assigned", "task-1", taskAssignedEffectType, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	svc := &Service{}
	jobID, err := svc.enqueueTaskAssignedEffectTx(context.Background(), tx, task)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if jobID != "task:task-1:task_assigned" {
		t.Fatalf("job id=%q", jobID)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestEnqueuePlanInsertedEffectUsesTaskTransaction(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectBegin()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	task := TaskRecord{ID: "task-plan-1", Title: "确认客户", Status: "open", Assignee: "alice", Creator: "manager"}
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO task_effect_jobs")).
		WithArgs("task:task-plan-1:plan_inserted", "task-plan-1", taskPlanInsertedEffectType, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	svc := &Service{}
	jobID, err := svc.enqueueTaskPlanInsertedEffectTx(context.Background(), tx, task)
	if err != nil {
		t.Fatal(err)
	}
	if jobID != "task:task-plan-1:plan_inserted" {
		t.Fatalf("job id=%q", jobID)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestEnqueueTaskCompletedEffectUsesDurableJob(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	task := TaskRecord{ID: "task-1", Title: "确认客户", Status: "done", Assignee: "alice", Creator: "manager"}
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO task_effect_jobs")).
		WithArgs("task:task-1:task_completed", "task-1", taskCompletedEffectType, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	svc := &Service{db: db}
	if err := svc.enqueueTaskCompletedEffect(context.Background(), task, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestProcessTaskCompletedEffectPersistsCreatorNotification(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	task := TaskRecord{ID: "task-1", Title: "确认客户", Status: "done", Assignee: "alice", Creator: "manager"}
	payload := mustJSON(map[string]any{"task": task, "actor": "alice"})
	mock.ExpectQuery("WITH candidate AS").WithArgs("task:task-1:task_completed").
		WillReturnRows(sqlmock.NewRows([]string{"id", "task_id", "event_type", "payload", "attempts"}).
			AddRow("task:task-1:task_completed", "task-1", taskCompletedEffectType, payload, 1))
	mock.ExpectExec("INSERT INTO notifications").
		WithArgs("manager", feedTaskCompleted, feedTitleKey(feedTaskCompleted), "", "task", "task-1", "alice", sqlmock.AnyArg(), "task_completed:task-1:manager").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("UPDATE task_effect_jobs").
		WithArgs("task:task-1:task_completed", 1).
		WillReturnResult(sqlmock.NewResult(0, 1))
	svc := &Service{db: db, feed: NewSQLNotificationFeedStore(db)}
	state, err := svc.processTaskAssignedEffectJob(context.Background(), "task:task-1:task_completed")
	if err != nil || state != "done" {
		t.Fatalf("state=%q err=%v", state, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestProcessTaskAssignedEffectJobPersistsDedupedFeed(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	task := TaskRecord{ID: "task-1", Title: "确认客户", Status: "open", Assignee: "alice", Creator: "manager"}
	payload := mustJSON(map[string]any{"task": task})
	mock.ExpectQuery("WITH candidate AS").WithArgs("task:task-1:task_assigned").
		WillReturnRows(sqlmock.NewRows([]string{"id", "task_id", "event_type", "payload", "attempts"}).
			AddRow("task:task-1:task_assigned", "task-1", taskAssignedEffectType, payload, 1))
	mock.ExpectExec("INSERT INTO notifications").
		WithArgs("alice", feedTaskAssigned, feedTitleKey(feedTaskAssigned), "", "task", "task-1", "manager", sqlmock.AnyArg(), "task_assigned:task-1:alice").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("UPDATE task_effect_jobs").
		WithArgs("task:task-1:task_assigned", 1).
		WillReturnResult(sqlmock.NewResult(0, 1))
	svc := &Service{db: db, feed: NewSQLNotificationFeedStore(db)}
	state, err := svc.processTaskAssignedEffectJob(context.Background(), "task:task-1:task_assigned")
	if err != nil || state != "done" {
		t.Fatalf("state=%q err=%v", state, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestProcessPlanInsertedEffectPersistsDedupedPlanFeed(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	task := TaskRecord{ID: "task-plan-2", Title: "准备合同", Status: "open", Assignee: "alice", Creator: "manager", Metadata: map[string]any{"assignees": []any{"alice"}, "plan_kind": "routine", "plan_status": "approved"}}
	payload := mustJSON(map[string]any{"task": task})
	mock.ExpectQuery("WITH candidate AS").WithArgs("task:task-plan-2:plan_inserted").
		WillReturnRows(sqlmock.NewRows([]string{"id", "task_id", "event_type", "payload", "attempts"}).
			AddRow("task:task-plan-2:plan_inserted", "task-plan-2", taskPlanInsertedEffectType, payload, 1))
	mock.ExpectExec("INSERT INTO notifications").
		WithArgs("alice", feedPlanInserted, feedTitleKey(feedPlanInserted), "", "task", "task-plan-2", "manager", sqlmock.AnyArg(), "plan_inserted:task-plan-2:alice").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("UPDATE task_effect_jobs").
		WithArgs("task:task-plan-2:plan_inserted", 1).
		WillReturnResult(sqlmock.NewResult(0, 1))
	svc := &Service{db: db, feed: NewSQLNotificationFeedStore(db)}
	state, err := svc.processTaskAssignedEffectJob(context.Background(), "task:task-plan-2:plan_inserted")
	if err != nil || state != "done" {
		t.Fatalf("state=%q err=%v", state, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestProcessTaskAssignedEffectJobRetriesFeedFailure(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	task := TaskRecord{ID: "task-2", Title: "准备合同", Status: "open", Assignee: "alice", Creator: "manager"}
	payload := mustJSON(map[string]any{"task": task})
	mock.ExpectQuery("WITH candidate AS").WithArgs("task:task-2:task_assigned").
		WillReturnRows(sqlmock.NewRows([]string{"id", "task_id", "event_type", "payload", "attempts"}).
			AddRow("task:task-2:task_assigned", "task-2", taskAssignedEffectType, payload, 1))
	mock.ExpectExec("INSERT INTO notifications").WillReturnError(errors.New("database unavailable"))
	mock.ExpectExec("UPDATE task_effect_jobs").
		WithArgs("task:task-2:task_assigned", "pending", sqlmock.AnyArg(), "database unavailable", 1).
		WillReturnResult(sqlmock.NewResult(0, 1))
	svc := &Service{db: db, feed: NewSQLNotificationFeedStore(db)}
	state, err := svc.processTaskAssignedEffectJob(context.Background(), "task:task-2:task_assigned")
	if err == nil || state != "pending" {
		t.Fatalf("state=%q err=%v", state, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestTaskEffectRetryAndFencing(t *testing.T) {
	if got := taskEffectRetryDelay(1); got != 15*time.Second {
		t.Fatalf("first retry=%s", got)
	}
	if got := taskEffectRetryDelay(20); got != 8*time.Minute {
		t.Fatalf("capped retry=%s", got)
	}
	if taskEffectFailureState(11) != "pending" || taskEffectFailureState(12) != "failed" {
		t.Fatal("dead-letter threshold changed")
	}
	if !taskEffectClaimOwns("processing", 2, 2) || taskEffectClaimOwns("processing", 2, 1) || taskEffectClaimOwns("done", 2, 2) {
		t.Fatal("lease fencing ownership is invalid")
	}
}

func TestDrainTaskEffectJobsStopsWhenNoJobIsDue(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery("WITH candidate AS").WithArgs("").WillReturnRows(
		sqlmock.NewRows([]string{"id", "task_id", "event_type", "payload", "attempts"}),
	)
	if err := (&Service{db: db}).drainTaskEffectJobs(context.Background(), 20); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestExecuteTaskEffectRejectsPayloadForAnotherTask(t *testing.T) {
	svc := &Service{feed: &SQLNotificationFeedStore{}}
	err := svc.executeTaskEffectJob(context.Background(), taskEffectJob{
		ID: "task:task-1:task_assigned", TaskID: "task-1", EventType: taskAssignedEffectType,
		Payload: map[string]any{"task": TaskRecord{ID: "task-2", Assignee: "alice"}},
	})
	if err == nil || err.Error() != "task effect payload mismatch" {
		t.Fatalf("error=%v", err)
	}
}
