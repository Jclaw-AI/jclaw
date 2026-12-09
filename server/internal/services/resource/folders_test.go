package resource

import (
	"strings"
	"testing"
)

func TestResourceFolderIDSync(t *testing.T) {

	r := normalizeResource(ResourceRecord{FolderID: "fld-1"})
	if r.FolderID != "fld-1" || r.Metadata["folder_id"] != "fld-1" {
		t.Fatalf("create sync: id=%q meta=%v", r.FolderID, r.Metadata["folder_id"])
	}

	r2 := normalizeResource(ResourceRecord{Metadata: map[string]any{"folder_id": "fld-2"}})
	if r2.FolderID != "fld-2" {
		t.Fatalf("scan sync: %q", r2.FolderID)
	}

	cur := normalizeResource(ResourceRecord{FolderID: "fld-3"})
	moved := applyResourcePatch(cur, map[string]any{"folder_id": "fld-9"})
	if moved.FolderID != "fld-9" || moved.Metadata["folder_id"] != "fld-9" {
		t.Fatalf("move: %q meta=%v", moved.FolderID, moved.Metadata["folder_id"])
	}

	cleared := applyResourcePatch(cur, map[string]any{"folder_id": ""})
	if cleared.FolderID != "" {
		t.Fatalf("clear FolderID: %q", cleared.FolderID)
	}
	if _, has := cleared.Metadata["folder_id"]; has {
		t.Fatalf("clear metadata: still %v", cleared.Metadata["folder_id"])
	}
}

func TestFolderAsResourceACL(t *testing.T) {
	f := FolderRecord{Owner: "alice", Visibility: "private"}
	rec := folderAsResource(f)
	if rec.Owner != "alice" || rec.Visibility != "private" || rec.ACL == nil {
		t.Fatalf("adapter: %+v", rec)
	}

	if !canReadResource(rec, resourcePrincipal{Username: "alice", Active: true}) {
		t.Fatal("owner should read own private folder")
	}
	if canReadResource(rec, resourcePrincipal{Username: "carol", Active: true}) {
		t.Fatal("carol should not read alice's private folder")
	}

	pub := folderAsResource(FolderRecord{Owner: "alice", Visibility: "public"})
	if !canReadResource(pub, resourcePrincipal{Username: "carol", Active: true}) {
		t.Fatal("public folder should be readable by others")
	}
}

func TestNewFolderID(t *testing.T) {
	if id := newFolderID(); !strings.HasPrefix(id, "fld-") {
		t.Fatalf("newFolderID=%q", id)
	}
}
