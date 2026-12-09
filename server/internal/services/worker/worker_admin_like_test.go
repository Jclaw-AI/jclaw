package worker

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func TestWorkerAdminLikeIdentityRecognizesBossAndSuperAdmin(t *testing.T) {
	cases := []struct {
		roles string
		want  bool
	}{
		{"boss", true},
		{"super_admin", true},
		{"system_admin", true},
		{"ceo", true},
		{"manager", true},
		{"boss system_admin", true},
		{"BOSS", true},
		{"member", false},
		{"", false},
		{"employee", false},
		{"lead", false},

		{"admin", false},
	}
	s := &Service{}
	for _, c := range cases {
		got := s.workerAdminLikeIdentity(context.Background(), requestauth.Identity{Roles: c.roles})
		if got != c.want {
			t.Errorf("workerAdminLikeIdentity(roles=%q) = %v, want %v", c.roles, got, c.want)
		}
	}
}

func TestWorkerCapabilityTiers(t *testing.T) {
	s := &Service{}
	ctx := context.Background()
	if s.workerIdentityHasCapability(ctx, requestauth.Identity{Roles: "manager"}, workerCapabilityCompanyWide) {
		t.Fatal("manager 不得是 company-wide(部长跨部门口子)")
	}
	if !s.workerIdentityHasCapability(ctx, requestauth.Identity{Roles: "manager"}, workerCapabilityAssignTasks) {
		t.Fatal("manager 应可派任务")
	}
	if !s.workerIdentityHasCapability(ctx, requestauth.Identity{Roles: "boss"}, workerCapabilityCompanyWide) {
		t.Fatal("boss 应是 company-wide")
	}
	if s.workerIdentityHasCapability(ctx, requestauth.Identity{Roles: "member"}, workerCapabilityAssignTasks) {
		t.Fatal("member 不得派任务")
	}
}

func TestWorkerAdminLikeRejectsForgedHeaders(t *testing.T) {
	s := &Service{config: Config{SessionSecret: "sekret"}}
	req := httptest.NewRequest("GET", "/api/plan/pool?roles=system_admin", nil)
	req.Header.Set("X-JClaw-Roles", "system_admin")
	req.Header.Set("X-User-Roles", "system_admin")
	req.Header.Set("X-JClaw-Is-Admin", "true")
	if s.workerAdminLike(req) {
		t.Fatal("伪造 X-JClaw-Roles/X-User-Roles/?roles=/X-JClaw-Is-Admin 不得拿到管理视角")
	}
	if s.workerCanAssignTasks(req) {
		t.Fatal("伪造头不得拿到派单能力")
	}
	if s.workerCompanyWideLike(req) {
		t.Fatal("伪造头不得拿到全公司视角")
	}
}
