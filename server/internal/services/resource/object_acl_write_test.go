package resource

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func newObjectACLWriteTestService(t *testing.T) (*Service, sqlmock.Sqlmock) {
	t.Helper()
	dir := t.TempDir()
	svc, err := New(Config{
		ResourcesFile: filepath.Join(dir, "resources.json"), SystemDocsFile: filepath.Join(dir, "system-docs.json"),
		LibraryDir: filepath.Join(dir, "library"), FileRecordsFile: filepath.Join(dir, "files.json"),
		SessionSecret: "test-secret", FileServiceToken: "test-file-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	mock.MatchExpectationsInOrder(false)
	svc.db = db
	return svc, mock
}

func expectPrivateAliceFolderLookup(mock sqlmock.Sqlmock) {
	now := time.Now().UTC()
	columns := []string{"id", "name", "owner", "parent_id", "visibility", "acl", "created_at", "updated_at"}
	mock.ExpectQuery("FROM resource_folders WHERE id = \\$1").WithArgs("fld-alice-private").
		WillReturnRows(sqlmock.NewRows(columns).AddRow("fld-alice-private", "Alice private", "alice", "", "private", `{}`, now, now))
	mock.ExpectQuery("FROM resource_folders ORDER BY lower\\(name\\)").
		WillReturnRows(sqlmock.NewRows(columns).AddRow("fld-alice-private", "Alice private", "alice", "", "private", `{}`, now, now))
}

func objectACLRequest(t *testing.T, handler http.Handler, method, path, body, username string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	addResourceWebSession(t, req, username, "")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	return res
}

func TestCrossOwnerFolderWritesAreConcealedBeforeSideEffects(t *testing.T) {
	svc, mock := newObjectACLWriteTestService(t)
	handler := svc.Routes()

	created, err := svc.store.Create(context.Background(), ResourceRecord{
		ID: "bob-owned", Type: resourceTypeArticle, Title: "Bob owned", Owner: "bob", Visibility: "private",
		Payload: map[string]any{"format": "markdown", "content_text": "before"},
	})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name, method, path, body string
	}{
		{"create resource", http.MethodPost, "/api/resources", `{"title":"Denied","type":"article","folder_id":"fld-alice-private"}`},
		{"move resource", http.MethodPatch, "/api/resources/" + created.ID, `{"folder_id":"fld-alice-private"}`},
		{"create folder", http.MethodPost, "/api/resource-folders", `{"name":"Denied child","parent_id":"fld-alice-private"}`},
		{"upload resource", http.MethodPost, "/api/library/documents", `{"title":"Denied upload","filename":"denied.txt","mime":"text/plain","base64":"ZGVuaWVk","folder_id":"fld-alice-private"}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			expectPrivateAliceFolderLookup(mock)
			res := objectACLRequest(t, handler, test.method, test.path, test.body, "bob")
			if res.Code != http.StatusNotFound || !strings.Contains(res.Body.String(), `"error":"not found"`) {
				t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
			}
		})
	}

	unchanged, found, err := svc.store.Get(context.Background(), created.ID)
	if err != nil || !found || unchanged.FolderID != "" {
		t.Fatalf("owned resource changed through denied move: found=%t record=%+v err=%v", found, unchanged, err)
	}
	resources, err := svc.store.List(context.Background(), ResourceFilter{})
	if err != nil || len(resources) != 1 {
		t.Fatalf("denied create/upload left resources: count=%d err=%v", len(resources), err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("denied folder writes reached unexpected SQL: %v", err)
	}
}

func TestCrossOwnerResourceAndRowMutationsStayConcealed(t *testing.T) {
	svc, mock := newObjectACLWriteTestService(t)
	handler := svc.Routes()
	article, err := svc.store.Create(context.Background(), ResourceRecord{
		ID: "alice-article", Type: resourceTypeArticle, Title: "Alice article", Owner: "alice", Visibility: "private",
		Payload: map[string]any{"format": "markdown", "content_text": "before"},
	})
	if err != nil {
		t.Fatal(err)
	}
	table, err := svc.store.Create(context.Background(), ResourceRecord{
		ID: "alice-table", Type: resourceTypeTable, Title: "Alice table", Owner: "alice", Visibility: "private",
		Payload: map[string]any{"row_storage": true, "columns": []any{map[string]any{"key": "name", "label": "Name", "type": "text"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	row, err := svc.rows.Create(context.Background(), TableRow{ResourceID: table.ID, Data: map[string]any{"name": "before"}, CreatedBy: "alice"})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct{ name, method, path, body string }{
		{"update resource", http.MethodPatch, "/api/resources/" + article.ID, `{"summary":"denied"}`},
		{"delete resource", http.MethodDelete, "/api/resources/" + article.ID, ``},
		{"create row", http.MethodPost, "/api/resources/" + table.ID + "/rows", `{"data":{"name":"denied"}}`},
		{"update row", http.MethodPatch, "/api/resources/" + table.ID + "/rows/" + row.ID, `{"data":{"name":"denied"}}`},
		{"delete row", http.MethodDelete, "/api/resources/" + table.ID + "/rows/" + row.ID, ``},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			res := objectACLRequest(t, handler, test.method, test.path, test.body, "bob")
			if res.Code != http.StatusNotFound {
				t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
			}
		})
	}
	storedArticle, found, _ := svc.store.Get(context.Background(), article.ID)
	if !found || storedArticle.Summary != "" {
		t.Fatalf("article mutated: %+v found=%t", storedArticle, found)
	}
	page, err := svc.rows.List(context.Background(), table.ID, RowQuery{Limit: 10})
	if err != nil || len(page.Rows) != 1 || page.Rows[0].Data["name"] != "before" {
		t.Fatalf("rows mutated: %+v err=%v", page.Rows, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
