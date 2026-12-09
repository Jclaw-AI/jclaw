package authz

import "testing"

func TestHolidayReadIsASeparateHumanRoleDefault(t *testing.T) {
	for _, role := range []string{"super_admin", "boss", "ceo", "manager", "member"} {
		if !contains(DefaultPermissionsForRole(role), "admin.holidays.read") {
			t.Fatalf("role %q is missing admin.holidays.read", role)
		}
	}
	if contains(DefaultPermissionsForRole("bot"), "admin.holidays.read") {
		t.Fatal("non-interactive bot unexpectedly received the human holiday calendar")
	}
	for _, role := range []string{"boss", "ceo", "manager", "member"} {
		if contains(DefaultPermissionsForRole(role), "admin.system.write") {
			t.Fatalf("role %q gained admin.system.write with holiday read", role)
		}
	}
}
