package authz

import "testing"

func TestCompanyViewAllIsInCatalog(t *testing.T) {
	for _, p := range Permissions() {
		if p.Key == "org.company.view_all" {
			if p.Service != "people" {
				t.Fatalf("service = %q, want people", p.Service)
			}
			return
		}
	}
	t.Fatal("权限目录缺 org.company.view_all")
}

func TestCompanyViewAllIsNotARoleDefault(t *testing.T) {
	for _, role := range Roles() {
		if role.Key == "super_admin" {
			continue
		}
		for _, key := range DefaultPermissionsForRole(role.Key) {
			if key == "org.company.view_all" {
				t.Fatalf("角色 %s 默认带了 org.company.view_all —— 取消勾选会被重灌;ceo 带上则子公司社长看全集团", role.Key)
			}
		}
	}
}
