package resource

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	fileServiceMultipartPartSize         = int64(8 << 20)
	fileServiceMultipartMaxConcurrency   = 3
	fileServiceMultipartMaxParts         = 10000
	fileServiceMultipartStatusCompleting = "multipart_completing"
	fileServiceMultipartStatusCompleted  = "multipart_completed"
	fileServiceMultipartStatusAborting   = "multipart_aborting"
	fileServiceMultipartStatusDeleting   = "multipart_deleting"
)

type FileServiceMultipartPart struct {
	PartNumber int    `json:"part_number"`
	ETag       string `json:"etag,omitempty"`
}

type FileServiceMultipartSigner interface {
	InitiateMultipart(ctx context.Context, input FileServiceSignInput) (string, error)
	PresignUploadPart(ctx context.Context, input FileServiceSignInput, uploadID string, partNumber int) (FileServiceSignedURL, error)
	CompleteMultipart(ctx context.Context, input FileServiceSignInput, uploadID string, parts []FileServiceMultipartPart) (string, error)
	AbortMultipart(ctx context.Context, input FileServiceSignInput, uploadID string) error
}

func (s *Service) multipartSigner() (FileServiceMultipartSigner, bool) {
	signer, ok := s.signer.(FileServiceMultipartSigner)
	return signer, ok
}

func (s *Service) handleFileServiceMultipartInitiate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	actor, ok := s.requireFileServiceToken(w, r)
	if !ok {
		return
	}
	signer, ok := s.multipartSigner()
	if !ok {
		writeJSON(w, http.StatusNotImplemented, map[string]any{"error": "multipart upload is unavailable"})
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
	partSize := int64FromAny(body["part_size_bytes"], fileServiceMultipartPartSize)
	if partSize != fileServiceMultipartPartSize {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "part_size_bytes must be 8 MiB"})
		return
	}
	partCount := int((file.SizeBytes + partSize - 1) / partSize)
	if partCount < 1 || partCount > fileServiceMultipartMaxParts {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "multipart part count exceeds storage limit"})
		return
	}
	created, err := s.files.CreatePendingFile(r.Context(), file)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	input := FileServiceSignInput{
		Bucket: s.config.FileS3Bucket, Key: s.fileServiceObjectKey(created),
		MimeType: created.MimeType, ExpiresIn: s.config.FileUploadURLTTLSeconds,
	}
	uploadID, err := signer.InitiateMultipart(r.Context(), input)
	if err != nil {
		_, _, _ = s.files.DeleteFile(r.Context(), created.FileID, time.Now().UTC().Format(time.RFC3339Nano))
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "object storage multipart initiation failed"})
		return
	}
	if err := s.files.SetMultipartUpload(r.Context(), created.FileID, uploadID, partSize); err != nil {
		_ = signer.AbortMultipart(r.Context(), input, uploadID)
		_, _, _ = s.files.DeleteFile(r.Context(), created.FileID, time.Now().UTC().Format(time.RFC3339Nano))
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "multipart upload state could not be persisted"})
		return
	}
	parts := make([]map[string]any, 0, partCount)
	for partNumber := 1; partNumber <= partCount; partNumber++ {
		upload, signErr := signer.PresignUploadPart(r.Context(), input, uploadID, partNumber)
		if signErr != nil {
			_ = signer.AbortMultipart(r.Context(), input, uploadID)
			_, _, _ = s.files.DeleteFile(r.Context(), created.FileID, time.Now().UTC().Format(time.RFC3339Nano))
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "object storage multipart signing failed"})
			return
		}
		parts = append(parts, multipartUploadPartContract(partNumber, upload, s.config.FileUploadURLTTLSeconds))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "file_id": created.FileID, "upload_id": uploadID,
		"part_size_bytes": partSize, "max_concurrency": fileServiceMultipartMaxConcurrency,
		"parts": parts,
	})
}

func (s *Service) handleFileServiceMultipartPart(w http.ResponseWriter, r *http.Request, fileID string, actor string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	signer, ok := s.multipartSigner()
	if !ok {
		writeJSON(w, http.StatusNotImplemented, map[string]any{"error": "multipart upload is unavailable"})
		return
	}
	body, ok := readFileServiceJSONMap(w, r)
	if !ok {
		return
	}
	file, ok := s.requirePendingMultipartFile(w, r, fileID, actor)
	if !ok {
		return
	}
	uploadID, err := normalizeMultipartUploadID(stringFrom(body, "upload_id"))
	partNumber := int(int64FromAny(body["part_number"], 0))
	expectedParts := int((file.SizeBytes + fileServiceMultipartPartSize - 1) / fileServiceMultipartPartSize)
	if err != nil || uploadID != file.MultipartUploadID || partNumber < 1 || partNumber > expectedParts {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid multipart part request"})
		return
	}
	upload, err := signer.PresignUploadPart(r.Context(), FileServiceSignInput{
		Bucket: s.config.FileS3Bucket, Key: s.fileServiceObjectKey(file), MimeType: file.MimeType,
		ExpiresIn: s.config.FileUploadURLTTLSeconds,
	}, uploadID, partNumber)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "object storage multipart signing failed"})
		return
	}
	writeJSON(w, http.StatusOK, multipartUploadPartContract(partNumber, upload, s.config.FileUploadURLTTLSeconds))
}

func (s *Service) handleFileServiceMultipartComplete(w http.ResponseWriter, r *http.Request, fileID string, actor string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	signer, ok := s.multipartSigner()
	if !ok {
		writeJSON(w, http.StatusNotImplemented, map[string]any{"error": "multipart upload is unavailable"})
		return
	}
	body, ok := readFileServiceJSONMap(w, r)
	if !ok {
		return
	}
	file, ok := s.requireMultipartFile(w, r, fileID, actor, "pending", fileServiceMultipartStatusCompleting, fileServiceMultipartStatusCompleted)
	if !ok {
		return
	}
	uploadID, err := normalizeMultipartUploadID(stringFrom(body, "upload_id"))
	parts, partsErr := normalizeMultipartParts(body["parts"])
	expectedParts := int((file.SizeBytes + fileServiceMultipartPartSize - 1) / fileServiceMultipartPartSize)
	if err != nil || uploadID != file.MultipartUploadID || partsErr != nil || len(parts) != expectedParts {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid multipart completion request"})
		return
	}
	var etag string
	if file.Status == fileServiceMultipartStatusCompleted {
		var touched bool
		var touchErr error
		file, touched, touchErr = s.files.MarkMultipartCompleted(r.Context(), file.FileID, uploadID)
		if touchErr != nil || !touched {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "multipart completion lease could not be renewed"})
			return
		}
		objectMeta, headErr := s.signer.HeadObject(r.Context(), s.config.FileS3Bucket, s.fileServiceObjectKey(file))
		if headErr != nil || !objectMeta.SizeKnown || objectMeta.SizeBytes != file.SizeBytes {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "completed multipart object is unavailable"})
			return
		}
		etag = objectMeta.ETag
	} else {
		file, claimed, claimErr := s.files.ClaimMultipartCompletion(r.Context(), file.FileID, uploadID)
		if claimErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "multipart completion state could not be persisted"})
			return
		}
		if !claimed {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "multipart upload is already finalizing"})
			return
		}
		etag, err = signer.CompleteMultipart(r.Context(), FileServiceSignInput{
			Bucket: s.config.FileS3Bucket, Key: s.fileServiceObjectKey(file), MimeType: file.MimeType,
			ExpiresIn: s.config.FileUploadURLTTLSeconds,
		}, uploadID, parts)
	}
	if file.Status != fileServiceMultipartStatusCompleted && (err != nil || uploadID != file.MultipartUploadID) {

		objectMeta, headErr := s.signer.HeadObject(r.Context(), s.config.FileS3Bucket, s.fileServiceObjectKey(file))
		if headErr != nil || !objectMeta.SizeKnown || objectMeta.SizeBytes != file.SizeBytes {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "object storage multipart completion failed"})
			return
		}
		etag = objectMeta.ETag
	}
	verificationDownload, err := s.signer.PresignGet(r.Context(), FileServiceSignInput{
		Bucket: s.config.FileS3Bucket, Key: s.fileServiceObjectKey(file), ExpiresIn: s.config.FileDownloadURLTTLSeconds,
	})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "multipart verification signing failed"})
		return
	}
	if file.Status != fileServiceMultipartStatusCompleted {
		if _, marked, markErr := s.files.MarkMultipartCompleted(r.Context(), file.FileID, uploadID); markErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "multipart completion state could not be persisted"})
			return
		} else if !marked {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "multipart upload finalization changed"})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "file_id": file.FileID, "etag": strings.Trim(etag, `"`),
		"verification_download": map[string]any{"method": "GET", "url": verificationDownload.URL, "expires_in": s.config.FileDownloadURLTTLSeconds},
	})
}

func (s *Service) handleFileServiceMultipartAbort(w http.ResponseWriter, r *http.Request, fileID string, actor string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	signer, ok := s.multipartSigner()
	if !ok {
		writeJSON(w, http.StatusNotImplemented, map[string]any{"error": "multipart upload is unavailable"})
		return
	}
	body, ok := readFileServiceJSONMap(w, r)
	if !ok {
		return
	}
	file, ok := s.requireMultipartFile(w, r, fileID, actor, "pending", fileServiceMultipartStatusAborting)
	if !ok {
		return
	}
	uploadID, err := normalizeMultipartUploadID(stringFrom(body, "upload_id"))
	if err != nil || uploadID != file.MultipartUploadID {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid upload_id"})
		return
	}
	if s.multipartObjectIsComplete(r.Context(), file) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "multipart completion is already materialized"})
		return
	}
	file, claimed, claimErr := s.files.ClaimMultipartAbort(r.Context(), file.FileID, uploadID)
	if claimErr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "multipart abort state could not be persisted"})
		return
	}
	if !claimed {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "multipart upload is already finalizing"})
		return
	}
	input := FileServiceSignInput{
		Bucket: s.config.FileS3Bucket, Key: s.fileServiceObjectKey(file), ExpiresIn: 60,
	}
	if err := signer.AbortMultipart(r.Context(), FileServiceSignInput{
		Bucket: input.Bucket, Key: input.Key, ExpiresIn: input.ExpiresIn,
	}, uploadID); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "object storage multipart abort failed"})
		return
	}

	if s.multipartObjectIsComplete(r.Context(), file) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "multipart completion is already materialized"})
		return
	}
	if err := s.signer.DeleteObject(r.Context(), s.config.FileS3Bucket, s.fileServiceObjectKey(file)); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "object storage multipart object deletion failed"})
		return
	}
	deleted, deletedOK, deleteErr := s.files.DeleteFile(r.Context(), file.FileID, time.Now().UTC().Format(time.RFC3339Nano))
	if deleteErr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "multipart metadata could not be deleted"})
		return
	}
	if !deletedOK || deleted.Status != "deleted" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "multipart metadata deletion did not complete"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "file_id": file.FileID})
}

func (s *Service) multipartObjectIsComplete(ctx context.Context, file FileServiceRecord) bool {
	meta, err := s.signer.HeadObject(ctx, s.config.FileS3Bucket, s.fileServiceObjectKey(file))
	return err == nil && meta.SizeKnown && meta.SizeBytes == file.SizeBytes
}

func (s *Service) requirePendingMultipartFile(w http.ResponseWriter, r *http.Request, fileID string, actor string) (FileServiceRecord, bool) {
	return s.requireMultipartFile(w, r, fileID, actor, "pending")
}

func (s *Service) requireMultipartFile(w http.ResponseWriter, r *http.Request, fileID string, actor string, allowedStatuses ...string) (FileServiceRecord, bool) {
	file, found, err := s.files.GetFile(r.Context(), strings.TrimSpace(fileID))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return FileServiceRecord{}, false
	}
	statusAllowed := false
	for _, status := range allowedStatuses {
		statusAllowed = statusAllowed || file.Status == status
	}
	if !found || !statusAllowed || !canReadFileServiceRecord(file, FileServiceReadContext{
		Actor: actor, ScopeType: r.Header.Get("X-JClaw-Scope-Type"), ScopeValue: r.Header.Get("X-JClaw-Scope-Value"),
	}) || !canDeleteFileServiceRecord(file, actor) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return FileServiceRecord{}, false
	}
	return file, true
}

func multipartUploadPartContract(partNumber int, upload FileServiceSignedURL, expiresIn int) map[string]any {
	return map[string]any{"part_number": partNumber, "upload": map[string]any{
		"method": "PUT", "url": upload.URL, "headers": upload.Headers, "expires_in": expiresIn,
	}}
}

func normalizeMultipartUploadID(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 2048 || strings.ContainsAny(value, "\r\n\x00") {
		return "", errors.New("invalid upload id")
	}
	return value, nil
}

func normalizeMultipartParts(value any) ([]FileServiceMultipartPart, error) {
	raw, ok := value.([]any)
	if !ok || len(raw) == 0 || len(raw) > fileServiceMultipartMaxParts {
		return nil, errors.New("invalid multipart parts")
	}
	parts := make([]FileServiceMultipartPart, 0, len(raw))
	seen := map[int]bool{}
	for _, item := range raw {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, errors.New("invalid multipart part")
		}
		partNumber := int(int64FromAny(entry["part_number"], 0))
		etag := strings.Trim(strings.TrimSpace(stringFrom(entry, "etag")), `"`)
		if partNumber < 1 || partNumber > fileServiceMultipartMaxParts || seen[partNumber] || etag == "" || len(etag) > 200 || strings.ContainsAny(etag, "\r\n<>") {
			return nil, errors.New("invalid multipart part")
		}
		seen[partNumber] = true
		parts = append(parts, FileServiceMultipartPart{PartNumber: partNumber, ETag: etag})
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].PartNumber < parts[j].PartNumber })
	for index, part := range parts {
		if part.PartNumber != index+1 {
			return nil, errors.New("multipart parts must be contiguous")
		}
	}
	return parts, nil
}

type initiateMultipartUploadResult struct {
	XMLName  xml.Name `xml:"InitiateMultipartUploadResult"`
	UploadID string   `xml:"UploadId"`
}

type completeMultipartUploadBody struct {
	XMLName xml.Name                      `xml:"CompleteMultipartUpload"`
	Parts   []completeMultipartUploadPart `xml:"Part"`
}

type completeMultipartUploadPart struct {
	PartNumber int    `xml:"PartNumber"`
	ETag       string `xml:"ETag"`
}

type completeMultipartUploadResult struct {
	XMLName xml.Name `xml:"CompleteMultipartUploadResult"`
	ETag    string   `xml:"ETag"`
}

type multipartStorageError struct {
	XMLName xml.Name `xml:"Error"`
	Code    string   `xml:"Code"`
}

func (s *S3FileServiceSigner) InitiateMultipart(ctx context.Context, input FileServiceSignInput) (string, error) {
	target, err := s.presign(http.MethodPost, input, url.Values{"uploads": {""}})
	if err != nil {
		return "", err
	}
	res, err := s.doMultipartRequest(ctx, http.MethodPost, target, nil, input.MimeType)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, res.Body)
		return "", fmt.Errorf("initiate multipart status %d", res.StatusCode)
	}
	var result initiateMultipartUploadResult
	if err := xml.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&result); err != nil {
		return "", err
	}
	if result.XMLName.Local != "InitiateMultipartUploadResult" {
		return "", errors.New("invalid initiate multipart response")
	}
	return normalizeMultipartUploadID(result.UploadID)
}

func (s *S3FileServiceSigner) PresignUploadPart(_ context.Context, input FileServiceSignInput, uploadID string, partNumber int) (FileServiceSignedURL, error) {
	if _, err := normalizeMultipartUploadID(uploadID); err != nil || partNumber < 1 || partNumber > fileServiceMultipartMaxParts {
		return FileServiceSignedURL{}, errors.New("invalid multipart part")
	}
	target, err := s.presign(http.MethodPut, input, url.Values{"uploadId": {uploadID}, "partNumber": {strconv.Itoa(partNumber)}})
	return FileServiceSignedURL{URL: target, Headers: map[string]string{}}, err
}

func (s *S3FileServiceSigner) CompleteMultipart(ctx context.Context, input FileServiceSignInput, uploadID string, parts []FileServiceMultipartPart) (string, error) {
	if _, err := normalizeMultipartUploadID(uploadID); err != nil {
		return "", err
	}
	body := completeMultipartUploadBody{Parts: make([]completeMultipartUploadPart, 0, len(parts))}
	for _, part := range parts {
		body.Parts = append(body.Parts, completeMultipartUploadPart{PartNumber: part.PartNumber, ETag: `"` + strings.Trim(part.ETag, `"`) + `"`})
	}
	encoded, err := xml.Marshal(body)
	if err != nil {
		return "", err
	}
	target, err := s.presign(http.MethodPost, input, url.Values{"uploadId": {uploadID}})
	if err != nil {
		return "", err
	}
	res, err := s.doMultipartRequest(ctx, http.MethodPost, target, bytes.NewReader(encoded), "application/xml")
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, res.Body)
		return "", fmt.Errorf("complete multipart status %d", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return "", err
	}
	var root struct{ XMLName xml.Name }
	if err := xml.Unmarshal(raw, &root); err != nil {
		return "", err
	}
	if root.XMLName.Local == "Error" {
		var storageErr multipartStorageError
		_ = xml.Unmarshal(raw, &storageErr)
		return "", fmt.Errorf("complete multipart storage error: %s", firstString(strings.TrimSpace(storageErr.Code), "unknown"))
	}
	if root.XMLName.Local != "CompleteMultipartUploadResult" {
		return "", errors.New("invalid complete multipart response")
	}
	var result completeMultipartUploadResult
	if err := xml.Unmarshal(raw, &result); err != nil {
		return "", err
	}
	etag := strings.Trim(firstString(result.ETag, res.Header.Get("ETag")), `"`)
	if etag == "" || len(etag) > 200 || strings.ContainsAny(etag, "\r\n") {
		return "", errors.New("complete multipart response missing etag")
	}
	return etag, nil
}

func (s *S3FileServiceSigner) AbortMultipart(ctx context.Context, input FileServiceSignInput, uploadID string) error {
	if _, err := normalizeMultipartUploadID(uploadID); err != nil {
		return err
	}
	target, err := s.presign(http.MethodDelete, input, url.Values{"uploadId": {uploadID}})
	if err != nil {
		return err
	}
	res, err := s.doMultipartRequest(ctx, http.MethodDelete, target, nil, "")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var storageErr multipartStorageError
	_ = xml.Unmarshal(raw, &storageErr)
	if res.StatusCode == http.StatusNotFound && strings.EqualFold(strings.TrimSpace(storageErr.Code), "NoSuchUpload") {
		return nil
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("abort multipart status %d", res.StatusCode)
	}
	return nil
}

func (s *S3FileServiceSigner) doMultipartRequest(ctx context.Context, method string, target string, body io.Reader, contentType string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return s.client.Do(req)
}
