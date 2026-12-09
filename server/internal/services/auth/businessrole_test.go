package auth

import "testing"

func TestMergeBusinessRole(t *testing.T) {
	cases := []struct {
		name string
		sys  string
		emp  string
		want string
	}{
		{"ceo 并入系统角色", "system_user system_admin", "ceo", "system_user system_admin ceo"},
		{"manager 并入", "system_user", "manager", "system_user manager"},
		{"无业务角色按 member", "system_user", "", "system_user member"},
		{"已有 member 去重", "system_user member", "member", "system_user member"},
		{"大小写归一", "system_user", "CEO", "system_user ceo"},
		{"系统角色为空", "", "ceo", "ceo"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := mergeBusinessRole(tc.sys, tc.emp); got != tc.want {
				t.Fatalf("mergeBusinessRole(%q, %q) = %q, want %q", tc.sys, tc.emp, got, tc.want)
			}
		})
	}
}
