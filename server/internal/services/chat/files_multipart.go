package chat

import (
	"crypto/hmac"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/objectstore"
)

const chatMultipartPartSize = int64(8 << 20)

func (s *Service) handleMultipartUploadInitiate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if !s.mattermostEnabled() || !s.fileServiceConfigured() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "multipart attachment transfer unavailable"})
		return
	}
	client, identity, errPayload, ok := s.mattermostClientForRequest(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, errPayload)
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	channelID := strings.TrimSpace(stringFrom(body, "channel_id"))
	filename := decodeChatFilename(stringFrom(body, "filename"), "attachment.bin")
	mimeType, mimeErr := normalizeDirectUploadMime(stringFrom(body, "mime_type"))
	sizeBytes := int64FromAny(body["size_bytes"], 0)
	sha256Hex, shaErr := normalizeDirectUploadSHA256(stringFrom(body, "sha256"))
	partSize := int64FromAny(body["part_size_bytes"], chatMultipartPartSize)
	if mimeErr != nil || shaErr != nil || channelID == "" || len(channelID) > 200 || sizeBytes <= 0 || sizeBytes > chatUploadMaxBytes || partSize != chatMultipartPartSize {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid attachment metadata"})
		return
	}
	if strings.TrimSpace(identity.UID) == "" || client.verifyMembership(r.Context(), channelID, identity.UID) != nil || s.ensureMattermostChannelIDAccessible(r.Context(), client, channelID, identity.Username, identity.UID) != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "你不是该频道的成员"})
		return
	}
	actor := normalizeUsername(identity.Username)
	base := strings.TrimRight(strings.TrimSpace(s.config.FileServiceURL), "/")
	var initiated map[string]any
	err := s.fileServiceJSON(r.Context(), http.MethodPost, base+"/v1/files/multipart/initiate", actor, "project", channelID, map[string]any{
		"filename": filename, "mime_type": mimeType, "size_bytes": sizeBytes,
		"owner": actor, "scope_type": "project", "scope_value": channelID,
		"source_module": "chat-attachment", "source_ref": "channel:" + channelID,
		"part_size_bytes": chatMultipartPartSize,
	}, &initiated)
	if err != nil {
		var downstream fileServiceHTTPError
		if errors.As(err, &downstream) && (downstream.Status == http.StatusNotFound || downstream.Status == http.StatusMethodNotAllowed || downstream.Status == http.StatusNotImplemented) {
			writeJSON(w, downstream.Status, map[string]any{"error": downstream.Error()})
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	fileID := strings.TrimSpace(anyString(initiated["file_id"]))
	uploadID := strings.TrimSpace(anyString(initiated["upload_id"]))
	if fileID == "" || uploadID == "" {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "file-service returned incomplete multipart contract"})
		return
	}
	ticket, err := s.signDirectUploadTicket(chatDirectUploadTicket{
		Version: 1, FileID: fileID, Username: actor, ChannelID: channelID, Filename: filename,
		MimeType: mimeType, SizeBytes: sizeBytes, SHA256: sha256Hex, UploadID: uploadID,
		ExpiresAt: time.Now().UTC().Add(time.Hour).Unix(),
	})
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "multipart attachment transfer unavailable"})
		return
	}
	initiated["ok"] = true
	initiated["commit_token"] = ticket
	decorateMultipartTransferContracts(initiated)
	writeJSON(w, http.StatusOK, initiated)
}

func (s *Service) handleMultipartUploadPart(w http.ResponseWriter, r *http.Request, fileID string) {
	body, ticket, actor, channelID, ok := s.authorizeMultipartRequest(w, r, fileID)
	if !ok {
		return
	}
	partNumber := int64FromAny(body["part_number"], 0)
	if partNumber < 1 || partNumber > 10000 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid part_number"})
		return
	}
	base := strings.TrimRight(strings.TrimSpace(s.config.FileServiceURL), "/")
	var refreshed map[string]any
	if err := s.fileServiceJSON(r.Context(), http.MethodPost, base+"/v1/files/"+url.PathEscape(ticket.FileID)+"/multipart/part", actor, "project", channelID, map[string]any{
		"upload_id": ticket.UploadID, "part_number": partNumber,
	}, &refreshed); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	decorateMultipartTransferContracts(refreshed)
	writeJSON(w, http.StatusOK, refreshed)
}

func decorateMultipartTransferContracts(payload map[string]any) {
	decorate := func(upload map[string]any) {
		if upload != nil {
			upload["url"] = objectstore.PublicURL(anyString(upload["url"]))
			upload["host_class"] = chatTransferHostClass(anyString(upload["url"]))
		}
	}
	if upload, _ := payload["upload"].(map[string]any); upload != nil {
		decorate(upload)
		payload["host_class"] = upload["host_class"]
	}
	parts, _ := payload["parts"].([]any)
	for _, item := range parts {
		part, _ := item.(map[string]any)
		upload, _ := part["upload"].(map[string]any)
		decorate(upload)
		if payload["host_class"] == nil && upload != nil {
			payload["host_class"] = upload["host_class"]
		}
	}
}

func (s *Service) handleMultipartUploadComplete(w http.ResponseWriter, r *http.Request, fileID string) {
	body, ticket, actor, channelID, ok := s.authorizeMultipartRequest(w, r, fileID)
	if !ok {
		return
	}
	sha256Hex, shaErr := normalizeDirectUploadSHA256(stringFrom(body, "sha256"))
	sizeBytes := int64FromAny(body["size_bytes"], 0)
	parts, partsOK := body["parts"].([]any)
	if shaErr != nil || !hmac.Equal([]byte(sha256Hex), []byte(ticket.SHA256)) || sizeBytes != ticket.SizeBytes || !partsOK || len(parts) == 0 || len(parts) > 10000 {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "multipart completion metadata mismatch"})
		return
	}
	base := strings.TrimRight(strings.TrimSpace(s.config.FileServiceURL), "/")
	metadata, err := s.getFileServiceMetadata(r.Context(), ticket.FileID, actor, "project", channelID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "attachment not found"})
		return
	}
	file, _ := metadata["file"].(map[string]any)
	if !multipartUploadMetadataMatches(file, ticket) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "attachment scope mismatch"})
		return
	}
	if strings.EqualFold(anyString(file["status"]), "ready") {
		file["channel_id"] = channelID
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "file_id": ticket.FileID, "file_ids": []string{ticket.FileID},
			"files": []chatAttachmentMeta{chatAttachmentMetaFromMap(file)},
		})
		return
	}
	var completed map[string]any
	if err = s.fileServiceJSON(r.Context(), http.MethodPost, base+"/v1/files/"+url.PathEscape(ticket.FileID)+"/multipart/complete", actor, "project", channelID, map[string]any{
		"upload_id": ticket.UploadID, "parts": parts,
	}, &completed); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	metadata, err = s.getFileServiceMetadata(r.Context(), ticket.FileID, actor, "project", channelID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "attachment not found"})
		return
	}
	file, _ = metadata["file"].(map[string]any)
	if !multipartUploadMetadataMatches(file, ticket) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "attachment scope mismatch"})
		return
	}
	var committed map[string]any
	if err := s.fileServiceJSON(r.Context(), http.MethodPost, base+"/v1/files/"+url.PathEscape(ticket.FileID)+"/commit", actor, "project", channelID, map[string]any{
		"sha256": sha256Hex, "size_bytes": sizeBytes, "etag": strings.Trim(anyString(completed["etag"]), `"`),
	}, &committed); err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	committedFile, _ := committed["file"].(map[string]any)
	if committedFile == nil {
		committedFile = file
	}
	committedFile["channel_id"] = channelID
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "file_id": ticket.FileID, "file_ids": []string{ticket.FileID},
		"files": []chatAttachmentMeta{chatAttachmentMetaFromMap(committedFile)},
	})
}

func (s *Service) handleMultipartUploadAbort(w http.ResponseWriter, r *http.Request, fileID string) {
	_, ticket, actor, channelID, ok := s.authorizeMultipartRequest(w, r, fileID)
	if !ok {
		return
	}
	base := strings.TrimRight(strings.TrimSpace(s.config.FileServiceURL), "/")
	var aborted map[string]any
	if err := s.fileServiceJSON(r.Context(), http.MethodPost, base+"/v1/files/"+url.PathEscape(ticket.FileID)+"/multipart/abort", actor, "project", channelID, map[string]any{
		"upload_id": ticket.UploadID,
	}, &aborted); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, aborted)
}

func (s *Service) authorizeMultipartRequest(w http.ResponseWriter, r *http.Request, fileID string) (map[string]any, chatDirectUploadTicket, string, string, bool) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return nil, chatDirectUploadTicket{}, "", "", false
	}
	client, identity, errPayload, ok := s.mattermostClientForRequest(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, errPayload)
		return nil, chatDirectUploadTicket{}, "", "", false
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return nil, chatDirectUploadTicket{}, "", "", false
	}
	ticket, err := s.verifyDirectUploadTicket(stringFrom(body, "commit_token"))
	actor := normalizeUsername(identity.Username)
	channelID := strings.TrimSpace(stringFrom(body, "channel_id"))
	uploadID := strings.TrimSpace(stringFrom(body, "upload_id"))
	if err != nil || ticket.FileID != strings.TrimSpace(fileID) || ticket.Username != actor || ticket.ChannelID != channelID || ticket.UploadID == "" || ticket.UploadID != uploadID {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "upload authorization expired or invalid"})
		return nil, chatDirectUploadTicket{}, "", "", false
	}
	if strings.TrimSpace(identity.UID) == "" || client.verifyMembership(r.Context(), channelID, identity.UID) != nil || s.ensureMattermostChannelIDAccessible(r.Context(), client, channelID, identity.Username, identity.UID) != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "你不是该频道的成员"})
		return nil, chatDirectUploadTicket{}, "", "", false
	}
	return body, ticket, actor, channelID, true
}
