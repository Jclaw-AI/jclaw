package resource

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/objectstore"
)

func (s *Service) handleBrowserPresignUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || strings.TrimSpace(identity.Username) == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "no session"})
		return
	}
	owner := normalizeResourceUsername(identity.Username)

	body, ok := readFileServiceJSONMap(w, r)
	if !ok {
		return
	}
	maxBytes := s.config.FileMaxUploadBytes
	if maxBytes <= 0 {
		maxBytes = browserUploadMaxBytes
	}
	filename := decodeBrowserFilename(stringFrom(body, "filename"), "attachment.bin")
	scope := sanitizeBrowserUploadScope(stringFrom(body, "scope"))
	create, err := normalizeCreateFileRequest(map[string]any{
		"filename":      filename,
		"mime_type":     firstString(stringFrom(body, "mime_type"), "application/octet-stream"),
		"size_bytes":    body["size_bytes"],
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
	uploadHeaders := map[string]string{"Content-Type": created.MimeType}
	if isAlibabaOSSProvider(s.fileServiceStorageProvider()) {
		uploadHeaders["x-oss-forbid-overwrite"] = "true"
	}
	upload, err := s.signer.PresignPut(r.Context(), FileServiceSignInput{
		Bucket:    s.config.FileS3Bucket,
		Key:       objectKey,
		MimeType:  created.MimeType,
		ExpiresIn: s.config.FileUploadURLTTLSeconds,
		Headers:   uploadHeaders,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"file_id": created.FileID,
		"status":  created.Status,
		"upload": map[string]any{
			"method":     "PUT",
			"url":        objectstore.PublicURL(upload.URL),
			"headers":    upload.Headers,
			"expires_in": s.config.FileUploadURLTTLSeconds,
		},
		"commit_url": "/api/resources/files/" + url.PathEscape(created.FileID) + "/commit",
	})
}

func (s *Service) handleBrowserFileCommit(w http.ResponseWriter, r *http.Request, fileID string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || strings.TrimSpace(identity.Username) == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "no session"})
		return
	}
	actor := normalizeResourceUsername(identity.Username)
	file, found, err := s.files.GetFile(r.Context(), fileID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found || !strings.EqualFold(strings.TrimSpace(file.Owner), actor) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	s.handleFileServiceCommit(w, r, fileID)
}
