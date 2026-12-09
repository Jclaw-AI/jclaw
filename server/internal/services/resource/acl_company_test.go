package resource

import "testing"

func TestCompanyVisibilityReadableByActiveNonOwner(t *testing.T) {
	other := resourcePrincipal{Username: "carol", Active: true}

	company := ResourceRecord{Owner: "alice", Visibility: "company"}
	if !canReadResource(company, other) {
		t.Fatal("company-visibility resource must be readable by any active non-owner (全公司可见)")
	}

	private := ResourceRecord{Owner: "alice", Visibility: "private"}
	if canReadResource(private, other) {
		t.Fatal("private must NOT be readable by non-owner")
	}

	inactive := resourcePrincipal{Username: "dave", Active: false}
	if canReadResource(company, inactive) {
		t.Fatal("inactive principal must not read anything")
	}

	companyFolder := folderAsResource(FolderRecord{Owner: "alice", Visibility: "company"})
	if !canReadResource(companyFolder, other) {
		t.Fatal("company folder must be readable so others can create subfolders under it")
	}

	if canEditResource(company, other) {
		t.Fatal("company visibility grants read only, not edit")
	}
}

func TestSharedWithPayloadGrantsRead(t *testing.T) {
	record := ResourceRecord{
		ID: "ds-1", Type: "table", Title: "t", Owner: "tanaka", Visibility: "private",
		ACL:     map[string]any{"editors": []any{"min"}},
		Payload: map[string]any{"row_storage": true, "shared_with": []any{"aki", "min"}},
	}
	if !canReadResource(record, resourcePrincipal{Username: "aki", Active: true}) {
		t.Fatal("shared_with member should read")
	}
	if canReadResource(record, resourcePrincipal{Username: "zhang", Active: true}) {
		t.Fatal("non-member must not read private dataset")
	}
}
