package people

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

var offrEnqueueInTx = true

type offrMM struct {
	mu    sync.Mutex
	mode  map[string]string
	calls map[string]int
}

func (m *offrMM) set(id, mode string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mode[id] = mode
}

func (m *offrMM) count(id string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls[id]
}

func (m *offrMM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v4/users/")
	if !strings.HasSuffix(path, "/active") || r.Method != http.MethodPut {
		http.NotFound(w, r)
		return
	}
	id := strings.TrimSuffix(path, "/active")
	var body struct {
		Active bool `json:"active"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.Active {
		writeJSON(w, http.StatusOK, map[string]any{"status": "OK"})
		return
	}
	m.mu.Lock()
	m.calls[id]++
	mode := m.mode[id]
	m.mu.Unlock()
	switch mode {
	case "timeout":
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
		return
	case "500":
		http.Error(w, `{"message":"internal"}`, http.StatusInternalServerError)
	case "404":
		http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"status": "OK"})
	}
}

func TestEmployeeMMDeactivationRetryPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed MM deactivation retry test")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.Config{Driver: "pgx", URL: url, MaxOpenConns: 4, MaxIdleConns: 2, PingTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	items, err := migrations.List()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Apply(ctx, db, items); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	if err := platformauthz.SeedDefaults(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	cleanup := func() {
		for _, stmt := range []string{
			`DELETE FROM employee_mm_deactivation_jobs WHERE username LIKE 'offr_%'`,
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'offr_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'offr_%')`,
			`DELETE FROM users WHERE username LIKE 'offr_%'`,
			`DELETE FROM departments WHERE name LIKE 'offr_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	defer cleanup()
	exec(`INSERT INTO departments (key, name) VALUES ('offr_hq', 'offr_hq')`)
	for _, u := range []struct{ name, role string }{
		{"offr_root", "super_admin"}, {"offr_alice", "member"}, {"offr_bob", "member"},
		{"offr_carol", "member"}, {"offr_dave", "member"}, {"offr_erin", "member"}, {"offr_nomm", "member"},
	} {
		mmID := "mm-" + u.name
		if u.name == "offr_nomm" {
			mmID = ""
		}
		exec(`INSERT INTO users (username, display_name, status, principal_type, mattermost_user_id) VALUES ($1, $1, 'active', 'employee', NULLIF($2, ''))`, u.name, mmID)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = 'offr_hq'`, u.name)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}

	mm := &offrMM{mode: map[string]string{}, calls: map[string]int{}}
	mmServer := httptest.NewServer(mm)
	defer mmServer.Close()
	newSvc := func() *Service {
		t.Helper()
		svc, err := New(Config{SessionSecret: "test-secret", DatabaseURL: url, MattermostAPIURL: mmServer.URL, MattermostBotToken: "mm-token", MattermostTeamID: "team-hq", EmployeesFile: t.TempDir() + "/employees.json"})
		if err != nil {
			t.Fatal(err)
		}
		svc.teamClientOverride = &fakeTeamClient{teams: map[string][]string{}}
		svc.mmDeactivationTimeout = 200 * time.Millisecond
		return svc
	}
	svc := newSvc()
	call := func(svc *Service, method, target, body string) (int, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		addPeopleSession(t, r, "offr_root", "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		out := map[string]any{}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		if out == nil {
			out = map[string]any{}
		}
		out["_raw"] = res.Body.String()
		return res.Code, out
	}
	type jobRow struct {
		state, lastError string
		attempts         int
	}
	job := func(username string) (jobRow, bool) {
		t.Helper()
		var row jobRow
		err := db.QueryRowContext(ctx, `SELECT state, attempts, last_error FROM employee_mm_deactivation_jobs WHERE username = $1`, username).Scan(&row.state, &row.attempts, &row.lastError)
		if err != nil {
			return jobRow{}, false
		}
		return row, true
	}
	syncOf := func(body map[string]any) map[string]any {
		status, _ := body["mm_deactivation"].(map[string]any)
		return status
	}
	dropIfDisabled := func(username string) {
		if !offrEnqueueInTx {
			exec(`DELETE FROM employee_mm_deactivation_jobs WHERE username = $1`, username)
		}
	}

	mm.set("mm-offr_alice", "timeout")
	started := time.Now()
	code, body := call(svc, http.MethodDelete, "/api/employees/offr_alice", "")
	elapsed := time.Since(started)
	st := syncOf(body)
	if code != http.StatusOK || body["lifecycle_action"] != "offboarded" || body["mm_deactivated"] != false || st == nil || st["state"] != "pending" || st["local_disabled"] != true || st["attempts"] != float64(1) || st["last_error"] == "" || !strings.Contains(stringFromAny(body["mm_warning"]), "待同步队列") {
		t.Fatalf("MM 超时:离职应成功且留下 pending 任务: %d %v", code, body["_raw"])
	}
	if elapsed > 2*time.Second {
		t.Errorf("MM 超时应按单次超时快速返回,实际 %s", elapsed)
	}
	var localStatus string
	_ = db.QueryRowContext(ctx, `SELECT status FROM users WHERE username = 'offr_alice'`).Scan(&localStatus)
	if localStatus != "disabled" {
		t.Errorf("本地应已停用,status=%s", localStatus)
	}
	dropIfDisabled("offr_alice")

	mm.set("mm-offr_bob", "500")
	code, body = call(svc, http.MethodPut, "/api/employees/offr_bob", `{"active":false}`)
	st = syncOf(body)
	if code != http.StatusOK || body["lifecycle_action"] != "offboarded" || st == nil || st["state"] != "pending" || !strings.Contains(stringFromAny(st["last_error"]), "500") {
		t.Fatalf("MM 500:应落 pending 且记录 500: %d %v", code, body["_raw"])
	}
	dropIfDisabled("offr_bob")

	code, body = call(svc, http.MethodGet, "/api/employees/offr_alice", "")
	if st = syncOf(body); code != http.StatusOK || st == nil || st["state"] != "pending" || st["chat_deactivated"] != false {
		t.Errorf("GET 应返回 mm_deactivation=pending: %d %v", code, body["_raw"])
	}

	if n, err := svc.DrainMMDeactivationJobs(ctx, 20); err != nil || n != 0 {
		t.Errorf("未到重试时间不应领取: n=%d err=%v", n, err)
	}

	_ = svc.Close()
	exec(`UPDATE employee_mm_deactivation_jobs SET state='processing', lease_until=now()-interval '1 second' WHERE username='offr_alice'`)
	exec(`UPDATE employee_mm_deactivation_jobs SET next_attempt_at=now() WHERE username='offr_bob'`)
	mm.set("mm-offr_alice", "ok")
	mm.set("mm-offr_bob", "ok")
	svc2 := newSvc()
	defer svc2.Close()
	aliceBefore, bobBefore := mm.count("mm-offr_alice"), mm.count("mm-offr_bob")
	if n, err := svc2.DrainMMDeactivationJobs(ctx, 20); err != nil || n != 2 {
		t.Errorf("重启后应接手两条任务: n=%d err=%v", n, err)
	}
	if row, _ := job("offr_alice"); row.state != "done" || row.attempts != 2 || row.lastError != "" {
		t.Errorf("alice 重启后应完成(第 2 次): %+v", row)
	}
	if row, _ := job("offr_bob"); row.state != "done" || row.attempts != 2 {
		t.Errorf("bob 重试后应完成: %+v", row)
	}
	if mm.count("mm-offr_alice") != aliceBefore+1 || mm.count("mm-offr_bob") != bobBefore+1 {
		t.Errorf("重启恢复各应调 MM 一次: alice %d→%d bob %d→%d", aliceBefore, mm.count("mm-offr_alice"), bobBefore, mm.count("mm-offr_bob"))
	}
	code, body = call(svc2, http.MethodGet, "/api/employees/offr_alice", "")
	if st = syncOf(body); st == nil || st["state"] != "done" || st["chat_deactivated"] != true || st["completed_at"] == nil {
		t.Errorf("GET 应显示 done: %v", body["_raw"])
	}

	before := mm.count("mm-offr_alice")
	if n, _ := svc2.DrainMMDeactivationJobs(ctx, 20); n != 0 || mm.count("mm-offr_alice") != before {
		t.Errorf("done 任务不应再执行: n=%d calls %d→%d", n, before, mm.count("mm-offr_alice"))
	}
	code, body = call(svc2, http.MethodDelete, "/api/employees/offr_alice", "")
	if st = syncOf(body); code != http.StatusOK || body["mm_deactivated"] != true || st == nil || st["state"] != "done" || st["attempts"] != float64(1) || mm.count("mm-offr_alice") != before+1 {
		t.Errorf("再次离职应重新排队并完成: %d %v calls=%d", code, body["_raw"], mm.count("mm-offr_alice"))
	}
	if _, has := body["mm_warning"]; has {
		t.Errorf("成功时不应有 mm_warning: %v", body["_raw"])
	}
	exec(`UPDATE employee_mm_deactivation_jobs SET state='pending', next_attempt_at=now(), attempts=0 WHERE username='offr_alice'`)
	svc3 := newSvc()
	defer svc3.Close()
	before = mm.count("mm-offr_alice")
	var wg sync.WaitGroup
	for _, s := range []*Service{svc2, svc3} {
		wg.Add(1)
		go func(s *Service) {
			defer wg.Done()
			_, _ = s.DrainMMDeactivationJobs(ctx, 20)
		}(s)
	}
	wg.Wait()
	if got := mm.count("mm-offr_alice") - before; got != 1 {
		t.Errorf("并发 drain 应只调 MM 一次,实际 %d", got)
	}

	mm.set("mm-offr_bob", "500")
	call(svc2, http.MethodDelete, "/api/employees/offr_bob", "")
	exec(`UPDATE employee_mm_deactivation_jobs SET attempts=11, next_attempt_at=now() WHERE username='offr_bob'`)
	_, _ = svc2.DrainMMDeactivationJobs(ctx, 20)
	if row, _ := job("offr_bob"); row.state != "failed" || row.attempts != 12 {
		t.Errorf("第 12 次失败应进 failed: %+v", row)
	}
	exec(`UPDATE employee_mm_deactivation_jobs SET next_attempt_at=now() WHERE username='offr_bob'`)
	before = mm.count("mm-offr_bob")
	if _, _ = svc2.DrainMMDeactivationJobs(ctx, 20); mm.count("mm-offr_bob") != before {
		t.Errorf("failed 不应自动重试")
	}
	code, body = call(svc2, http.MethodGet, "/api/employees/offr_bob", "")
	if st = syncOf(body); st == nil || st["state"] != "failed" || st["attempts"] != float64(12) || st["max_attempts"] != float64(12) {
		t.Errorf("GET 应显示 failed 12/12: %v", body["_raw"])
	}
	mm.set("mm-offr_bob", "ok")
	code, body = call(svc2, http.MethodDelete, "/api/employees/offr_bob", "")
	if st = syncOf(body); st == nil || st["state"] != "done" {
		t.Errorf("failed 后再次离职应能完成: %v", body["_raw"])
	}

	mm.set("mm-offr_carol", "500")
	call(svc2, http.MethodDelete, "/api/employees/offr_carol", "")
	code, body = call(svc2, http.MethodPut, "/api/employees/offr_carol", `{"active":true}`)
	if code != http.StatusOK || body["lifecycle_action"] != "reactivated" {
		t.Fatalf("复职失败: %d %v", code, body["_raw"])
	}
	if row, _ := job("offr_carol"); row.state != "cancelled" {
		t.Errorf("复职应取消停用任务: %+v", row)
	}
	exec(`UPDATE employee_mm_deactivation_jobs SET next_attempt_at=now() WHERE username='offr_carol'`)
	before = mm.count("mm-offr_carol")
	if _, _ = svc2.DrainMMDeactivationJobs(ctx, 20); mm.count("mm-offr_carol") != before {
		t.Errorf("已复职的人不应再被停用")
	}

	exec(`UPDATE employee_mm_deactivation_jobs SET state='pending', next_attempt_at=now() WHERE username='offr_carol'`)
	if _, _ = svc2.DrainMMDeactivationJobs(ctx, 20); mm.count("mm-offr_carol") != before {
		t.Errorf("本地 active 时执行前应作废")
	}
	if row, _ := job("offr_carol"); row.state != "cancelled" {
		t.Errorf("兜底作废: %+v", row)
	}

	mm.set("mm-offr_erin", "404")
	code, body = call(svc2, http.MethodDelete, "/api/employees/offr_erin", "")
	if st = syncOf(body); st == nil || st["state"] != "done" {
		t.Errorf("MM 404 应视为完成: %v", body["_raw"])
	}

	code, body = call(svc2, http.MethodDelete, "/api/employees/offr_nomm", "")
	if st = syncOf(body); code != http.StatusOK || st == nil || st["state"] != "not_applicable" {
		t.Errorf("无 MM 账号应 not_applicable: %v", body["_raw"])
	}
	if _, found := job("offr_nomm"); found {
		t.Errorf("无 MM 账号不应入队")
	}

	mm.set("mm-offr_dave", "500")
	call(svc2, http.MethodDelete, "/api/employees/offr_dave", "")
	dropIfDisabled("offr_dave")
	mm.set("mm-offr_dave", "ok")
	exec(`UPDATE employee_mm_deactivation_jobs SET next_attempt_at=now() WHERE username='offr_dave'`)
	bgCtx, stop := context.WithCancel(ctx)
	svc2.mmDeactivationPoll = 50 * time.Millisecond
	done := make(chan struct{})
	go func() { svc2.RunBackground(bgCtx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if row, _ := job("offr_dave"); row.state == "done" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	stop()
	<-done
	if row, _ := job("offr_dave"); row.state != "done" {
		t.Errorf("后台循环应补做完成: %+v", row)
	}
}
