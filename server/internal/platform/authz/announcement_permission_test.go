package authz

import "testing"

func TestAnnouncementPublishIsCatalogOnlyNotDefaultGranted(t *testing.T) {
	const key = "announcement.publish"

	found := false
	for _, permission := range Permissions() {
		if permission.Key == key {
			found = true
			if permission.Service != "worker" {
				t.Errorf("%s 应挂在 worker 服务下, got=%s", key, permission.Service)
			}
		}
	}
	if !found {
		t.Fatalf("%s 不在 permissionCatalog 里——后台勾不到它", key)
	}

	for role := range defaultRolePermissions {
		if role == "super_admin" {
			continue
		}
		for _, granted := range DefaultPermissionsForRoles([]string{role}) {
			if granted == key {
				t.Errorf("角色 %s 默认带了 %s——后台取消勾选会被 SeedDefaults 重灌回来", role, key)
			}
		}
	}

	superAdmin := false
	for _, granted := range DefaultPermissionsForRoles([]string{"super_admin"}) {
		if granted == key {
			superAdmin = true
		}
	}
	if !superAdmin {
		t.Errorf("super_admin 应通过 allPermissionKeysExcept 自动获得 %s", key)
	}

	memberDefaults := DefaultPermissionsForRoles([]string{"member"})
	if len(memberDefaults) == 0 {
		t.Fatal("member 默认权限为空——这条用例会空转，判定无效")
	}
}
