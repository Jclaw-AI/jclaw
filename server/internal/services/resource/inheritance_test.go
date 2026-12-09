package resource

import "testing"

func TestInheritResolution(t *testing.T) {
	alice := resourcePrincipal{Username: "alice", Active: true}
	carol := resourcePrincipal{Username: "carol", Active: true}

	folders := []FolderRecord{
		{ID: "fld-team", Owner: "alice", Visibility: "team", ACL: map[string]any{"users": []any{"carol"}}},
		{ID: "fld-child", Owner: "alice", ParentID: "fld-team", Visibility: visibilityInherit},
		{ID: "fld-priv", Owner: "alice", Visibility: "private"},
	}
	rr := newACLResolver(folders)

	res := ResourceRecord{Owner: "alice", Visibility: visibilityInherit, FolderID: "fld-team"}
	if !rr.canReadResolved(res, carol) {
		t.Fatal("carol should read inherit-resource under team folder")
	}

	if !rr.canReadResolved(res, alice) {
		t.Fatal("owner should always read own resource")
	}

	if !rr.canReadFolderResolved(folders[1], carol) {
		t.Fatal("carol should read inherit child folder (resolves up to team)")
	}

	privRes := ResourceRecord{Owner: "alice", Visibility: visibilityInherit, FolderID: "fld-priv"}
	if rr.canReadResolved(privRes, carol) {
		t.Fatal("carol must not read inherit-resource under private folder")
	}

	rootRes := ResourceRecord{Owner: "alice", Visibility: visibilityInherit, FolderID: ""}
	if rr.canReadResolved(rootRes, carol) {
		t.Fatal("root inherit must resolve to private")
	}

	override := ResourceRecord{Owner: "alice", Visibility: "public", FolderID: "fld-priv"}
	if !rr.canReadResolved(override, carol) {
		t.Fatal("explicit public on resource should override private folder")
	}
}

func TestAgentFolderReadContractPreservesInheritedPrivateACL(t *testing.T) {
	owner := resourcePrincipal{Username: "alice", Active: true}
	unrelated := resourcePrincipal{Username: "bob", Active: true}
	folders := []FolderRecord{
		{ID: "private-parent", Owner: "alice", Visibility: "private"},
		{ID: "inherited-child", Owner: "alice", ParentID: "private-parent", Visibility: visibilityInherit},
	}
	resolver := newACLResolver(folders)
	if !resolver.canReadFolderResolved(folders[1], owner) {
		t.Fatal("owner must read inherited child folder")
	}
	if resolver.canReadFolderResolved(folders[1], unrelated) {
		t.Fatal("unrelated principal must not read a child inheriting private ACL")
	}
}

func TestInheritCycleGuard(t *testing.T) {

	folders := []FolderRecord{
		{ID: "a", Owner: "x", ParentID: "b", Visibility: visibilityInherit},
		{ID: "b", Owner: "x", ParentID: "a", Visibility: visibilityInherit},
	}
	rr := newACLResolver(folders)
	scope := rr.folderScope("a")
	if scope.Visibility != "private" {
		t.Fatalf("cycle should resolve to private, got %q", scope.Visibility)
	}
}
