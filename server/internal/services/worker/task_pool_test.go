package worker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestTaskPoolListReturnsOnlyUnassignedAvailableTasks(t *testing.T) {
	store := NewFileTaskStore(filepath.Join(t.TempDir(), "tasks.json"))
	for _, task := range []TaskRecord{
		{ID: "pool-available", Title: "Available", Status: "open", Metadata: map[string]any{"pool_status": "available"}},
		{ID: "pool-claimed", Title: "Claimed", Status: "open", Assignee: "bob", Metadata: map[string]any{"pool_status": "claimed"}},
		{ID: "pool-stale", Title: "Stale", Status: "open", Assignee: "bob", Metadata: map[string]any{"pool_status": "available"}},
		{ID: "normal-task", Title: "Normal", Status: "open"},
	} {
		if _, err := store.Create(context.Background(), task); err != nil {
			t.Fatal(err)
		}
	}
	svc := &Service{config: Config{SessionSecret: "test-secret"}, tasks: store}

	poolReq := httptest.NewRequest(http.MethodGet, "/api/tasks?pool=available", nil)
	addWorkerWebSession(t, poolReq, "alice", "")
	poolRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(poolRes, poolReq)
	poolBody := poolRes.Body.String()
	if poolRes.Code != http.StatusOK || !strings.Contains(poolBody, `"count":1`) || !strings.Contains(poolBody, `"pool-available"`) || strings.Contains(poolBody, `"pool-stale"`) || strings.Contains(poolBody, `"normal-task"`) {
		t.Fatalf("pool list status=%d body=%s", poolRes.Code, poolBody)
	}

	allReq := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	addWorkerWebSession(t, allReq, "alice", "")
	allRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(allRes, allReq)
	if allRes.Code != http.StatusOK || !strings.Contains(allRes.Body.String(), `"count":4`) {
		t.Fatalf("normal list status=%d body=%s", allRes.Code, allRes.Body.String())
	}
}

func TestTaskPoolClaimAndAssignedReceiveRemainDistinct(t *testing.T) {
	store := NewFileTaskStore(filepath.Join(t.TempDir(), "tasks.json"))
	for _, task := range []TaskRecord{
		{ID: "pool-task", Title: "Pool", Status: "open", Metadata: map[string]any{"pool_status": "available"}},
		{ID: "assigned-task", Title: "Assigned", Status: "open", Assignee: "alice"},
	} {
		if _, err := store.Create(context.Background(), task); err != nil {
			t.Fatal(err)
		}
	}
	svc := &Service{config: Config{SessionSecret: "test-secret"}, tasks: store}
	handler := svc.Routes()

	claimReq := httptest.NewRequest(http.MethodPost, "/api/tasks/pool-task/receive", nil)
	addWorkerWebSession(t, claimReq, "bob", "")
	claimRes := httptest.NewRecorder()
	handler.ServeHTTP(claimRes, claimReq)
	if claimRes.Code != http.StatusOK || !strings.Contains(claimRes.Body.String(), `"mode":"claim"`) || !strings.Contains(claimRes.Body.String(), `"pool_status":"claimed"`) {
		t.Fatalf("claim status=%d body=%s", claimRes.Code, claimRes.Body.String())
	}

	repeatReq := httptest.NewRequest(http.MethodPost, "/api/tasks/pool-task/receive", nil)
	addWorkerWebSession(t, repeatReq, "charlie", "")
	repeatRes := httptest.NewRecorder()
	handler.ServeHTTP(repeatRes, repeatReq)
	if repeatRes.Code != http.StatusConflict || !strings.Contains(repeatRes.Body.String(), "已被其他人领取") {
		t.Fatalf("repeat claim status=%d body=%s", repeatRes.Code, repeatRes.Body.String())
	}

	acceptReq := httptest.NewRequest(http.MethodPost, "/api/tasks/assigned-task/receive", strings.NewReader(`{"action":"accept"}`))
	addWorkerWebSession(t, acceptReq, "alice", "")
	acceptRes := httptest.NewRecorder()
	handler.ServeHTTP(acceptRes, acceptReq)
	if acceptRes.Code != http.StatusOK || !strings.Contains(acceptRes.Body.String(), `"mode":"accept"`) {
		t.Fatalf("assigned receive status=%d body=%s", acceptRes.Code, acceptRes.Body.String())
	}
}
