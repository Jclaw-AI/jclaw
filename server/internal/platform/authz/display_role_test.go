package authz

import "testing"

func TestDisplayRoleFor(t *testing.T) {
	cases := []struct {
		roles []string
		names map[string]string
		want  string
	}{
		{[]string{"super_admin"}, nil, "super_admin/超级管理员"},
		{[]string{"system_user", "member", "super_admin"}, nil, "super_admin/超级管理员"},
		{[]string{"system_user", "system_admin"}, nil, "super_admin/超级管理员"},
		{[]string{"BOSS"}, map[string]string{"boss": "社长"}, "boss/社长"},
		{[]string{"manager"}, map[string]string{"manager": "  "}, "manager/主管"},
		{[]string{"member", "sales_lead"}, map[string]string{"sales_lead": "销售组长"}, "sales_lead/销售组长"},
		{[]string{"sales_lead"}, nil, "sales_lead/sales_lead"},
		{nil, nil, "member/普通员工"},
		{[]string{"system_user"}, nil, "member/普通员工"},
	}
	for _, tc := range cases {
		got := DisplayRoleFor(tc.roles, tc.names)
		if got.Key+"/"+got.Label != tc.want {
			t.Errorf("DisplayRoleFor(%v) = %s/%s, want %s", tc.roles, got.Key, got.Label, tc.want)
		}
	}
}

func TestRoleNamesFromJSON(t *testing.T) {
	if got := RoleNamesFromJSON(`{"Super_Admin":"超级管理员"}`); got["super_admin"] != "超级管理员" {
		t.Fatalf("names = %#v", got)
	}
	for _, raw := range []string{"", "null", "{bad"} {
		if got := RoleNamesFromJSON(raw); got != nil {
			t.Fatalf("RoleNamesFromJSON(%q) = %#v, want nil", raw, got)
		}
	}
}
