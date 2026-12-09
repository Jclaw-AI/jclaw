package resource

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/httpserve"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/serviceauth"
)

type FileServiceStore interface {
	CreatePendingFile(ctx context.Context, file FileServiceRecord) (FileServiceRecord, error)
	GetFile(ctx context.Context, fileID string) (FileServiceRecord, bool, error)
	GetBlob(ctx context.Context, blobHash string) (FileServiceBlob, bool, error)
	CommitFile(ctx context.Context, fileID string, blob FileServiceBlob) (FileServiceRecord, bool, error)
	DeleteFile(ctx context.Context, fileID string, deletedAt string) (FileServiceRecord, bool, error)
	ListStalePendingFiles(ctx context.Context, createdBefore string, limit int) ([]FileServiceRecord, error)
	SetMultipartUpload(ctx context.Context, fileID string, uploadID string, partSize int64) error
	ClaimMultipartCompletion(ctx context.Context, fileID string, uploadID string) (FileServiceRecord, bool, error)
	ClaimMultipartAbort(ctx context.Context, fileID string, uploadID string) (FileServiceRecord, bool, error)
	MarkMultipartCompleted(ctx context.Context, fileID string, uploadID string) (FileServiceRecord, bool, error)
	ClaimCompletedMultipartDelete(ctx context.Context, fileID string, uploadID string) (FileServiceRecord, bool, error)
	ReleaseCompletedMultipartDelete(ctx context.Context, fileID string, uploadID string) error
	ClaimStaleMultipartCleanup(ctx context.Context, fileID string, uploadID string, cutoff string) (FileServiceRecord, bool, error)
}

type FileServiceRecord struct {
	FileID                string `json:"file_id"`
	BlobHash              string `json:"blob_hash,omitempty"`
	Status                string `json:"status"`
	Filename              string `json:"filename"`
	MimeType              string `json:"mime_type"`
	SizeBytes             int64  `json:"size_bytes"`
	Owner                 string `json:"owner"`
	ScopeType             string `json:"scope_type"`
	ScopeValue            string `json:"scope_value,omitempty"`
	SourceModule          string `json:"source_module"`
	SourceRef             string `json:"source_ref,omitempty"`
	CreatedAt             string `json:"created_at"`
	CommittedAt           string `json:"committed_at,omitempty"`
	DeletedAt             string `json:"deleted_at,omitempty"`
	MultipartUploadID     string `json:"multipart_upload_id,omitempty"`
	MultipartPartSize     int64  `json:"multipart_part_size,omitempty"`
	MultipartFinalizingAt string `json:"multipart_finalizing_at,omitempty"`
}

type FileServiceBlob struct {
	BlobHash        string `json:"blob_hash"`
	StorageProvider string `json:"storage_provider"`
	Bucket          string `json:"bucket"`
	ObjectKey       string `json:"object_key"`
	ETag            string `json:"etag,omitempty"`
	SizeBytes       int64  `json:"size_bytes"`
	MimeType        string `json:"mime_type"`
	CreatedAt       string `json:"created_at"`
}

type FileServiceSigner interface {
	PresignPut(ctx context.Context, input FileServiceSignInput) (FileServiceSignedURL, error)
	PresignGet(ctx context.Context, input FileServiceSignInput) (FileServiceSignedURL, error)
	HeadObject(ctx context.Context, bucket string, key string) (FileServiceObjectMeta, error)
	DeleteObject(ctx context.Context, bucket string, key string) error
}

type FileServiceSignInput struct {
	Bucket        string
	Key           string
	MimeType      string
	ExpiresIn     int
	Filename      string
	ForceDownload bool
	Headers       map[string]string
}

type FileServiceSignedURL struct {
	URL     string
	Headers map[string]string
}

type FileServiceObjectMeta struct {
	ETag      string
	SizeBytes int64
	SizeKnown bool
	MimeType  string
}

type FileServicePublicFile struct {
	FileID            string `json:"file_id"`
	Status            string `json:"status"`
	Filename          string `json:"filename"`
	MimeType          string `json:"mime_type"`
	SizeBytes         int64  `json:"size_bytes"`
	Owner             string `json:"owner"`
	ScopeType         string `json:"scope_type"`
	ScopeValue        string `json:"scope_value,omitempty"`
	SourceModule      string `json:"source_module"`
	SourceRef         string `json:"source_ref,omitempty"`
	CreatedAt         string `json:"created_at"`
	CommittedAt       string `json:"committed_at,omitempty"`
	HasPreviewImage   bool   `json:"has_preview_image,omitempty"`
	ThumbnailMimeType string `json:"thumbnail_mime_type,omitempty"`
	SHA256            string `json:"sha256,omitempty"`
	ETag              string `json:"etag,omitempty"`
	CacheKey          string `json:"cache_key,omitempty"`
}

func (s *Service) handleFileServicePresignUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	actor, ok := s.requireFileServiceToken(w, r)
	if !ok {
		return
	}
	body, ok := readFileServiceJSONMap(w, r)
	if !ok {
		return
	}
	file, err := normalizeCreateFileRequest(body, actor, s.config.FileMaxUploadBytes)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	created, err := s.files.CreatePendingFile(r.Context(), file)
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
			"url":        upload.URL,
			"headers":    upload.Headers,
			"expires_in": s.config.FileUploadURLTTLSeconds,
		},
	})
}

func (s *Service) handleFileServiceNested(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireFileServiceToken(w, r)
	if !ok {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/files/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) == 1 && parts[0] != "" {
		switch r.Method {
		case http.MethodGet:
			s.handleFileServiceMetadata(w, r, parts[0], actor)
		case http.MethodDelete:
			s.handleFileServiceDelete(w, r, parts[0], actor)
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		}
		return
	}
	if len(parts) == 3 && parts[0] != "" && parts[1] == "multipart" {
		switch parts[2] {
		case "part":
			s.handleFileServiceMultipartPart(w, r, parts[0], actor)
		case "complete":
			s.handleFileServiceMultipartComplete(w, r, parts[0], actor)
		case "abort":
			s.handleFileServiceMultipartAbort(w, r, parts[0], actor)
		default:
			http.NotFound(w, r)
		}
		return
	}
	if len(parts) != 2 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	switch parts[1] {
	case "commit":
		s.handleFileServiceCommit(w, r, parts[0])
	case "presign-download":
		s.handleFileServicePresignDownload(w, r, parts[0], actor)
	default:
		http.NotFound(w, r)
	}
}

func (s *Service) handleFileServiceMetadata(w http.ResponseWriter, r *http.Request, fileID string, actor string) {
	file, found, err := s.files.GetFile(r.Context(), fileID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found || file.Status == "deleted" {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	if !canReadFileServiceRecord(file, FileServiceReadContext{
		Actor:      actor,
		ScopeType:  r.Header.Get("X-JClaw-Scope-Type"),
		ScopeValue: r.Header.Get("X-JClaw-Scope-Value"),
	}) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	public := publicFileServiceRecord(file)
	if file.Status == "ready" && file.BlobHash != "" {
		if blob, found, err := s.files.GetBlob(r.Context(), file.BlobHash); err == nil && found {
			public = publicFileServiceRecordWithBlob(file, blob)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "file": public})
}

func (s *Service) handleFileServiceDelete(w http.ResponseWriter, r *http.Request, fileID string, actor string) {
	file, found, err := s.files.GetFile(r.Context(), fileID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	if !canDeleteFileServiceRecord(file, actor) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	if file.Status == "deleted" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "file_id": file.FileID, "status": file.Status})
		return
	}
	if file.MultipartUploadID != "" {
		var claimedFile FileServiceRecord
		var claimed bool
		var claimErr error
		switch file.Status {
		case "pending", fileServiceMultipartStatusAborting:
			claimedFile, claimed, claimErr = s.files.ClaimMultipartAbort(r.Context(), file.FileID, file.MultipartUploadID)
		case fileServiceMultipartStatusCompleted:
			if !s.multipartObjectIsComplete(r.Context(), file) {
				writeJSON(w, http.StatusConflict, map[string]any{"error": "completed multipart object is unavailable"})
				return
			}
			claimedFile, claimed, claimErr = s.files.ClaimCompletedMultipartDelete(r.Context(), file.FileID, file.MultipartUploadID)
		default:
			writeJSON(w, http.StatusConflict, map[string]any{"error": "multipart upload is already finalizing"})
			return
		}
		if claimErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "multipart abort state could not be persisted"})
			return
		}
		if !claimed {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "multipart upload is already finalizing"})
			return
		}
		file = claimedFile
		switch file.Status {
		case fileServiceMultipartStatusAborting:
			signer, ok := s.multipartSigner()
			if !ok || signer.AbortMultipart(r.Context(), FileServiceSignInput{
				Bucket: s.config.FileS3Bucket, Key: s.fileServiceObjectKey(file), ExpiresIn: 60,
			}, file.MultipartUploadID) != nil {
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": "multipart upload could not be aborted"})
				return
			}
			if err := s.signer.DeleteObject(r.Context(), s.config.FileS3Bucket, s.fileServiceObjectKey(file)); err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": "multipart object could not be deleted"})
				return
			}
		case fileServiceMultipartStatusDeleting:
			if err := s.signer.DeleteObject(r.Context(), s.config.FileS3Bucket, s.fileServiceObjectKey(file)); err != nil {
				_ = s.files.ReleaseCompletedMultipartDelete(r.Context(), file.FileID, file.MultipartUploadID)
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": "multipart object could not be deleted"})
				return
			}
		}
	} else if file.Status == "pending" {
		_ = s.signer.DeleteObject(r.Context(), s.config.FileS3Bucket, s.fileServiceObjectKey(file))
	}
	deleted, ok, err := s.files.DeleteFile(r.Context(), file.FileID, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "file_id": deleted.FileID, "status": deleted.Status})
}

func (s *Service) handleFileServiceCommit(w http.ResponseWriter, r *http.Request, fileID string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readFileServiceJSONMap(w, r)
	if !ok {
		return
	}
	input, err := normalizeCommitRequest(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	file, found, err := s.files.GetFile(r.Context(), fileID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found || file.Status == "deleted" {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	if file.Status == "ready" {
		public := publicFileServiceRecord(file)
		if blob, found, err := s.files.GetBlob(r.Context(), file.BlobHash); err == nil && found {
			public = publicFileServiceRecordWithBlob(file, blob)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "file_id": file.FileID, "status": file.Status, "file": public})
		return
	}
	if file.Status != "pending" && file.Status != fileServiceMultipartStatusCompleted {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "file upload is already finalizing"})
		return
	}
	objectKey := s.fileServiceObjectKey(file)
	objectMeta, err := s.signer.HeadObject(r.Context(), s.config.FileS3Bucket, objectKey)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "object not found in storage"})
		return
	}
	if objectMeta.SizeKnown && objectMeta.SizeBytes != file.SizeBytes {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "uploaded object size mismatch"})
		return
	}
	if input.SizeBytes > 0 && input.SizeBytes != file.SizeBytes {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "uploaded object size mismatch"})
		return
	}
	sizeBytes := file.SizeBytes
	etag := firstString(objectMeta.ETag, input.ETag)
	committed, ok, err := s.files.CommitFile(r.Context(), file.FileID, FileServiceBlob{
		BlobHash:        input.SHA256,
		StorageProvider: s.fileServiceStorageProvider(),
		Bucket:          s.config.FileS3Bucket,
		ObjectKey:       objectKey,
		ETag:            etag,
		SizeBytes:       sizeBytes,
		MimeType:        firstString(file.MimeType, objectMeta.MimeType, "application/octet-stream"),
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	if committed.Status != "ready" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "file upload finalization changed"})
		return
	}
	s.warmFileServicePreview(committed, FileServiceBlob{
		BlobHash:        input.SHA256,
		StorageProvider: s.fileServiceStorageProvider(),
		Bucket:          s.config.FileS3Bucket,
		ObjectKey:       objectKey,
		ETag:            etag,
		SizeBytes:       sizeBytes,
		MimeType:        firstString(file.MimeType, objectMeta.MimeType, "application/octet-stream"),
	})
	committedBlob, _, _ := s.files.GetBlob(r.Context(), committed.BlobHash)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"file_id": committed.FileID,
		"status":  committed.Status,
		"file":    publicFileServiceRecordWithBlob(committed, committedBlob),
	})
}

func (s *Service) handleFileServicePresignDownload(w http.ResponseWriter, r *http.Request, fileID string, actor string) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	file, found, err := s.files.GetFile(r.Context(), fileID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found || file.Status != "ready" {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	if !canReadFileServiceRecord(file, FileServiceReadContext{
		Actor:      actor,
		ScopeType:  r.Header.Get("X-JClaw-Scope-Type"),
		ScopeValue: r.Header.Get("X-JClaw-Scope-Value"),
	}) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	blob, found, err := s.files.GetBlob(r.Context(), file.BlobHash)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	variant, err := normalizeFileServicePreviewVariant(r.URL.Query().Get("variant"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	downloadBlob := blob
	filename := file.Filename
	if variant != "" {
		preview, ok, err := s.ensureFileServicePreview(r.Context(), file, blob)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "preview not available"})
			return
		}
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "preview not available"})
			return
		}
		downloadBlob = preview
		filename = fileServicePreviewFilename(file)
	}
	download, err := s.signer.PresignGet(r.Context(), FileServiceSignInput{
		Bucket:        downloadBlob.Bucket,
		Key:           downloadBlob.ObjectKey,
		ExpiresIn:     s.config.FileDownloadURLTTLSeconds,
		Filename:      filename,
		ForceDownload: strings.TrimSpace(r.URL.Query().Get("download")) == "1",
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"file": publicFileServiceRecordWithBlob(file, downloadBlob),
		"download": map[string]any{
			"method":         "GET",
			"url":            download.URL,
			"expires_in":     s.config.FileDownloadURLTTLSeconds,
			"variant":        variant,
			"content_length": downloadBlob.SizeBytes,
			"sha256":         downloadBlob.BlobHash,
			"etag":           strings.Trim(strings.TrimSpace(downloadBlob.ETag), `"`),
			"cache_key":      fileServiceCacheKey(file.FileID, downloadBlob),
		},
	})
}

func (s *Service) handleFileServiceCleanupPending(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if _, ok := s.requireFileServiceToken(w, r); !ok {
		return
	}
	now := time.Now().UTC()
	cutoff := now.Add(-time.Duration(s.config.FilePendingTTLSeconds) * time.Second).Format(time.RFC3339Nano)
	staleFiles, err := s.files.ListStalePendingFiles(r.Context(), cutoff, s.config.FileCleanupBatchSize)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	deletedFiles := 0
	storageDeleteAttempts := 0
	objectDeleteFailures := 0
	multipartAbortAttempts := 0
	multipartAbortFailures := 0
	for _, file := range staleFiles {
		if file.Status == "pending" || file.Status == fileServiceMultipartStatusCompleting || file.Status == fileServiceMultipartStatusCompleted || file.Status == fileServiceMultipartStatusAborting || file.Status == fileServiceMultipartStatusDeleting {
			if file.MultipartUploadID != "" {
				var claimedFile FileServiceRecord
				var claimed bool
				var claimErr error
				if file.Status != "pending" {
					claimedFile, claimed, claimErr = s.files.ClaimStaleMultipartCleanup(r.Context(), file.FileID, file.MultipartUploadID, cutoff)
				} else {
					claimedFile, claimed, claimErr = s.files.ClaimMultipartAbort(r.Context(), file.FileID, file.MultipartUploadID)
				}
				if claimErr != nil || !claimed {
					multipartAbortFailures++
					continue
				}
				file = claimedFile
				if file.Status == fileServiceMultipartStatusAborting {
					signer, multipartOK := s.multipartSigner()
					if !multipartOK {
						multipartAbortFailures++
						continue
					}
					multipartAbortAttempts++
					if err := signer.AbortMultipart(r.Context(), FileServiceSignInput{
						Bucket: s.config.FileS3Bucket, Key: s.fileServiceObjectKey(file), ExpiresIn: 60,
					}, file.MultipartUploadID); err != nil {
						multipartAbortFailures++
						continue
					}
				}
				storageDeleteAttempts++
				if err := s.signer.DeleteObject(r.Context(), s.config.FileS3Bucket, s.fileServiceObjectKey(file)); err != nil {
					objectDeleteFailures++
					continue
				}
			} else {
				storageDeleteAttempts++
				if err := s.signer.DeleteObject(r.Context(), s.config.FileS3Bucket, s.fileServiceObjectKey(file)); err != nil {
					objectDeleteFailures++
				}
			}
		}
		if _, ok, err := s.files.DeleteFile(r.Context(), file.FileID, now.Format(time.RFC3339Nano)); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		} else if ok {
			deletedFiles++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                       true,
		"cutoff":                   cutoff,
		"scanned":                  len(staleFiles),
		"deleted_files":            deletedFiles,
		"storage_delete_attempts":  storageDeleteAttempts,
		"object_delete_failures":   objectDeleteFailures,
		"multipart_abort_attempts": multipartAbortAttempts,
		"multipart_abort_failures": multipartAbortFailures,
	})
}

func (s *Service) requireFileServiceToken(w http.ResponseWriter, r *http.Request) (string, bool) {
	if !serviceauth.ValidateSharedToken(r, s.config.FileServiceToken) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return "", false
	}
	return normalizeResourceUsername(r.Header.Get(serviceauth.HeaderActor)), true
}

type createFileRequest struct {
	Filename     string
	MimeType     string
	SizeBytes    int64
	Owner        string
	ScopeType    string
	ScopeValue   string
	SourceModule string
	SourceRef    string
}

type commitFileRequest struct {
	SHA256    string
	ETag      string
	SizeBytes int64
}

func normalizeCreateFileRequest(body map[string]any, actor string, maxUploadBytes int64) (FileServiceRecord, error) {
	input := createFileRequest{
		Filename:     normalizeFileServiceName(firstString(stringFromAny(body["filename"]), "attachment.bin"), "attachment.bin"),
		MimeType:     strings.TrimSpace(firstString(stringFromAny(body["mime_type"]), stringFromAny(body["mime"]), "application/octet-stream")),
		SizeBytes:    int64FromAny(firstNonNil(body["size_bytes"], body["size"]), 0),
		Owner:        normalizeResourceUsername(firstString(stringFromAny(body["owner"]), actor)),
		ScopeType:    strings.ToLower(firstString(stringFromAny(body["scope_type"]), "private")),
		ScopeValue:   normalizeResourceUsername(stringFromAny(body["scope_value"])),
		SourceModule: strings.ToLower(firstString(stringFromAny(body["source_module"]), "jclaw")),
		SourceRef:    truncate(strings.TrimSpace(stringFromAny(body["source_ref"])), 200),
	}
	if input.SizeBytes <= 0 {
		return FileServiceRecord{}, errors.New("size_bytes must be a positive integer")
	}
	if maxUploadBytes > 0 && input.SizeBytes > maxUploadBytes {
		return FileServiceRecord{}, errors.New("file too large")
	}
	if input.Owner == "" {
		return FileServiceRecord{}, errors.New("owner required")
	}
	if input.ScopeType != "private" && input.ScopeType != "project" && input.ScopeType != "public" {
		return FileServiceRecord{}, errors.New("invalid scope_type")
	}
	if input.ScopeType == "project" && input.ScopeValue == "" {
		return FileServiceRecord{}, errors.New("scope_value required for project scope")
	}
	if !sourceModulePattern.MatchString(input.SourceModule) {
		return FileServiceRecord{}, errors.New("invalid source_module")
	}
	return FileServiceRecord{
		FileID:       newFileServiceID(),
		Status:       "pending",
		Filename:     input.Filename,
		MimeType:     truncate(input.MimeType, 120),
		SizeBytes:    input.SizeBytes,
		Owner:        input.Owner,
		ScopeType:    input.ScopeType,
		ScopeValue:   input.ScopeValue,
		SourceModule: input.SourceModule,
		SourceRef:    input.SourceRef,
		CreatedAt:    time.Now().UTC().Format(time.RFC3339Nano),
	}, nil
}

func normalizeCommitRequest(body map[string]any) (commitFileRequest, error) {
	out := commitFileRequest{
		SHA256: strings.ToLower(strings.TrimSpace(stringFromAny(body["sha256"]))),
		ETag:   truncate(strings.TrimSpace(stringFromAny(body["etag"])), 200),
	}
	if !sha256Pattern.MatchString(out.SHA256) {
		return commitFileRequest{}, errors.New("sha256 required")
	}
	if value, ok := body["size_bytes"]; ok && value != nil {
		sizeBytes := int64FromAny(value, 0)
		if sizeBytes <= 0 {
			return commitFileRequest{}, errors.New("size_bytes must be a positive integer")
		}
		out.SizeBytes = sizeBytes
	}
	return out, nil
}

var (
	sourceModulePattern               = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	sha256Pattern                     = regexp.MustCompile(`^[a-f0-9]{64}$`)
	fileServiceStorageProviderPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
)

func buildFileServiceObjectKey(file FileServiceRecord) string {
	created, err := time.Parse(time.RFC3339Nano, file.CreatedAt)
	if err != nil {
		created = time.Now().UTC()
	}
	source := sanitizeFileServiceKeyPart(firstString(file.SourceModule, "jclaw"), "jclaw")
	name := sanitizeFileServiceKeyPart(firstString(file.Filename, "attachment.bin"), "attachment.bin")
	return path.Join("org", "default", source, created.UTC().Format("2006"), created.UTC().Format("01"), file.FileID, name)
}

func validateFileServiceObjectPrefix(raw string) (string, bool) {
	trimmed := strings.Trim(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", true
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || cleaned != trimmed {
		return "", false
	}
	for _, part := range strings.Split(cleaned, "/") {
		if !sourceModulePattern.MatchString(part) {
			return "", false
		}
	}
	return cleaned, true
}

func normalizeFileServiceObjectPrefix(raw string) string {
	prefix, _ := validateFileServiceObjectPrefix(raw)
	return prefix
}

func (s *Service) fileServiceObjectKey(file FileServiceRecord) string {
	return path.Join(s.config.FileS3ObjectPrefix, buildFileServiceObjectKey(file))
}

func (s *Service) fileServiceStorageProvider() string {
	return firstString(strings.TrimSpace(s.config.FileStorageProvider), "seaweedfs")
}

func publicFileServiceRecord(file FileServiceRecord) FileServicePublicFile {
	hasPreview := fileServiceSupportsPreview(file.MimeType)
	return FileServicePublicFile{
		FileID:            file.FileID,
		Status:            file.Status,
		Filename:          file.Filename,
		MimeType:          file.MimeType,
		SizeBytes:         file.SizeBytes,
		Owner:             file.Owner,
		ScopeType:         file.ScopeType,
		ScopeValue:        file.ScopeValue,
		SourceModule:      file.SourceModule,
		SourceRef:         file.SourceRef,
		CreatedAt:         file.CreatedAt,
		CommittedAt:       file.CommittedAt,
		HasPreviewImage:   hasPreview,
		ThumbnailMimeType: map[bool]string{true: "image/jpeg"}[hasPreview],
	}
}

func publicFileServiceRecordWithBlob(file FileServiceRecord, blob FileServiceBlob) FileServicePublicFile {
	public := publicFileServiceRecord(file)
	public.SHA256 = blob.BlobHash
	public.ETag = strings.Trim(strings.TrimSpace(blob.ETag), `"`)
	public.CacheKey = fileServiceCacheKey(file.FileID, blob)
	return public
}

func fileServiceCacheKey(fileID string, blob FileServiceBlob) string {
	etag := strings.Trim(strings.TrimSpace(blob.ETag), `"`)
	if fileID == "" || (blob.BlobHash == "" && etag == "") {
		return ""
	}
	digest := sha256.Sum256([]byte(fileID + "\x00" + blob.BlobHash + "\x00" + etag))
	return fileID + ":" + hex.EncodeToString(digest[:])
}

func isAlibabaOSSProvider(provider string) bool {
	provider = strings.ToLower(strings.TrimSpace(provider))
	return strings.Contains(provider, "aliyun") || strings.Contains(provider, "alibaba") || provider == "oss"
}

func (s *Service) warmFileServicePreview(file FileServiceRecord, blob FileServiceBlob) {
	if !fileServiceSupportsPreview(file.MimeType) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		if _, _, err := s.ensureFileServicePreview(ctx, file, blob); err != nil {
			log.Printf("[file-preview] warm failed file_id=%s mime=%s: %v", file.FileID, file.MimeType, err)
		}
	}()
}

type FileServiceReadContext struct {
	Actor      string
	ScopeType  string
	ScopeValue string
}

func canReadFileServiceRecord(file FileServiceRecord, ctx FileServiceReadContext) bool {
	actor := normalizeResourceUsername(ctx.Actor)
	if actor == "" {
		return false
	}
	owner := normalizeResourceUsername(file.Owner) == actor
	if ownerOnlyFileSourceModule(file.SourceModule) {

		return owner
	}
	if file.ScopeType == "public" || owner {
		return true
	}
	return file.ScopeType == "project" &&
		strings.EqualFold(strings.TrimSpace(ctx.ScopeType), "project") &&
		normalizeResourceUsername(ctx.ScopeValue) == normalizeResourceUsername(file.ScopeValue)
}

func canDeleteFileServiceRecord(file FileServiceRecord, actor string) bool {
	return normalizeResourceUsername(file.Owner) == normalizeResourceUsername(actor) && normalizeResourceUsername(actor) != ""
}

type FileServiceFileStore struct {
	path string
	mu   sync.Mutex
}

type fileServiceDiskDB struct {
	Files map[string]FileServiceRecord `json:"files"`
	Blobs map[string]FileServiceBlob   `json:"blobs"`
}

func NewFileServiceStore(path string) *FileServiceFileStore {
	return &FileServiceFileStore{path: path}
}

func (s *FileServiceFileStore) CreatePendingFile(_ context.Context, file FileServiceRecord) (FileServiceRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return FileServiceRecord{}, err
	}
	db.Files[file.FileID] = file
	if err := s.saveLocked(db); err != nil {
		return FileServiceRecord{}, err
	}
	return file, nil
}

func (s *FileServiceFileStore) GetFile(_ context.Context, fileID string) (FileServiceRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return FileServiceRecord{}, false, err
	}
	file, ok := db.Files[fileID]
	return file, ok, nil
}

func (s *FileServiceFileStore) GetBlob(_ context.Context, blobHash string) (FileServiceBlob, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return FileServiceBlob{}, false, err
	}
	blob, ok := db.Blobs[blobHash]
	return blob, ok, nil
}

func (s *FileServiceFileStore) CommitFile(_ context.Context, fileID string, blob FileServiceBlob) (FileServiceRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return FileServiceRecord{}, false, err
	}
	file, ok := db.Files[fileID]
	if !ok {
		return FileServiceRecord{}, false, nil
	}
	if file.Status != "pending" && file.Status != fileServiceMultipartStatusCompleted {
		return file, true, nil
	}
	if blob.CreatedAt == "" {
		blob.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	db.Blobs[blob.BlobHash] = blob
	file.BlobHash = blob.BlobHash
	file.Status = "ready"
	file.CommittedAt = time.Now().UTC().Format(time.RFC3339Nano)
	file.MultipartUploadID = ""
	file.MultipartPartSize = 0
	file.MultipartFinalizingAt = ""
	db.Files[fileID] = file
	if err := s.saveLocked(db); err != nil {
		return FileServiceRecord{}, false, err
	}
	return file, true, nil
}

func (s *FileServiceFileStore) SetMultipartUpload(_ context.Context, fileID string, uploadID string, partSize int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return err
	}
	file, ok := db.Files[fileID]
	if !ok || file.Status != "pending" {
		return errors.New("pending file not found")
	}
	file.MultipartUploadID = uploadID
	file.MultipartPartSize = partSize
	db.Files[fileID] = file
	return s.saveLocked(db)
}

func (s *FileServiceFileStore) ClaimMultipartCompletion(ctx context.Context, fileID string, uploadID string) (FileServiceRecord, bool, error) {
	return s.claimMultipartOperation(ctx, fileID, uploadID, fileServiceMultipartStatusCompleting)
}

func (s *FileServiceFileStore) ClaimMultipartAbort(ctx context.Context, fileID string, uploadID string) (FileServiceRecord, bool, error) {
	return s.claimMultipartOperation(ctx, fileID, uploadID, fileServiceMultipartStatusAborting)
}

func (s *FileServiceFileStore) MarkMultipartCompleted(_ context.Context, fileID string, uploadID string) (FileServiceRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return FileServiceRecord{}, false, err
	}
	file, ok := db.Files[fileID]
	if !ok || file.MultipartUploadID != uploadID {
		return FileServiceRecord{}, false, nil
	}
	if file.Status == fileServiceMultipartStatusCompleted {
		file.MultipartFinalizingAt = time.Now().UTC().Format(time.RFC3339Nano)
		db.Files[fileID] = file
		if err := s.saveLocked(db); err != nil {
			return FileServiceRecord{}, false, err
		}
		return file, true, nil
	}
	if file.Status != fileServiceMultipartStatusCompleting {
		return file, false, nil
	}
	file.Status = fileServiceMultipartStatusCompleted
	file.MultipartFinalizingAt = time.Now().UTC().Format(time.RFC3339Nano)
	db.Files[fileID] = file
	if err := s.saveLocked(db); err != nil {
		return FileServiceRecord{}, false, err
	}
	return file, true, nil
}

func (s *FileServiceFileStore) ClaimCompletedMultipartDelete(_ context.Context, fileID string, uploadID string) (FileServiceRecord, bool, error) {
	return s.claimMultipartCleanup(fileID, uploadID, "", false)
}

func (s *FileServiceFileStore) ReleaseCompletedMultipartDelete(_ context.Context, fileID string, uploadID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return err
	}
	file, ok := db.Files[fileID]
	if !ok || file.MultipartUploadID != uploadID || file.Status != fileServiceMultipartStatusDeleting {
		return nil
	}
	file.Status = fileServiceMultipartStatusCompleted
	file.MultipartFinalizingAt = time.Now().UTC().Format(time.RFC3339Nano)
	db.Files[fileID] = file
	return s.saveLocked(db)
}

func (s *FileServiceFileStore) ClaimStaleMultipartCleanup(_ context.Context, fileID string, uploadID string, cutoff string) (FileServiceRecord, bool, error) {
	return s.claimMultipartCleanup(fileID, uploadID, cutoff, true)
}

func (s *FileServiceFileStore) claimMultipartCleanup(fileID string, uploadID string, cutoff string, requireStale bool) (FileServiceRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return FileServiceRecord{}, false, err
	}
	file, ok := db.Files[fileID]
	if !ok || file.MultipartUploadID != uploadID {
		return FileServiceRecord{}, false, nil
	}
	if requireStale {
		cutoffAt, parseErr := time.Parse(time.RFC3339Nano, cutoff)
		leaseAt, leaseErr := time.Parse(time.RFC3339Nano, firstString(file.MultipartFinalizingAt, file.CreatedAt))
		if parseErr != nil {
			return FileServiceRecord{}, false, parseErr
		}
		if leaseErr != nil {
			return FileServiceRecord{}, false, leaseErr
		}
		if !leaseAt.Before(cutoffAt) {
			return file, false, nil
		}
	} else if file.Status != fileServiceMultipartStatusCompleted {
		return file, false, nil
	}
	if file.Status != fileServiceMultipartStatusCompleting && file.Status != fileServiceMultipartStatusCompleted && file.Status != fileServiceMultipartStatusDeleting && (file.Status != fileServiceMultipartStatusAborting || !requireStale) {
		return file, false, nil
	}
	if requireStale && (file.Status == fileServiceMultipartStatusCompleting || file.Status == fileServiceMultipartStatusAborting) {
		file.Status = fileServiceMultipartStatusAborting
	} else {
		file.Status = fileServiceMultipartStatusDeleting
	}
	file.MultipartFinalizingAt = time.Now().UTC().Format(time.RFC3339Nano)
	db.Files[fileID] = file
	if err := s.saveLocked(db); err != nil {
		return FileServiceRecord{}, false, err
	}
	return file, true, nil
}

func (s *FileServiceFileStore) claimMultipartOperation(_ context.Context, fileID string, uploadID string, targetStatus string) (FileServiceRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return FileServiceRecord{}, false, err
	}
	file, ok := db.Files[fileID]
	if !ok || file.MultipartUploadID != uploadID {
		return FileServiceRecord{}, false, nil
	}
	if file.Status == targetStatus {
		file.MultipartFinalizingAt = time.Now().UTC().Format(time.RFC3339Nano)
		db.Files[fileID] = file
		if err := s.saveLocked(db); err != nil {
			return FileServiceRecord{}, false, err
		}
		return file, true, nil
	}
	if file.Status != "pending" {
		return file, false, nil
	}
	file.Status = targetStatus
	file.MultipartFinalizingAt = time.Now().UTC().Format(time.RFC3339Nano)
	db.Files[fileID] = file
	if err := s.saveLocked(db); err != nil {
		return FileServiceRecord{}, false, err
	}
	return file, true, nil
}

func (s *FileServiceFileStore) DeleteFile(_ context.Context, fileID string, deletedAt string) (FileServiceRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return FileServiceRecord{}, false, err
	}
	file, ok := db.Files[fileID]
	if !ok {
		return FileServiceRecord{}, false, nil
	}
	if deletedAt == "" {
		deletedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	file.Status = "deleted"
	file.DeletedAt = deletedAt
	db.Files[fileID] = file
	if err := s.saveLocked(db); err != nil {
		return FileServiceRecord{}, false, err
	}
	return file, true, nil
}

func (s *FileServiceFileStore) ListStalePendingFiles(_ context.Context, createdBefore string, limit int) ([]FileServiceRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	cutoff, err := time.Parse(time.RFC3339Nano, createdBefore)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	var files []FileServiceRecord
	for _, file := range db.Files {
		if file.Status != "pending" && file.Status != fileServiceMultipartStatusCompleting && file.Status != fileServiceMultipartStatusCompleted && file.Status != fileServiceMultipartStatusAborting && file.Status != fileServiceMultipartStatusDeleting {
			continue
		}
		staleAt := file.CreatedAt
		if file.Status != "pending" && file.MultipartFinalizingAt != "" {
			staleAt = file.MultipartFinalizingAt
		}
		operationAt, err := time.Parse(time.RFC3339Nano, staleAt)
		if err != nil || !operationAt.Before(cutoff) {
			continue
		}
		files = append(files, file)
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].CreatedAt < files[j].CreatedAt
	})
	if len(files) > limit {
		files = files[:limit]
	}
	return files, nil
}

func (s *FileServiceFileStore) loadLocked() (fileServiceDiskDB, error) {
	db := fileServiceDiskDB{Files: map[string]FileServiceRecord{}, Blobs: map[string]FileServiceBlob{}}
	if strings.TrimSpace(s.path) == "" {
		return db, nil
	}
	body, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return db, nil
		}
		return db, err
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return db, nil
	}
	if err := json.Unmarshal(body, &db); err != nil {
		return db, err
	}
	if db.Files == nil {
		db.Files = map[string]FileServiceRecord{}
	}
	if db.Blobs == nil {
		db.Blobs = map[string]FileServiceBlob{}
	}
	return db, nil
}

func (s *FileServiceFileStore) saveLocked(db fileServiceDiskDB) error {
	if strings.TrimSpace(s.path) == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(db, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return os.WriteFile(s.path, body, 0o600)
}

type SQLFileServiceStore struct {
	db *sql.DB
}

func NewSQLFileServiceStore(db *sql.DB) *SQLFileServiceStore {
	return &SQLFileServiceStore{db: db}
}

func ensureFileServiceSchema(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS blobs (
  blob_hash text PRIMARY KEY,
  storage_provider text NOT NULL DEFAULT 'seaweedfs',
  bucket text NOT NULL,
  object_key text NOT NULL UNIQUE,
  etag text,
  size_bytes bigint NOT NULL,
  mime_type text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS files (
  file_id text PRIMARY KEY,
  blob_hash text REFERENCES blobs(blob_hash),
	  status text NOT NULL CHECK (status IN ('pending', 'multipart_completing', 'multipart_completed', 'multipart_aborting', 'multipart_deleting', 'ready', 'deleted')),
  filename text NOT NULL,
  mime_type text NOT NULL,
  size_bytes bigint NOT NULL,
  owner text NOT NULL,
  scope_type text NOT NULL CHECK (scope_type IN ('private', 'project', 'public')),
  scope_value text,
  source_module text NOT NULL,
  source_ref text,
  created_at timestamptz NOT NULL DEFAULT now(),
  committed_at timestamptz,
  deleted_at timestamptz
);

ALTER TABLE files ADD COLUMN IF NOT EXISTS multipart_upload_id text;
ALTER TABLE files ADD COLUMN IF NOT EXISTS multipart_part_size bigint;
ALTER TABLE files ADD COLUMN IF NOT EXISTS multipart_finalizing_at timestamptz;

	DO $$
	BEGIN
	  IF NOT EXISTS (
	    SELECT 1
	      FROM pg_constraint
	     WHERE conrelid = 'files'::regclass
	       AND conname = 'files_status_check'
	       AND pg_get_constraintdef(oid) LIKE '%multipart_deleting%'
	  ) THEN
	    ALTER TABLE files DROP CONSTRAINT IF EXISTS files_status_check;
	    ALTER TABLE files ADD CONSTRAINT files_status_check
	      CHECK (status IN ('pending', 'multipart_completing', 'multipart_completed', 'multipart_aborting', 'multipart_deleting', 'ready', 'deleted'));
	  END IF;
	END $$;

CREATE INDEX IF NOT EXISTS idx_files_owner ON files(owner);
CREATE INDEX IF NOT EXISTS idx_files_scope ON files(scope_type, scope_value);
CREATE INDEX IF NOT EXISTS idx_files_source ON files(source_module, source_ref);
`)
	return err
}

func (s *SQLFileServiceStore) CreatePendingFile(ctx context.Context, file FileServiceRecord) (FileServiceRecord, error) {
	return scanFileServiceRecord(s.db.QueryRowContext(ctx, `
INSERT INTO files (
  file_id, blob_hash, status, filename, mime_type, size_bytes, owner,
  scope_type, scope_value, source_module, source_ref, created_at
) VALUES ($1, null, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
RETURNING file_id, COALESCE(blob_hash, ''), status, filename, mime_type, size_bytes, owner, scope_type, COALESCE(scope_value, ''), source_module, COALESCE(source_ref, ''), created_at, committed_at, deleted_at, COALESCE(multipart_upload_id, ''), COALESCE(multipart_part_size, 0), multipart_finalizing_at
`, file.FileID, file.Status, file.Filename, file.MimeType, file.SizeBytes, file.Owner, file.ScopeType, nullableSQLString(file.ScopeValue), file.SourceModule, nullableSQLString(file.SourceRef), file.CreatedAt))
}

func (s *SQLFileServiceStore) GetFile(ctx context.Context, fileID string) (FileServiceRecord, bool, error) {
	file, err := scanFileServiceRecord(s.db.QueryRowContext(ctx, `
SELECT file_id, COALESCE(blob_hash, ''), status, filename, mime_type, size_bytes, owner, scope_type, COALESCE(scope_value, ''), source_module, COALESCE(source_ref, ''), created_at, committed_at, deleted_at, COALESCE(multipart_upload_id, ''), COALESCE(multipart_part_size, 0), multipart_finalizing_at
FROM files
WHERE file_id = $1
LIMIT 1`, fileID))
	if errors.Is(err, sql.ErrNoRows) {
		return FileServiceRecord{}, false, nil
	}
	return file, err == nil, err
}

func (s *SQLFileServiceStore) SetMultipartUpload(ctx context.Context, fileID string, uploadID string, partSize int64) error {
	result, err := s.db.ExecContext(ctx, `
UPDATE files
   SET multipart_upload_id = $2, multipart_part_size = $3
 WHERE file_id = $1 AND status = 'pending'`, fileID, uploadID, partSize)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return errors.New("pending file not found")
	}
	return nil
}

func (s *SQLFileServiceStore) ClaimMultipartCompletion(ctx context.Context, fileID string, uploadID string) (FileServiceRecord, bool, error) {
	return s.claimMultipartOperation(ctx, fileID, uploadID, fileServiceMultipartStatusCompleting)
}

func (s *SQLFileServiceStore) ClaimMultipartAbort(ctx context.Context, fileID string, uploadID string) (FileServiceRecord, bool, error) {
	return s.claimMultipartOperation(ctx, fileID, uploadID, fileServiceMultipartStatusAborting)
}

func (s *SQLFileServiceStore) MarkMultipartCompleted(ctx context.Context, fileID string, uploadID string) (FileServiceRecord, bool, error) {
	file, err := scanFileServiceRecord(s.db.QueryRowContext(ctx, `
UPDATE files
	   SET status = 'multipart_completed', multipart_finalizing_at = now()
	 WHERE file_id = $1 AND multipart_upload_id = $2 AND status IN ('multipart_completing', 'multipart_completed')
RETURNING file_id, COALESCE(blob_hash, ''), status, filename, mime_type, size_bytes, owner, scope_type, COALESCE(scope_value, ''), source_module, COALESCE(source_ref, ''), created_at, committed_at, deleted_at, COALESCE(multipart_upload_id, ''), COALESCE(multipart_part_size, 0), multipart_finalizing_at`, fileID, uploadID))
	if err == nil {
		return file, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return FileServiceRecord{}, false, err
	}
	file, found, err := s.GetFile(ctx, fileID)
	if err != nil || !found {
		return file, false, err
	}
	return file, file.Status == fileServiceMultipartStatusCompleted && file.MultipartUploadID == uploadID, nil
}

func (s *SQLFileServiceStore) ClaimCompletedMultipartDelete(ctx context.Context, fileID string, uploadID string) (FileServiceRecord, bool, error) {
	return s.claimMultipartCleanup(ctx, fileID, uploadID, time.Time{}, false)
}

func (s *SQLFileServiceStore) ReleaseCompletedMultipartDelete(ctx context.Context, fileID string, uploadID string) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE files
   SET status = 'multipart_completed', multipart_finalizing_at = now()
 WHERE file_id = $1 AND multipart_upload_id = $2 AND status = 'multipart_deleting'`, fileID, uploadID)
	return err
}

func (s *SQLFileServiceStore) ClaimStaleMultipartCleanup(ctx context.Context, fileID string, uploadID string, cutoff string) (FileServiceRecord, bool, error) {
	cutoffAt, err := time.Parse(time.RFC3339Nano, cutoff)
	if err != nil {
		return FileServiceRecord{}, false, err
	}
	return s.claimMultipartCleanup(ctx, fileID, uploadID, cutoffAt, true)
}

func (s *SQLFileServiceStore) claimMultipartCleanup(ctx context.Context, fileID string, uploadID string, cutoff time.Time, requireStale bool) (FileServiceRecord, bool, error) {
	statusClause := "status = 'multipart_completed'"
	args := []any{fileID, uploadID}
	if requireStale {
		statusClause = "status IN ('multipart_completing', 'multipart_completed', 'multipart_aborting', 'multipart_deleting') AND COALESCE(multipart_finalizing_at, created_at) < $3"
		args = append(args, cutoff)
	}
	file, err := scanFileServiceRecord(s.db.QueryRowContext(ctx, `
UPDATE files
   SET status = CASE
         WHEN status IN ('multipart_completed', 'multipart_deleting') THEN 'multipart_deleting'
         ELSE 'multipart_aborting'
       END,
       multipart_finalizing_at = now()
 WHERE file_id = $1 AND multipart_upload_id = $2 AND `+statusClause+`
RETURNING file_id, COALESCE(blob_hash, ''), status, filename, mime_type, size_bytes, owner, scope_type, COALESCE(scope_value, ''), source_module, COALESCE(source_ref, ''), created_at, committed_at, deleted_at, COALESCE(multipart_upload_id, ''), COALESCE(multipart_part_size, 0), multipart_finalizing_at`, args...))
	if err == nil {
		return file, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return FileServiceRecord{}, false, err
	}
	return FileServiceRecord{}, false, nil
}

func (s *SQLFileServiceStore) claimMultipartOperation(ctx context.Context, fileID string, uploadID string, targetStatus string) (FileServiceRecord, bool, error) {
	if targetStatus != fileServiceMultipartStatusCompleting && targetStatus != fileServiceMultipartStatusAborting {
		return FileServiceRecord{}, false, errors.New("invalid multipart operation")
	}
	file, err := scanFileServiceRecord(s.db.QueryRowContext(ctx, `
UPDATE files
   SET status = $3, multipart_finalizing_at = now()
	 WHERE file_id = $1 AND multipart_upload_id = $2 AND status IN ('pending', $3)
RETURNING file_id, COALESCE(blob_hash, ''), status, filename, mime_type, size_bytes, owner, scope_type, COALESCE(scope_value, ''), source_module, COALESCE(source_ref, ''), created_at, committed_at, deleted_at, COALESCE(multipart_upload_id, ''), COALESCE(multipart_part_size, 0), multipart_finalizing_at`, fileID, uploadID, targetStatus))
	if err == nil {
		return file, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return FileServiceRecord{}, false, err
	}
	file, found, err := s.GetFile(ctx, fileID)
	if err != nil || !found {
		return file, false, err
	}
	return file, file.Status == targetStatus && file.MultipartUploadID == uploadID, nil
}

func (s *SQLFileServiceStore) GetBlob(ctx context.Context, blobHash string) (FileServiceBlob, bool, error) {
	blob, err := scanFileServiceBlob(s.db.QueryRowContext(ctx, `
SELECT blob_hash, storage_provider, bucket, object_key, COALESCE(etag, ''), size_bytes, mime_type, created_at
FROM blobs
WHERE blob_hash = $1
LIMIT 1`, blobHash))
	if errors.Is(err, sql.ErrNoRows) {
		return FileServiceBlob{}, false, nil
	}
	return blob, err == nil, err
}

func (s *SQLFileServiceStore) CommitFile(ctx context.Context, fileID string, blob FileServiceBlob) (FileServiceRecord, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return FileServiceRecord{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if blob.CreatedAt == "" {
		blob.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	current, err := scanFileServiceRecord(tx.QueryRowContext(ctx, `
SELECT file_id, COALESCE(blob_hash, ''), status, filename, mime_type, size_bytes, owner, scope_type, COALESCE(scope_value, ''), source_module, COALESCE(source_ref, ''), created_at, committed_at, deleted_at, COALESCE(multipart_upload_id, ''), COALESCE(multipart_part_size, 0), multipart_finalizing_at
  FROM files
 WHERE file_id = $1
 FOR UPDATE`, fileID))
	if errors.Is(err, sql.ErrNoRows) {
		return FileServiceRecord{}, false, nil
	}
	if err != nil {
		return FileServiceRecord{}, false, err
	}
	if current.Status != "pending" && current.Status != fileServiceMultipartStatusCompleted {
		if err := tx.Commit(); err != nil {
			return FileServiceRecord{}, false, err
		}
		return current, true, nil
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO blobs (blob_hash, storage_provider, bucket, object_key, etag, size_bytes, mime_type, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (blob_hash) DO NOTHING`, blob.BlobHash, firstString(blob.StorageProvider, "seaweedfs"), blob.Bucket, blob.ObjectKey, nullableSQLString(blob.ETag), blob.SizeBytes, blob.MimeType, blob.CreatedAt); err != nil {
		return FileServiceRecord{}, false, err
	}
	file, err := scanFileServiceRecord(tx.QueryRowContext(ctx, `
UPDATE files
	   SET blob_hash = $2, status = 'ready', committed_at = now(), multipart_upload_id = null, multipart_part_size = null, multipart_finalizing_at = null
	 WHERE file_id = $1 AND status IN ('pending', 'multipart_completed')
RETURNING file_id, COALESCE(blob_hash, ''), status, filename, mime_type, size_bytes, owner, scope_type, COALESCE(scope_value, ''), source_module, COALESCE(source_ref, ''), created_at, committed_at, deleted_at, COALESCE(multipart_upload_id, ''), COALESCE(multipart_part_size, 0), multipart_finalizing_at`, fileID, blob.BlobHash))
	if errors.Is(err, sql.ErrNoRows) {
		return FileServiceRecord{}, false, errors.New("file state changed during commit")
	}
	if err != nil {
		return FileServiceRecord{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return FileServiceRecord{}, false, err
	}
	return file, true, nil
}

func (s *SQLFileServiceStore) DeleteFile(ctx context.Context, fileID string, deletedAt string) (FileServiceRecord, bool, error) {
	if deletedAt == "" {
		deletedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	file, err := scanFileServiceRecord(s.db.QueryRowContext(ctx, `
UPDATE files
   SET status = 'deleted', deleted_at = $2
 WHERE file_id = $1 AND status <> 'deleted'
RETURNING file_id, COALESCE(blob_hash, ''), status, filename, mime_type, size_bytes, owner, scope_type, COALESCE(scope_value, ''), source_module, COALESCE(source_ref, ''), created_at, committed_at, deleted_at, COALESCE(multipart_upload_id, ''), COALESCE(multipart_part_size, 0), multipart_finalizing_at`, fileID, deletedAt))
	if errors.Is(err, sql.ErrNoRows) {
		return s.GetFile(ctx, fileID)
	}
	return file, err == nil, err
}

func (s *SQLFileServiceStore) ListStalePendingFiles(ctx context.Context, createdBefore string, limit int) ([]FileServiceRecord, error) {
	cutoff, err := time.Parse(time.RFC3339Nano, createdBefore)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT file_id, COALESCE(blob_hash, ''), status, filename, mime_type, size_bytes, owner, scope_type, COALESCE(scope_value, ''), source_module, COALESCE(source_ref, ''), created_at, committed_at, deleted_at, COALESCE(multipart_upload_id, ''), COALESCE(multipart_part_size, 0), multipart_finalizing_at
FROM files
	WHERE ((status = 'pending' AND created_at < $1)
	    OR (status IN ('multipart_completing', 'multipart_completed', 'multipart_aborting', 'multipart_deleting') AND COALESCE(multipart_finalizing_at, created_at) < $1))
ORDER BY created_at ASC
LIMIT $2`, cutoff, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []FileServiceRecord
	for rows.Next() {
		file, err := scanFileServiceRecord(rows)
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	return files, rows.Err()
}

type sqlScanner interface {
	Scan(dest ...any) error
}

func scanFileServiceRecord(row sqlScanner) (FileServiceRecord, error) {
	var file FileServiceRecord
	var createdAt time.Time
	var committedAt sql.NullTime
	var deletedAt sql.NullTime
	var finalizingAt sql.NullTime
	err := row.Scan(&file.FileID, &file.BlobHash, &file.Status, &file.Filename, &file.MimeType, &file.SizeBytes, &file.Owner, &file.ScopeType, &file.ScopeValue, &file.SourceModule, &file.SourceRef, &createdAt, &committedAt, &deletedAt, &file.MultipartUploadID, &file.MultipartPartSize, &finalizingAt)
	if err == nil {
		file.CreatedAt = createdAt.UTC().Format(time.RFC3339Nano)
		if committedAt.Valid {
			file.CommittedAt = committedAt.Time.UTC().Format(time.RFC3339Nano)
		}
		if deletedAt.Valid {
			file.DeletedAt = deletedAt.Time.UTC().Format(time.RFC3339Nano)
		}
		if finalizingAt.Valid {
			file.MultipartFinalizingAt = finalizingAt.Time.UTC().Format(time.RFC3339Nano)
		}
	}
	return file, err
}

func scanFileServiceBlob(row sqlScanner) (FileServiceBlob, error) {
	var blob FileServiceBlob
	var createdAt time.Time
	err := row.Scan(&blob.BlobHash, &blob.StorageProvider, &blob.Bucket, &blob.ObjectKey, &blob.ETag, &blob.SizeBytes, &blob.MimeType, &createdAt)
	if err == nil {
		blob.CreatedAt = createdAt.UTC().Format(time.RFC3339Nano)
	}
	return blob, err
}

type S3FileServiceConfig struct {
	Endpoint                   string
	Region                     string
	Bucket                     string
	AccessKeyID                string
	SecretAccessKey            string
	ForcePathStyle             bool
	EndpointHostIncludesBucket bool
}

type S3FileServiceSigner struct {
	config S3FileServiceConfig
	client *http.Client
}

func NewS3FileServiceSigner(config S3FileServiceConfig) *S3FileServiceSigner {
	return &S3FileServiceSigner{config: config, client: &http.Client{Timeout: 10 * time.Second}}
}

func (s *S3FileServiceSigner) PresignPut(_ context.Context, input FileServiceSignInput) (FileServiceSignedURL, error) {
	url, err := s.presign("PUT", input, nil)
	return FileServiceSignedURL{URL: url, Headers: cloneStringMap(input.Headers)}, err
}

func (s *S3FileServiceSigner) PresignGet(_ context.Context, input FileServiceSignInput) (FileServiceSignedURL, error) {
	extra := url.Values{}
	if input.ForceDownload {
		extra.Set("response-content-disposition", httpserve.ContentDisposition("attachment", firstString(input.Filename, "download.bin")))
	}
	url, err := s.presign("GET", input, extra)
	return FileServiceSignedURL{URL: url, Headers: cloneStringMap(input.Headers)}, err
}

func (s *S3FileServiceSigner) HeadObject(ctx context.Context, bucket string, key string) (FileServiceObjectMeta, error) {
	url, err := s.presign("HEAD", FileServiceSignInput{Bucket: bucket, Key: key, ExpiresIn: 60}, nil)
	if err != nil {
		return FileServiceObjectMeta{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return FileServiceObjectMeta{}, err
	}
	res, err := s.client.Do(req)
	if err != nil {
		return FileServiceObjectMeta{}, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return FileServiceObjectMeta{}, fmt.Errorf("head object status %d", res.StatusCode)
	}
	meta := FileServiceObjectMeta{
		ETag:     res.Header.Get("ETag"),
		MimeType: res.Header.Get("Content-Type"),
	}
	if raw := strings.TrimSpace(res.Header.Get("Content-Length")); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil {
			meta.SizeBytes = parsed
			meta.SizeKnown = true
		}
	}
	_, _ = io.Copy(io.Discard, res.Body)
	return meta, nil
}

func (s *S3FileServiceSigner) DeleteObject(ctx context.Context, bucket string, key string) error {
	url, err := s.presign("DELETE", FileServiceSignInput{Bucket: bucket, Key: key, ExpiresIn: 60}, nil)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, nil)
	if err != nil {
		return err
	}
	res, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("delete object status %d", res.StatusCode)
	}
	return nil
}

func (s *S3FileServiceSigner) presign(method string, input FileServiceSignInput, extra url.Values) (string, error) {
	endpoint, err := url.Parse(firstString(s.config.Endpoint, "http://127.0.0.1:8333"))
	if err != nil {
		return "", err
	}
	bucket := firstString(input.Bucket, s.config.Bucket)
	if bucket == "" {
		return "", errors.New("s3 bucket required")
	}
	if s.config.EndpointHostIncludesBucket {
		if err := s.validateBucketBoundEndpoint(endpoint, bucket); err != nil {
			return "", err
		}
	}
	now := time.Now().UTC()
	scopeDate := now.Format("20060102")
	amzDate := now.Format("20060102T150405Z")
	region := firstString(s.config.Region, "us-east-1")
	service := "s3"
	credentialScope := strings.Join([]string{scopeDate, region, service, "aws4_request"}, "/")
	accessKey := firstString(s.config.AccessKeyID, "jclaw-dev")
	secretKey := firstString(s.config.SecretAccessKey, "jclaw-dev-secret")
	expires := input.ExpiresIn
	if expires <= 0 {
		expires = 300
	}

	u := *endpoint
	if s.config.ForcePathStyle {
		u.Path = joinURLPath(endpoint.Path, bucket, input.Key)
	} else if s.config.EndpointHostIncludesBucket {
		u.Path = joinURLPath(endpoint.Path, input.Key)
	} else {
		u.Host = bucket + "." + endpoint.Host
		u.Path = joinURLPath(endpoint.Path, input.Key)
	}
	u.RawQuery = ""
	query := url.Values{}
	if extra != nil {
		for key, values := range extra {
			for _, value := range values {
				query.Add(key, value)
			}
		}
	}
	query.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	query.Set("X-Amz-Credential", accessKey+"/"+credentialScope)
	query.Set("X-Amz-Date", amzDate)
	query.Set("X-Amz-Expires", strconv.Itoa(expires))
	signedHeaderValues := map[string]string{"host": u.Host}
	for key, value := range input.Headers {
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.Join(strings.Fields(value), " ")
		if key != "" && key != "host" && value != "" {
			signedHeaderValues[key] = value
		}
	}
	signedHeaderNames := make([]string, 0, len(signedHeaderValues))
	for key := range signedHeaderValues {
		signedHeaderNames = append(signedHeaderNames, key)
	}
	sort.Strings(signedHeaderNames)
	signedHeaders := strings.Join(signedHeaderNames, ";")
	query.Set("X-Amz-SignedHeaders", signedHeaders)

	canonicalQuery := canonicalQueryString(query)
	canonicalURI := canonicalURI(u.Path)
	var canonicalHeaderBuilder strings.Builder
	for _, key := range signedHeaderNames {
		canonicalHeaderBuilder.WriteString(key)
		canonicalHeaderBuilder.WriteByte(':')
		canonicalHeaderBuilder.WriteString(signedHeaderValues[key])
		canonicalHeaderBuilder.WriteByte('\n')
	}
	canonicalHeaders := canonicalHeaderBuilder.String()
	canonicalRequest := strings.Join([]string{
		method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		signedHeaders,
		"UNSIGNED-PAYLOAD",
	}, "\n")
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		credentialScope,
		hex.EncodeToString(sha256Bytes([]byte(canonicalRequest))),
	}, "\n")
	signature := hmacHex(signingKey(secretKey, scopeDate, region, service), stringToSign)
	query.Set("X-Amz-Signature", signature)
	u.RawQuery = canonicalQueryString(query)
	return u.String(), nil
}

func (s *S3FileServiceSigner) validateBucketBoundEndpoint(endpoint *url.URL, bucket string) error {
	if s.config.ForcePathStyle {
		return errors.New("s3 endpoint bucket mode is ambiguous")
	}
	if endpoint == nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.Port() != "" || endpoint.User != nil || endpoint.Path != "" || endpoint.RawPath != "" || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return errors.New("bucket-bound s3 endpoint must be an HTTPS origin without credentials, port, path, query, or fragment")
	}
	configuredBucket := strings.TrimSpace(s.config.Bucket)
	if configuredBucket == "" || bucket != configuredBucket {
		return errors.New("bucket-bound s3 endpoint cannot override its configured bucket")
	}
	return nil
}

func cloneStringMap(input map[string]string) map[string]string {
	if len(input) == 0 {
		return map[string]string{}
	}
	out := make(map[string]string, len(input))
	for key, value := range input {
		out[key] = value
	}
	return out
}

func readFileServiceJSONMap(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	defer r.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.UseNumber()
	var body map[string]any
	if err := decoder.Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON"})
		return nil, false
	}
	if body == nil {
		body = map[string]any{}
	}
	return body, true
}

func normalizeFileServiceName(value string, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		value = fallback
	}
	value = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r < 32 {
			return '_'
		}
		return r
	}, value)
	runes := []rune(value)
	if len(runes) > 255 {
		value = string(runes[:255])
	}
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func sanitizeFileServiceKeyPart(value string, fallback string) string {
	value = normalizeFileServiceName(value, fallback)
	var out []rune
	lastUnderscore := false
	for _, r := range value {
		allowed := unicode.IsLetter(r) || unicode.IsNumber(r) || r == '.' || r == '_' || r == '-'
		if allowed {
			out = append(out, r)
			lastUnderscore = false
			continue
		}
		if !lastUnderscore {
			out = append(out, '_')
			lastUnderscore = true
		}
	}
	clean := strings.Trim(string(out), "_")
	runes := []rune(clean)
	if len(runes) > 160 {
		clean = string(runes[:160])
	}
	if clean == "" {
		return fallback
	}
	return clean
}

func newFileServiceID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("fil_%d", time.Now().UnixNano())
	}
	return "fil_" + hex.EncodeToString(buf)
}

func normalizeResourceUsername(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func int64FromAny(value any, fallback int64) int64 {
	switch typed := value.(type) {
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return parsed
		}
	case float64:
		if typed > 0 && typed == float64(int64(typed)) {
			return int64(typed)
		}
	case int:
		return int64(typed)
	case int64:
		return typed
	case string:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64); err == nil {
			return parsed
		}
	}
	return fallback
}

func firstNonNil(values ...any) any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func nullableSQLString(value string) any {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return value
}

func intEnv(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return parsed
}

func int64Env(key string, fallback int64) int64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	parsed, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return fallback
	}
	return parsed
}

func boolEnv(key string, fallback bool) bool {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	return raw == "1" || strings.EqualFold(raw, "true") || strings.EqualFold(raw, "yes")
}

func joinURLPath(parts ...string) string {
	cleaned := []string{}
	for _, part := range parts {
		part = strings.Trim(part, "/")
		if part != "" {
			cleaned = append(cleaned, part)
		}
	}
	if len(cleaned) == 0 {
		return "/"
	}
	return "/" + strings.Join(cleaned, "/")
}

func canonicalURI(rawPath string) string {
	if rawPath == "" {
		return "/"
	}
	segments := strings.Split(rawPath, "/")
	for i, segment := range segments {
		segments[i] = strings.ReplaceAll(url.PathEscape(segment), "%2F", "/")
	}
	out := strings.Join(segments, "/")
	if !strings.HasPrefix(out, "/") {
		out = "/" + out
	}
	return out
}

func canonicalQueryString(values url.Values) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := []string{}
	for _, key := range keys {
		vals := append([]string(nil), values[key]...)
		sort.Strings(vals)
		for _, value := range vals {
			parts = append(parts, awsEncode(key)+"="+awsEncode(value))
		}
	}
	return strings.Join(parts, "&")
}

func awsEncode(value string) string {
	return strings.ReplaceAll(url.QueryEscape(value), "+", "%20")
}

func sha256Bytes(body []byte) []byte {
	sum := sha256.Sum256(body)
	return sum[:]
}

func hmacBytes(key []byte, value string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(value))
	return mac.Sum(nil)
}

func hmacHex(key []byte, value string) string {
	return hex.EncodeToString(hmacBytes(key, value))
}

func signingKey(secret string, date string, region string, service string) []byte {
	kDate := hmacBytes([]byte("AWS4"+secret), date)
	kRegion := hmacBytes(kDate, region)
	kService := hmacBytes(kRegion, service)
	return hmacBytes(kService, "aws4_request")
}
