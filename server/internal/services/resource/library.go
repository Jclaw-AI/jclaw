package resource

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/httpserve"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxLibraryDocumentBytes = 20 * 1024 * 1024

func (s *Service) handleLibraryDocumentsRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/library/documents" {
		http.NotFound(w, r)
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.listLibraryDocuments(w, r, identity.Username)
	case http.MethodPost:
		s.createLibraryDocument(w, r, identity.Username)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleLibraryDocumentsNested(w http.ResponseWriter, r *http.Request) {
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "no session"})
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/library/documents/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] != "file" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	doc, found, err := s.findLibraryDocument(r, parts[0])
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	principal, _ := s.resourcePrincipalFromRequest(r)

	if !s.newResolver(r.Context()).canReadResolved(doc, principal) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	s.serveLibraryDocumentFile(w, r, doc)
}

func (s *Service) handleLibraryFilesNested(w http.ResponseWriter, r *http.Request) {
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "no session"})
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	fileID, err := url.PathUnescape(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/library/files/"), "/"))
	if err != nil || strings.TrimSpace(fileID) == "" || strings.Contains(fileID, "/") {
		http.NotFound(w, r)
		return
	}
	doc, found, err := s.findLibraryDocumentByFileID(r, fileID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	principal, _ := s.resourcePrincipalFromRequest(r)

	if !s.newResolver(r.Context()).canReadResolved(doc, principal) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	s.serveLibraryDocumentFile(w, r, doc)
}

func (s *Service) serveLibraryDocumentFile(w http.ResponseWriter, r *http.Request, doc ResourceRecord) {
	if fileID := strings.TrimSpace(stringFromAny(doc.Metadata["file_id"])); fileID != "" {
		if s.serveLibraryDocumentFileFromFileService(w, r, fileID) {
			return
		}
	}
	path := strings.TrimSpace(stringFromAny(doc.Metadata["path"]))
	if path == "" {
		path = strings.TrimSpace(stringFromAny(doc.Metadata["file_path"]))
	}
	if path == "" || !libraryPathAllowed(s.config.LibraryDir, path) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	fh, err := os.Open(path)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	defer fh.Close()
	info, err := fh.Stat()
	if err != nil || info.IsDir() {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	filename := firstString(stringFromAny(doc.Metadata["filename"]), doc.Title, filepath.Base(path))
	contentType := firstString(stringFromAny(doc.Metadata["mime"]), mime.TypeByExtension(filepath.Ext(filename)), "application/octet-stream")
	disposition := "inline"
	if strings.TrimSpace(r.URL.Query().Get("download")) != "" {
		disposition = "attachment"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", httpserve.ContentDisposition(disposition, filename))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, filename, info.ModTime(), fh)
}

func (s *Service) serveLibraryDocumentFileFromFileService(w http.ResponseWriter, r *http.Request, fileID string) bool {
	file, found, err := s.files.GetFile(r.Context(), fileID)
	if err != nil || !found || file.Status != "ready" {
		return false
	}

	blob, found, err := s.files.GetBlob(r.Context(), file.BlobHash)
	if err != nil || !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return true
	}
	forceDownload := strings.TrimSpace(r.URL.Query().Get("download")) != ""
	signed, err := s.signer.PresignGet(r.Context(), FileServiceSignInput{
		Bucket:        blob.Bucket,
		Key:           blob.ObjectKey,
		ExpiresIn:     s.config.FileDownloadURLTTLSeconds,
		Filename:      file.Filename,
		ForceDownload: forceDownload,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return true
	}
	getReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, signed.URL, nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return true
	}
	getRes, err := (&http.Client{Timeout: 2 * time.Minute}).Do(getReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return true
	}
	defer getRes.Body.Close()
	if getRes.StatusCode < 200 || getRes.StatusCode >= 300 {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return true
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
	return true
}

func (s *Service) createLibraryDocument(w http.ResponseWriter, r *http.Request, username string) {
	var body map[string]any
	if err := jsonDecoder(r, maxLibraryDocumentBytes*2).Decode(&body); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "invalid JSON"})
		return
	}
	filename := strings.TrimSpace(stringFrom(body, "filename"))
	if filename == "" || len(filename) > 255 || strings.ContainsAny(filename, `/\`) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "invalid filename"})
		return
	}
	rawBase64 := strings.TrimSpace(stringFrom(body, "base64"))
	if comma := strings.Index(rawBase64, ","); strings.HasPrefix(rawBase64, "data:") && comma >= 0 {
		rawBase64 = rawBase64[comma+1:]
	}
	if rawBase64 == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "base64 required"})
		return
	}
	buf, err := base64.StdEncoding.DecodeString(rawBase64)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "base64 decode failed"})
		return
	}
	if len(buf) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "empty file"})
		return
	}
	if len(buf) > maxLibraryDocumentBytes {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "file too large (>20MB)"})
		return
	}
	id := "doc-" + randomHex(6)
	mimeType := firstString(stringFrom(body, "mime"), mime.TypeByExtension(filepath.Ext(filename)), "application/octet-stream")
	title := firstString(stringFrom(body, "title"), filename)
	scopeType := normalizeLibraryScope(stringFrom(body, "scope_type"))
	project := normalizeUsername(stringFrom(body, "project"))
	folderID := strings.TrimSpace(stringFrom(body, "folder_id"))
	if folderID != "" {
		principal, principalOK := s.resourcePrincipalFromRequest(r)
		if !principalOK {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
			return
		}
		parent, found, folderErr := s.getFolder(r.Context(), folderID)
		if folderErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": folderErr.Error()})
			return
		}
		if !found || !s.newResolver(r.Context()).canReadFolderResolved(parent, principal) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
	}
	acl := aclFromBody(body["acl"])
	if scopeType == "public" {
		acl["public"] = true
	}
	if scopeType == "project" && project != "" {
		acl["projects"] = []string{project}
	}
	indexed := libraryDocumentIndexed(filename, buf)
	createdFile, err := s.createLibraryManagedFile(r.Context(), id, filename, mimeType, buf, username, scopeType, project)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	record, err := s.store.Create(r.Context(), ResourceRecord{
		ID:         id,
		Category:   "doc",
		Title:      title,
		Summary:    filename,
		Details:    "",
		Owner:      username,
		FolderID:   folderID,
		Visibility: libraryVisibility(scopeType),
		Tags:       []string{"document"},
		ACL:        acl,
		Metadata: map[string]any{
			"document_id": id,
			"file_id":     createdFile.FileID,
			"filename":    filename,
			"mime":        mimeType,
			"size":        len(buf),
			"indexed":     indexed,
			"scope_type":  scopeType,
			"project":     project,
			"uploaded_at": time.Now().UTC().Format(time.RFC3339),
		},
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"id":           id,
		"memory_id":    nil,
		"file_id":      createdFile.FileID,
		"url":          libraryFileURL(createdFile.FileID, false),
		"download_url": libraryFileURL(createdFile.FileID, true),
		"filename":     filename,
		"size":         len(buf),
		"indexed":      indexed,
		"scope_type":   scopeType,
		"scope":        []string{"user:" + normalizeUsername(username)},
		"resource_id":  record.ID,
	})
}

func (s *Service) createLibraryManagedFile(ctx context.Context, documentID string, filename string, mimeType string, body []byte, username string, scopeType string, project string) (FileServiceRecord, error) {
	scopeValue := ""
	if scopeType == "project" {
		scopeValue = project
	}
	create, err := normalizeCreateFileRequest(map[string]any{
		"filename":      filename,
		"mime_type":     mimeType,
		"size_bytes":    len(body),
		"owner":         username,
		"scope_type":    scopeType,
		"scope_value":   scopeValue,
		"source_module": "library",
		"source_ref":    documentID,
	}, username, s.config.FileMaxUploadBytes)
	if err != nil {
		return FileServiceRecord{}, err
	}
	created, err := s.files.CreatePendingFile(ctx, create)
	if err != nil {
		return FileServiceRecord{}, err
	}
	objectKey := s.fileServiceObjectKey(created)
	signed, err := s.signer.PresignPut(ctx, FileServiceSignInput{
		Bucket:    s.config.FileS3Bucket,
		Key:       objectKey,
		MimeType:  created.MimeType,
		ExpiresIn: s.config.FileUploadURLTTLSeconds,
	})
	if err != nil {
		return FileServiceRecord{}, err
	}
	putReq, err := http.NewRequestWithContext(ctx, http.MethodPut, signed.URL, bytes.NewReader(body))
	if err != nil {
		return FileServiceRecord{}, err
	}
	putReq.Header.Set("Content-Type", created.MimeType)
	putRes, err := (&http.Client{Timeout: 2 * time.Minute}).Do(putReq)
	if err != nil {
		return FileServiceRecord{}, fmt.Errorf("object store upload failed: %w", err)
	}
	defer putRes.Body.Close()
	_, _ = io.Copy(io.Discard, putRes.Body)
	if putRes.StatusCode < 200 || putRes.StatusCode >= 300 {
		return FileServiceRecord{}, fmt.Errorf("object store upload failed: %d", putRes.StatusCode)
	}
	sum := sha256.Sum256(body)
	committed, ok, err := s.files.CommitFile(ctx, created.FileID, FileServiceBlob{
		BlobHash:        hex.EncodeToString(sum[:]),
		StorageProvider: s.fileServiceStorageProvider(),
		Bucket:          s.config.FileS3Bucket,
		ObjectKey:       objectKey,
		ETag:            strings.Trim(putRes.Header.Get("ETag"), `"`),
		SizeBytes:       int64(len(body)),
		MimeType:        created.MimeType,
	})
	if err != nil {
		return FileServiceRecord{}, err
	}
	if !ok {
		return FileServiceRecord{}, fmt.Errorf("commit failed")
	}
	return committed, nil
}

func (s *Service) listLibraryDocuments(w http.ResponseWriter, r *http.Request, username string) {
	limit := intQuery(r, "limit", 20, 1, 50)
	resources, err := s.store.List(r.Context(), ResourceFilter{Category: "doc"})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	docs := []map[string]any{}
	principal, _ := s.resourcePrincipalFromRequest(r)

	resolver := s.newResolver(r.Context())
	for _, resource := range resources {
		if !resolver.canReadResolved(resource, principal) {
			continue
		}
		doc := libraryDocumentView(resource)
		if doc == nil {
			continue
		}
		docs = append(docs, doc)
		if len(docs) >= limit {
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"documents": docs, "total": len(docs), "viewer": normalizeUsername(username)})
}

func (s *Service) findLibraryDocument(r *http.Request, id string) (ResourceRecord, bool, error) {
	if record, found, err := s.store.Get(r.Context(), id); err != nil || found {
		return record, found, err
	}
	resources, err := s.store.List(r.Context(), ResourceFilter{Category: "doc"})
	if err != nil {
		return ResourceRecord{}, false, err
	}
	for _, resource := range resources {
		if stringFromAny(resource.Metadata["document_id"]) == id {
			return resource, true, nil
		}
	}
	return ResourceRecord{}, false, nil
}

func (s *Service) findLibraryDocumentByFileID(r *http.Request, fileID string) (ResourceRecord, bool, error) {
	fileID = strings.TrimSpace(fileID)
	if fileID == "" {
		return ResourceRecord{}, false, nil
	}
	resources, err := s.store.List(r.Context(), ResourceFilter{Category: "doc"})
	if err != nil {
		return ResourceRecord{}, false, err
	}
	for _, resource := range resources {
		if libraryDocumentFileID(resource) == fileID {
			return resource, true, nil
		}
	}
	return ResourceRecord{}, false, nil
}

func (s *Service) handleResourceReveal(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var ok bool
	r, ok = s.webSessionRequest(w, r)
	if !ok {
		return
	}
	principal, ok := s.resourcePrincipalFromRequest(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return
	}
	reason, ok := revealReasonFromRequest(w, r)
	if !ok {
		return
	}
	record, found, err := s.store.Get(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		_ = s.auditResourceReveal(r, id, ResourceRecord{}, principal, "not_found", reason, "not found")
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	if !canRevealResource(record, principal) {
		_ = s.auditResourceReveal(r, id, record, principal, "denied", reason, "not found")
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	if reason == "" {
		if err := s.auditResourceReveal(r, id, record, principal, "failed", reason, "missing reason"); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "reason 必填（会写入 audit）"})
		return
	}
	plaintext, hasSecret, found, err := s.store.Reveal(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		_ = s.auditResourceReveal(r, id, record, principal, "not_found", reason, "not found")
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	plaintext, err = s.openResourceCredential(plaintext)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if err := s.auditResourceReveal(r, id, record, principal, "success", reason, ""); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                   hasSecret,
		"plaintext":            plaintext,
		"credential_plaintext": plaintext,
		"has_secret":           hasSecret,
		"ttl_seconds":          30,
	})
}

func revealReasonFromRequest(w http.ResponseWriter, r *http.Request) (string, bool) {
	reason := strings.TrimSpace(r.URL.Query().Get("reason"))
	if reason != "" || r.Method != http.MethodPost {
		return truncate(reason, 200), true
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体过大"})
		return "", false
	}
	if strings.TrimSpace(string(raw)) == "" {
		return "", true
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON"})
		return "", false
	}
	return truncate(strings.TrimSpace(stringFromAny(body["reason"])), 200), true
}

func (s *Service) auditResourceReveal(_ *http.Request, requestedID string, record ResourceRecord, principal resourcePrincipal, outcome string, reason string, failure string) error {
	resourceID := firstString(record.ID, strings.TrimSpace(requestedID))
	event := map[string]any{
		"type":        "resource.reveal",
		"action":      "reveal",
		"resource_id": resourceID,
		"viewer":      principal.Username,
		"outcome":     outcome,
		"reason":      reason,
	}
	if record.Owner != "" {
		event["owner"] = record.Owner
	}
	if record.Category != "" {
		event["category"] = record.Category
	}
	if failure != "" {
		event["error"] = failure
	}
	return s.appendResourceAuditEvent(event)
}

func libraryDocumentView(resource ResourceRecord) map[string]any {
	if resource.Category != "doc" {
		return nil
	}
	id := firstString(stringFromAny(resource.Metadata["document_id"]), resource.ID)
	fileID := libraryDocumentFileID(resource)
	return map[string]any{
		"id":           id,
		"file_id":      fileID,
		"url":          libraryFileURL(fileID, false),
		"download_url": libraryFileURL(fileID, true),
		"title":        firstString(resource.Title, stringFromAny(resource.Metadata["filename"])),
		"filename":     stringFromAny(resource.Metadata["filename"]),
		"mime":         stringFromAny(resource.Metadata["mime"]),
		"size":         resource.Metadata["size"],
		"indexed":      resource.Metadata["indexed"] == true,
		"scope_type":   stringFromAny(resource.Metadata["scope_type"]),
		"project":      stringFromAny(resource.Metadata["project"]),
		"ts":           resource.CreatedAt.Format(time.RFC3339),
		"uploader":     resource.Owner,
	}
}

func libraryDocumentFileID(resource ResourceRecord) string {
	if fileID := strings.TrimSpace(stringFromAny(resource.Metadata["file_id"])); fileID != "" {
		return fileID
	}
	return libraryDocumentFileIDFromDocumentID(firstString(stringFromAny(resource.Metadata["document_id"]), resource.ID))
}

func libraryDocumentFileIDFromDocumentID(documentID string) string {
	documentID = strings.TrimSpace(documentID)
	if documentID == "" {
		return ""
	}
	if strings.HasPrefix(documentID, "fil_") {
		return documentID
	}
	return "fil_" + strings.ReplaceAll(documentID, "-", "_")
}

func libraryFileURL(fileID string, download bool) string {
	if fileID == "" {
		return ""
	}
	out := "/api/library/files/" + url.PathEscape(fileID)
	if download {
		out += "?download=1"
	}
	return out
}

func normalizeLibraryScope(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "public", "project":
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return "private"
	}
}

func libraryVisibility(scopeType string) string {
	if scopeType == "public" {
		return "public"
	}
	if scopeType == "project" {
		return "team"
	}
	return "private"
}

func libraryDocumentIndexed(filename string, body []byte) bool {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(filename), "."))
	switch ext {
	case "", "txt", "md", "markdown", "json", "csv", "log", "html", "xml":
		text := strings.TrimSpace(string(body))
		return len(strings.ReplaceAll(text, "\uFFFD", "")) >= 5
	default:
		return false
	}
}

func randomHex(bytes int) string {
	buf := make([]byte, bytes)
	if _, err := rand.Read(buf); err != nil {
		return strings.ReplaceAll(time.Now().UTC().Format("20060102-150405.000000000"), ".", "-")
	}
	return hex.EncodeToString(buf)
}

func libraryPathAllowed(root string, path string) bool {
	if path == "" {
		return false
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	if strings.TrimSpace(root) == "" {
		return true
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absPath)
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..")
}

func jsonDecoder(r *http.Request, maxBytes int64) *json.Decoder {
	var reader io.Reader = r.Body
	if maxBytes > 0 {
		reader = io.LimitReader(r.Body, maxBytes)
	}
	decoder := json.NewDecoder(reader)
	decoder.UseNumber()
	return decoder
}

func stringFromAny(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case json.Number:
		return typed.String()
	case nil:
		return ""
	default:
		return strings.Trim(strings.TrimSpace(fmt.Sprint(typed)), `"`)
	}
}

func mapFromAny(value any) map[string]any {
	if typed, ok := value.(map[string]any); ok && typed != nil {
		return typed
	}
	return map[string]any{}
}
