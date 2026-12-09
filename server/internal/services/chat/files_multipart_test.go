package chat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestChatMultipartInitiatePreservesFallbackStatus(t *testing.T) {
	const channelID = "channel-multipart-fallback"
	fileService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotImplemented, map[string]any{"error": "multipart upload is unavailable"})
	}))
	defer fileService.Close()
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/"+channelID+"/members/mm-alice" {
			writeJSON(w, http.StatusOK, map[string]any{"channel_id": channelID, "user_id": "mm-alice"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mm.Close()
	svc, err := New(Config{ChatFile: filepath.Join(t.TempDir(), "chat.json"), SessionSecret: "test-secret", MattermostAPIURL: mm.URL, FileServiceURL: fileService.URL, FileServiceToken: "svc-token"})
	if err != nil {
		t.Fatal(err)
	}
	contentSum := sha256.Sum256([]byte("multipart-fallback"))
	body := `{"channel_id":"` + channelID + `","filename":"large.bin","mime_type":"application/octet-stream","size_bytes":17,"sha256":"` + hex.EncodeToString(contentSum[:]) + `","part_size_bytes":8388608}`
	res := multipartChatRequest(t, svc, "/api/chat/files/multipart/initiate", body)
	if res.Code != http.StatusNotImplemented || !strings.Contains(res.Body.String(), "multipart upload is unavailable") {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestChatMultipartAttachmentLifecycle(t *testing.T) {
	const channelID = "channel-multipart"
	const fileID = "fil_multipart_1"
	contentSum := sha256.Sum256([]byte("multipart-content"))
	contentSHA := hex.EncodeToString(contentSum[:])
	status := "pending"
	var resourceCalls []string
	fileService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resourceCalls = append(resourceCalls, r.Method+" "+r.URL.Path)
		if r.Header.Get("X-JClaw-Service-Token") != "svc-token" || r.Header.Get("X-JClaw-Scope-Value") != channelID {
			t.Errorf("resource authorization headers = %#v", r.Header)
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/files/multipart/initiate":
			writeJSON(w, http.StatusOK, map[string]any{
				"file_id": fileID, "upload_id": "upload-1", "part_size_bytes": chatMultipartPartSize, "max_concurrency": 3,
				"parts": []any{map[string]any{"part_number": 1, "upload": map[string]any{"method": "PUT", "url": "https://oss.example.test/part-1"}}},
			})
		case "POST /v1/files/" + fileID + "/multipart/part":
			writeJSON(w, http.StatusOK, map[string]any{"part_number": 1, "upload": map[string]any{"method": "PUT", "url": "https://oss.example.test/refreshed"}})
		case "POST /v1/files/" + fileID + "/multipart/complete":
			status = "multipart_completed"
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "file_id": fileID, "etag": "multipart-etag"})
		case "GET /v1/files/" + fileID:
			writeJSON(w, http.StatusOK, map[string]any{"file": multipartTestFile(fileID, channelID, contentSHA, status)})
		case "POST /v1/files/" + fileID + "/commit":
			status = "ready"
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "file": multipartTestFile(fileID, channelID, contentSHA, status)})
		default:
			t.Errorf("unexpected resource request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fileService.Close()
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/"+channelID+"/members/mm-alice" {
			writeJSON(w, http.StatusOK, map[string]any{"channel_id": channelID, "user_id": "mm-alice"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mm.Close()
	svc, err := New(Config{ChatFile: filepath.Join(t.TempDir(), "chat.json"), SessionSecret: "test-secret", MattermostAPIURL: mm.URL, FileServiceURL: fileService.URL, FileServiceToken: "svc-token"})
	if err != nil {
		t.Fatal(err)
	}

	initBody := `{"channel_id":"` + channelID + `","filename":"large.pdf","mime_type":"application/pdf","size_bytes":17,"sha256":"` + contentSHA + `","part_size_bytes":8388608}`
	initRes := multipartChatRequest(t, svc, "/api/chat/files/multipart/initiate", initBody)
	if initRes.Code != http.StatusOK {
		t.Fatalf("initiate status=%d body=%s", initRes.Code, initRes.Body.String())
	}
	var initiated map[string]any
	_ = json.Unmarshal(initRes.Body.Bytes(), &initiated)
	token := anyString(initiated["commit_token"])
	if token == "" || anyString(initiated["upload_id"]) != "upload-1" || int64FromAny(initiated["max_concurrency"], 0) != 3 {
		t.Fatalf("initiate response=%s", initRes.Body.String())
	}

	common := `"channel_id":"` + channelID + `","upload_id":"upload-1","commit_token":"` + token + `"`
	partRes := multipartChatRequest(t, svc, "/api/chat/files/"+fileID+"/multipart/part", `{`+common+`,"part_number":1}`)
	if partRes.Code != http.StatusOK || !strings.Contains(partRes.Body.String(), "refreshed") {
		t.Fatalf("part status=%d body=%s", partRes.Code, partRes.Body.String())
	}
	badRes := multipartChatRequest(t, svc, "/api/chat/files/"+fileID+"/multipart/part", `{"channel_id":"foreign","upload_id":"upload-1","commit_token":"`+token+`","part_number":1}`)
	if badRes.Code != http.StatusForbidden {
		t.Fatalf("cross-channel status=%d body=%s", badRes.Code, badRes.Body.String())
	}
	completeRes := multipartChatRequest(t, svc, "/api/chat/files/"+fileID+"/multipart/complete", `{`+common+`,"sha256":"`+contentSHA+`","size_bytes":17,"parts":[{"part_number":1,"etag":"etag-1"}]}`)
	if completeRes.Code != http.StatusOK || !strings.Contains(completeRes.Body.String(), `"file_ids":["`+fileID+`"]`) {
		t.Fatalf("complete status=%d body=%s", completeRes.Code, completeRes.Body.String())
	}
	retryRes := multipartChatRequest(t, svc, "/api/chat/files/"+fileID+"/multipart/complete", `{`+common+`,"sha256":"`+contentSHA+`","size_bytes":17,"parts":[{"part_number":1,"etag":"etag-1"}]}`)
	if retryRes.Code != http.StatusOK || !strings.Contains(retryRes.Body.String(), `"file_ids":["`+fileID+`"]`) {
		t.Fatalf("idempotent complete status=%d body=%s", retryRes.Code, retryRes.Body.String())
	}
	if len(resourceCalls) != 7 {
		t.Fatalf("resource calls=%#v", resourceCalls)
	}
}

func multipartTestFile(fileID, channelID, sha, status string) map[string]any {
	return map[string]any{"file_id": fileID, "status": status, "filename": "large.pdf", "mime_type": "application/pdf", "size_bytes": 17, "owner": "alice", "scope_type": "project", "scope_value": channelID, "source_module": "chat-attachment", "sha256": sha, "etag": "multipart-etag"}
}

func multipartChatRequest(t *testing.T, svc *Service, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	addDirectTransferSession(t, req)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	return res
}
