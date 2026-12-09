package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestTaskStatsEnforcesMemberManagerAndBossObjectScope(t *testing.T) {
	svc := newTaskStatsACLTestService(t)

	member := requestTaskStats(t, svc, "/api/tasks/stats", "alice", "boss")
	assertTaskStats(t, member, http.StatusOK, 3, []string{"alice"}, []string{"bob", "manager-a", "outsider"})

	manager := requestTaskStats(t, svc, "/api/tasks/stats", "manager-a", "member")
	assertTaskStats(t, manager, http.StatusOK, 3, []string{"alice", "manager-a"}, []string{"bob", "manager-b", "outsider"})

	boss := requestTaskStats(t, svc, "/api/tasks/stats", "boss", "member")
	assertTaskStats(t, boss, http.StatusOK, 4, []string{"alice", "bob", "manager-a"}, []string{"disabled-user", "outsider"})
}

func TestTaskStatsRejectsExplicitCrossEmployeeAndOrganizationTargets(t *testing.T) {
	svc := newTaskStatsACLTestService(t)
	tests := []struct {
		name     string
		username string
		path     string
	}{
		{name: "member other employee", username: "alice", path: "/api/tasks/stats?assignee=bob"},
		{name: "member scope cannot overwrite target", username: "alice", path: "/api/tasks/stats?scope=sent&creator=bob"},
		{name: "manager other department", username: "manager-a", path: "/api/tasks/stats?creator=manager-b"},
		{name: "manager cross department participant", username: "manager-a", path: "/api/tasks/stats?participants=alice,bob"},
		{name: "boss outside organization", username: "boss", path: "/api/tasks/stats?assignee=outsider"},
		{name: "boss inactive existing employee", username: "boss", path: "/api/tasks/stats?assignee=disabled-user"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := requestTaskStats(t, svc, test.path, test.username, "boss")
			if response.Code != http.StatusForbidden {
				t.Fatalf("status=%d want=%d body=%s", response.Code, http.StatusForbidden, response.Body.String())
			}
		})
	}
}

func TestTaskStatsAllowsNarrowerTargetsInsideAuthoritativeScope(t *testing.T) {
	svc := newTaskStatsACLTestService(t)

	manager := requestTaskStats(t, svc, "/api/tasks/stats?assignee=alice", "manager-a", "member")
	assertTaskStats(t, manager, http.StatusOK, 2, []string{"alice"}, []string{"bob", "outsider"})

	boss := requestTaskStats(t, svc, "/api/tasks/stats?assignee=bob", "boss", "member")
	assertTaskStats(t, boss, http.StatusOK, 2, []string{"alice", "bob"}, []string{"outsider"})
}

func newTaskStatsACLTestService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	tasks := []string{
		`{"id":"task-a-owned","message":"A owned","status":"open","assignees":["alice"],"created_by":"manager-a","created_at":"2026-08-20T01:00:00Z"}`,
		`{"id":"task-a-created","message":"A created","status":"done","assignees":["manager-a"],"created_by":"alice","created_at":"2026-08-20T02:00:00Z","completed_at":"2026-08-21T02:00:00Z"}`,
		`{"id":"task-b","message":"B owned","status":"open","assignees":["bob"],"created_by":"manager-b","created_at":"2026-08-20T03:00:00Z"}`,
		`{"id":"task-shared","message":"Shared","status":"open","assignees":["alice","bob"],"created_by":"manager-a","created_at":"2026-08-20T04:00:00Z"}`,
		`{"id":"task-external","message":"External","status":"open","assignees":["outsider"],"created_by":"outsider","created_at":"2026-08-20T05:00:00Z"}`,
		`{"id":"task-disabled","message":"Disabled","status":"open","assignees":["disabled-user"],"created_by":"disabled-user","created_at":"2026-08-20T06:00:00Z"}`,
	}
	svc, err := New(Config{
		TasksFile:     filepath.Join(dir, "tasks.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, rawTask := range tasks {
		var task map[string]any
		if err := json.Unmarshal([]byte(rawTask), &task); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.tasks.Create(context.Background(), taskRecordFromLegacy(task)); err != nil {
			t.Fatal(err)
		}
	}
	svc.db = newTaskStatsACLTestDB(t)
	return svc
}

func newTaskStatsACLTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	statements := []string{
		`CREATE TABLE users (id text PRIMARY KEY, username text NOT NULL, status text NOT NULL DEFAULT 'active', mattermost_user_id text, principal_type text NOT NULL DEFAULT 'employee', metadata text NOT NULL DEFAULT '{}')`,
		`CREATE TABLE roles (id text PRIMARY KEY, key text NOT NULL)`,
		`CREATE TABLE permissions (id text PRIMARY KEY, key text NOT NULL)`,
		`CREATE TABLE user_roles (user_id text NOT NULL, role_id text NOT NULL)`,
		`CREATE TABLE role_permissions (role_id text NOT NULL, permission_id text NOT NULL)`,
		`CREATE TABLE user_permission_overrides (user_id text NOT NULL, permission_id text NOT NULL, effect text NOT NULL)`,
		`CREATE TABLE departments (id text PRIMARY KEY, name text NOT NULL, parent_department_id text)`,
		`CREATE TABLE employee_profiles (user_id text PRIMARY KEY, department_id text, active boolean NOT NULL DEFAULT true)`,
		`INSERT INTO roles (id,key) VALUES ('r-member','member'),('r-manager','manager'),('r-boss','boss')`,
		`INSERT INTO permissions (id,key) VALUES ('p-read','worker.task.read')`,
		`INSERT INTO role_permissions (role_id,permission_id) VALUES ('r-member','p-read'),('r-manager','p-read'),('r-boss','p-read')`,
		`INSERT INTO departments (id,name,parent_department_id) VALUES ('d-root','Company',NULL),('d-a','A','d-root'),('d-a-child','A Child','d-a'),('d-b','B','d-root')`,
		`INSERT INTO users (id,username,status) VALUES ('u-boss','boss','active'),('u-ma','manager-a','active'),('u-alice','alice','active'),('u-mb','manager-b','active'),('u-bob','bob','active'),('u-disabled','disabled-user','disabled')`,
		`INSERT INTO employee_profiles (user_id,department_id,active) VALUES ('u-boss','d-root',true),('u-ma','d-a',true),('u-alice','d-a-child',true),('u-mb','d-b',true),('u-bob','d-b',true),('u-disabled','d-a',true)`,
		`INSERT INTO user_roles (user_id,role_id) VALUES ('u-boss','r-boss'),('u-ma','r-manager'),('u-alice','r-member'),('u-mb','r-manager'),('u-bob','r-member')`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("setup task stats ACL database: %v", err)
		}
	}
	return db
}

func requestTaskStats(t *testing.T, svc *Service, path, username, sessionRole string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	addWorkerWebSession(t, request, username, sessionRole)
	response := httptest.NewRecorder()
	svc.Routes().ServeHTTP(response, request)
	return response
}

func assertTaskStats(t *testing.T, response *httptest.ResponseRecorder, status, total int, included, excluded []string) {
	t.Helper()
	if response.Code != status {
		t.Fatalf("status=%d want=%d body=%s", response.Code, status, response.Body.String())
	}
	var body struct {
		Total  int               `json:"total"`
		People []taskPersonStats `json:"people"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Total != total {
		t.Fatalf("total=%d want=%d body=%s", body.Total, total, response.Body.String())
	}
	people := map[string]bool{}
	for _, person := range body.People {
		people[person.Username] = true
	}
	for _, username := range included {
		if !people[username] {
			t.Fatalf("people=%v missing=%s", people, username)
		}
	}
	for _, username := range excluded {
		if people[username] {
			t.Fatalf("people=%v leaked=%s", people, username)
		}
	}
}
