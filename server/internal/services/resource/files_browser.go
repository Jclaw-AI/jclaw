package resource

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/httpserve"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/objectstore"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const browserUploadMaxBytes = 2 << 30

func browserUploadPutTimeout(size int64) time.Duration {
	d := time.Duration(size/(2<<20)) * time.Second
	if d < 5*time.Minute {
		return 5 * time.Minute
	}
	return d
}

func browserUploadTooLargeMsg(max int64) string {
	if max >= 1<<30 {
		return fmt.Sprintf("文件太大，单个上限 %d GB", max>>30)
	}
	return fmt.Sprintf("文件太大，单个上限 %d MB", max>>20)
}

func (s *Service) handleBrowserFileUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || strings.TrimSpace(identity.Username) == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	owner := normalizeResourceUsername(identity.Username)

	maxBytes := s.config.FileMaxUploadBytes
	if maxBytes <= 0 {
		maxBytes = browserUploadMaxBytes
	}

	tmp, err := os.CreateTemp("", "resource-upload-*")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	hasher := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if size > maxBytes {
		writeJSON(w, http.StatusOK, map[string]any{"error": browserUploadTooLargeMsg(maxBytes)})
		return
	}
	if size == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "empty upload body"})
		return
	}
	sha256Hex := hex.EncodeToString(hasher.Sum(nil))

	contentType := strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	filename := decodeBrowserFilename(r.Header.Get("X-File-Name"), "attachment.bin")
	scope := sanitizeBrowserUploadScope(r.URL.Query().Get("scope"))

	create, err := normalizeCreateFileRequest(map[string]any{
		"filename":      filename,
		"mime_type":     contentType,
		"size_bytes":    size,
		"owner":         owner,
		"scope_type":    browserUploadScopeType(scope),
		"source_module": scope,
		"source_ref":    "upload:" + scope,
	}, owner, maxBytes)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	created, err := s.files.CreatePendingFile(r.Context(), create)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	objectKey := s.fileServiceObjectKey(created)
	signed, err := s.signer.PresignPut(r.Context(), FileServiceSignInput{
		Bucket:    s.config.FileS3Bucket,
		Key:       objectKey,
		MimeType:  created.MimeType,
		ExpiresIn: s.config.FileUploadURLTTLSeconds,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	putReq, err := http.NewRequestWithContext(r.Context(), http.MethodPut, signed.URL, tmp)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	putReq.ContentLength = size
	putReq.Header.Set("Content-Type", created.MimeType)
	putRes, err := (&http.Client{Timeout: browserUploadPutTimeout(size)}).Do(putReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "object store upload failed: " + err.Error()})
		return
	}
	defer putRes.Body.Close()
	_, _ = io.Copy(io.Discard, putRes.Body)
	if putRes.StatusCode < 200 || putRes.StatusCode >= 300 {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": fmt.Sprintf("object store upload failed: %d", putRes.StatusCode)})
		return
	}

	committed, ok, err := s.files.CommitFile(r.Context(), created.FileID, FileServiceBlob{
		BlobHash:        sha256Hex,
		StorageProvider: s.fileServiceStorageProvider(),
		Bucket:          s.config.FileS3Bucket,
		ObjectKey:       objectKey,
		ETag:            strings.Trim(putRes.Header.Get("ETag"), `"`),
		SizeBytes:       size,
		MimeType:        created.MimeType,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "commit failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"file_id": committed.FileID,
		"id":      committed.FileID,
		"name":    created.Filename,
		"mime":    created.MimeType,
		"size":    size,
		"url":     "/api/resources/files/" + url.PathEscape(committed.FileID),
	})
}

func (s *Service) handleBrowserFileDownload(w http.ResponseWriter, r *http.Request) {
	identity, ok := s.sessionIdentity(r)
	if !ok || strings.TrimSpace(identity.Username) == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "no session"})
		return
	}
	fileID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/resources/files/"), "/")
	if rest, ok := strings.CutSuffix(fileID, "/commit"); ok && !strings.Contains(rest, "/") {
		s.handleBrowserFileCommit(w, r, rest)
		return
	}
	if fileID == "" || strings.Contains(fileID, "/") {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	file, found, err := s.files.GetFile(r.Context(), fileID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found || file.Status != "ready" {
		http.NotFound(w, r)
		return
	}
	if !canReadFileServiceRecord(file, FileServiceReadContext{Actor: identity.Username}) && !s.fileSharedThroughLibrary(r, file) {
		http.NotFound(w, r)
		return
	}
	blob, found, err := s.files.GetBlob(r.Context(), file.BlobHash)
	if err != nil || !found {
		http.NotFound(w, r)
		return
	}
	forceDownload := strings.TrimSpace(r.URL.Query().Get("download")) == "1"
	signed, err := s.signer.PresignGet(r.Context(), FileServiceSignInput{
		Bucket:        blob.Bucket,
		Key:           blob.ObjectKey,
		ExpiresIn:     s.config.FileDownloadURLTTLSeconds,
		Filename:      file.Filename,
		ForceDownload: forceDownload,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if s.config.FileDownloadRedirect {

		http.Redirect(w, r, objectstore.PublicURL(signed.URL), http.StatusFound)
		return
	}
	getReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, signed.URL, nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	getRes, err := (&http.Client{Timeout: 2 * time.Minute}).Do(getReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	defer getRes.Body.Close()
	if getRes.StatusCode < 200 || getRes.StatusCode >= 300 {
		http.Error(w, "object not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", firstString(file.MimeType, "application/octet-stream"))
	if cl := getRes.Header.Get("Content-Length"); cl != "" {
		w.Header().Set("Content-Length", cl)
	}
	disposition := "inline"
	if forceDownload {
		disposition = "attachment"
	}
	w.Header().Set("Content-Disposition", httpserve.ContentDisposition(disposition, file.Filename))
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, getRes.Body)
	}
}

func decodeBrowserFilename(raw string, fallback string) string {
	name := strings.TrimSpace(raw)
	if name == "" {
		return fallback
	}
	if decoded, err := url.QueryUnescape(name); err == nil {
		name = strings.TrimSpace(decoded)
	}
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, "\\", "_")
	if name == "" {
		return fallback
	}
	if len(name) > 200 {
		name = name[len(name)-200:]
	}
	return name
}

var ownerOnlyFileSourceModules = map[string]bool{"assistant-attachment": true, "assistant-export": true}

func ownerOnlyFileSourceModule(module string) bool {
	return ownerOnlyFileSourceModules[strings.ToLower(strings.TrimSpace(module))]
}

func browserUploadScopeType(scope string) string {
	if ownerOnlyFileSourceModules[scope] {
		return "private"
	}
	return "public"
}

func (s *Service) fileSharedThroughLibrary(r *http.Request, file FileServiceRecord) bool {
	if s.store == nil || !ownerOnlyFileSourceModule(file.SourceModule) || strings.TrimSpace(file.FileID) == "" {
		return false
	}
	principal, ok := s.resourcePrincipalFromRequest(r)
	if !ok {
		return false
	}
	owner := normalizeUsername(file.Owner)
	if owner == "" {
		return false
	}
	records, err := s.store.List(r.Context(), ResourceFilter{Type: "file", Query: file.FileID, Summary: true})
	if err != nil {
		return false
	}
	resolver := s.newResolver(r.Context())
	for _, record := range records {
		if normalizeUsername(record.Owner) != owner || strings.TrimSpace(stringFromAny(record.Payload["file_id"])) != file.FileID {
			continue
		}
		if resolver.canReadResolved(record, principal) {
			return true
		}
	}
	return false
}

func sanitizeBrowserUploadScope(raw string) string {
	scope := strings.ToLower(strings.TrimSpace(raw))
	if !sourceModulePattern.MatchString(scope) {
		return "upload"
	}
	return scope
}
