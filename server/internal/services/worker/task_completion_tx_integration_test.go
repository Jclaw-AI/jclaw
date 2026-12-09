package worker

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestTaskCompletionTransactionSerializesConcurrentAttempts(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if databaseURL == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the task-completion transaction test")
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	suffix := strings.ReplaceAll(fmt.Sprintf("%d", time.Now().UnixNano()), "-", "")
	taskID := "completion-atomic-" + suffix
	username := "completion-user-" + suffix
	var userID string
	if err := db.QueryRowContext(ctx, `
INSERT INTO users(username,display_name,status,source)
VALUES($1,$1,'active','integration-test') RETURNING id::text`, username).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO tasks(legacy_id,title,status,priority,assignee_user_id,creator_user_id,metadata)
VALUES($1,'atomic completion','open','normal',$2::uuid,$2::uuid,$3::jsonb)`, taskID, userID, mustJSON(map[string]any{"assignees": []string{username}})); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM notification_push_intents WHERE topic_key=$1`, "task:"+taskID)
		_, _ = db.Exec(`DELETE FROM tasks WHERE legacy_id=$1`, taskID)
		_, _ = db.Exec(`DELETE FROM users WHERE username=$1`, username)
	})
	if _, err := db.ExecContext(ctx, `
INSERT INTO reminders(task_id,user_id,title,status,scheduled_at)
SELECT id,$2::uuid,'pending','scheduled',now()+interval '1 hour' FROM tasks WHERE legacy_id=$1`, taskID, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO notification_push_intents(event_id,recipient,kind,topic_key,dedupe_key,available_at)
VALUES($1,$2,'task_reminder',$3,$1,now()+interval '1 hour')`, "completion-event-"+suffix, username, "task:"+taskID); err != nil {
		t.Fatal(err)
	}

	svc := &Service{db: db, tasks: newGenerationTaskStore(NewSQLTaskStore(db))}
	request := taskCompletionRequest{TaskID: taskID, Actor: username, CompletionNote: "已经完成并核对结果"}
	results := make(chan taskCompletionResult, 2)
	errs := make(chan error, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			result, completeErr := svc.completeTaskSQL(ctx, request)
			results <- result
			errs <- completeErr
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)
	for completeErr := range errs {
		if completeErr != nil {
			t.Fatal(completeErr)
		}
	}
	completed, already := 0, 0
	for result := range results {
		if result.Already {
			already++
		} else {
			completed++
		}
	}
	if completed != 1 || already != 1 {
		t.Fatalf("completed=%d already=%d", completed, already)
	}

	var comments, effects, transitions int
	var reminderStatus, intentState, firstGeneration string
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM task_comments tc JOIN tasks t ON t.id=tc.task_id WHERE t.legacy_id=$1`, taskID).Scan(&comments); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*),max(payload->>'completion_generation') FROM task_effect_jobs WHERE task_id=$1 AND event_type=$2`, taskID, taskCompletedEffectType).Scan(&effects, &firstGeneration); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT jsonb_array_length(COALESCE(metadata->'transitions','[]'::jsonb)) FROM tasks WHERE legacy_id=$1`, taskID).Scan(&transitions); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT r.status FROM reminders r JOIN tasks t ON t.id=r.task_id WHERE t.legacy_id=$1`, taskID).Scan(&reminderStatus); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT state FROM notification_push_intents WHERE topic_key=$1`, "task:"+taskID).Scan(&intentState); err != nil {
		t.Fatal(err)
	}
	if comments != 1 || effects != 1 || transitions != 1 || reminderStatus != "cancelled" || intentState != "cancelled" {
		t.Fatalf("comments=%d effects=%d transitions=%d reminder=%s intent=%s", comments, effects, transitions, reminderStatus, intentState)
	}

	if _, err := db.ExecContext(ctx, `UPDATE tasks SET status='open',completed_at=NULL,metadata=metadata-'completion_generation' WHERE legacy_id=$1`, taskID); err != nil {
		t.Fatal(err)
	}
	second, err := svc.completeTaskSQL(ctx, request)
	if err != nil || second.Already {
		t.Fatalf("re-completion result=%#v err=%v", second, err)
	}
	var secondGeneration string
	if err := db.QueryRowContext(ctx, `SELECT payload->>'completion_generation' FROM task_effect_jobs WHERE task_id=$1 AND event_type=$2`, taskID, taskCompletedEffectType).Scan(&secondGeneration); err != nil {
		t.Fatal(err)
	}
	if firstGeneration == "" || secondGeneration == "" || firstGeneration == secondGeneration {
		t.Fatalf("completion generations first=%q second=%q", firstGeneration, secondGeneration)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM task_comments tc JOIN tasks t ON t.id=tc.task_id WHERE t.legacy_id=$1`, taskID).Scan(&comments); err != nil {
		t.Fatal(err)
	}
	if comments != 2 {
		t.Fatalf("re-completion comments=%d", comments)
	}
}
