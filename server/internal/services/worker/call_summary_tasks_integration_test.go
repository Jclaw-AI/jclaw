package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func TestCallSummaryTaskPostgresIntegration(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed call-summary task test")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.Config{
		Driver: "pgx", URL: url, MaxOpenConns: 8, MaxIdleConns: 4, PingTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	items, err := migrations.List()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Apply(ctx, db, items); err != nil {
		t.Fatal(err)
	}

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	actor := "itest_summary_actor_" + suffix
	assignee := "itest_summary_assignee_" + suffix
	outsider := "itest_summary_outsider_" + suffix
	testCohort := "call-summary-" + suffix
	var actorID, assigneeID, outsiderID string
	for username, target := range map[string]*string{actor: &actorID, assignee: &assigneeID, outsider: &outsiderID} {
		if err := db.QueryRowContext(ctx, `
INSERT INTO users (username, display_name, status, source, principal_type, metadata)
VALUES ($1, $1, 'active', 'integration-test', 'test', jsonb_build_object('test_cohort', $2::text))
RETURNING id::text`, username, testCohort).Scan(target); err != nil {
			t.Fatal(err)
		}
	}
	callID := uuid.NewString()
	if _, err := db.ExecContext(ctx, `
INSERT INTO call_sessions (id, legacy_call_id, room_name, channel_id, caller_user_id, status, metadata)
VALUES ($1::uuid, $1, 'integration-room', 'integration-channel', $2::uuid, 'ended', '{"summary_version":1}'::jsonb)`, callID, actorID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO call_participants(call_session_id,user_id,status)
VALUES ($1::uuid,$2::uuid,'invited')`, callID, outsiderID); err != nil {
		t.Fatal(err)
	}
	itemIDs := []string{uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()}
	for ordinal, itemID := range itemIDs {
		if _, err := db.ExecContext(ctx, `
INSERT INTO call_summary_items (
  id, call_session_id, summary_version, section, ordinal, content, evidence_text, active
) VALUES ($1::uuid, $2::uuid, 1, 'todo', $3, $4, $5, true)`, itemID, callID, ordinal, "纪要任务 "+itemID, "通话证据 "+itemID); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		cleanupCtx := context.Background()
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM call_summary_task_links WHERE summary_item_id = ANY($1::uuid[])`, itemIDs)
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM tasks WHERE metadata->>'source_call_session_id' = $1`, callID)
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM call_sessions WHERE id = $1::uuid`, callID)
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM users WHERE id = ANY($1::uuid[])`, []string{actorID, assigneeID, outsiderID})
	})

	svc := &Service{
		config: Config{SessionSecret: "test-secret", SummaryTasksEnabled: true},
		db:     db,
		tasks:  newGenerationTaskStore(NewSQLTaskStore(db)),
	}
	handler := svc.Routes()
	post := func(itemID, destination, target, key string) (int, map[string]any) {
		body := map[string]any{
			"summary_item_id": itemID, "destination": destination, "idempotency_key": key,
			"plan_date": "2026-07-15", "due_at": "2026-07-16T09:00:00+09:00", "estimate_hours": 2,
		}
		if target != "" {
			body["assignee"] = target
		}
		encoded, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/tasks/from-call-summary", strings.NewReader(string(encoded)))
		addWorkerWebSession(t, req, actor, "system_admin")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		var payload map[string]any
		_ = json.Unmarshal(res.Body.Bytes(), &payload)
		return res.Code, payload
	}

	start := make(chan struct{})
	codes := make([]int, 2)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			codes[index], _ = post(itemIDs[0], "assigned", assignee, uuid.NewString())
		}(i)
	}
	close(start)
	wg.Wait()
	sort.Ints(codes)
	if codes[0] != http.StatusOK || codes[1] != http.StatusCreated {
		t.Fatalf("concurrent response codes = %v", codes)
	}
	var linkCount, taskCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM call_summary_task_links WHERE summary_item_id = $1::uuid`, itemIDs[0]).Scan(&linkCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE metadata->>'source_summary_item_id' = $1`, itemIDs[0]).Scan(&taskCount); err != nil {
		t.Fatal(err)
	}
	if linkCount != 1 || taskCount != 1 {
		t.Fatalf("link count=%d task count=%d", linkCount, taskCount)
	}
	if generation, ok := taskStoreGeneration(svc.tasks); !ok || generation == 0 {
		t.Fatalf("committed task write did not invalidate snapshot cache: generation=%d supported=%v", generation, ok)
	}
	if code, payload := post(itemIDs[0], "assigned", assignee, uuid.NewString()); code != http.StatusOK || payload["deduped"] != true {
		t.Fatalf("repeat status=%d payload=%#v", code, payload)
	}

	if code, payload := post(itemIDs[1], "self", assignee, uuid.NewString()); code != http.StatusCreated {
		t.Fatalf("self status=%d payload=%#v", code, payload)
	}
	if code, payload := post(itemIDs[2], "pool", assignee, uuid.NewString()); code != http.StatusCreated {
		t.Fatalf("pool status=%d payload=%#v", code, payload)
	}
	var selfAssignee, poolAssignee, poolStatus, planDate string
	if err := db.QueryRowContext(ctx, `
SELECT COALESCE(u.username, ''), COALESCE(t.metadata->>'plan_date', '')
FROM call_summary_task_links link
JOIN tasks t ON t.legacy_id = link.task_legacy_id
LEFT JOIN users u ON u.id = t.assignee_user_id
WHERE link.summary_item_id = $1::uuid`, itemIDs[1]).Scan(&selfAssignee, &planDate); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `
SELECT COALESCE(u.username, ''), COALESCE(t.metadata->>'pool_status', '')
FROM call_summary_task_links link
JOIN tasks t ON t.legacy_id = link.task_legacy_id
LEFT JOIN users u ON u.id = t.assignee_user_id
WHERE link.summary_item_id = $1::uuid`, itemIDs[2]).Scan(&poolAssignee, &poolStatus); err != nil {
		t.Fatal(err)
	}
	if selfAssignee != actor || planDate != "2026-07-15" || poolAssignee != "" || poolStatus != "available" {
		t.Fatalf("self=%q plan=%q pool_assignee=%q pool_status=%q", selfAssignee, planDate, poolAssignee, poolStatus)
	}

	item, found, err := loadCallSummaryTaskItem(ctx, db, itemIDs[0], outsider)
	if err != nil || !found || item.ActorParticipant || callSummaryTaskAdmin(requestauth.Identity{Roles: "member"}) {
		t.Fatalf("outsider item=%#v found=%v err=%v", item, found, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE call_participants SET joined_at=now() WHERE call_session_id=$1::uuid AND user_id=$2::uuid`, callID, outsiderID); err != nil {
		t.Fatal(err)
	}
	item, found, err = loadCallSummaryTaskItem(ctx, db, itemIDs[0], outsider)
	if err != nil || !found || !item.ActorParticipant {
		t.Fatalf("joined participant item=%#v found=%v err=%v", item, found, err)
	}

	var existingTaskID string
	if err := db.QueryRowContext(ctx, `SELECT task_legacy_id FROM call_summary_task_links WHERE summary_item_id=$1::uuid`, itemIDs[0]).Scan(&existingTaskID); err != nil {
		t.Fatal(err)
	}
	const sharedKey = "same-opaque-key-for-two-users"
	if _, err := db.ExecContext(ctx, `
INSERT INTO call_summary_task_links(summary_item_id,task_legacy_id,destination,created_by_user_id,idempotency_key)
VALUES ($1::uuid,$2,'self',$3::uuid,$4)`, itemIDs[3], existingTaskID, actorID, sharedKey); err != nil {
		t.Fatalf("first actor key insert: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO call_summary_task_links(summary_item_id,task_legacy_id,destination,created_by_user_id,idempotency_key)
VALUES ($1::uuid,$2,'self',$3::uuid,$4)`, itemIDs[4], existingTaskID, outsiderID, sharedKey); err != nil {
		t.Fatalf("second actor same key insert: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO call_summary_task_links(summary_item_id,task_legacy_id,destination,created_by_user_id,idempotency_key)
VALUES ($1::uuid,$2,'self',$3::uuid,$4)`, itemIDs[5], existingTaskID, actorID, sharedKey); err == nil {
		t.Fatal("same actor reused an idempotency key across summary items")
	}
}
