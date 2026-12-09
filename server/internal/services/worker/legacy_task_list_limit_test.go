package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResolveLegacyTaskListLimit(t *testing.T) {
	cases := []struct {
		requested   int
		wantLimit   int
		wantReduced bool
	}{
		{requested: 50, wantLimit: 50, wantReduced: false},
		{requested: 500, wantLimit: 500, wantReduced: false},
		{requested: 2000, wantLimit: 2000, wantReduced: false},
		{requested: 5000, wantLimit: 2000, wantReduced: true},
		{requested: 100000, wantLimit: 2000, wantReduced: true},

		{requested: -1, wantLimit: 2000, wantReduced: true},
	}
	for _, tc := range cases {
		limit, reduced := resolveLegacyTaskListLimit(tc.requested)
		if limit != tc.wantLimit || reduced != tc.wantReduced {
			t.Fatalf("resolveLegacyTaskListLimit(%d) = (%d, %v), want (%d, %v)",
				tc.requested, limit, reduced, tc.wantLimit, tc.wantReduced)
		}
	}
}

func newLegacyTaskListService(t *testing.T, count int) *Service {
	t.Helper()
	store := NewFileTaskStore(filepath.Join(t.TempDir(), "tasks.json"))
	stamp := time.Date(2026, 9, 3, 10, 0, 0, 0, time.UTC)
	for i := 0; i < count; i++ {
		record := TaskRecord{
			ID:        fmt.Sprintf("task-%04d", i),
			Title:     fmt.Sprintf("任务 %d", i),
			Status:    "open",
			CreatedAt: stamp,
			UpdatedAt: stamp,
			Metadata:  map[string]any{"assignees": []any{"alice"}},
		}
		if _, err := store.Create(context.Background(), record); err != nil {
			t.Fatalf("seed task: %v", err)
		}
	}
	return &Service{
		config: Config{SessionSecret: "test-secret"},
		tasks:  newGenerationTaskStore(store),
	}
}

func getLegacyTaskList(t *testing.T, svc *Service, query string, userAgent string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/tasks"+query, nil)
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	addWorkerWebSession(t, req, "alice", "system_admin")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("GET /api/tasks%s status=%d body=%s", query, res.Code, res.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return res, payload
}

func TestLegacyTaskListCapsAndAnnouncesTruncation(t *testing.T) {
	svc := newLegacyTaskListService(t, maxLegacyTaskListLimit+10)
	res, payload := getLegacyTaskList(t, svc, "?limit=5000", "vue3-admin-test")

	tasks, _ := payload["tasks"].([]any)
	if len(tasks) != maxLegacyTaskListLimit {
		t.Fatalf("返回 %d 条，want %d", len(tasks), maxLegacyTaskListLimit)
	}
	if payload["limit_capped"] != true {
		t.Fatalf("limit_capped = %v，want true（真的丢了数据）", payload["limit_capped"])
	}
	if got := intFromAny(payload["limit_max"], -1); got != maxLegacyTaskListLimit {
		t.Fatalf("limit_max = %v，want %d", payload["limit_max"], maxLegacyTaskListLimit)
	}
	warning := res.Header().Get("Warning")
	if !strings.Contains(warning, "truncated") || !strings.Contains(warning, legacyTaskListSuccessorPath) {
		t.Fatalf("Warning 头 = %q，应说明被截断并指向后继端点", warning)
	}
}

func TestLegacyTaskListDoesNotClaimTruncationWhenNothingLost(t *testing.T) {
	svc := newLegacyTaskListService(t, 100)
	res, payload := getLegacyTaskList(t, svc, "?limit=5000", "vue3-admin-test")

	if tasks, _ := payload["tasks"].([]any); len(tasks) != 100 {
		t.Fatalf("返回 %d 条，want 100（一条都不该丢）", len(tasks))
	}
	if payload["limit_capped"] != false {
		t.Fatalf("limit_capped = %v，want false（没丢数据就别报截断）", payload["limit_capped"])
	}
	if got := intFromAny(payload["limit_max"], -1); got != maxLegacyTaskListLimit {
		t.Fatalf("limit_max = %v，调用方仍应知道上限", payload["limit_max"])
	}
	if warning := res.Header().Get("Warning"); warning != "" {
		t.Fatalf("没截断却回了 Warning：%q", warning)
	}
}

func TestLegacyTaskListLeavesInRangeCallersUntouched(t *testing.T) {
	svc := newLegacyTaskListService(t, 600)
	res, payload := getLegacyTaskList(t, svc, "?limit=500", "in-range-client-test")

	if tasks, _ := payload["tasks"].([]any); len(tasks) != 500 {
		t.Fatalf("返回 %d 条，want 500", len(tasks))
	}
	if _, exists := payload["limit_capped"]; exists {
		t.Fatalf("没越界却出了 limit_capped：%v", payload["limit_capped"])
	}
	if _, exists := payload["limit_max"]; exists {
		t.Fatalf("没越界却出了 limit_max：%v", payload["limit_max"])
	}
	if warning := res.Header().Get("Warning"); warning != "" {
		t.Fatalf("没越界却回了 Warning：%q", warning)
	}
}

func TestLegacyTaskListNegativeLimitFallsBackToDefault(t *testing.T) {
	svc := newLegacyTaskListService(t, 600)
	res, payload := getLegacyTaskList(t, svc, "?limit=-1", "script-test")
	if tasks, _ := payload["tasks"].([]any); len(tasks) != 500 {
		t.Fatalf("limit=-1 返回 %d 条，want 回退默认值 500", len(tasks))
	}
	if _, exists := payload["limit_capped"]; exists {
		t.Fatalf("回退到默认值不算越界,不该出 limit_capped：%v", payload["limit_capped"])
	}
	if warning := res.Header().Get("Warning"); warning != "" {
		t.Fatalf("回退到默认值却回了 Warning：%q", warning)
	}
}

func TestLegacyTaskListMarksDeprecation(t *testing.T) {
	svc := newLegacyTaskListService(t, 3)
	res, payload := getLegacyTaskList(t, svc, "", "in-range-client-test")
	if res.Header().Get("Deprecation") != "true" {
		t.Fatalf("缺 Deprecation 头：%#v", res.Header())
	}
	if got := res.Header().Get("X-JClaw-Replacement-Path"); got != legacyTaskListSuccessorPath {
		t.Fatalf("X-JClaw-Replacement-Path = %q，want %q", got, legacyTaskListSuccessorPath)
	}

	if tasks, _ := payload["tasks"].([]any); len(tasks) != 3 {
		t.Fatalf("打标记后返回 %d 条，want 3", len(tasks))
	}
}
