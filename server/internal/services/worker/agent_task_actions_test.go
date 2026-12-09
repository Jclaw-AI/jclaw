package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
	"github.com/google/uuid"
)

func TestAgentTaskCommandRejectsUnspecifiedAndUnknownFields(t *testing.T) {
	for _, tc := range []struct{ action, body string }{
		{"edit", `{"title":"new","expected_version":"bad","idempotency_key":"x"}`},
		{"edit", `{"status":"done","expected_version":"2026-10-01T10:00:00+09:00","idempotency_key":"x"}`},
		{"edit", `{"expected_version":"2026-10-01T10:00:00+09:00","idempotency_key":"x"}`},
		{"edit", `{"due_at":"tomorrow","expected_version":"2026-10-01T10:00:00+09:00","idempotency_key":"x"}`},
		{"comment", `{"body":" ","idempotency_key":"x"}`},
		{"comment", `{"body":"hello","actor":"someone","idempotency_key":"x"}`},
		{"delete", `{"expected_version":"bad","idempotency_key":"x"}`},
		{"delete", `{"expected_version":"2026-10-01T10:00:00+09:00","idempotency_key":"x","hard":true}`},
	} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		if _, err := decodeTaskAgentCommand(httptest.NewRecorder(), r, "task", tc.action); err == nil {
			t.Errorf("accepted invalid body %s", tc.body)
		}
	}
}

func TestAgentTaskCommentsApplyLiveObjectScope(t *testing.T) {
	s := newTaskStatsACLTestService(t)
	for _, tc := range []struct {
		actor, id string
		status    int
	}{
		{"alice", "task-a-owned", 200}, {"alice", "task-b", 404}, {"manager-a", "task-b", 404}, {"boss", "task-b", 200}, {"boss", "task-external", 404},
	} {
		res := requestTaskStats(t, s, "/api/tasks/"+tc.id+"/agent-comments", tc.actor, "boss")
		if res.Code != tc.status {
			t.Errorf("%+v: %d %s", tc, res.Code, res.Body.String())
		}
	}
}

func TestTaskAgentActionsPostgresAtomicReplayAndComments(t *testing.T) {
	dsn := os.Getenv("JCLAW_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.Config{Driver: "pgx", URL: dsn, MaxOpenConns: 8, MaxIdleConns: 4, PingTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	items, err := migrations.List()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = migrations.Apply(ctx, db, items); err != nil {
		t.Fatal(err)
	}
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	outsider := "agent_task_outside_" + suffix
	actor, other, taskID := "agent_task_a_"+suffix, "agent_task_b_"+suffix, "agent-task-"+suffix
	for _, u := range []string{actor, other, outsider} {
		if _, err = db.ExecContext(ctx, `INSERT INTO users(username,display_name,status,source) VALUES ($1,$1,'active','integration-test')`, u); err != nil {
			t.Fatal(err)
		}
		if _, err = db.ExecContext(ctx, `INSERT INTO user_roles(user_id,role_id) SELECT u.id,r.id FROM users u CROSS JOIN roles r WHERE u.username=$1 AND r.key='member'`, u); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		db.ExecContext(ctx, `DELETE FROM notifications WHERE actor=ANY($1::text[])`, []string{actor, other, outsider})
		db.ExecContext(ctx, `DELETE FROM worker_task_action_receipts WHERE actor_username=ANY($1::text[])`, []string{actor, other, outsider})
		db.ExecContext(ctx, `DELETE FROM task_effect_jobs WHERE task_id=$1`, taskID)
		db.ExecContext(ctx, `DELETE FROM tasks WHERE legacy_id=$1`, taskID)
		db.ExecContext(ctx, `DELETE FROM users WHERE username=ANY($1::text[])`, []string{actor, other, outsider})
	})
	store := newGenerationTaskStore(NewSQLTaskStore(db))
	s := &Service{db: db, tasks: store, taskComments: NewSQLTaskCommentStore(db), feed: NewSQLNotificationFeedStore(db), config: Config{SessionSecret: "test-secret"}}
	if _, err = store.Create(ctx, TaskRecord{ID: taskID, Title: "original", Status: "open", Creator: other, Assignee: actor, Metadata: map[string]any{"assignees": []any{actor}}}); err != nil {
		t.Fatal(err)
	}
	task, _, err := store.Get(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	invoke := func(user, action, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/tasks/"+taskID+"/agent-"+action, strings.NewReader(body))
		addWorkerWebSession(t, r, user, "")
		res := httptest.NewRecorder()
		s.Routes().ServeHTTP(res, r)
		return res
	}
	raw, _ := json.Marshal(map[string]any{"title": "edited once", "description": "", "due_at": "2099-12-31T17:00:00+09:00", "estimated_hours": 2, "expected_version": task.UpdatedAt.Format(time.RFC3339Nano), "idempotency_key": "edit-1"})
	var results [2]*httptest.ResponseRecorder
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func(i int) { defer wg.Done(); results[i] = invoke(actor, "edit", string(raw)) }(i)
	}
	wg.Wait()
	dedupes := 0
	for _, r := range results {
		if r.Code != 200 {
			t.Fatalf("edit: %d %s", r.Code, r.Body.String())
		}
		if strings.Contains(r.Body.String(), `"deduped":true`) {
			dedupes++
		}
	}
	if dedupes != 1 {
		t.Fatalf("concurrent replay count=%d", dedupes)
	}
	task, _, _ = store.Get(ctx, taskID)
	if task.Title != "edited once" || task.DueAt == "" || task.Description != "" || taskIsPlan(taskRecordAsLegacy(task)) || isPlanItem(task) || numFromAny(task.Metadata["estimated_hours"]) != 2 {
		t.Fatalf("task=%+v", task)
	}
	if _, _, err = store.Update(ctx, taskID, map[string]any{"title": "later manual edit"}); err != nil {
		t.Fatal(err)
	}
	replay := invoke(actor, "edit", string(raw))
	if replay.Code != 200 || !strings.Contains(replay.Body.String(), "edited once") || strings.Contains(replay.Body.String(), "later manual edit") {
		t.Fatalf("frozen receipt=%s", replay.Body.String())
	}
	if r := invoke(outsider, "edit", string(raw)); r.Code != 404 {
		t.Fatalf("outside task edit=%d %s", r.Code, r.Body.String())
	}
	if r := invoke(outsider, "comment", `{"body":"unrelated","idempotency_key":"outside"}`); r.Code != 404 {
		t.Fatalf("outside task comment=%d %s", r.Code, r.Body.String())
	}
	changed := strings.Replace(string(raw), "edited once", "different payload", 1)
	if r := invoke(actor, "edit", changed); r.Code != 409 {
		t.Fatalf("key reuse=%d %s", r.Code, r.Body.String())
	}
	stale := strings.Replace(string(raw), "edit-1", "edit-stale", 1)
	if r := invoke(actor, "edit", stale); r.Code != 409 {
		t.Fatalf("stale version=%d %s", r.Code, r.Body.String())
	}
	for _, key := range []string{"comment-1", "comment-2"} {
		body := `{"body":"已补充客户资料","idempotency_key":"` + key + `"}`
		for i := 0; i < 2; i++ {
			if r := invoke(actor, "comment", body); r.Code != 200 {
				t.Fatalf("comment=%d %s", r.Code, r.Body.String())
			}
		}
	}

	if r := invoke(other, "comment", `{"body":"已补充客户资料","idempotency_key":"comment-1"}`); r.Code != 200 {
		t.Fatalf("actor scoped comment=%d %s", r.Code, r.Body.String())
	}
	var comments, receipts, effects int
	db.QueryRowContext(ctx, `SELECT count(*) FROM task_comments tc JOIN tasks t ON t.id=tc.task_id WHERE t.legacy_id=$1`, taskID).Scan(&comments)
	db.QueryRowContext(ctx, `SELECT count(*) FROM worker_task_action_receipts WHERE task_id=$1`, taskID).Scan(&receipts)
	db.QueryRowContext(ctx, `SELECT count(*) FROM task_effect_jobs WHERE task_id=$1`, taskID).Scan(&effects)
	if comments != 3 || receipts != 4 || effects != 4 {
		t.Fatalf("comments=%d receipts=%d effects=%d", comments, receipts, effects)
	}

	current, _, err := store.Get(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	failureBody, _ := json.Marshal(map[string]any{"title": "must roll back", "expected_version": current.UpdatedAt.Format(time.RFC3339Nano), "idempotency_key": "rollback"})
	failureRequest := httptest.NewRequest("POST", "/", strings.NewReader(string(failureBody)))
	command, err := decodeTaskAgentCommand(httptest.NewRecorder(), failureRequest, taskID, "edit")
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(actor + "\x00" + command.Hash))
	effectHash := hex.EncodeToString(digest[:])
	effectID := "task-agent:" + effectHash
	if _, err = db.ExecContext(ctx, `INSERT INTO task_effect_jobs(id,task_id,event_type,payload) VALUES ($1,$2,$3,'{}')`, effectID, taskID, "TASK_AGENT_ACTION:"+effectHash); err != nil {
		t.Fatal(err)
	}
	failed := invoke(actor, "edit", string(failureBody))
	if failed.Code != 503 {
		t.Fatalf("fault injection status=%d %s", failed.Code, failed.Body.String())
	}
	current, _, err = store.Get(ctx, taskID)
	if err != nil || current.Title != "later manual edit" {
		t.Fatalf("mutation survived rollback: %+v %v", current, err)
	}
	var rollbackReceipts int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM worker_task_action_receipts WHERE actor_username=$1 AND idempotency_key='rollback'`, actor).Scan(&rollbackReceipts); err != nil || rollbackReceipts != 0 {
		t.Fatalf("rollback receipts=%d %v", rollbackReceipts, err)
	}
	if _, err = db.ExecContext(ctx, `DELETE FROM task_effect_jobs WHERE id=$1`, effectID); err != nil {
		t.Fatal(err)
	}

	rows, err := db.QueryContext(ctx, `SELECT id FROM task_effect_jobs WHERE task_id=$1`, taskID)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		for i := 0; i < 2; i++ {
			state, err := s.processTaskAssignedEffectJob(ctx, id)
			if err != nil || state != "done" {
				t.Fatalf("effect %s=%s %v", id, state, err)
			}
		}
	}
	var notifications int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM notifications WHERE ref_id=$1`, taskID).Scan(&notifications); err != nil {
		t.Fatal(err)
	}
	if notifications != 4 {
		t.Fatalf("notifications=%d", notifications)
	}
	response := requestTaskStats(t, s, "/api/tasks/"+taskID+"/agent-comments?limit=1", actor, "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"next_cursor":1`) {
		t.Fatalf("comments page=%s", response.Body.String())
	}

	current, _, _ = store.Get(ctx, taskID)
	clearRaw, _ := json.Marshal(map[string]any{"clear_due_at": true, "expected_version": current.UpdatedAt.Format(time.RFC3339Nano), "idempotency_key": "clear-deadline"})
	if res := invoke(outsider, "edit", string(clearRaw)); res.Code != 404 {
		t.Fatalf("outside clear: %d", res.Code)
	}
	for i := 0; i < 2; i++ {
		if res := invoke(actor, "edit", string(clearRaw)); res.Code != 200 {
			t.Fatalf("clear: %d %s", res.Code, res.Body.String())
		}
	}
	cleared, _, err := store.Get(ctx, taskID)
	if err != nil || cleared.DueAt != "" || cleared.Title != current.Title || cleared.Assignee != current.Assignee {
		t.Fatalf("deadline clear: %+v %v", cleared, err)
	}
	var clearedNull bool
	if err = db.QueryRowContext(ctx, `SELECT due_at IS NULL FROM tasks WHERE legacy_id=$1`, taskID).Scan(&clearedNull); err != nil || !clearedNull {
		t.Fatalf("deadline column not NULL: %v %v", clearedNull, err)
	}
	var clearEffects int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM task_effect_jobs WHERE task_id=$1 AND payload->>'due_changed'='true' AND payload->'task'->>'due_at' IS NULL`, taskID).Scan(&clearEffects); err != nil || clearEffects != 1 {
		t.Fatalf("clear outbox count=%d %v", clearEffects, err)
	}

	if _, _, err = store.Update(ctx, taskID, map[string]any{"due_at": "2099-12-31T17:00:00+09:00"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = store.Update(ctx, taskID, map[string]any{"due_at": nil}); err != nil {
		t.Fatal(err)
	}
	cleared, _, err = store.Get(ctx, taskID)
	if err != nil || cleared.DueAt != "" {
		t.Fatalf("native clear: %+v %v", cleared, err)
	}

	if _, _, err = store.Update(ctx, taskID, map[string]any{"estimate_hours": 1}); err != nil {
		t.Fatal(err)
	}
	current, _, _ = store.Get(ctx, taskID)
	legacyPlanBody, _ := json.Marshal(map[string]any{"expected_version": current.UpdatedAt.Format(time.RFC3339Nano), "idempotency_key": "legacy-plan-delete"})
	if r := invoke(actor, "delete", string(legacyPlanBody)); r.Code != 409 {
		t.Fatalf("legacy plan deletion=%d %s", r.Code, r.Body.String())
	}
	if _, _, err = store.Update(ctx, taskID, map[string]any{"estimate_hours": 0}); err != nil {
		t.Fatal(err)
	}
	current, _, err = store.Get(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	deleteRaw, _ := json.Marshal(map[string]any{"expected_version": current.UpdatedAt.Format(time.RFC3339Nano), "idempotency_key": "delete-1"})
	if r := invoke(outsider, "delete", string(deleteRaw)); r.Code != 404 {
		t.Fatalf("outside delete=%d %s", r.Code, r.Body.String())
	}
	staleDelete := strings.Replace(string(deleteRaw), current.UpdatedAt.Format(time.RFC3339Nano), "2000-01-01T00:00:00Z", 1)
	if r := invoke(actor, "delete", staleDelete); r.Code != 409 {
		t.Fatalf("stale delete=%d %s", r.Code, r.Body.String())
	}
	deleteRequest := httptest.NewRequest("POST", "/", strings.NewReader(string(deleteRaw)))
	deleteCommand, err := decodeTaskAgentCommand(httptest.NewRecorder(), deleteRequest, taskID, "delete")
	if err != nil {
		t.Fatal(err)
	}
	deleteDigest := sha256.Sum256([]byte(actor + "\x00" + deleteCommand.Hash))
	deleteHash := hex.EncodeToString(deleteDigest[:])
	deleteEffect := "task-agent:" + deleteHash
	if _, err = db.ExecContext(ctx, `INSERT INTO task_effect_jobs(id,task_id,event_type,payload) VALUES ($1,$2,$3,'{}')`, deleteEffect, taskID, "TASK_AGENT_ACTION:"+deleteHash); err != nil {
		t.Fatal(err)
	}
	if r := invoke(actor, "delete", string(deleteRaw)); r.Code != 503 {
		t.Fatalf("delete rollback=%d %s", r.Code, r.Body.String())
	}
	rolledBack, _, err := store.Get(ctx, taskID)
	if err != nil || rolledBack.Status == "cancelled" || stringFromAny(rolledBack.Metadata["deleted_at"]) != "" {
		t.Fatalf("delete survived rollback: %+v %v", rolledBack, err)
	}
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM worker_task_action_receipts WHERE actor_username=$1 AND idempotency_key='delete-1'`, actor).Scan(&rollbackReceipts); err != nil || rollbackReceipts != 0 {
		t.Fatalf("delete rollback receipt=%d %v", rollbackReceipts, err)
	}
	if _, err = db.ExecContext(ctx, `DELETE FROM task_effect_jobs WHERE id=$1`, deleteEffect); err != nil {
		t.Fatal(err)
	}
	for i := range results {
		wg.Add(1)
		go func(i int) { defer wg.Done(); results[i] = invoke(actor, "delete", string(deleteRaw)) }(i)
	}
	wg.Wait()
	dedupes = 0
	for _, r := range results {
		if r.Code != 200 {
			t.Fatalf("delete=%d %s", r.Code, r.Body.String())
		}
		if strings.Contains(r.Body.String(), `"deduped":true`) {
			dedupes++
		}
	}
	if dedupes != 1 {
		t.Fatalf("delete replay=%d", dedupes)
	}
	current, _, err = store.Get(ctx, taskID)
	if err != nil || current.Status != "cancelled" || stringFromAny(current.Metadata["deleted_mode"]) != "soft" || stringFromAny(current.Metadata["deleted_by"]) != actor || stringFromAny(current.Metadata["deleted_at"]) == "" || boolFromAny(current.Metadata["hard_deleted"]) {
		t.Fatalf("deleted task=%+v err=%v", current, err)
	}
	if r := invoke(actor, "delete", staleDelete); r.Code != 409 {
		t.Fatalf("changed delete replay=%d %s", r.Code, r.Body.String())
	}
	if r := invoke(actor, "delete", strings.Replace(string(deleteRaw), "delete-1", "delete-2", 1)); r.Code != 404 {
		t.Fatalf("new action on deleted task=%d %s", r.Code, r.Body.String())
	}
	if r := invoke(actor, "comment", `{"body":"after delete","idempotency_key":"after-delete"}`); r.Code != 404 {
		t.Fatalf("comment after delete=%d", r.Code)
	}
	if r := invoke(outsider, "delete", string(deleteRaw)); r.Code != 404 {
		t.Fatalf("outside replay=%d", r.Code)
	}

	if _, _, err = store.Update(ctx, taskID, map[string]any{"assignee": other, "assignees": []string{other}}); err != nil {
		t.Fatal(err)
	}
	if r := invoke(actor, "delete", string(deleteRaw)); r.Code != 404 {
		t.Fatalf("revoked actor replay=%d %s", r.Code, r.Body.String())
	}
}

func TestAgentTaskDeleteCommandRequiresCurrentVersion(t *testing.T) {
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"expected_version":"2026-10-01T10:00:00+09:00","idempotency_key":"delete-1"}`))
	cmd, err := decodeTaskAgentCommand(httptest.NewRecorder(), r, "task", "delete")
	if err != nil || cmd.Key != "delete-1" || cmd.Hash == "" {
		t.Fatalf("delete command=%+v err=%v", cmd, err)
	}
}

func TestTaskStorePostgresUpdatePreservesConcurrentDeletion(t *testing.T) {
	dsn := os.Getenv("JCLAW_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires initialized disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := database.Open(ctx, database.Config{Driver: "pgx", URL: dsn, MaxOpenConns: 4, MaxIdleConns: 4, PingTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id := "agent-delete-race-" + uuid.NewString()
	store := NewSQLTaskStore(db)
	if _, err = store.Create(ctx, TaskRecord{ID: id, Title: "before", Status: "open"}); err != nil {
		t.Fatal(err)
	}
	defer db.ExecContext(context.Background(), `DELETE FROM tasks WHERE legacy_id=$1`, id)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, _, err = store.GetForUpdateTx(ctx, tx, id); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, _, err := store.Update(ctx, id, map[string]any{"title": "native edit"}); done <- err }()
	blocked := false
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		var n int
		if err = db.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND wait_event_type='Lock' AND query ILIKE '%tasks%'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			blocked = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !blocked {
		t.Fatal("native update did not reach the contested row")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE tasks SET status='cancelled', metadata=metadata||'{"deleted_at":"2026-10-01T10:00:00+09:00","deleted_mode":"soft"}'::jsonb WHERE legacy_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	task, _, err := store.Get(ctx, id)
	if err != nil || task.Title != "native edit" || task.Status != "cancelled" || stringFromAny(task.Metadata["deleted_at"]) == "" {
		t.Fatalf("concurrent deletion lost: %+v %v", task, err)
	}
}

func TestAgentTaskEditClearDeadlineIsExplicitAndExclusive(t *testing.T) {
	for _, tc := range []struct {
		change string
		valid  bool
	}{
		{`"clear_due_at":true`, true},
		{`"clear_due_at":false`, false},
		{`"clear_due_at":true,"due_at":"2099-12-31T17:00:00+09:00"`, false},
		{`"clear_due_at":false,"title":"核对合同"`, true},
	} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(`{`+tc.change+`,"expected_version":"2026-10-01T10:00:00+09:00","idempotency_key":"clear-deadline"}`))
		_, err := decodeTaskAgentCommand(httptest.NewRecorder(), r, "task", "edit")
		if (err == nil) != tc.valid {
			t.Fatalf("%s: %v", tc.change, err)
		}
	}
}
