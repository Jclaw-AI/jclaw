package resource

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type multipartRetrySigner struct{}

func (multipartRetrySigner) PresignPut(context.Context, FileServiceSignInput) (FileServiceSignedURL, error) {
	return FileServiceSignedURL{}, nil
}
func (multipartRetrySigner) PresignGet(context.Context, FileServiceSignInput) (FileServiceSignedURL, error) {
	return FileServiceSignedURL{URL: "https://storage.example.test/object"}, nil
}
func (multipartRetrySigner) HeadObject(context.Context, string, string) (FileServiceObjectMeta, error) {
	return FileServiceObjectMeta{ETag: "existing-etag", SizeBytes: 17, SizeKnown: true}, nil
}
func (multipartRetrySigner) DeleteObject(context.Context, string, string) error { return nil }
func (multipartRetrySigner) InitiateMultipart(context.Context, FileServiceSignInput) (string, error) {
	return "upload-1", nil
}
func (multipartRetrySigner) PresignUploadPart(context.Context, FileServiceSignInput, string, int) (FileServiceSignedURL, error) {
	return FileServiceSignedURL{}, nil
}
func (multipartRetrySigner) CompleteMultipart(context.Context, FileServiceSignInput, string, []FileServiceMultipartPart) (string, error) {
	return "", errors.New("NoSuchUpload after successful completion")
}
func (multipartRetrySigner) AbortMultipart(context.Context, FileServiceSignInput, string) error {
	return nil
}

type multipartCleanupSigner struct {
	aborts          int
	deletes         int
	completedObject bool
	completeOnAbort bool
	deleteErr       error
}

func (*multipartCleanupSigner) PresignPut(context.Context, FileServiceSignInput) (FileServiceSignedURL, error) {
	return FileServiceSignedURL{}, nil
}
func (*multipartCleanupSigner) PresignGet(context.Context, FileServiceSignInput) (FileServiceSignedURL, error) {
	return FileServiceSignedURL{}, nil
}
func (s *multipartCleanupSigner) HeadObject(context.Context, string, string) (FileServiceObjectMeta, error) {
	if s.completedObject {
		return FileServiceObjectMeta{SizeKnown: true, SizeBytes: 17, ETag: "completed-etag"}, nil
	}
	return FileServiceObjectMeta{}, errors.New("not found")
}
func (s *multipartCleanupSigner) DeleteObject(context.Context, string, string) error {
	s.deletes++
	return s.deleteErr
}
func (*multipartCleanupSigner) InitiateMultipart(context.Context, FileServiceSignInput) (string, error) {
	return "upload-1", nil
}
func (*multipartCleanupSigner) PresignUploadPart(context.Context, FileServiceSignInput, string, int) (FileServiceSignedURL, error) {
	return FileServiceSignedURL{}, nil
}
func (*multipartCleanupSigner) CompleteMultipart(context.Context, FileServiceSignInput, string, []FileServiceMultipartPart) (string, error) {
	return "etag", nil
}
func (s *multipartCleanupSigner) AbortMultipart(context.Context, FileServiceSignInput, string) error {
	s.aborts++
	if s.completeOnAbort {
		s.completedObject = true
	}
	return nil
}

func TestNormalizeMultipartPartsRequiresUniqueContiguousParts(t *testing.T) {
	parts, err := normalizeMultipartParts([]any{
		map[string]any{"part_number": float64(2), "etag": `"second"`},
		map[string]any{"part_number": float64(1), "etag": "first"},
	})
	if err != nil || len(parts) != 2 || parts[0].PartNumber != 1 || parts[0].ETag != "first" {
		t.Fatalf("normalized parts = %#v, err=%v", parts, err)
	}
	invalid := []any{map[string]any{"part_number": float64(2), "etag": "second"}}
	if _, err := normalizeMultipartParts(invalid); err == nil {
		t.Fatal("non-contiguous parts accepted")
	}
}

func TestS3FileServiceSignerMultipartContract(t *testing.T) {
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.RawQuery)
		switch r.Method {
		case http.MethodPost:
			if _, initiated := r.URL.Query()["uploads"]; initiated {
				if r.Header.Get("Content-Type") != "application/octet-stream" {
					t.Errorf("initiate Content-Type = %q", r.Header.Get("Content-Type"))
				}
				_, _ = io.WriteString(w, `<InitiateMultipartUploadResult><UploadId>upload-1</UploadId></InitiateMultipartUploadResult>`)
				return
			}
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), `<PartNumber>1</PartNumber>`) || !strings.Contains(string(body), `<ETag>&#34;etag-1&#34;</ETag>`) {
				t.Errorf("complete XML = %s", body)
			}
			_, _ = io.WriteString(w, `<CompleteMultipartUploadResult><ETag>final-etag</ETag></CompleteMultipartUploadResult>`)
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()

	signer := NewS3FileServiceSigner(S3FileServiceConfig{
		Endpoint: server.URL, Region: "cn-test", Bucket: "bucket", AccessKeyID: "key", SecretAccessKey: "secret", ForcePathStyle: true,
	})
	input := FileServiceSignInput{Bucket: "bucket", Key: "objects/file.bin", MimeType: "application/octet-stream", ExpiresIn: 900}
	uploadID, err := signer.InitiateMultipart(context.Background(), input)
	if err != nil || uploadID != "upload-1" {
		t.Fatalf("initiate uploadID=%q err=%v", uploadID, err)
	}
	part, err := signer.PresignUploadPart(context.Background(), input, uploadID, 3)
	if err != nil || !strings.Contains(part.URL, "partNumber=3") || !strings.Contains(part.URL, "uploadId=upload-1") {
		t.Fatalf("part contract=%#v err=%v", part, err)
	}
	etag, err := signer.CompleteMultipart(context.Background(), input, uploadID, []FileServiceMultipartPart{{PartNumber: 1, ETag: "etag-1"}})
	if err != nil || etag != "final-etag" {
		t.Fatalf("complete etag=%q err=%v", etag, err)
	}
	if err := signer.AbortMultipart(context.Background(), input, uploadID); err != nil {
		t.Fatalf("abort: %v", err)
	}
	if len(requests) != 3 || !strings.Contains(requests[0], "uploads=") || !strings.Contains(requests[1], "uploadId=upload-1") || !strings.Contains(requests[2], "uploadId=upload-1") {
		t.Fatalf("requests = %#v", requests)
	}
}

func TestMultipartCompleteRetryAcceptsAlreadyCompletedObject(t *testing.T) {
	store := NewFileServiceStore(filepath.Join(t.TempDir(), "files.json"))
	file := FileServiceRecord{
		FileID: "fil_retry", Status: "pending", Filename: "retry.bin", MimeType: "application/octet-stream",
		SizeBytes: 17, Owner: "alice", ScopeType: "private", SourceModule: "chat-attachment",
	}
	if _, err := store.CreatePendingFile(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	if err := store.SetMultipartUpload(context.Background(), file.FileID, "upload-1", fileServiceMultipartPartSize); err != nil {
		t.Fatal(err)
	}
	svc := &Service{config: Config{FileS3Bucket: "bucket", FileS3ObjectPrefix: "files"}, files: store, signer: multipartRetrySigner{}}
	req := httptest.NewRequest(http.MethodPost, "/v1/files/fil_retry/multipart/complete", strings.NewReader(`{"upload_id":"upload-1","parts":[{"part_number":1,"etag":"etag-1"}]}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	svc.handleFileServiceMultipartComplete(res, req, "fil_retry", "alice")
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"etag":"existing-etag"`) || !strings.Contains(res.Body.String(), `"verification_download"`) {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestMultipartStorageErrorAndAbortIdempotency(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		switch r.Method {
		case http.MethodPost:
			_, _ = io.WriteString(w, `<Error><Code>InvalidPart</Code><Message>bad part</Message></Error>`)
		case http.MethodDelete:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `<Error><Code>NoSuchUpload</Code></Error>`)
		}
	}))
	defer server.Close()
	signer := NewS3FileServiceSigner(S3FileServiceConfig{Endpoint: server.URL, Region: "cn-test", Bucket: "bucket", AccessKeyID: "key", SecretAccessKey: "secret", ForcePathStyle: true})
	input := FileServiceSignInput{Bucket: "bucket", Key: "objects/file.bin", MimeType: "application/octet-stream", ExpiresIn: 900}
	if _, err := signer.CompleteMultipart(context.Background(), input, "upload-1", []FileServiceMultipartPart{{PartNumber: 1, ETag: "etag-1"}}); err == nil || !strings.Contains(err.Error(), "InvalidPart") {
		t.Fatalf("embedded storage error = %v", err)
	}
	if err := signer.AbortMultipart(context.Background(), input, "upload-1"); err != nil {
		t.Fatalf("idempotent NoSuchUpload abort = %v", err)
	}
}

func TestPendingCleanupAbortsPersistedMultipartUpload(t *testing.T) {
	store := NewFileServiceStore(filepath.Join(t.TempDir(), "files.json"))
	file := FileServiceRecord{FileID: "fil_stale", Status: "pending", Filename: "stale.bin", MimeType: "application/octet-stream", SizeBytes: 17, Owner: "alice", ScopeType: "private", SourceModule: "chat-attachment", CreatedAt: time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339Nano)}
	if _, err := store.CreatePendingFile(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	if err := store.SetMultipartUpload(context.Background(), file.FileID, "upload-1", fileServiceMultipartPartSize); err != nil {
		t.Fatal(err)
	}
	signer := &multipartCleanupSigner{}
	svc := &Service{config: Config{FileServiceToken: "token", FilePendingTTLSeconds: 60, FileCleanupBatchSize: 10, FileS3Bucket: "bucket", FileS3ObjectPrefix: "files"}, files: store, signer: signer}
	req := httptest.NewRequest(http.MethodPost, "/v1/admin/cleanup-pending", nil)
	req.Header.Set("X-JClaw-Service-Token", "token")
	res := httptest.NewRecorder()
	svc.handleFileServiceCleanupPending(res, req)
	if res.Code != http.StatusOK || signer.aborts != 1 || signer.deletes != 1 || !strings.Contains(res.Body.String(), `"multipart_abort_attempts":1`) {
		t.Fatalf("status=%d aborts=%d deletes=%d body=%s", res.Code, signer.aborts, signer.deletes, res.Body.String())
	}
}

func TestPendingCleanupDeletesCompletedMultipartWithoutAbort(t *testing.T) {
	store := NewFileServiceStore(filepath.Join(t.TempDir(), "files.json"))
	file := FileServiceRecord{FileID: "fil_stale_completed", Status: "pending", Filename: "completed.bin", MimeType: "application/octet-stream", SizeBytes: 17, Owner: "alice", ScopeType: "private", SourceModule: "chat-attachment", CreatedAt: time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339Nano)}
	if _, err := store.CreatePendingFile(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	if err := store.SetMultipartUpload(context.Background(), file.FileID, "upload-1", fileServiceMultipartPartSize); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ClaimMultipartCompletion(context.Background(), file.FileID, "upload-1"); err != nil || !ok {
		t.Fatalf("complete claim ok=%v err=%v", ok, err)
	}
	if _, ok, err := store.MarkMultipartCompleted(context.Background(), file.FileID, "upload-1"); err != nil || !ok {
		t.Fatalf("completed mark ok=%v err=%v", ok, err)
	}
	store.mu.Lock()
	db, err := store.loadLocked()
	if err == nil {
		persisted := db.Files[file.FileID]
		persisted.MultipartFinalizingAt = time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339Nano)
		db.Files[file.FileID] = persisted
		err = store.saveLocked(db)
	}
	store.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	signer := &multipartCleanupSigner{completedObject: true}
	svc := &Service{config: Config{FileServiceToken: "token", FilePendingTTLSeconds: 60, FileCleanupBatchSize: 10, FileS3Bucket: "bucket", FileS3ObjectPrefix: "files"}, files: store, signer: signer}
	req := httptest.NewRequest(http.MethodPost, "/v1/admin/cleanup-pending", nil)
	req.Header.Set("X-JClaw-Service-Token", "token")
	res := httptest.NewRecorder()
	svc.handleFileServiceCleanupPending(res, req)
	if res.Code != http.StatusOK || signer.aborts != 0 || signer.deletes != 1 || !strings.Contains(res.Body.String(), `"multipart_abort_attempts":0`) {
		t.Fatalf("status=%d aborts=%d deletes=%d body=%s", res.Code, signer.aborts, signer.deletes, res.Body.String())
	}
	persisted, found, err := store.GetFile(context.Background(), file.FileID)
	if err != nil || !found || persisted.Status != "deleted" {
		t.Fatalf("persisted=%#v found=%v err=%v", persisted, found, err)
	}
}

func TestMultipartAbortRejectsDifferentPersistedUploadID(t *testing.T) {
	store := NewFileServiceStore(filepath.Join(t.TempDir(), "files.json"))
	file := FileServiceRecord{FileID: "fil_abort", Status: "pending", Filename: "abort.bin", MimeType: "application/octet-stream", SizeBytes: 17, Owner: "alice", ScopeType: "private", SourceModule: "chat-attachment", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	if _, err := store.CreatePendingFile(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	if err := store.SetMultipartUpload(context.Background(), file.FileID, "expected-upload", fileServiceMultipartPartSize); err != nil {
		t.Fatal(err)
	}
	signer := &multipartCleanupSigner{}
	svc := &Service{config: Config{FileS3Bucket: "bucket", FileS3ObjectPrefix: "files"}, files: store, signer: signer}
	req := httptest.NewRequest(http.MethodPost, "/v1/files/fil_abort/multipart/abort", strings.NewReader(`{"upload_id":"different-upload"}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	svc.handleFileServiceMultipartAbort(res, req, file.FileID, "alice")
	if res.Code != http.StatusBadRequest || signer.aborts != 0 || signer.deletes != 0 {
		t.Fatalf("status=%d aborts=%d deletes=%d body=%s", res.Code, signer.aborts, signer.deletes, res.Body.String())
	}
}

func TestMultipartAbortPreservesCompletedObjectAfterLostResponse(t *testing.T) {
	store := NewFileServiceStore(filepath.Join(t.TempDir(), "files.json"))
	file := FileServiceRecord{FileID: "fil_completed", Status: "pending", Filename: "completed.bin", MimeType: "application/octet-stream", SizeBytes: 17, Owner: "alice", ScopeType: "private", SourceModule: "chat-attachment", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	if _, err := store.CreatePendingFile(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	if err := store.SetMultipartUpload(context.Background(), file.FileID, "upload-1", fileServiceMultipartPartSize); err != nil {
		t.Fatal(err)
	}
	signer := &multipartCleanupSigner{completedObject: true}
	svc := &Service{config: Config{FileS3Bucket: "bucket", FileS3ObjectPrefix: "files"}, files: store, signer: signer}
	req := httptest.NewRequest(http.MethodPost, "/v1/files/fil_completed/multipart/abort", strings.NewReader(`{"upload_id":"upload-1"}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	svc.handleFileServiceMultipartAbort(res, req, file.FileID, "alice")
	if res.Code != http.StatusConflict || signer.aborts != 0 || signer.deletes != 0 {
		t.Fatalf("status=%d aborts=%d deletes=%d body=%s", res.Code, signer.aborts, signer.deletes, res.Body.String())
	}
	persisted, found, err := store.GetFile(context.Background(), file.FileID)
	if err != nil || !found || persisted.Status != "pending" {
		t.Fatalf("persisted=%#v found=%v err=%v", persisted, found, err)
	}
}

func TestMultipartAbortPreservesObjectWhenCompletionWinsDuringAbort(t *testing.T) {
	store := NewFileServiceStore(filepath.Join(t.TempDir(), "files.json"))
	file := FileServiceRecord{FileID: "fil_race", Status: "pending", Filename: "race.bin", MimeType: "application/octet-stream", SizeBytes: 17, Owner: "alice", ScopeType: "private", SourceModule: "chat-attachment", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	if _, err := store.CreatePendingFile(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	if err := store.SetMultipartUpload(context.Background(), file.FileID, "upload-1", fileServiceMultipartPartSize); err != nil {
		t.Fatal(err)
	}
	signer := &multipartCleanupSigner{completeOnAbort: true}
	svc := &Service{config: Config{FileS3Bucket: "bucket", FileS3ObjectPrefix: "files"}, files: store, signer: signer}
	req := httptest.NewRequest(http.MethodPost, "/v1/files/fil_race/multipart/abort", strings.NewReader(`{"upload_id":"upload-1"}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	svc.handleFileServiceMultipartAbort(res, req, file.FileID, "alice")
	if res.Code != http.StatusConflict || signer.aborts != 1 || signer.deletes != 0 {
		t.Fatalf("status=%d aborts=%d deletes=%d body=%s", res.Code, signer.aborts, signer.deletes, res.Body.String())
	}
}

func TestMultipartFinalizationClaimIsAtomicAndIdempotent(t *testing.T) {
	store := NewFileServiceStore(filepath.Join(t.TempDir(), "files.json"))
	file := FileServiceRecord{FileID: "fil_claim", Status: "pending", Filename: "claim.bin", MimeType: "application/octet-stream", SizeBytes: 17, Owner: "alice", ScopeType: "private", SourceModule: "chat-attachment", CreatedAt: time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339Nano)}
	if _, err := store.CreatePendingFile(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	if err := store.SetMultipartUpload(context.Background(), file.FileID, "upload-1", fileServiceMultipartPartSize); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := store.ClaimMultipartCompletion(context.Background(), file.FileID, "upload-1")
	if err != nil || !ok || claimed.Status != fileServiceMultipartStatusCompleting {
		t.Fatalf("complete claim=%#v ok=%v err=%v", claimed, ok, err)
	}
	if _, ok, err := store.ClaimMultipartCompletion(context.Background(), file.FileID, "upload-1"); err != nil || !ok {
		t.Fatalf("idempotent complete claim ok=%v err=%v", ok, err)
	}
	if competing, ok, err := store.ClaimMultipartAbort(context.Background(), file.FileID, "upload-1"); err != nil || ok || competing.Status != fileServiceMultipartStatusCompleting {
		t.Fatalf("competing abort claim=%#v ok=%v err=%v", competing, ok, err)
	}
	stale, err := store.ListStalePendingFiles(context.Background(), time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano), 10)
	if err != nil || len(stale) != 0 {
		t.Fatalf("active finalization treated as stale=%#v err=%v", stale, err)
	}
	store.mu.Lock()
	db, err := store.loadLocked()
	if err == nil {
		old := db.Files[file.FileID]
		old.MultipartFinalizingAt = time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339Nano)
		db.Files[file.FileID] = old
		err = store.saveLocked(db)
	}
	store.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	stale, err = store.ListStalePendingFiles(context.Background(), cutoff, 10)
	if err != nil || len(stale) != 1 {
		t.Fatalf("stale snapshot=%#v err=%v", stale, err)
	}
	if _, ok, err := store.ClaimMultipartCompletion(context.Background(), file.FileID, "upload-1"); err != nil || !ok {
		t.Fatalf("complete lease renewal ok=%v err=%v", ok, err)
	}
	if claimed, ok, err := store.ClaimStaleMultipartCleanup(context.Background(), file.FileID, "upload-1", cutoff); err != nil || ok || claimed.Status != fileServiceMultipartStatusCompleting {
		t.Fatalf("stale cleanup stole renewed lease claim=%#v ok=%v err=%v", claimed, ok, err)
	}
	completed, ok, err := store.MarkMultipartCompleted(context.Background(), file.FileID, "upload-1")
	if err != nil || !ok || completed.Status != fileServiceMultipartStatusCompleted {
		t.Fatalf("completed mark=%#v ok=%v err=%v", completed, ok, err)
	}
	stale, err = store.ListStalePendingFiles(context.Background(), time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano), 10)
	if err != nil || len(stale) != 1 || stale[0].Status != fileServiceMultipartStatusCompleted {
		t.Fatalf("expired finalization=%#v err=%v", stale, err)
	}
	cleaning, ok, err := store.ClaimStaleMultipartCleanup(context.Background(), file.FileID, "upload-1", time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano))
	if err != nil || !ok || cleaning.Status != fileServiceMultipartStatusDeleting {
		t.Fatalf("cleanup claim=%#v ok=%v err=%v", cleaning, ok, err)
	}
	if claimed, ok, err := store.ClaimMultipartAbort(context.Background(), file.FileID, "upload-1"); err != nil || ok || claimed.Status != fileServiceMultipartStatusDeleting {
		t.Fatalf("abort reclaimed deleting state claim=%#v ok=%v err=%v", claimed, ok, err)
	}
	if claimed, ok, err := store.ClaimCompletedMultipartDelete(context.Background(), file.FileID, "upload-1"); err != nil || ok || claimed.Status != fileServiceMultipartStatusDeleting {
		t.Fatalf("concurrent completed delete reclaimed state claim=%#v ok=%v err=%v", claimed, ok, err)
	}
	store.mu.Lock()
	db, err = store.loadLocked()
	if err == nil {
		old := db.Files[file.FileID]
		old.MultipartFinalizingAt = time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339Nano)
		db.Files[file.FileID] = old
		err = store.saveLocked(db)
	}
	store.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	cutoff = time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	if stale, err := store.ListStalePendingFiles(context.Background(), cutoff, 10); err != nil || len(stale) != 1 {
		t.Fatalf("stale delete snapshot=%#v err=%v", stale, err)
	}
	if claimed, ok, err := store.ClaimStaleMultipartCleanup(context.Background(), file.FileID, "upload-1", cutoff); err != nil || !ok || claimed.Status != fileServiceMultipartStatusDeleting {
		t.Fatalf("stale cleanup claim=%#v ok=%v err=%v", claimed, ok, err)
	}
	if claimed, ok, err := store.ClaimStaleMultipartCleanup(context.Background(), file.FileID, "upload-1", cutoff); err != nil || ok || claimed.Status != fileServiceMultipartStatusDeleting {
		t.Fatalf("stale cleanup stole renewed delete lease claim=%#v ok=%v err=%v", claimed, ok, err)
	}
	blob := FileServiceBlob{BlobHash: strings.Repeat("a", 64), Bucket: "bucket", ObjectKey: "object", SizeBytes: 17, MimeType: "application/octet-stream"}
	committed, ok, err := store.CommitFile(context.Background(), file.FileID, blob)
	if err != nil || !ok || committed.Status != fileServiceMultipartStatusDeleting {
		t.Fatalf("commit after delete claim=%#v ok=%v err=%v", committed, ok, err)
	}
	if _, found, err := store.GetBlob(context.Background(), blob.BlobHash); err != nil || found {
		t.Fatalf("aborting commit persisted blob found=%v err=%v", found, err)
	}
}

func TestDeleteCleansCompletedVerificationFixture(t *testing.T) {
	store := NewFileServiceStore(filepath.Join(t.TempDir(), "files.json"))
	file := FileServiceRecord{FileID: "fil_verify", Status: "pending", Filename: "verify.bin", MimeType: "application/octet-stream", SizeBytes: 17, Owner: "alice", ScopeType: "private", SourceModule: "chat-attachment"}
	if _, err := store.CreatePendingFile(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	if err := store.SetMultipartUpload(context.Background(), file.FileID, "upload-1", fileServiceMultipartPartSize); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ClaimMultipartCompletion(context.Background(), file.FileID, "upload-1"); err != nil || !ok {
		t.Fatalf("complete claim ok=%v err=%v", ok, err)
	}
	if _, ok, err := store.MarkMultipartCompleted(context.Background(), file.FileID, "upload-1"); err != nil || !ok {
		t.Fatalf("completed mark ok=%v err=%v", ok, err)
	}
	signer := &multipartCleanupSigner{completedObject: true}
	svc := &Service{config: Config{FileS3Bucket: "bucket", FileS3ObjectPrefix: "files"}, files: store, signer: signer}
	req := httptest.NewRequest(http.MethodDelete, "/v1/files/fil_verify", nil)
	res := httptest.NewRecorder()
	svc.handleFileServiceDelete(res, req, file.FileID, "alice")
	if res.Code != http.StatusOK || signer.aborts != 0 || signer.deletes != 1 {
		t.Fatalf("status=%d aborts=%d deletes=%d body=%s", res.Code, signer.aborts, signer.deletes, res.Body.String())
	}
	persisted, found, err := store.GetFile(context.Background(), file.FileID)
	if err != nil || !found || persisted.Status != "deleted" {
		t.Fatalf("persisted=%#v found=%v err=%v", persisted, found, err)
	}
}

func TestDeleteAbortsPendingMultipartBeforeDeletingObject(t *testing.T) {
	store := NewFileServiceStore(filepath.Join(t.TempDir(), "files.json"))
	file := FileServiceRecord{FileID: "fil_pending_delete", Status: "pending", Filename: "pending.bin", MimeType: "application/octet-stream", SizeBytes: 17, Owner: "alice", ScopeType: "private", SourceModule: "chat-attachment"}
	if _, err := store.CreatePendingFile(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	if err := store.SetMultipartUpload(context.Background(), file.FileID, "upload-1", fileServiceMultipartPartSize); err != nil {
		t.Fatal(err)
	}
	signer := &multipartCleanupSigner{}
	svc := &Service{config: Config{FileS3Bucket: "bucket", FileS3ObjectPrefix: "files"}, files: store, signer: signer}
	res := httptest.NewRecorder()
	svc.handleFileServiceDelete(res, httptest.NewRequest(http.MethodDelete, "/v1/files/"+file.FileID, nil), file.FileID, "alice")
	if res.Code != http.StatusOK || signer.aborts != 1 || signer.deletes != 1 {
		t.Fatalf("status=%d aborts=%d deletes=%d body=%s", res.Code, signer.aborts, signer.deletes, res.Body.String())
	}
}

func TestCompletedMultipartDeleteFailureCanRetryWithoutAbort(t *testing.T) {
	store := NewFileServiceStore(filepath.Join(t.TempDir(), "files.json"))
	file := FileServiceRecord{FileID: "fil_delete_retry", Status: "pending", Filename: "retry.bin", MimeType: "application/octet-stream", SizeBytes: 17, Owner: "alice", ScopeType: "private", SourceModule: "chat-attachment"}
	if _, err := store.CreatePendingFile(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	if err := store.SetMultipartUpload(context.Background(), file.FileID, "upload-1", fileServiceMultipartPartSize); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ClaimMultipartCompletion(context.Background(), file.FileID, "upload-1"); err != nil || !ok {
		t.Fatalf("complete claim ok=%v err=%v", ok, err)
	}
	if _, ok, err := store.MarkMultipartCompleted(context.Background(), file.FileID, "upload-1"); err != nil || !ok {
		t.Fatalf("completed mark ok=%v err=%v", ok, err)
	}
	signer := &multipartCleanupSigner{completedObject: true, deleteErr: errors.New("storage unavailable")}
	svc := &Service{config: Config{FileS3Bucket: "bucket", FileS3ObjectPrefix: "files"}, files: store, signer: signer}

	res := httptest.NewRecorder()
	svc.handleFileServiceDelete(res, httptest.NewRequest(http.MethodDelete, "/v1/files/"+file.FileID, nil), file.FileID, "alice")
	if res.Code != http.StatusBadGateway || signer.aborts != 0 || signer.deletes != 1 {
		t.Fatalf("first status=%d aborts=%d deletes=%d body=%s", res.Code, signer.aborts, signer.deletes, res.Body.String())
	}
	persisted, found, err := store.GetFile(context.Background(), file.FileID)
	if err != nil || !found || persisted.Status != fileServiceMultipartStatusCompleted {
		t.Fatalf("recoverable state=%#v found=%v err=%v", persisted, found, err)
	}

	signer.deleteErr = nil
	res = httptest.NewRecorder()
	svc.handleFileServiceDelete(res, httptest.NewRequest(http.MethodDelete, "/v1/files/"+file.FileID, nil), file.FileID, "alice")
	if res.Code != http.StatusOK || signer.aborts != 0 || signer.deletes != 2 {
		t.Fatalf("retry status=%d aborts=%d deletes=%d body=%s", res.Code, signer.aborts, signer.deletes, res.Body.String())
	}
	persisted, found, err = store.GetFile(context.Background(), file.FileID)
	if err != nil || !found || persisted.Status != "deleted" {
		t.Fatalf("deleted state=%#v found=%v err=%v", persisted, found, err)
	}
}
