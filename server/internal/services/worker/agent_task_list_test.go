package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestAgentTaskListReadsEveryAuthorizedPage(t *testing.T) {
	s := newTaskStatsACLTestService(t)
	stamp := time.Date(2026, 9, 30, 1, 0, 0, 0, time.UTC)
	for i := 0; i < 503; i++ {
		_, err := s.tasks.Create(context.Background(), TaskRecord{ID: fmt.Sprintf("page-%04d", i), Title: "分页任务", Status: "open", Assignee: "alice", Creator: "alice", CreatedAt: stamp, UpdatedAt: stamp, Metadata: map[string]any{"assignees": []string{"alice"}, "details": strings.Repeat("分页说明", 150)}})
		if err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 600 {
			t.Fatal("pagination did not terminate")
		}
		r := requestTaskStats(t, s, "/api/agent/tasks?limit=100&cursor="+url.QueryEscape(cursor), "alice", "boss")
		if r.Code != http.StatusOK {
			t.Fatalf("page status=%d: %s", r.Code, r.Body.String())
		}
		if r.Body.Len() > 14000 {
			t.Fatalf("page exceeds MCP context budget: %d bytes", r.Body.Len())
		}
		var p struct {
			Total    int              `json:"total"`
			Count    int              `json:"count"`
			HasMore  bool             `json:"has_more"`
			Next     string           `json:"next_cursor"`
			Complete bool             `json:"complete"`
			Tasks    []map[string]any `json:"tasks"`
		}
		if err := json.Unmarshal(r.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		if p.Total != 506 || p.Count != len(p.Tasks) || p.Complete {
			t.Fatalf("misleading completeness/counts: %s", r.Body.String())
		}
		for _, task := range p.Tasks {
			id, _ := task["id"].(string)
			if id == "" || seen[id] {
				t.Fatalf("missing/duplicate ID: %q", id)
			}
			if !strings.HasPrefix(id, "page-") && id != "task-a-owned" && id != "task-a-created" && id != "task-shared" {
				t.Fatalf("outside fixture scope: %q", id)
			}
			seen[id] = true
		}
		if !p.HasMore {
			if p.Next != "" {
				t.Fatal("last page has cursor")
			}
			break
		}
		if p.Next == "" || p.Next == cursor || p.Count == 0 {
			t.Fatal("cursor does not advance")
		}
		cursor = p.Next
	}
	if len(seen) != 506 {
		t.Fatalf("retrieved %d tasks, want 506", len(seen))
	}
}

func TestAgentTaskListUsesLiveScopeBeforePagination(t *testing.T) {
	s := newTaskStatsACLTestService(t)
	for _, tc := range []struct {
		actor, query  string
		status, total int
	}{
		{"alice", "", 200, 3}, {"manager-a", "", 200, 3}, {"boss", "", 200, 4},
		{"manager-a", "?assignee=alice", 200, 2},
		{"alice", "?assignee=bob", 403, 0}, {"manager-a", "?creator=manager-b", 403, 0},
		{"boss", "?assignee=outsider", 403, 0}, {"alice", "?scope=sent&creator=bob", 403, 0},
		{"alice", "?cursor=invalid", 400, 0},
	} {
		r := requestTaskStats(t, s, "/api/agent/tasks"+tc.query, tc.actor, "boss")
		if r.Code != tc.status {
			t.Errorf("%s %s status=%d want=%d: %s", tc.actor, tc.query, r.Code, tc.status, r.Body.String())
			continue
		}
		if tc.status != 200 {
			continue
		}
		var p struct {
			Total    int  `json:"total"`
			Complete bool `json:"complete"`
			HasMore  bool `json:"has_more"`
		}
		if err := json.Unmarshal(r.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		if p.Total != tc.total || !p.Complete || p.HasMore {
			t.Errorf("%s %s: %s", tc.actor, tc.query, r.Body.String())
		}
	}
	if _, err := s.db.Exec(`DELETE FROM role_permissions`); err != nil {
		t.Fatal(err)
	}
	r := requestTaskStats(t, s, "/api/agent/tasks", "alice", "boss")
	if r.Code != http.StatusForbidden {
		t.Fatalf("revoked read permission status=%d", r.Code)
	}
}
