package chat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSpoolChatUploadHashSizeAndCleanup(t *testing.T) {
	content := "hello streaming upload"
	spool, err := spoolChatUpload(strings.NewReader(content))
	if err != nil {
		t.Fatalf("spoolChatUpload: %v", err)
	}
	if spool.size != int64(len(content)) {
		t.Fatalf("size = %d, want %d", spool.size, len(content))
	}
	sum := sha256.Sum256([]byte(content))
	if spool.sha256Hex != hex.EncodeToString(sum[:]) {
		t.Fatalf("sha256 = %s, want %s", spool.sha256Hex, hex.EncodeToString(sum[:]))
	}
	if _, err := spool.file.Seek(0, io.SeekStart); err != nil {
		t.Fatalf("seek: %v", err)
	}
	round, err := io.ReadAll(spool.file)
	if err != nil || string(round) != content {
		t.Fatalf("temp content = %q err=%v, want %q", round, err, content)
	}
	name := spool.file.Name()
	spool.Close()
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Fatalf("temp file %s still exists after Close (err=%v)", name, err)
	}
}

func TestSpoolChatUploadRejectsOversize(t *testing.T) {
	_, err := spoolChatUploadLimit(strings.NewReader("abcdef"), 3)
	if !errors.Is(err, errChatUploadTooLarge) {
		t.Fatalf("err = %v, want errChatUploadTooLarge", err)
	}
	if !strings.Contains(errChatUploadTooLarge.Error(), "2 GB") {
		t.Fatalf("too-large message = %q, want mention of 2 GB", errChatUploadTooLarge.Error())
	}
}

func TestChatUploadPutTimeoutScalesWithSize(t *testing.T) {
	if got := chatUploadPutTimeout(1024); got != 5*time.Minute {
		t.Fatalf("small file timeout = %v, want 5m floor", got)
	}
	if got := chatUploadPutTimeout(2 << 30); got != 1024*time.Second {
		t.Fatalf("2GiB timeout = %v, want %v", got, 1024*time.Second)
	}
}

func TestChatUploadLocalPathStreamsToDisk(t *testing.T) {
	uploadDir := t.TempDir()
	svc, err := New(Config{
		ChatFile:      filepath.Join(t.TempDir(), "chat.json"),
		SessionSecret: "test-secret",
		UploadDir:     uploadDir,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/chat/upload?channel_id=c1", strings.NewReader(""))
	req.Header.Set("Content-Type", "image/png")
	addChatSessionPayload(t, req, map[string]any{"username": "alice"})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "empty upload body") {
		t.Fatalf("empty upload status=%d body=%s", res.Code, res.Body.String())
	}

	content := "tiny-png-bytes"
	req = httptest.NewRequest(http.MethodPost, "/api/chat/upload?channel_id=c1", strings.NewReader(content))
	req.Header.Set("Content-Type", "image/png")
	req.Header.Set("X-File-Name", "pic.png")
	addChatSessionPayload(t, req, map[string]any{"username": "alice"})
	res = httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("upload status=%d body=%s", res.Code, res.Body.String())
	}
	var out struct {
		OK    bool           `json:"ok"`
		Files []chatFileMeta `json:"files"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v (%s)", err, res.Body.String())
	}
	if !out.OK || len(out.Files) != 1 {
		t.Fatalf("upload response = %s", res.Body.String())
	}
	meta := out.Files[0]
	if meta.Size != int64(len(content)) {
		t.Fatalf("meta size = %d, want %d", meta.Size, len(content))
	}
	saved, err := os.ReadFile(meta.Path)
	if err != nil || string(saved) != content {
		t.Fatalf("saved file = %q err=%v, want %q", saved, err, content)
	}
}

func TestChatUploadMattermostPathStreamsToFileService(t *testing.T) {
	content := strings.Repeat("v", 4096)
	wantSum := sha256.Sum256([]byte(content))
	wantSha := hex.EncodeToString(wantSum[:])

	var putContentLength int64 = -2
	var putBodyLen int
	var commitBody map[string]any

	fileService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/files/presign-upload":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if got, _ := body["size_bytes"].(float64); int64(got) != int64(len(content)) {
				t.Errorf("presign size_bytes = %v, want %d", body["size_bytes"], len(content))
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"file_id": "f-123",
				"upload":  map[string]any{"url": "http://" + r.Host + "/object/f-123", "method": http.MethodPut},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/object/f-123":
			putContentLength = r.ContentLength
			raw, _ := io.ReadAll(r.Body)
			putBodyLen = len(raw)
			w.Header().Set("ETag", `"etag-1"`)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/files/f-123/commit":
			_ = json.NewDecoder(r.Body).Decode(&commitBody)
			writeJSON(w, http.StatusOK, map[string]any{"file_id": "f-123"})
		default:
			t.Errorf("unexpected file-service request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fileService.Close()

	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-1/members/mm-alice" {
			writeJSON(w, http.StatusOK, map[string]any{"channel_id": "channel-1", "user_id": "mm-alice"})
			return
		}
		t.Errorf("unexpected mm request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mm.Close()

	svc, err := New(Config{
		ChatFile:         filepath.Join(t.TempDir(), "chat.json"),
		SessionSecret:    "test-secret",
		MattermostAPIURL: mm.URL,
		FileServiceURL:   fileService.URL,
		FileServiceToken: "svc-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/chat/upload?channel_id=channel-1", strings.NewReader(content))
	req.Header.Set("Content-Type", "video/mp4")
	req.Header.Set("X-File-Name", "clip.mp4")
	addChatSessionPayload(t, req, map[string]any{"username": "alice", "uid": "mm-alice"})
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"ok":true`) {
		t.Fatalf("upload status=%d body=%s", res.Code, res.Body.String())
	}
	if putContentLength != int64(len(content)) {
		t.Fatalf("PUT ContentLength = %d, want %d (chunked body may break presigned uploads)", putContentLength, len(content))
	}
	if putBodyLen != len(content) {
		t.Fatalf("PUT body length = %d, want %d", putBodyLen, len(content))
	}
	if got, _ := commitBody["sha256"].(string); got != wantSha {
		t.Fatalf("commit sha256 = %q, want %q", got, wantSha)
	}
	if got, _ := commitBody["size_bytes"].(float64); int64(got) != int64(len(content)) {
		t.Fatalf("commit size_bytes = %v, want %d", commitBody["size_bytes"], len(content))
	}
}
