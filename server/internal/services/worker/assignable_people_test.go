package worker

import (
	"context"
	"database/sql"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func TestListTaskAssignablePeopleScopesTestPrincipalsToCohortAndPermission(t *testing.T) {
	db := newAssignmentScopeTestDB(t)
	svc := &Service{db: db}
	identity := requestauth.Identity{Username: "zhangsan"}

	people, err := svc.listTaskAssignablePeople(context.Background(), identity, taskCreateAuthorization{
		CanCreate: true, CanAssignAll: true,
	}, "lisi", 10)
	if err != nil {
		t.Fatalf("list all assignable cohort people: %v", err)
	}
	if len(people) != 1 || people[0].Username != "lisi" || people[0].DisplayName != "李四" {
		t.Fatalf("people = %#v, want only lisi with minimal identity", people)
	}

	people, err = svc.listTaskAssignablePeople(context.Background(), identity, taskCreateAuthorization{
		CanCreate: true, CanAssignSelf: true,
	}, "", 10)
	if err != nil {
		t.Fatalf("list self assignable people: %v", err)
	}
	if len(people) != 1 || people[0].Username != "zhangsan" {
		t.Fatalf("self-scoped people = %#v, want only zhangsan", people)
	}
}

func TestTaskTargetsStayWithinEmployeeOrTestPrincipalBoundary(t *testing.T) {
	db := newAssignmentScopeTestDB(t)
	svc := &Service{db: db}

	for _, tc := range []struct {
		name   string
		actor  string
		target string
		want   bool
	}{
		{name: "same test cohort", actor: "zhangsan", target: "lisi", want: true},
		{name: "different test cohort", actor: "zhangsan", target: "other-test", want: false},
		{name: "test cannot assign employee", actor: "zhangsan", target: "employee-one", want: false},
		{name: "employee cannot assign test", actor: "employee-one", target: "lisi", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := svc.taskTargetsWithinPrincipalBoundary(context.Background(), tc.actor, []string{tc.target})
			if err != nil {
				t.Fatalf("check principal boundary: %v", err)
			}
			if got != tc.want {
				t.Fatalf("allowed = %v, want %v", got, tc.want)
			}
		})
	}
}

func newAssignmentScopeTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, stmt := range []string{
		`CREATE TABLE users (id text PRIMARY KEY, username text NOT NULL, display_name text NOT NULL, status text NOT NULL, principal_type text NOT NULL, metadata text NOT NULL)`,
		`CREATE TABLE employee_profiles (user_id text PRIMARY KEY, active boolean NOT NULL)`,
		`INSERT INTO users VALUES
			('u-zhangsan', 'zhangsan', '张三', 'active', 'test', '{"test_cohort":"acceptance-a"}'),
			('u-lisi', 'lisi', '李四', 'active', 'test', '{"test_cohort":"acceptance-a"}'),
			('u-other', 'other-test', '其他测试账号', 'active', 'test', '{"test_cohort":"acceptance-b"}'),
			('u-employee', 'employee-one', '员工一', 'active', 'employee', '{}')`,
		`INSERT INTO employee_profiles VALUES ('u-zhangsan', true), ('u-lisi', true), ('u-other', true), ('u-employee', true)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("exec fixture: %v", err)
		}
	}
	return db
}
