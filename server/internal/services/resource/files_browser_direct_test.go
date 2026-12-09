package resource

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

type fakeBrowserSigner struct {
	headSize  int64
	headErr   error
	lastGet   FileServiceSignInput
	lastPut   FileServiceSignInput
	getURL    string
	putURL    string
	headKnown bool
}

func (f *fakeBrowserSigner) PresignPut(_ context.Context, in FileServiceSignInput) (FileServiceSignedURL, error) {
	f.lastPut = in
	return FileServiceSignedURL{URL: f.putURL, Headers: cloneStringMap(in.Headers)}, nil
}

func (f *fakeBrowserSigner) PresignGet(_ context.Context, in FileServiceSignInput) (FileServiceSignedURL, error) {
	f.lastGet = in
	return FileServiceSignedURL{URL: f.getURL}, nil
}

func (f *fakeBrowserSigner) HeadObject(context.Context, string, string) (FileServiceObjectMeta, error) {
	if f.headErr != nil {
		return FileServiceObjectMeta{}, f.headErr
	}
	return FileServiceObjectMeta{SizeBytes: f.headSize, SizeKnown: f.headKnown, ETag: `"fake-etag"`}, nil
}

func (f *fakeBrowserSigner) DeleteObject(context.Context, string, string) error { return nil }

func newBrowserDirectTestService(t *testing.T) (*Service, *fakeBrowserSigner) {
	t.Helper()
	dir := t.TempDir()
	svc, err := New(Config{
		ResourcesFile:   filepath.Join(dir, "resources.json"),
		SystemDocsFile:  filepath.Join(dir, "system-docs.json"),
		FileRecordsFile: filepath.Join(dir, "file-service-records.json"),
		SessionSecret:   "test-secret",

		FileDownloadRedirect: true,
		FileStorageProvider:  "aliyun-oss",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	fake := &fakeBrowserSigner{getURL: "https://bucket.oss.example/signed-get", putURL: "https://bucket.oss.example/signed-put"}
	svc.signer = fake
	return svc, fake
}

func seedReadyBrowserFile(t *testing.T, svc *Service, owner string) FileServiceRecord {
	t.Helper()
	create, err := normalizeCreateFileRequest(map[string]any{
		"filename": "big.bin", "mime_type": "application/octet-stream", "size_bytes": 2048,
		"owner": owner, "scope_type": "public", "source_module": "checkin", "source_ref": "upload:checkin",
	}, owner, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	created, err := svc.files.CreatePendingFile(context.Background(), create)
	if err != nil {
		t.Fatal(err)
	}
	committed, ok, err := svc.files.CommitFile(context.Background(), created.FileID, FileServiceBlob{
		BlobHash: strings.Repeat("a", 64), StorageProvider: "aliyun-oss",
		Bucket: "test-bucket", ObjectKey: svc.fileServiceObjectKey(created),
		SizeBytes: 2048, MimeType: "application/octet-stream",
	})
	if err != nil || !ok {
		t.Fatalf("commit seed: %v ok=%v", err, ok)
	}
	return committed
}

func TestBrowserFileDownloadRedirects(t *testing.T) {
	svc, fake := newBrowserDirectTestService(t)
	file := seedReadyBrowserFile(t, svc, "alice")
	handler := svc.Routes()

	req := httptest.NewRequest(http.MethodGet, "/api/resources/files/"+file.FileID+"?download=1", nil)
	addResourceWebSession(t, req, "alice", "")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusFound {
		t.Fatalf("code=%d body=%s", res.Code, res.Body.String())
	}
	if loc := res.Header().Get("Location"); loc != fake.getURL {
		t.Fatalf("Location=%q", loc)
	}
	if !fake.lastGet.ForceDownload || fake.lastGet.Filename != "big.bin" {
		t.Fatalf("presign input=%+v", fake.lastGet)
	}

	anon := httptest.NewRecorder()
	handler.ServeHTTP(anon, httptest.NewRequest(http.MethodGet, "/api/resources/files/"+file.FileID, nil))
	if anon.Code != http.StatusUnauthorized {
		t.Fatalf("anon code=%d", anon.Code)
	}
}

func TestBrowserPresignUploadCommitFlow(t *testing.T) {
	svc, fake := newBrowserDirectTestService(t)
	fake.headSize, fake.headKnown = 4096, true
	handler := svc.Routes()

	req := httptest.NewRequest(http.MethodPost, "/api/resources/files/presign-upload",
		strings.NewReader(`{"filename":"video.mp4","mime_type":"video/mp4","size_bytes":4096,"scope":"checkin"}`))
	addResourceWebSession(t, req, "alice", "")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"upload"`) {
		t.Fatalf("presign code=%d body=%s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), fake.putURL) {
		t.Fatalf("missing put url: %s", res.Body.String())
	}
	if fake.lastPut.Headers["x-oss-forbid-overwrite"] != "true" {
		t.Fatalf("put headers=%+v", fake.lastPut.Headers)
	}
	body := res.Body.String()
	start := strings.Index(body, `"file_id":"`) + len(`"file_id":"`)
	fileID := body[start : start+strings.Index(body[start:], `"`)]

	evil := httptest.NewRequest(http.MethodPost, "/api/resources/files/"+fileID+"/commit",
		strings.NewReader(`{"sha256":"`+strings.Repeat("b", 64)+`","size_bytes":4096}`))
	addResourceWebSession(t, evil, "mallory", "")
	evilRes := httptest.NewRecorder()
	handler.ServeHTTP(evilRes, evil)
	if evilRes.Code != http.StatusNotFound {
		t.Fatalf("mallory commit code=%d", evilRes.Code)
	}

	commit := httptest.NewRequest(http.MethodPost, "/api/resources/files/"+fileID+"/commit",
		strings.NewReader(`{"sha256":"`+strings.Repeat("b", 64)+`","size_bytes":4096}`))
	addResourceWebSession(t, commit, "alice", "")
	commitRes := httptest.NewRecorder()
	handler.ServeHTTP(commitRes, commit)
	if commitRes.Code != http.StatusOK || !strings.Contains(commitRes.Body.String(), `"status":"ready"`) {
		t.Fatalf("commit code=%d body=%s", commitRes.Code, commitRes.Body.String())
	}
}
