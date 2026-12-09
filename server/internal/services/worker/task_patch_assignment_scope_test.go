package worker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTaskPatchAssignmentRechecksTargetScopeBeforeMutation(t *testing.T) {
	for _, tc := range []struct {
		name, actor, targets string
		want                 int
	}{
		{"member keeps own", "alice", `["alice"]`, 200},
		{"member cannot reassign", "alice", `["bob"]`, 403},
		{"manager self", "manager-a", `["manager-a"]`, 200},
		{"manager descendant", "manager-a", `["alice"]`, 200},
		{"manager other team", "manager-a", `["bob"]`, 403},
		{"boss employee", "boss", `["bob"]`, 200},
		{"boss unknown", "boss", `["unknown-target"]`, 403},
		{"boss inactive", "boss", `["disabled-user"]`, 403},
		{"employee to test", "boss", `["test-person"]`, 403},
		{"empty", "boss", `[]`, 400},
		{"mixed type", "boss", `["bob",42]`, 400},
		{"string", "boss", `"bob"`, 400},
		{"null", "boss", `null`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := newTaskStatsACLTestService(t)
			for _, stmt := range []string{
				`ALTER TABLE employee_profiles ADD COLUMN reports_to_user_id text`,
				`UPDATE employee_profiles SET reports_to_user_id='u-ma' WHERE user_id='u-alice'`,
				`INSERT INTO permissions(id,key) VALUES ('p-self','worker.task.assign_self'),('p-team','worker.task.assign_team'),('p-all','worker.task.assign_all')`,
				`INSERT INTO role_permissions(role_id,permission_id) VALUES ('r-member','p-self'),('r-manager','p-self'),('r-manager','p-team'),('r-boss','p-all')`,
				`INSERT INTO users(id,username,principal_type) VALUES ('u-test','test-person','test')`,
			} {
				if _, err := svc.db.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}

			_, err := svc.tasks.Create(context.Background(), TaskRecord{ID: "reassign-owned", Title: "Original", Creator: tc.actor, Assignee: tc.actor, Metadata: map[string]any{"assignees": []string{tc.actor}}, Status: "open"})
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPatch, "/api/tasks/reassign-owned", strings.NewReader(`{"assignees":`+tc.targets+`,"title":"Changed"}`))
			addWorkerWebSession(t, req, tc.actor, "member")
			response := httptest.NewRecorder()
			svc.Routes().ServeHTTP(response, req)
			if response.Code != tc.want {
				t.Fatalf("code=%d body=%s", response.Code, response.Body.String())
			}
			task, found, err := svc.tasks.Get(context.Background(), "reassign-owned")
			if err != nil || !found {
				t.Fatalf("readback found=%v err=%v", found, err)
			}
			if tc.want != 200 && (task.Title != "Original" || task.Assignee != tc.actor) {
				t.Fatalf("rejected patch mutated task: %+v", task)
			}
			if tc.want == 200 && task.Title != "Changed" {
				t.Fatalf("allowed patch did not apply: %+v", task)
			}
		})
	}
}

type concurrentTaskAssignmentStore struct{ TaskStore }

func (s concurrentTaskAssignmentStore) Update(ctx context.Context, id string, patch map[string]any) (TaskRecord, bool, error) {

	if _, _, err := s.TaskStore.Update(ctx, id, map[string]any{"assignees": []string{"charlie"}}); err != nil {
		return TaskRecord{}, false, err
	}
	return s.TaskStore.Update(ctx, id, patch)
}
func TestTaskPatchUnchangedAssigneePreservesConcurrentReassignment(t *testing.T) {
	svc := newTaskStatsACLTestService(t)
	_, err := svc.tasks.Create(context.Background(), TaskRecord{ID: "concurrent-edit", Title: "Original", Creator: "alice", Assignee: "bob", Status: "open", Metadata: map[string]any{"assignees": []string{"bob"}}})
	if err != nil {
		t.Fatal(err)
	}
	svc.tasks = concurrentTaskAssignmentStore{svc.tasks}
	req := httptest.NewRequest(http.MethodPatch, "/api/tasks/concurrent-edit", strings.NewReader(`{"assignees":["bob"],"title":"Changed"}`))
	addWorkerWebSession(t, req, "alice", "member")
	response := httptest.NewRecorder()
	svc.Routes().ServeHTTP(response, req)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"ok":true`) {
		t.Fatalf("code=%d body=%s", response.Code, response.Body.String())
	}
	task, found, err := svc.tasks.Get(context.Background(), "concurrent-edit")
	if err != nil || !found || task.Assignee != "charlie" || task.Title != "Changed" {
		t.Fatalf("lost concurrent assignment: task=%+v found=%v err=%v", task, found, err)
	}
}
