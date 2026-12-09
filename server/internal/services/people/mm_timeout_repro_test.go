package people

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	reproObserveWindow = 12 * time.Second
)

func skipUnlessRepro(t *testing.T) {
	t.Helper()
	if os.Getenv("PEOPLE_MM_TIMEOUT_REPRO") == "" {
		t.Skip("set PEOPLE_MM_TIMEOUT_REPRO=1 to run the slow-MM reproduction")
	}
}

type hangingMM struct {
	server    *httptest.Server
	release   chan struct{}
	once      sync.Once
	mu        sync.Mutex
	hits      []string
	onArrive  func(path string)
	hangPaths map[string]bool
	handlers  map[string]http.HandlerFunc
}

func newHangingMM(t *testing.T) *hangingMM {
	t.Helper()
	m := &hangingMM{release: make(chan struct{}), hangPaths: map[string]bool{}, handlers: map[string]http.HandlerFunc{}}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		m.mu.Lock()
		m.hits = append(m.hits, key)
		arrive := m.onArrive
		m.mu.Unlock()
		if arrive != nil {
			arrive(key)
		}
		if h, ok := m.handlers[key]; ok && !m.hangPaths[key] {
			h(w, r)
			return
		}
		if m.hangPaths[key] {
			select {
			case <-m.release:
			case <-r.Context().Done():
			}
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(func() { m.Release(); m.server.Close() })
	return m
}

func (m *hangingMM) Release() { m.once.Do(func() { close(m.release) }) }

func (m *hangingMM) Hits() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.hits...)
}

type reproResult struct {
	returned bool
	elapsed  time.Duration
	status   int
	body     string
}

func serveWithin(handler http.Handler, req *http.Request, observe time.Duration, cancelAfter time.Duration) (beforeCancel reproResult, final reproResult) {
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	start := time.Now()
	go func() {
		handler.ServeHTTP(rec, req)
		close(done)
	}()
	select {
	case <-done:
		r := reproResult{returned: true, elapsed: time.Since(start), status: rec.Code, body: rec.Body.String()}
		return r, r
	case <-time.After(observe):
		beforeCancel = reproResult{returned: false, elapsed: time.Since(start)}
	}
	if cancelAfter > observe {
		time.Sleep(cancelAfter - observe)
	}
	cancel()
	select {
	case <-done:
		final = reproResult{returned: true, elapsed: time.Since(start), status: rec.Code, body: rec.Body.String()}
	case <-time.After(5 * time.Second):
		final = reproResult{returned: false, elapsed: time.Since(start)}
	}
	return beforeCancel, final
}

func TestReproMMSlowRenameHangsAfterLocalSave(t *testing.T) {
	skipUnlessRepro(t)
	mm := newHangingMM(t)
	mm.hangPaths["PUT /api/v4/users/mm-alice/patch"] = true

	svc, err := New(Config{
		EmployeesFile:      filepath.Join(t.TempDir(), "employees.json"),
		SessionSecret:      "test-secret",
		MattermostAPIURL:   mm.server.URL,
		MattermostBotToken: "mm-admin-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := svc.Routes()
	seed := httptest.NewRecorder()
	handler.ServeHTTP(seed, newPeopleAdminRequest(t, http.MethodPost, "/api/employees", `{"username":"alice","display_name":"Alice","mm_user_id":"mm-alice"}`))
	if seed.Code != http.StatusCreated {
		t.Fatalf("seed status=%d body=%s", seed.Code, seed.Body.String())
	}

	var savedWhenMMHit string
	var mmHitAt time.Duration
	start := time.Now()
	mm.onArrive = func(string) {
		mmHitAt = time.Since(start)
		rec, _, _ := svc.store.Get(context.Background(), "alice")
		savedWhenMMHit = rec.stringValue("display_name")
	}

	req := httptest.NewRequest(http.MethodPut, "/api/me/display-name", strings.NewReader(`{"display_name":"Alice Zhang"}`))
	addPeopleSession(t, req, "alice", "system_user")
	start = time.Now()
	before, final := serveWithin(handler, req, reproObserveWindow, reproObserveWindow)

	after, _, _ := svc.store.Get(context.Background(), "alice")
	t.Logf("[rename] MM 收到 PATCH 用时=%s；此刻本地 display_name=%q（已落库=%v）", mmHitAt.Round(time.Millisecond), savedWhenMMHit, savedWhenMMHit == "Alice Zhang")
	t.Logf("[rename] 观察 %s 内 handler 返回=%v（elapsed=%s）", reproObserveWindow, before.returned, before.elapsed.Round(time.Millisecond))
	t.Logf("[rename] 客户端取消后返回=%v elapsed=%s status=%d body=%s", final.returned, final.elapsed.Round(time.Millisecond), final.status, truncatePeopleText(final.body, 300))
	t.Logf("[rename] 结束后本地 display_name=%q；MM 命中=%v", after.stringValue("display_name"), mm.Hits())

	if savedWhenMMHit != "Alice Zhang" {
		t.Errorf("expected local save before MM call, got %q", savedWhenMMHit)
	}
	if before.returned {
		t.Logf("[观察] handler returned within %s elapsed=%s body=%s（未挂住：服务自身 deadline 生效）", reproObserveWindow, before.elapsed, before.body)
	}
}

func TestReproMMSlowCreateLeavesOrphanAndRetryConflicts(t *testing.T) {
	skipUnlessRepro(t)
	mm := newHangingMM(t)
	var mu sync.Mutex
	created := false
	mm.hangPaths["POST /api/v4/users"] = true
	mm.onArrive = func(key string) {
		if key != "POST /api/v4/users" {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if created {

			mm.hangPaths["POST /api/v4/users"] = false
			return
		}
		created = true
	}
	mm.handlers["POST /api/v4/users"] = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"id": "app.user.save.username_exists.app_error", "message": "An account with that username already exists."})
	}
	svc, err := New(Config{
		EmployeesFile:      filepath.Join(t.TempDir(), "employees.json"),
		SessionSecret:      "test-secret",
		MattermostAPIURL:   mm.server.URL,
		MattermostBotToken: "mm-admin-token",
		MattermostTeamID:   "team-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := svc.Routes()
	body := `{"username":"newmate","email":"newmate@example.com","password":"Jclaw-temp-123!","display_name":"New Mate"}`
	before, final := serveWithin(handler, newPeopleAdminRequest(t, http.MethodPost, "/api/employees", body), reproObserveWindow, reproObserveWindow)
	_, found, _ := svc.store.Get(context.Background(), "newmate")
	t.Logf("[create] 观察 %s 内 handler 返回=%v", reproObserveWindow, before.returned)
	t.Logf("[create] 客户端取消后返回=%v elapsed=%s status=%d body=%s", final.returned, final.elapsed.Round(time.Millisecond), final.status, truncatePeopleText(final.body, 300))
	t.Logf("[create] 本地员工已落库=%v；MM 侧已建=%v", found, created)

	retryStart := time.Now()
	retry := httptest.NewRecorder()
	handler.ServeHTTP(retry, newPeopleAdminRequest(t, http.MethodPost, "/api/employees", body))
	_, foundAfterRetry, _ := svc.store.Get(context.Background(), "newmate")
	t.Logf("[create] 盲目重试 elapsed=%s status=%d body=%s；本地落库=%v", time.Since(retryStart).Round(time.Millisecond), retry.Code, truncatePeopleText(retry.Body.String(), 300), foundAfterRetry)
	t.Logf("[create] MM 命中=%v", mm.Hits())

	if before.returned {
		t.Logf("[观察] create returned within %s（未挂住：服务自身 deadline 生效）", reproObserveWindow)
	}
	if retry.Code == http.StatusConflict {
		t.Logf("[观察] 重试 409：MM 侧已有孤儿账号，盲目重试走不通")
	}
}

type ctxStore struct{ EmployeeStore }

func (c ctxStore) Create(ctx context.Context, username string, patch EmployeeRecord) (EmployeeRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.EmployeeStore.Create(ctx, username, patch)
}

func (c ctxStore) Update(ctx context.Context, username string, patch EmployeeRecord) (EmployeeRecord, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	return c.EmployeeStore.Update(ctx, username, patch)
}

func TestReproMMSlowTeamJoinBlocksLocalSave(t *testing.T) {
	skipUnlessRepro(t)
	mm := newHangingMM(t)
	mm.handlers["POST /api/v4/users"] = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusCreated, map[string]any{"id": "mm-user-1", "username": "newmate", "email": "newmate@example.com"})
	}
	mm.hangPaths["POST /api/v4/teams/team-1/members"] = true
	svc, err := New(Config{
		EmployeesFile:      filepath.Join(t.TempDir(), "employees.json"),
		SessionSecret:      "test-secret",
		MattermostAPIURL:   mm.server.URL,
		MattermostBotToken: "mm-admin-token",
		MattermostTeamID:   "team-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.store = ctxStore{svc.store}
	handler := svc.Routes()
	body := `{"username":"newmate","email":"newmate@example.com","password":"Jclaw-temp-123!","display_name":"New Mate"}`
	before, final := serveWithin(handler, newPeopleAdminRequest(t, http.MethodPost, "/api/employees", body), reproObserveWindow, reproObserveWindow)
	_, found, _ := svc.store.Get(context.Background(), "newmate")
	t.Logf("[team] 观察 %s 内 handler 返回=%v", reproObserveWindow, before.returned)
	t.Logf("[team] 客户端取消后返回=%v elapsed=%s status=%d body=%s", final.returned, final.elapsed.Round(time.Millisecond), final.status, truncatePeopleText(final.body, 300))
	t.Logf("[team] 本地员工已落库=%v；MM 命中=%v", found, mm.Hits())
	if before.returned {
		t.Logf("[观察] create returned within %s（未挂住：服务自身 deadline 生效）", reproObserveWindow)
	}
}
