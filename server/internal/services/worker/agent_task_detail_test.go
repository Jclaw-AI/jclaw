package worker

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestAgentTaskDetailUsesLiveObjectScopeAndPreservesFields(t *testing.T) {
	s := newTaskStatsACLTestService(t)
	_, _, err := s.tasks.Update(context.Background(), "task-a-owned", map[string]any{"description": "ALPHA-713", "priority": "high", "due_at": "2099-12-31T09:00:00+09:00"})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		actor, id string
		status    int
	}{
		{"alice", "task-a-owned", http.StatusOK},
		{"alice", "task-b", http.StatusNotFound},
		{"manager-a", "task-a-owned", http.StatusOK},
		{"manager-a", "task-b", http.StatusNotFound},
		{"boss", "task-b", http.StatusOK},
		{"boss", "task-external", http.StatusNotFound},
		{"boss", "missing", http.StatusNotFound},
	}
	for _, c := range cases {
		r := requestTaskStats(t, s, "/api/agent/tasks/"+c.id, c.actor, "boss")
		if r.Code != c.status {
			t.Errorf("actor=%s id=%s status=%d body=%s", c.actor, c.id, r.Code, r.Body.String())
		}
		if c.id == "task-a-owned" && c.status == http.StatusOK {
			for _, field := range []string{"ALPHA-713", "high", "2099-12-31"} {
				if !strings.Contains(r.Body.String(), field) {
					t.Errorf("missing %s: %s", field, r.Body.String())
				}
			}
		}
	}
}
