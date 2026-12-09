package worker

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func TestConfigFromEnvCallSummaryTasksRequiresOptIn(t *testing.T) {
	t.Setenv("JCLAW_CALL_SUMMARY_TASKS_ENABLED", "")
	if ConfigFromEnv().SummaryTasksEnabled {
		t.Fatal("call summary tasks must be disabled by default")
	}
	t.Setenv("JCLAW_CALL_SUMMARY_TASKS_ENABLED", "true")
	if !ConfigFromEnv().SummaryTasksEnabled {
		t.Fatal("call summary tasks were not enabled")
	}
}

func TestTaskFromAuthoritativeBodyStoresPlanDateAndEstimate(t *testing.T) {
	task := taskFromAuthoritativeBody(map[string]any{
		"title": "发布说明", "plan_date": "2026-07-15", "estimated_hours": 2.5,
	}, "alice", "test")
	if task.Metadata["plan_date"] != "2026-07-15" || task.Metadata["estimate_hours"] != 2.5 {
		t.Fatalf("task metadata = %#v", task.Metadata)
	}
	if _, exists := task.Metadata["estimated_hours"]; exists {
		t.Fatalf("legacy alias leaked into canonical metadata: %#v", task.Metadata)
	}
}

func TestCallSummaryTaskBodyUsesStoredItemAsSource(t *testing.T) {
	item := callSummaryTaskItem{
		ID: "item-1", CallSessionID: "call-1", SummaryVersion: 3, Section: "todo",
		Content: "数据库中的纪要", Evidence: "数据库中的证据", MentionedOwner: "李四", MentionedDate: "2026-07-15",
	}
	body, err := callSummaryTaskBody(map[string]any{
		"title": "用户确认后的标题", "details": "用户补充详情", "plan_date": "2026-07-16",
		"estimate_hours": 2.0,
		"metadata":       map[string]any{"source_summary_item_id": "forged"},
	}, item, "pool", "")
	if err != nil {
		t.Fatal(err)
	}
	task := taskFromAuthoritativeBody(body, "alice", "call_summary_item")
	if task.Title != "用户确认后的标题" || task.Description != "用户补充详情" || task.Assignee != "" {
		t.Fatalf("task = %#v", task)
	}
	if task.Metadata["source_summary_item_id"] != "item-1" || task.Metadata["source_call_session_id"] != "call-1" || task.Metadata["source_section"] != "todo" {
		t.Fatalf("source metadata = %#v", task.Metadata)
	}
	if task.Metadata["pool_status"] != "available" || task.Metadata["plan_date"] != "2026-07-16" || task.Metadata["estimate_hours"] != 2.0 {
		t.Fatalf("task metadata = %#v", task.Metadata)
	}
}

func TestCallSummaryTaskAssigneeModes(t *testing.T) {
	assigned, err := callSummaryTaskAssignee("assigned", map[string]any{"assignee": " Bob "}, "alice")
	if err != nil || assigned != "bob" {
		t.Fatalf("assigned = %q err=%v", assigned, err)
	}
	self, err := callSummaryTaskAssignee("self", map[string]any{"assignee": "bob"}, "Alice")
	if err != nil || self != "alice" {
		t.Fatalf("self = %q err=%v", self, err)
	}
	pool, err := callSummaryTaskAssignee("pool", map[string]any{"assignee": "bob"}, "alice")
	if err != nil || pool != "" {
		t.Fatalf("pool = %q err=%v", pool, err)
	}
	if _, err := callSummaryTaskAssignee("assigned", map[string]any{}, "alice"); err == nil {
		t.Fatal("assigned mode accepted an empty assignee")
	}
}

func TestCallActionTaskRoutesForceDestination(t *testing.T) {
	body := map[string]any{"destination": "pool", "assignee": "mallory"}
	if got := callSummaryTaskDestination(body, "self"); got != "self" {
		t.Fatalf("self route destination=%q", got)
	}
	if got := callSummaryTaskDestination(body, "assigned"); got != "assigned" {
		t.Fatalf("assign route destination=%q", got)
	}
	if got := callSummaryTaskDestination(body, ""); got != "pool" {
		t.Fatalf("legacy route destination=%q", got)
	}
}

func TestCallActionTaskAgentRoutesRequireActualParticipant(t *testing.T) {
	admin := requestauth.Identity{Roles: "system_admin"}
	if callSummaryTaskActorAllowed(false, "self", admin) || callSummaryTaskActorAllowed(false, "assigned", admin) {
		t.Fatal("Agent route allowed an administrator who never joined the call")
	}
	if !callSummaryTaskActorAllowed(true, "self", requestauth.Identity{Roles: "member"}) {
		t.Fatal("actual participant was rejected")
	}
	if !callSummaryTaskActorAllowed(false, "", admin) {
		t.Fatal("legacy administrator override changed")
	}
}

func TestCallSummaryTaskIdempotencyKeyAcceptsOpaqueAgentActionKey(t *testing.T) {
	key := "agent-action:voice:run-42/create-call-task"
	if got, err := callSummaryTaskIdempotencyKey(key); err != nil || got != key {
		t.Fatalf("key=%q err=%v", got, err)
	}
	if _, err := callSummaryTaskIdempotencyKey(""); err == nil {
		t.Fatal("empty idempotency key accepted")
	}
	if _, err := callSummaryTaskIdempotencyKey(strings.Repeat("x", 201)); err == nil {
		t.Fatal("overlong idempotency key accepted")
	}
	if _, err := callSummaryTaskIdempotencyKey(strings.Repeat("幂", 200)); err != nil {
		t.Fatalf("200-character unicode idempotency key rejected: %v", err)
	}
}

func TestCallSummaryTaskIdempotencyLookupIsActorScoped(t *testing.T) {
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
	query := regexp.QuoteMeta("SELECT summary_item_id::text")
	mock.ExpectQuery(query).WithArgs("same-key", "alice").
		WillReturnRows(sqlmock.NewRows([]string{"summary_item_id"}).AddRow("item-alice"))
	mock.ExpectQuery(query).WithArgs("same-key", "bob").WillReturnError(sql.ErrNoRows)
	mock.ExpectRollback()

	itemID, found, err := callSummaryTaskLinkByIdempotencyKey(context.Background(), tx, "alice", "same-key")
	if err != nil || !found || itemID != "item-alice" {
		t.Fatalf("alice item=%q found=%v err=%v", itemID, found, err)
	}
	if _, found, err := callSummaryTaskLinkByIdempotencyKey(context.Background(), tx, "bob", "same-key"); err != nil || found {
		t.Fatalf("bob found=%v err=%v", found, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCreateAuthorizedTaskReusesTaskPermissionsAndCanonicalFields(t *testing.T) {
	dir := t.TempDir()
	svc := &Service{
		config: Config{TaskDedupWindow: 120},
		tasks:  NewFileTaskStore(filepath.Join(dir, "tasks.json")),
	}
	req := httptest.NewRequest(http.MethodPost, "/api/tasks", nil)
	req.Header.Set("X-JClaw-Roles", "manager")
	created, deduped, err := svc.createAuthorizedTask(context.Background(), requestauth.Identity{Username: "manager", Roles: "manager"}, req, map[string]any{
		"title": "确认标签", "assignee": "alice", "plan_date": "2026-07-15", "estimate_hours": 1.5,
	}, TaskCreateSource{Name: "test", Dedupe: true}, nil)
	if err != nil || deduped {
		t.Fatalf("created=%#v deduped=%v err=%v", created, deduped, err)
	}
	if created.Assignee != "alice" || created.Metadata["plan_date"] != "2026-07-15" || created.Metadata["estimate_hours"] != 1.5 {
		t.Fatalf("created task = %#v", created)
	}

	memberReq := httptest.NewRequest(http.MethodPost, "/api/tasks", nil)
	_, _, err = svc.createAuthorizedTask(context.Background(), requestauth.Identity{Username: "member", Roles: "member"}, memberReq, map[string]any{"title": "越权"}, TaskCreateSource{Name: "test"}, nil)
	var requestErr *taskCreateRequestError
	if err == nil || !errors.As(err, &requestErr) || requestErr.Status != http.StatusForbidden {
		t.Fatalf("member error = %#v", err)
	}

	_, _, err = svc.createAuthorizedTask(context.Background(), requestauth.Identity{Username: "manager", Roles: "manager"}, req, map[string]any{
		"title": "非法工时", "estimate_hours": "abc",
	}, TaskCreateSource{Name: "test"}, nil)
	if err == nil || !errors.As(err, &requestErr) || requestErr.Status != http.StatusBadRequest {
		t.Fatalf("invalid estimate error = %#v", err)
	}
}

func TestCallSummaryTaskRouteIsDarkUntilEnabled(t *testing.T) {
	svc := &Service{tasks: NewFileTaskStore(filepath.Join(t.TempDir(), "tasks.json"))}
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tasks/from-call-summary", strings.NewReader(`{}`))
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestCallSummaryTaskRouteValidatesIDsBeforeDatabase(t *testing.T) {
	svc := &Service{
		config: Config{SessionSecret: "test-secret", SummaryTasksEnabled: true},
		tasks:  NewFileTaskStore(filepath.Join(t.TempDir(), "tasks.json")),
	}
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tasks/from-call-summary", strings.NewReader(`{"summary_item_id":"bad","idempotency_key":"bad","destination":"self"}`))
	addWorkerWebSession(t, req, "alice", "system_admin")
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "summary_item_id") {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestGenerationTaskStorePreservesCallSummaryTransactionCapability(t *testing.T) {
	store := newGenerationTaskStore(NewSQLTaskStore(nil))
	txStore, ok := any(store).(callSummaryTaskStore)
	if !ok {
		t.Fatal("generation task store dropped call-summary transaction capability")
	}
	if _, err := txStore.CreateTx(context.Background(), nil, TaskRecord{}); err == nil || !strings.Contains(err.Error(), "transaction required") {
		t.Fatalf("CreateTx did not reach SQL task store: %v", err)
	}
	if generation := store.Generation(); generation != 0 {
		t.Fatalf("generation changed before transaction commit: %d", generation)
	}
	recordCommittedTaskStoreWrite(store)
	if generation := store.Generation(); generation != 1 {
		t.Fatalf("generation after committed write = %d, want 1", generation)
	}
}
