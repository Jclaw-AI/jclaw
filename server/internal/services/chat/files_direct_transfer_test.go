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

func TestChatDirectAttachmentTransferContractAndScope(t *testing.T) {
	const (
		channelID = "channel-1"
		fileID    = "fil_direct_1"
		content   = "direct-upload-content"
	)
	contentSum := sha256.Sum256([]byte(content))
	contentSHA := hex.EncodeToString(contentSum[:])
	var createBody map[string]any
	var commitBody map[string]any
	status := "pending"
	fileService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-JClaw-Service-Token") != "svc-token" || r.Header.Get("X-JClaw-Actor") != "alice" {
			t.Errorf("file-service auth headers = %#v", r.Header)
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/files/presign-upload":
			_ = json.NewDecoder(r.Body).Decode(&createBody)
			writeJSON(w, http.StatusOK, map[string]any{
				"file_id": fileID,
				"upload": map[string]any{
					"method": "PUT", "url": "https://oss.example.test/object",
					"headers": map[string]string{"Content-Type": "application/pdf"}, "expires_in": 900,
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/files/"+fileID:
			writeJSON(w, http.StatusOK, map[string]any{"file": map[string]any{
				"file_id": fileID, "status": status, "filename": "contract.pdf", "mime_type": "application/pdf",
				"size_bytes": len(content), "owner": "alice", "scope_type": "project", "scope_value": channelID,
				"source_module": "chat-attachment", "etag": "etag-1", "cache_key": fileID + ":cache-v1",
			}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/files/"+fileID+"/commit":
			_ = json.NewDecoder(r.Body).Decode(&commitBody)
			status = "ready"
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "file_id": fileID, "file": map[string]any{
				"file_id": fileID, "status": status, "filename": "contract.pdf", "mime_type": "application/pdf",
				"size_bytes": len(content), "owner": "alice", "scope_type": "project", "scope_value": channelID,
				"source_module": "chat-attachment", "sha256": contentSHA, "etag": "etag-1", "cache_key": fileID + ":cache-v1",
			}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/files/"+fileID+"/presign-download":
			writeJSON(w, http.StatusOK, map[string]any{
				"file": map[string]any{
					"file_id": fileID, "status": status, "filename": "contract.pdf", "mime_type": "application/pdf",
					"size_bytes": len(content), "scope_type": "project", "scope_value": channelID,
					"source_module": "chat-attachment", "etag": "etag-1", "cache_key": fileID + ":cache-v1",
				},
				"download": map[string]any{
					"method": "GET", "url": "https://oss.example.test/object", "expires_in": 300,
					"content_length": len(content), "sha256": contentSHA, "etag": "etag-1", "cache_key": fileID + ":cache-v1",
				},
			})
		default:
			t.Errorf("unexpected file-service request %s %s", r.Method, r.URL.String())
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

	svc, err := New(Config{
		ChatFile: filepath.Join(t.TempDir(), "chat.json"), SessionSecret: "test-secret",
		MattermostAPIURL: mm.URL, FileServiceURL: fileService.URL, FileServiceToken: "svc-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	presignReq := httptest.NewRequest(http.MethodPost, "/api/chat/files/presign-upload", strings.NewReader(`{
		"channel_id":"channel-1","filename":"contract.pdf","mime_type":"application/pdf","size_bytes":21,
		"sha256":"`+contentSHA+`"
	}`))
	addDirectTransferSession(t, presignReq)
	presignRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(presignRes, presignReq)
	if presignRes.Code != http.StatusOK {
		t.Fatalf("presign status=%d body=%s", presignRes.Code, presignRes.Body.String())
	}
	var presign map[string]any
	_ = json.Unmarshal(presignRes.Body.Bytes(), &presign)
	commitToken := anyString(presign["commit_token"])
	upload, _ := presign["upload"].(map[string]any)
	if commitToken == "" || int64FromAny(upload["content_length"], 0) != int64(len(content)) || anyString(upload["expires_at"]) == "" {
		t.Fatalf("presign response = %s", presignRes.Body.String())
	}
	if anyString(createBody["owner"]) != "alice" || anyString(createBody["scope_value"]) != channelID || anyString(createBody["source_module"]) != "chat-attachment" {
		t.Fatalf("file-service create body = %#v", createBody)
	}

	tamperedCommitReq := httptest.NewRequest(http.MethodPost, "/api/chat/files/"+fileID+"/commit", strings.NewReader(`{
		"channel_id":"channel-1","commit_token":"`+commitToken+`","sha256":"`+strings.Repeat("f", 64)+`","size_bytes":21
	}`))
	addDirectTransferSession(t, tamperedCommitReq)
	tamperedCommitRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(tamperedCommitRes, tamperedCommitReq)
	if tamperedCommitRes.Code != http.StatusForbidden {
		t.Fatalf("tampered checksum commit status=%d body=%s", tamperedCommitRes.Code, tamperedCommitRes.Body.String())
	}

	commitPayload := `{"channel_id":"channel-1","commit_token":"` + commitToken + `","sha256":"` + contentSHA + `","etag":"etag-1","size_bytes":21}`
	commitReq := httptest.NewRequest(http.MethodPost, "/api/chat/files/"+fileID+"/commit", strings.NewReader(commitPayload))
	addDirectTransferSession(t, commitReq)
	commitRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(commitRes, commitReq)
	if commitRes.Code != http.StatusOK || !strings.Contains(commitRes.Body.String(), `"cache_key":"`+fileID+`:cache-v1"`) ||
		!strings.Contains(commitRes.Body.String(), `"sha256":"`+contentSHA+`"`) {
		t.Fatalf("commit status=%d body=%s", commitRes.Code, commitRes.Body.String())
	}
	if int64FromAny(commitBody["size_bytes"], 0) != int64(len(content)) || anyString(commitBody["sha256"]) != contentSHA {
		t.Fatalf("file-service commit body = %#v", commitBody)
	}

	foreignAuthorizeReq := httptest.NewRequest(http.MethodGet, "/api/chat/files/"+fileID+"/authorize?channel_id=channel-2", nil)
	addDirectTransferSession(t, foreignAuthorizeReq)
	foreignAuthorizeRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(foreignAuthorizeRes, foreignAuthorizeReq)
	if foreignAuthorizeRes.Code != http.StatusNotFound || strings.Contains(foreignAuthorizeRes.Body.String(), "oss.example.test") {
		t.Fatalf("foreign authorize status=%d body=%s", foreignAuthorizeRes.Code, foreignAuthorizeRes.Body.String())
	}

	authorizeReq := httptest.NewRequest(http.MethodGet, "/api/chat/files/"+fileID+"/authorize?channel_id="+channelID, nil)
	addDirectTransferSession(t, authorizeReq)
	authorizeRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(authorizeRes, authorizeReq)
	if authorizeRes.Code != http.StatusOK || !strings.Contains(authorizeRes.Body.String(), `"mode":"direct"`) ||
		!strings.Contains(authorizeRes.Body.String(), `"mode":"proxy"`) || !strings.Contains(authorizeRes.Body.String(), `"content_length":21`) ||
		!strings.Contains(authorizeRes.Body.String(), `"host_class":"object_storage"`) ||
		!strings.Contains(authorizeRes.Body.String(), `"resume_supported":true`) ||
		!strings.Contains(authorizeRes.Body.String(), `"streaming_recommended":false`) {
		t.Fatalf("authorize status=%d body=%s", authorizeRes.Code, authorizeRes.Body.String())
	}
}

func TestChatTransferHostClass(t *testing.T) {
	tests := map[string]string{
		"https://files.s3.example.com/files/a?signature=secret": "object_storage",
		"https://files.s3-eu.example.com/files/a":               "object_storage",
		"https://storage.example.test/files/a":                  "object_storage",
		"not a url":                                             "unknown",
	}
	for rawURL, want := range tests {
		if got := chatTransferHostClass(rawURL); got != want {
			t.Errorf("chatTransferHostClass(%q)=%q want %q", rawURL, got, want)
		}
	}
}

func TestChatTransferStreamingRecommendation(t *testing.T) {
	for mimeType, want := range map[string]bool{
		"video/mp4":       true,
		"audio/mpeg":      true,
		" AUDIO/WEBM ":    true,
		"image/jpeg":      false,
		"application/pdf": false,
	} {
		if got := chatTransferStreamingRecommended(mimeType); got != want {
			t.Errorf("chatTransferStreamingRecommended(%q)=%v want %v", mimeType, got, want)
		}
	}
}

func TestChatDirectAttachmentCommitRejectsTicketTampering(t *testing.T) {
	svc, err := New(Config{ChatFile: filepath.Join(t.TempDir(), "chat.json"), SessionSecret: "test-secret"})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	token, err := svc.signDirectUploadTicket(chatDirectUploadTicket{
		Version: 1, FileID: "fil_1", Username: "alice", ChannelID: "c1", Filename: "a.txt",
		MimeType: "text/plain", SizeBytes: 1, SHA256: strings.Repeat("a", 64), ExpiresAt: 4102444800,
	})
	if err != nil {
		t.Fatalf("signDirectUploadTicket: %v", err)
	}
	if _, err := svc.verifyDirectUploadTicket(token + "x"); err == nil {
		t.Fatal("tampered ticket accepted")
	}
}

func TestChatDirectAttachmentPresignRejectsMissingChecksum(t *testing.T) {
	svc, err := New(Config{
		ChatFile: filepath.Join(t.TempDir(), "chat.json"), SessionSecret: "test-secret",
		MattermostAPIURL: "https://mattermost.example.test", FileServiceURL: "https://files.example.test", FileServiceToken: "svc-token",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/chat/files/presign-upload", strings.NewReader(`{
		"channel_id":"channel-1","filename":"contract.pdf","mime_type":"application/pdf","size_bytes":21
	}`))
	addDirectTransferSession(t, req)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("presign without sha256 status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestChatDirectAttachmentAuthorizeKeepsLegacyProxyFallback(t *testing.T) {
	const channelID = "channel-legacy"
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/"+channelID+"/members/mm-alice" {
			writeJSON(w, http.StatusOK, map[string]any{"channel_id": channelID, "user_id": "mm-alice"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mm.Close()

	svc, err := New(Config{
		ChatFile: filepath.Join(t.TempDir(), "chat.json"), SessionSecret: "test-secret", MattermostAPIURL: mm.URL,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/chat/files/mm-file-id/authorize?channel_id="+channelID+"&variant=thumbnail", nil)
	addDirectTransferSession(t, req)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"mode":"proxy"`) ||
		!strings.Contains(res.Body.String(), "/api/chat/files/mm-file-id/thumbnail?") {
		t.Fatalf("legacy authorize status=%d body=%s", res.Code, res.Body.String())
	}
}

func addDirectTransferSession(t *testing.T, req *http.Request) {
	t.Helper()
	addChatSessionPayload(t, req, map[string]any{"username": "alice", "uid": "mm-alice"})
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	req.Header.Set("Content-Type", "application/json")
}
