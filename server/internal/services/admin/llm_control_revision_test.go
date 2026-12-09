package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

const (
	testLLMRevisionOne = "1111111111111111111111111111111111111111111111111111111111111111"
	testLLMRevisionTwo = "2222222222222222222222222222222222222222222222222222222222222222"
)

type llmControlPlaneHTTPStore struct {
	AdminStore
	mu       sync.Mutex
	revision string
	saves    int
}

func (s *llmControlPlaneHTTPStore) GetLLMControlPlane(context.Context) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return map[string]any{
		"ok": true, "mode": "database", "database_ready": true,
		"capabilities": []any{}, "providers": []any{}, "models": []any{}, "routes": []any{},
		"revision": s.revision,
	}, nil
}

func (s *llmControlPlaneHTTPStore) SaveLLMControlPlane(_ context.Context, _ map[string]any, _ string, expected *string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if expected != nil && *expected != s.revision {
		return s.revision, ErrLLMControlPlaneRevisionConflict
	}
	s.saves++
	s.revision = testLLMRevisionTwo
	return s.revision, nil
}

func TestLLMControlPlaneGETReturnsMatchingStrongETag(t *testing.T) {
	store := &llmControlPlaneHTTPStore{revision: testLLMRevisionOne}
	svc := &Service{store: store}
	res := httptest.NewRecorder()
	svc.handleLLMControlPlane(res, httptest.NewRequest(http.MethodGet, "/api/llm-control-plane", nil))

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
	if got, want := res.Header().Get("ETag"), llmControlPlaneETag(testLLMRevisionOne); got != want {
		t.Fatalf("ETag = %q, want %q", got, want)
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["revision"] != testLLMRevisionOne {
		t.Fatalf("body revision = %v, want %s", body["revision"], testLLMRevisionOne)
	}
}

func TestLLMControlPlanePUTCASAndUnconditionalCompatibility(t *testing.T) {
	t.Run("matching If-Match succeeds", func(t *testing.T) {
		store := &llmControlPlaneHTTPStore{revision: testLLMRevisionOne}
		svc := &Service{store: store}
		req := httptest.NewRequest(http.MethodPut, "/api/llm-control-plane", strings.NewReader(`{"providers":[],"routes":[]}`))
		req.Header.Set("If-Match", llmControlPlaneETag(testLLMRevisionOne))
		res := httptest.NewRecorder()
		svc.handleLLMControlPlane(res, req)
		if res.Code != http.StatusOK || res.Header().Get("ETag") != llmControlPlaneETag(testLLMRevisionTwo) {
			t.Fatalf("status=%d ETag=%q body=%s", res.Code, res.Header().Get("ETag"), res.Body.String())
		}
		if store.saves != 1 {
			t.Fatalf("saves = %d, want 1", store.saves)
		}
	})

	t.Run("stale If-Match fails without overwrite", func(t *testing.T) {
		store := &llmControlPlaneHTTPStore{revision: testLLMRevisionTwo}
		svc := &Service{store: store}
		req := httptest.NewRequest(http.MethodPut, "/api/llm-control-plane", strings.NewReader(`{"providers":[],"routes":[]}`))
		req.Header.Set("If-Match", llmControlPlaneETag(testLLMRevisionOne))
		res := httptest.NewRecorder()
		svc.handleLLMControlPlane(res, req)
		if res.Code != http.StatusPreconditionFailed || res.Header().Get("ETag") != llmControlPlaneETag(testLLMRevisionTwo) {
			t.Fatalf("status=%d ETag=%q body=%s", res.Code, res.Header().Get("ETag"), res.Body.String())
		}
		if store.saves != 0 {
			t.Fatalf("saves = %d, want 0", store.saves)
		}
	})

	t.Run("body precondition succeeds", func(t *testing.T) {
		store := &llmControlPlaneHTTPStore{revision: testLLMRevisionOne}
		svc := &Service{store: store}
		body := `{"providers":[],"routes":[],"expected_revision":"` + testLLMRevisionOne + `"}`
		res := httptest.NewRecorder()
		svc.handleLLMControlPlane(res, httptest.NewRequest(http.MethodPut, "/api/llm-control-plane", strings.NewReader(body)))
		if res.Code != http.StatusOK || store.saves != 1 {
			t.Fatalf("status=%d saves=%d body=%s", res.Code, store.saves, res.Body.String())
		}
	})

	t.Run("missing precondition remains compatible", func(t *testing.T) {
		store := &llmControlPlaneHTTPStore{revision: testLLMRevisionOne}
		svc := &Service{store: store}
		res := httptest.NewRecorder()
		svc.handleLLMControlPlane(res, httptest.NewRequest(http.MethodPut, "/api/llm-control-plane", strings.NewReader(`{"providers":[],"routes":[]}`)))
		if res.Code != http.StatusOK || store.saves != 1 {
			t.Fatalf("status=%d saves=%d body=%s", res.Code, store.saves, res.Body.String())
		}
	})
}

func TestLLMControlPlanePUTRejectsAmbiguousOrWeakValidators(t *testing.T) {
	tests := []struct {
		name    string
		headers []string
		body    string
	}{
		{name: "weak", headers: []string{`W/"` + testLLMRevisionOne + `"`}, body: `{}`},
		{name: "unquoted", headers: []string{testLLMRevisionOne}, body: `{}`},
		{name: "wildcard", headers: []string{"*"}, body: `{}`},
		{name: "comma list", headers: []string{llmControlPlaneETag(testLLMRevisionOne) + ", " + llmControlPlaneETag(testLLMRevisionTwo)}, body: `{}`},
		{name: "multiple fields", headers: []string{llmControlPlaneETag(testLLMRevisionOne), llmControlPlaneETag(testLLMRevisionOne)}, body: `{}`},
		{name: "header body disagree", headers: []string{llmControlPlaneETag(testLLMRevisionOne)}, body: `{"expected_revision":"` + testLLMRevisionTwo + `"}`},
		{name: "uppercase body", body: `{"expected_revision":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := &llmControlPlaneHTTPStore{revision: testLLMRevisionOne}
			svc := &Service{store: store}
			req := httptest.NewRequest(http.MethodPut, "/api/llm-control-plane", strings.NewReader(tc.body))
			for _, value := range tc.headers {
				req.Header.Add("If-Match", value)
			}
			res := httptest.NewRecorder()
			svc.handleLLMControlPlane(res, req)
			if res.Code != http.StatusBadRequest || store.saves != 0 {
				t.Fatalf("status=%d saves=%d body=%s", res.Code, store.saves, res.Body.String())
			}
		})
	}
}

func TestLLMControlPlaneConcurrentCASAllowsOneWinner(t *testing.T) {
	store := &llmControlPlaneHTTPStore{revision: llmControlPlaneInitialRevision}
	svc := &Service{store: store}
	start := make(chan struct{})
	statuses := make(chan int, 2)
	for range 2 {
		go func() {
			<-start
			req := httptest.NewRequest(http.MethodPut, "/api/llm-control-plane", strings.NewReader(`{"providers":[]}`))
			req.Header.Set("If-Match", llmControlPlaneETag(llmControlPlaneInitialRevision))
			res := httptest.NewRecorder()
			svc.handleLLMControlPlane(res, req)
			statuses <- res.Code
		}()
	}
	close(start)
	counts := map[int]int{}
	for range 2 {
		counts[<-statuses]++
	}
	if counts[http.StatusOK] != 1 || counts[http.StatusPreconditionFailed] != 1 || store.saves != 1 {
		t.Fatalf("statuses=%v saves=%d, want one 200 and one 412", counts, store.saves)
	}
}

func TestSQLAdminStoreSaveLLMControlPlaneRejectsStaleRevisionBeforeWrites(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectBegin()
	expectLLMRevisionLock(mock, testLLMRevisionTwo)
	mock.ExpectRollback()

	got, err := NewSQLAdminStore(db, "").SaveLLMControlPlane(context.Background(), map[string]any{}, "admin", stringPointer(testLLMRevisionOne))
	if !errors.Is(err, ErrLLMControlPlaneRevisionConflict) || got != testLLMRevisionTwo {
		t.Fatalf("revision=%q err=%v, want current revision and conflict", got, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSQLAdminStoreSaveLLMControlPlaneCommitsRevisionAndAuditAtomically(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectBegin()
	expectLLMRevisionLock(mock, llmControlPlaneInitialRevision)
	mock.ExpectExec("UPDATE settings").WithArgs(llmControlPlaneRevisionSettingKey, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("INSERT INTO users").WithArgs("admin").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("user-id"))
	mock.ExpectExec("INSERT INTO audit_events").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	revision, err := NewSQLAdminStore(db, "").SaveLLMControlPlane(context.Background(), map[string]any{}, "admin", stringPointer(llmControlPlaneInitialRevision))
	if err != nil {
		t.Fatal(err)
	}
	if !validLLMControlPlaneRevision(revision) || revision == llmControlPlaneInitialRevision {
		t.Fatalf("new revision = %q", revision)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSQLAdminStoreSaveLLMControlPlaneRollsBackWhenAuditFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectBegin()
	expectLLMRevisionLock(mock, llmControlPlaneInitialRevision)
	mock.ExpectExec("UPDATE settings").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("INSERT INTO users").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("user-id"))
	mock.ExpectExec("INSERT INTO audit_events").WillReturnError(errors.New("audit unavailable"))
	mock.ExpectRollback()

	if revision, err := NewSQLAdminStore(db, "").SaveLLMControlPlane(context.Background(), map[string]any{}, "admin", nil); err == nil || revision != "" {
		t.Fatalf("revision=%q err=%v, want rollback error", revision, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSQLAdminStoreGetLLMControlPlaneUsesStableInitialRevisionSnapshot(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT value::text FROM settings").WithArgs(llmControlPlaneRevisionSettingKey).WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery("SELECT key, name, description").WillReturnRows(sqlmock.NewRows([]string{"key", "name", "description", "sort_order", "reserved", "active", "metadata"}))
	mock.ExpectQuery("SELECT p.id::text").WillReturnRows(sqlmock.NewRows([]string{"id", "key", "name", "protocol", "base_url", "status", "enabled", "owner_username", "metadata", "api_key", "updated_at"}))
	mock.ExpectQuery("SELECT m.id::text").WillReturnRows(sqlmock.NewRows([]string{"id", "provider_id", "provider_key", "provider_name", "provider_protocol", "key", "name", "enabled", "capabilities", "context_window", "metadata", "updated_at"}))
	mock.ExpectQuery("SELECT r.capability_key").WillReturnRows(sqlmock.NewRows([]string{"capability_key", "display_name", "provider_id", "provider_name", "provider_key", "primary_model", "fallback_provider_id", "fallback_provider_name", "fallback_provider_key", "fallback_model", "enabled", "status", "timeout_ms", "retry_count", "metadata", "updated_by", "updated_at"}))
	mock.ExpectCommit()

	payload, err := NewSQLAdminStore(db, "").GetLLMControlPlane(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if payload["revision"] != llmControlPlaneInitialRevision {
		t.Fatalf("revision=%v, want stable sentinel", payload["revision"])
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSQLAdminStoreImportAdvancesRevisionInSameTransaction(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(settingsPath, []byte(`{"llm":{"main":{"base":"https://unit.example/v1","key":"unit-secret","model":"unit-model","enabled":true}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectBegin()
	expectLLMRevisionLock(mock, testLLMRevisionOne)
	mock.ExpectQuery("INSERT INTO llm_providers").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("provider-id"))
	mock.ExpectExec("INSERT INTO llm_provider_secrets").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO llm_models").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO llm_capabilities").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT INTO llm_routes").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE settings").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("INSERT INTO users").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("user-id"))
	mock.ExpectExec("INSERT INTO audit_events").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	summary, err := NewSQLAdminStore(db, settingsPath).ImportSettingsIntoControlPlane(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	revision, _ := summary["revision"].(string)
	if !validLLMControlPlaneRevision(revision) || revision == testLLMRevisionOne {
		t.Fatalf("import revision = %q", revision)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func expectLLMRevisionLock(mock sqlmock.Sqlmock, revision string) {
	body, _ := json.Marshal(map[string]any{"revision": llmControlPlaneInitialRevision})
	mock.ExpectExec("INSERT INTO settings").WithArgs(llmControlPlaneRevisionSettingKey, string(body)).WillReturnResult(sqlmock.NewResult(0, 1))
	stored, _ := json.Marshal(map[string]any{"revision": revision})
	mock.ExpectQuery("SELECT value::text FROM settings.*FOR UPDATE").WithArgs(llmControlPlaneRevisionSettingKey).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(string(stored)))
}

func stringPointer(value string) *string {
	return &value
}
