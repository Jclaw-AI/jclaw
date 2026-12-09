package resource

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func browserFileStatus(t *testing.T, handler http.Handler, fileID, username string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/resources/files/"+fileID, nil)
	addResourceWebSession(t, req, username, "")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	return res.Code
}

func TestBrowserUploadAssistantAttachmentIsOwnerOnly(t *testing.T) {
	svc, fake := newBrowserDirectTestService(t)
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("ETag", `"etag"`)
	}))
	defer store.Close()
	fake.putURL = store.URL
	handler := svc.Routes()
	upload := func(query string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/resources/files/upload"+query, strings.NewReader("租赁合同正文"))
		req.Header.Set("Content-Type", "text/plain")
		req.Header.Set("X-File-Name", "contract.txt")
		addResourceWebSession(t, req, "alice", "")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		var out struct {
			FileID string `json:"file_id"`
		}
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &out) != nil || out.FileID == "" {
			t.Fatalf("upload%s code=%d body=%s", query, res.Code, res.Body.String())
		}
		return out.FileID
	}

	private := upload("?scope=assistant-attachment")
	record, found, err := svc.files.GetFile(t.Context(), private)
	if err != nil || !found || record.ScopeType != "private" || record.Owner != "alice" || record.SourceModule != "assistant-attachment" {
		t.Fatalf("stored record %+v found=%v err=%v", record, found, err)
	}
	if code := browserFileStatus(t, handler, private, "alice"); code != http.StatusFound {
		t.Fatalf("owner read code=%d", code)
	}

	if code := browserFileStatus(t, handler, private, "bob"); code != http.StatusNotFound {
		t.Fatalf("other user read code=%d, want 404", code)
	}
	if code := browserFileStatus(t, handler, "fil_does_not_exist", "bob"); code != http.StatusNotFound {
		t.Fatalf("missing file code=%d", code)
	}

	if record, _, _ := svc.files.GetFile(t.Context(), upload("?scope=%20Assistant-Attachment%20")); record.ScopeType != "private" {
		t.Fatalf("scope is matched after sanitizing, got %q", record.ScopeType)
	}

	for _, query := range []string{"?scope=checkin", "?scope=reminder", "?scope=general", "?scope=task", "?scope=feedback", ""} {
		shared := upload(query)
		record, _, _ := svc.files.GetFile(t.Context(), shared)
		if record.ScopeType != "public" {
			t.Fatalf("upload%s scope_type=%q, want public", query, record.ScopeType)
		}
		if code := browserFileStatus(t, handler, shared, "bob"); code != http.StatusFound {
			t.Fatalf("upload%s other user read code=%d, want 302", query, code)
		}
	}
}

func TestBrowserPresignUploadAssistantAttachmentIsOwnerOnly(t *testing.T) {
	svc, fake := newBrowserDirectTestService(t)
	fake.headSize, fake.headKnown = 4096, true
	handler := svc.Routes()
	presignAndCommit := func(scope string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/resources/files/presign-upload",
			strings.NewReader(`{"filename":"report.pdf","mime_type":"application/pdf","size_bytes":4096,"scope":"`+scope+`"}`))
		addResourceWebSession(t, req, "alice", "")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		var out struct {
			FileID string `json:"file_id"`
		}
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &out) != nil || out.FileID == "" {
			t.Fatalf("presign scope=%s code=%d body=%s", scope, res.Code, res.Body.String())
		}
		commit := httptest.NewRequest(http.MethodPost, "/api/resources/files/"+out.FileID+"/commit",
			strings.NewReader(`{"sha256":"`+strings.Repeat("c", 64)+`","size_bytes":4096}`))
		addResourceWebSession(t, commit, "alice", "")
		committed := httptest.NewRecorder()
		handler.ServeHTTP(committed, commit)
		if committed.Code != http.StatusOK {
			t.Fatalf("commit scope=%s code=%d body=%s", scope, committed.Code, committed.Body.String())
		}
		return out.FileID
	}
	private := presignAndCommit("assistant-attachment")
	if code := browserFileStatus(t, handler, private, "alice"); code != http.StatusFound {
		t.Fatalf("owner read code=%d", code)
	}
	if code := browserFileStatus(t, handler, private, "bob"); code != http.StatusNotFound {
		t.Fatalf("other user read code=%d, want 404", code)
	}
	shared := presignAndCommit("checkin")
	if code := browserFileStatus(t, handler, shared, "bob"); code != http.StatusFound {
		t.Fatalf("checkin attachment: other user read code=%d, want 302", code)
	}
}

func seedOldAssistantFile(t *testing.T, svc *Service, owner, module string) string {
	t.Helper()
	create, err := normalizeCreateFileRequest(map[string]any{
		"filename": "old.xlsx", "mime_type": "application/octet-stream", "size_bytes": 2048,
		"owner": owner, "scope_type": "public", "source_module": module, "source_ref": "upload:" + module,
	}, owner, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	created, err := svc.files.CreatePendingFile(context.Background(), create)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := svc.files.CommitFile(context.Background(), created.FileID, FileServiceBlob{
		BlobHash: strings.Repeat("d", 64), StorageProvider: "aliyun-oss", Bucket: "b", ObjectKey: "k/" + created.FileID, SizeBytes: 2048, MimeType: created.MimeType,
	}); err != nil || !ok {
		t.Fatalf("commit ok=%v err=%v", ok, err)
	}
	record, _, _ := svc.files.GetFile(context.Background(), created.FileID)
	if record.ScopeType != "public" || record.Status != "ready" {
		t.Fatalf("seeded old file %+v", record)
	}
	return created.FileID
}

func resourceJSON(t *testing.T, handler http.Handler, method, path, username, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	addResourceWebSession(t, req, username, "")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	var out map[string]any
	_ = json.Unmarshal(res.Body.Bytes(), &out)
	return res.Code, out
}

func TestAssistantGeneratedFileIsOwnerOnly(t *testing.T) {
	svc, fake := newBrowserDirectTestService(t)
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("ETag", `"etag"`)
	}))
	defer store.Close()
	fake.putURL = store.URL
	handler := svc.Routes()

	req := httptest.NewRequest(http.MethodPost, "/api/resources/files/upload?scope=assistant-export", strings.NewReader("xlsx bytes"))
	req.Header.Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	req.Header.Set("X-File-Name", "attendance.xlsx")
	addResourceWebSession(t, req, "alice", "")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	var uploaded struct {
		FileID string `json:"file_id"`
	}
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &uploaded) != nil || uploaded.FileID == "" {
		t.Fatalf("upload code=%d body=%s", res.Code, res.Body.String())
	}
	if record, _, _ := svc.files.GetFile(t.Context(), uploaded.FileID); record.ScopeType != "private" || record.Owner != "alice" || record.SourceModule != "assistant-export" {
		t.Fatalf("stored record %+v", record)
	}
	oldExport := seedOldAssistantFile(t, svc, "alice", "assistant-export")
	oldAttachment := seedOldAssistantFile(t, svc, "alice", "assistant-attachment")
	oldCheckin := seedOldAssistantFile(t, svc, "alice", "checkin")

	for name, fileID := range map[string]string{"new export": uploaded.FileID, "old export": oldExport, "old attachment": oldAttachment} {

		if code := browserFileStatus(t, handler, fileID, "alice"); code != http.StatusFound {
			t.Fatalf("%s: owner read code=%d", name, code)
		}
		download := httptest.NewRequest(http.MethodGet, "/api/resources/files/"+fileID+"?download=1", nil)
		addResourceWebSession(t, download, "alice", "")
		downloaded := httptest.NewRecorder()
		handler.ServeHTTP(downloaded, download)
		if downloaded.Code != http.StatusFound {
			t.Fatalf("%s: owner download code=%d", name, downloaded.Code)
		}

		if code := browserFileStatus(t, handler, fileID, "bob"); code != http.StatusNotFound {
			t.Fatalf("%s: other user read code=%d, want 404", name, code)
		}
		anonymous := httptest.NewRecorder()
		handler.ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, "/api/resources/files/"+fileID, nil))
		if anonymous.Code != http.StatusUnauthorized {
			t.Fatalf("%s: no session code=%d, want 401", name, anonymous.Code)
		}

		record, _, _ := svc.files.GetFile(t.Context(), fileID)
		if canReadFileServiceRecord(record, FileServiceReadContext{Actor: "bob"}) || !canReadFileServiceRecord(record, FileServiceReadContext{Actor: "Alice"}) {
			t.Fatalf("%s: file-service read rule", name)
		}
	}

	if code := browserFileStatus(t, handler, oldCheckin, "bob"); code != http.StatusFound {
		t.Fatalf("old checkin attachment: other user read code=%d, want 302", code)
	}
}

func TestAssistantGeneratedFileFollowsItsSharedLibraryEntry(t *testing.T) {
	svc, _ := newBrowserDirectTestService(t)
	handler := svc.Routes()
	fileID := seedOldAssistantFile(t, svc, "alice", "assistant-export")
	entry := func(owner, visibility string) string {
		t.Helper()
		code, out := resourceJSON(t, handler, http.MethodPost, "/api/resources", owner,
			`{"title":"attendance.xlsx","type":"file","category":"doc","visibility":"`+visibility+`","payload":{"file_id":"`+fileID+`","filename":"attendance.xlsx"}}`)
		resource, _ := out["resource"].(map[string]any)
		id, _ := resource["id"].(string)
		if code != http.StatusCreated || id == "" {
			t.Fatalf("create entry as %s: %d %v", owner, code, out)
		}
		return id
	}

	id := entry("alice", "private")
	if code := browserFileStatus(t, handler, fileID, "bob"); code != http.StatusNotFound {
		t.Fatalf("private entry: other user read code=%d, want 404", code)
	}

	entry("bob", "company")
	for _, user := range []string{"bob", "carol"} {
		if code := browserFileStatus(t, handler, fileID, user); code != http.StatusNotFound {
			t.Fatalf("someone else's entry: %s read code=%d, want 404", user, code)
		}
	}

	if code, out := resourceJSON(t, handler, http.MethodPatch, "/api/resources/"+id, "alice", `{"acl":{"users":["bob"]}}`); code != http.StatusOK {
		t.Fatalf("share with bob: %d %v", code, out)
	}
	if code := browserFileStatus(t, handler, fileID, "bob"); code != http.StatusFound {
		t.Fatalf("shared with bob: read code=%d, want 302", code)
	}
	if code := browserFileStatus(t, handler, fileID, "carol"); code != http.StatusNotFound {
		t.Fatalf("shared with bob only: carol read code=%d, want 404", code)
	}

	if code, out := resourceJSON(t, handler, http.MethodPatch, "/api/resources/"+id, "alice", `{"visibility":"company","acl":{}}`); code != http.StatusOK {
		t.Fatalf("share with the company: %d %v", code, out)
	}
	if code := browserFileStatus(t, handler, fileID, "carol"); code != http.StatusFound {
		t.Fatalf("company entry: carol read code=%d, want 302", code)
	}
	if code, out := resourceJSON(t, handler, http.MethodPatch, "/api/resources/"+id, "alice", `{"visibility":"private","acl":{}}`); code != http.StatusOK {
		t.Fatalf("unshare: %d %v", code, out)
	}
	for _, user := range []string{"bob", "carol"} {
		if code := browserFileStatus(t, handler, fileID, user); code != http.StatusNotFound {
			t.Fatalf("after unshare: %s read code=%d, want 404", user, code)
		}
	}
	if code := browserFileStatus(t, handler, fileID, "alice"); code != http.StatusFound {
		t.Fatalf("owner read code=%d", code)
	}
}
