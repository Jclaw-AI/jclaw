package admin

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func TestManifest(t *testing.T) {
	svc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	m := svc.Manifest()
	if m.ID != "jclaw-admin" {
		t.Fatalf("manifest ID = %q, want jclaw-admin", m.ID)
	}
	if len(m.Menus) == 0 {
		t.Fatal("manifest menus are empty")
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest Validate() returned error: %v", err)
	}
}

func TestValidateRuntimeConfigProduction(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{
		Addr:          "127.0.0.1:3467",
		Environment:   "production",
		SessionSecret: "test-secret",
		DatabaseURL:   "postgres://user:pass@localhost:5432/jclaw?sslmode=disable",
		LogsDir:       filepath.Join(dir, "logs"),
	}
	if err := os.MkdirAll(cfg.LogsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := cfg.ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error: %v", err)
	}
}

func TestValidateRuntimeConfigProductionFailures(t *testing.T) {
	cfg := Config{
		Environment: "production",
		DatabaseURL: "not-a-url",
		LogsDir:     filepath.Join(t.TempDir(), "missing"),
	}
	err := cfg.ValidateRuntimeConfig()
	if err == nil {
		t.Fatal("ValidateRuntimeConfig() returned nil, want error")
	}
	message := err.Error()
	for _, want := range []string{
		"addr_required",
		"session_secret_required",
		"database_url_invalid",
		"logs_dir_unreadable",
	} {
		if !strings.Contains(message, want) {
			t.Fatalf("ValidateRuntimeConfig() error = %v, want %s", err, want)
		}
	}
}

func TestValidateRuntimeConfigDevelopmentAllowsEmpty(t *testing.T) {
	if err := (Config{Environment: "development"}).ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error in development mode: %v", err)
	}
}

func TestReadyzReportsConfigFailure(t *testing.T) {
	svc := &Service{config: Config{Environment: "production"}}
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz status = %d, want 503; body=%s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "session_secret_required") {
		t.Fatalf("readyz body = %s, want session_secret_required", res.Body.String())
	}
}

func TestCheckReadyUsesLocalReadyzEndpoint(t *testing.T) {
	readyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			t.Fatalf("path = %s, want /readyz", r.URL.Path)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))
	defer readyServer.Close()
	if err := CheckReady(context.Background(), readyServer.URL); err != nil {
		t.Fatalf("CheckReady() returned error: %v", err)
	}

	notReadyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false})
	}))
	defer notReadyServer.Close()
	if err := CheckReady(context.Background(), notReadyServer.URL); err == nil {
		t.Fatal("CheckReady() returned nil, want non-ready error")
	}
}

func TestReadyURLFromAddr(t *testing.T) {
	cases := map[string]string{
		"":                  "http://127.0.0.1:3467/readyz",
		":3467":             "http://127.0.0.1:3467/readyz",
		"0.0.0.0:3467":      "http://127.0.0.1:3467/readyz",
		"127.0.0.1:3467":    "http://127.0.0.1:3467/readyz",
		"http://test:3467/": "http://test:3467/readyz",
	}
	for input, want := range cases {
		if got := ReadyURLFromAddr(input); got != want {
			t.Fatalf("ReadyURLFromAddr(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestCompatStatus(t *testing.T) {
	svc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/admin/compat", nil)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "go-admin-owned") {
		t.Fatalf("body = %q, want go-admin-owned", res.Body.String())
	}
}

func TestAdminManagementRoutesRejectAnonymousBeforeBodyParsing(t *testing.T) {
	svc, err := New(Config{SessionSecret: "test-secret"})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	tests := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "api health", method: http.MethodGet, path: "/api/health"},
		{name: "system", method: http.MethodGet, path: "/api/system"},
		{name: "settings read", method: http.MethodGet, path: "/api/settings"},
		{name: "settings write", method: http.MethodPut, path: "/api/settings", body: "{"},
		{name: "llm read", method: http.MethodGet, path: "/api/llm-config"},
		{name: "llm write", method: http.MethodPut, path: "/api/llm-config", body: "{"},
		{name: "llm control read", method: http.MethodGet, path: "/api/llm-control-plane"},
		{name: "llm control write", method: http.MethodPut, path: "/api/llm-control-plane", body: "{"},
		{name: "audit", method: http.MethodGet, path: "/api/audit/events?limit=1"},
		{name: "logs", method: http.MethodGet, path: "/api/logs/sources"},
		{name: "skill labels", method: http.MethodGet, path: "/api/skill-labels"},
		{name: "llm debug", method: http.MethodGet, path: "/api/admin/llm-debug"},

		{name: "holidays read", method: http.MethodGet, path: "/api/holidays"},
		{name: "holiday calendar read", method: http.MethodGet, path: "/api/holidays/calendar"},
		{name: "holidays write", method: http.MethodPost, path: "/api/holidays", body: "{"},
		{name: "holidays status write", method: http.MethodPut, path: "/api/holidays/status", body: "{"},
		{name: "holidays sync write", method: http.MethodPost, path: "/api/holidays/sync", body: "{"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			if tt.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != http.StatusUnauthorized || !strings.Contains(res.Body.String(), "not authenticated") {
				t.Fatalf("status=%d body=%s, want 401 not authenticated", res.Code, res.Body.String())
			}
			if strings.Contains(res.Body.String(), "invalid JSON") || strings.Contains(res.Body.String(), "Parse error") {
				t.Fatalf("anonymous request reached body parser: status=%d body=%s", res.Code, res.Body.String())
			}
		})
	}
}

func TestAdminManagementRoutesRejectNonAdminSession(t *testing.T) {
	svc, err := New(Config{SessionSecret: "test-secret"})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	req := httptest.NewRequest(http.MethodGet, "/api/system", nil)
	addAdminTestSession(t, req, "alice", "system_user")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "admin.system.read required") {
		t.Fatalf("status=%d body=%s, want 403 admin.system.read required", res.Code, res.Body.String())
	}
}

func TestAdminAPIHealthReturnsGroupedSnapshot(t *testing.T) {
	svc, err := New(Config{SessionSecret: "test-secret"})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	res := httptest.NewRecorder()
	adminTestHandler(t, svc.Routes()).ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	var body struct {
		PM2      []map[string]any `json:"pm2"`
		Groups   []map[string]any `json:"groups"`
		Services []map[string]any `json:"services"`
		Summary  map[string]any   `json:"summary"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode health body: %v", err)
	}
	if len(body.PM2) == 0 {
		t.Fatalf("pm2 list is empty: %s", res.Body.String())
	}
	if len(body.Groups) < 2 {
		t.Fatalf("groups list too small: %s", res.Body.String())
	}
	if len(body.Services) < len(body.PM2) {
		t.Fatalf("services list too small: %s", res.Body.String())
	}
	if _, ok := body.Summary["total"]; !ok {
		t.Fatalf("summary missing total: %s", res.Body.String())
	}
}

func TestSystemdPM2CompatParsing(t *testing.T) {
	blocks := parseSystemctlShowBlocks([]byte("MainPID=123\nNRestarts=2\nMemoryCurrent=5242880\nId=jclaw@jclaw-admin.service\nActiveState=active\nActiveEnterTimestampMonotonic=1000000\n\nMainPID=0\nNRestarts=0\nMemoryCurrent=0\nId=jclaw@jclaw-worker.service\nActiveState=failed\nActiveEnterTimestampMonotonic=0\n"))
	if len(blocks) != 2 {
		t.Fatalf("blocks=%#v", blocks)
	}
	if got := unitProcessName(blocks[0]["Id"]); got != "jclaw-admin" {
		t.Fatalf("unitProcessName=%q", got)
	}
	if got := pm2StatusFromSystemd(blocks[0]["ActiveState"]); got != "online" {
		t.Fatalf("active status=%q", got)
	}
	if got := pm2StatusFromSystemd(blocks[1]["ActiveState"]); got != "failed" {
		t.Fatalf("failed status=%q", got)
	}
	if got := bytesToMegabytes(int64FromString(blocks[0]["MemoryCurrent"])); got != 5 {
		t.Fatalf("mem_mb=%d", got)
	}
	if got := uptimeFromMonotonic(11, int64FromString(blocks[0]["ActiveEnterTimestampMonotonic"])); got != 10 {
		t.Fatalf("uptime=%d", got)
	}
}

func TestAdminSettingsLLMConfigAuditAndSystemHandledInGo(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		SessionSecret: "test-secret",
		SettingsFile:  filepath.Join(dir, "settings.json"),
		AuditFile:     filepath.Join(dir, "audit.json"),
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := adminTestHandler(t, svc.Routes())

	putSettingsReq := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"digest_hour":20}`))
	putSettingsReq.Header.Set("X-JClaw-Username", "alice")
	putSettingsRes := httptest.NewRecorder()
	handler.ServeHTTP(putSettingsRes, putSettingsReq)
	if putSettingsRes.Code != http.StatusOK || !strings.Contains(putSettingsRes.Body.String(), `"digest_hour":20`) {
		t.Fatalf("put settings status=%d body=%s", putSettingsRes.Code, putSettingsRes.Body.String())
	}

	llmReq := httptest.NewRequest(http.MethodPut, "/api/llm-config", strings.NewReader(`{"main":{"base":"https://api.example.com/v1","model":"jclaw-test","key":"sk-secret-value","enabled":true}}`))
	llmReq.Header.Set("X-JClaw-Username", "alice")
	llmRes := httptest.NewRecorder()
	handler.ServeHTTP(llmRes, llmReq)
	if llmRes.Code != http.StatusOK || !strings.Contains(llmRes.Body.String(), `"ok":true`) {
		t.Fatalf("put llm status=%d body=%s", llmRes.Code, llmRes.Body.String())
	}

	getLLMReq := httptest.NewRequest(http.MethodGet, "/api/llm-config", nil)
	getLLMRes := httptest.NewRecorder()
	handler.ServeHTTP(getLLMRes, getLLMReq)
	if getLLMRes.Code != http.StatusOK || strings.Contains(getLLMRes.Body.String(), "sk-secret-value") || !strings.Contains(getLLMRes.Body.String(), "key_preview") {
		t.Fatalf("get llm status=%d body=%s", getLLMRes.Code, getLLMRes.Body.String())
	}

	auditReq := httptest.NewRequest(http.MethodGet, "/api/audit/events?action=llm_config.updated&limit=10", nil)
	auditRes := httptest.NewRecorder()
	handler.ServeHTTP(auditRes, auditReq)
	if auditRes.Code != http.StatusOK || !strings.Contains(auditRes.Body.String(), "llm_config.updated") {
		t.Fatalf("audit status=%d body=%s", auditRes.Code, auditRes.Body.String())
	}

	systemReq := httptest.NewRequest(http.MethodGet, "/api/system", nil)
	systemRes := httptest.NewRecorder()
	handler.ServeHTTP(systemRes, systemReq)
	if systemRes.Code != http.StatusOK || !strings.Contains(systemRes.Body.String(), `"service":"jclaw-admin"`) {
		t.Fatalf("system status=%d body=%s", systemRes.Code, systemRes.Body.String())
	}
}

func TestAdminLLMControlPlaneFallsBackWithoutDatabase(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		SessionSecret: "test-secret",
		SettingsFile:  filepath.Join(dir, "settings.json"),
		AuditFile:     filepath.Join(dir, "audit.json"),
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := adminTestHandler(t, svc.Routes())

	getReq := httptest.NewRequest(http.MethodGet, "/api/llm-control-plane", nil)
	getRes := httptest.NewRecorder()
	handler.ServeHTTP(getRes, getReq)
	if getRes.Code != http.StatusOK ||
		!strings.Contains(getRes.Body.String(), `"mode":"file_only"`) ||
		!strings.Contains(getRes.Body.String(), `"database_ready":false`) ||
		!strings.Contains(getRes.Body.String(), `"revision":"`+llmControlPlaneInitialRevision+`"`) ||
		getRes.Header().Get("ETag") != llmControlPlaneETag(llmControlPlaneInitialRevision) {
		t.Fatalf("get llm control status=%d body=%s", getRes.Code, getRes.Body.String())
	}

	putReq := httptest.NewRequest(http.MethodPut, "/api/llm-control-plane", strings.NewReader(`{"providers":[],"routes":[]}`))
	putReq.Header.Set("Content-Type", "application/json")
	putRes := httptest.NewRecorder()
	handler.ServeHTTP(putRes, putReq)
	if putRes.Code != http.StatusInternalServerError || !strings.Contains(putRes.Body.String(), "database-backed admin store") {
		t.Fatalf("put llm control status=%d body=%s", putRes.Code, putRes.Body.String())
	}
}

func TestAdminLogsHandledInGo(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gateway.out.log"), []byte("2026-06-05T10:00:00Z boot\n2026-06-05T10:01:00Z trace_id=abc call ok\n"), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gateway.err.log"), []byte("2026-06-05T10:02:00Z failed thing\n"), 0o600); err != nil {
		t.Fatalf("write err log: %v", err)
	}
	svc, err := New(Config{
		SessionSecret: "test-secret",
		SettingsFile:  filepath.Join(dir, "settings.json"),
		AuditFile:     filepath.Join(dir, "audit.json"),
		LogsDir:       dir,
		HarnessDir:    dir,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := adminTestHandler(t, svc.Routes())

	sourcesReq := httptest.NewRequest(http.MethodGet, "/api/logs/sources", nil)
	sourcesRes := httptest.NewRecorder()
	handler.ServeHTTP(sourcesRes, sourcesReq)
	if sourcesRes.Code != http.StatusOK || !strings.Contains(sourcesRes.Body.String(), "gateway") {
		t.Fatalf("sources status=%d body=%s", sourcesRes.Code, sourcesRes.Body.String())
	}

	linesReq := httptest.NewRequest(http.MethodGet, "/api/logs/gateway?tail=10&filter=call", nil)
	linesRes := httptest.NewRecorder()
	handler.ServeHTTP(linesRes, linesReq)
	if linesRes.Code != http.StatusOK || !strings.Contains(linesRes.Body.String(), "call ok") || strings.Contains(linesRes.Body.String(), "boot") {
		t.Fatalf("lines status=%d body=%s", linesRes.Code, linesRes.Body.String())
	}

	traceReq := httptest.NewRequest(http.MethodGet, "/api/logs/gateway?trace_id=abc", nil)
	traceRes := httptest.NewRecorder()
	handler.ServeHTTP(traceRes, traceReq)
	if traceRes.Code != http.StatusOK || !strings.Contains(traceRes.Body.String(), "[gateway]") {
		t.Fatalf("trace status=%d body=%s", traceRes.Code, traceRes.Body.String())
	}
}

func TestSkillLabelsHandledInGo(t *testing.T) {
	dir := t.TempDir()
	labelsFile := filepath.Join(dir, "skill-labels.json")
	if err := os.WriteFile(labelsFile, []byte(`{"labels":{"daily-planner":"每日计划","vault":"资料库"}}`), 0o600); err != nil {
		t.Fatalf("write labels: %v", err)
	}
	svc, err := New(Config{
		SessionSecret:   "test-secret",
		SettingsFile:    filepath.Join(dir, "settings.json"),
		AuditFile:       filepath.Join(dir, "audit.json"),
		SkillLabelsFile: labelsFile,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	res := httptest.NewRecorder()
	adminTestHandler(t, svc.Routes()).ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/skill-labels", nil))
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"daily-planner":"每日计划"`) {
		t.Fatalf("skill labels status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestHolidaysHandledInGo(t *testing.T) {
	dir := t.TempDir()
	holidaysFile := filepath.Join(dir, "holidays.json")
	if err := os.WriteFile(holidaysFile, []byte(`["2026-01-01"]`), 0o600); err != nil {
		t.Fatalf("write holidays: %v", err)
	}
	svc, err := New(Config{
		SessionSecret: "test-secret",
		SettingsFile:  filepath.Join(dir, "settings.json"),
		AuditFile:     filepath.Join(dir, "audit.json"),
		HolidaysFile:  holidaysFile,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := adminTestHandler(t, svc.Routes())

	listRes := httptest.NewRecorder()
	handler.ServeHTTP(listRes, httptest.NewRequest(http.MethodGet, "/api/holidays", nil))
	if listRes.Code != http.StatusOK || !strings.Contains(listRes.Body.String(), `"date":"2026-01-01"`) || !strings.Contains(listRes.Body.String(), `"approved":1`) {
		t.Fatalf("list holidays status=%d body=%s", listRes.Code, listRes.Body.String())
	}

	createReq := httptest.NewRequest(http.MethodPost, "/api/holidays", strings.NewReader(`{"date":"2026-05-01","country":"JP","name":"May Day","status":"pending"}`))
	createRes := httptest.NewRecorder()
	handler.ServeHTTP(createRes, createReq)
	if createRes.Code != http.StatusOK || !strings.Contains(createRes.Body.String(), `"ok":true`) || !strings.Contains(createRes.Body.String(), `"country":"JP"`) {
		t.Fatalf("create holiday status=%d body=%s", createRes.Code, createRes.Body.String())
	}

	batchReq := httptest.NewRequest(http.MethodPost, "/api/holidays", strings.NewReader(`{"start_date":"2026-08-13","end_date":"2026-08-15","country":"JP","name":"Company summer leave","holiday_type":"company_special"}`))
	batchRes := httptest.NewRecorder()
	handler.ServeHTTP(batchRes, batchReq)
	if batchRes.Code != http.StatusOK ||
		!strings.Contains(batchRes.Body.String(), `"created":3`) ||
		!strings.Contains(batchRes.Body.String(), `"date":"2026-08-13"`) ||
		!strings.Contains(batchRes.Body.String(), `"date":"2026-08-15"`) ||
		!strings.Contains(batchRes.Body.String(), `"holiday_type":"company_special"`) {
		t.Fatalf("batch holiday status=%d body=%s", batchRes.Code, batchRes.Body.String())
	}

	statusReq := httptest.NewRequest(http.MethodPut, "/api/holidays/status", strings.NewReader(`{"approve":["2026-05-01|JP"]}`))
	statusRes := httptest.NewRecorder()
	handler.ServeHTTP(statusRes, statusReq)
	if statusRes.Code != http.StatusOK || !strings.Contains(statusRes.Body.String(), `"changed":1`) {
		t.Fatalf("status holiday status=%d body=%s", statusRes.Code, statusRes.Body.String())
	}

	deleteRes := httptest.NewRecorder()
	handler.ServeHTTP(deleteRes, httptest.NewRequest(http.MethodDelete, "/api/holidays/2026-05-01%7CJP", nil))
	if deleteRes.Code != http.StatusOK || !strings.Contains(deleteRes.Body.String(), `"removed":"2026-05-01|JP"`) {
		t.Fatalf("delete holiday status=%d body=%s", deleteRes.Code, deleteRes.Body.String())
	}
}

func TestAutoHolidaySyncAlreadyRanToday(t *testing.T) {
	svc := &Service{}
	ctx := context.Background()
	if svc.autoHolidaySyncAlreadyRanToday(ctx, "2026-06-29") {
		t.Fatal("expected false without database metadata")
	}
}

func TestRunAutoHolidaySyncSkipsOutsideWindow(t *testing.T) {
	svc := &Service{
		config: Config{
			AutoHolidaySyncEnabled: true,
			AutoHolidaySyncHour:    3,
			AutoHolidaySyncMinute:  10,
		},
	}
	now := time.Date(2026, 6, 29, 1, 0, 0, 0, time.UTC)
	if err := svc.runAutoHolidaySync(context.Background(), now); err != nil {
		t.Fatalf("runAutoHolidaySync() returned error outside window: %v", err)
	}
}

func adminTestHandler(t *testing.T, next http.Handler) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		addAdminTestSession(t, r, "admin", "system_user system_admin")
		next.ServeHTTP(w, r)
	})
}

func addAdminTestSession(t *testing.T, r *http.Request, username string, roles string) {
	t.Helper()
	r.AddCookie(&http.Cookie{
		Name: requestauth.SessionCookieName,
		Value: signedAdminSessionToken(t, "test-secret", map[string]any{
			"username": username,
			"roles":    roles,
			"exp":      time.Now().Add(time.Hour).UnixMilli(),
		}),
	})
}

func signedAdminSessionToken(t *testing.T, secret string, payload map[string]any) string {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	encodedBody := base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(encodedBody))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encodedBody + "." + sig
}
