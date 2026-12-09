package resource

import "testing"

func TestBossDoesNotReadOthersPrivateResources(t *testing.T) {
	private := ResourceRecord{Owner: "alice", Visibility: "private"}

	for _, role := range []string{"boss", "ceo"} {
		principal := resourcePrincipal{Username: "han", Roles: []string{role}, Active: true, TeamReadAll: true}
		if canReadResource(private, principal) {
			t.Errorf("%s must not read another member's private resource", role)
		}
		if canEditResource(private, principal) {
			t.Errorf("%s must not edit another member's private resource", role)
		}
		if canRevealResource(private, principal) {
			t.Errorf("%s must not reveal another member's private credential", role)
		}
	}

	member := resourcePrincipal{Username: "bob", Roles: []string{"member"}, Active: true}
	if canReadResource(private, member) {
		t.Fatal("member must not read another member's private resource")
	}

	inactiveBoss := resourcePrincipal{Username: "han", Roles: []string{"boss"}, Active: false}
	if canReadResource(private, inactiveBoss) {
		t.Fatal("inactive boss must not read resources")
	}
}

func TestExplicitACLStillAllowsCredentialReveal(t *testing.T) {
	shared := ResourceRecord{
		Owner:      "alice",
		Visibility: "private",
		ACL:        map[string]any{"roles": []string{"ceo"}},
	}
	ceo := resourcePrincipal{Username: "han", Roles: []string{"ceo"}, Active: true}
	if !canRevealResource(shared, ceo) {
		t.Fatal("explicit read ACL should continue to allow credential reveal")
	}

	for _, broad := range []ResourceRecord{
		{Owner: "alice", Visibility: "company"},
		{Owner: "alice", Visibility: "public"},
		{Owner: "alice", Visibility: "private", ACL: map[string]any{"public": true}},
	} {
		if canRevealResource(broad, resourcePrincipal{Username: "bob", Roles: []string{"member"}, Active: true}) {
			t.Fatal("broad visibility must not allow credential reveal")
		}
	}
}
