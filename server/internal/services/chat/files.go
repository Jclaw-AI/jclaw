package chat

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/httpserve"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/objectstore"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	chatUploadMaxBytes               = 2 << 30
	dynamicTranslationChannelID      = "dynamic-field"
	dynamicTranslationMaxTextBytes   = 8 << 10
	dynamicTranslationMaxSyntheticID = 160
)

var errChatUploadTooLarge = fmt.Errorf("附件太大，单个文件上限 %d GB", chatUploadMaxBytes>>30)

type spooledChatUpload struct {
	file      *os.File
	size      int64
	sha256Hex string
}

func (u *spooledChatUpload) Close() {
	if u == nil || u.file == nil {
		return
	}
	name := u.file.Name()
	_ = u.file.Close()
	_ = os.Remove(name)
	u.file = nil
}

func spoolChatUpload(src io.Reader) (*spooledChatUpload, error) {
	return spoolChatUploadLimit(src, chatUploadMaxBytes)
}

func spoolChatUploadLimit(src io.Reader, maxBytes int64) (*spooledChatUpload, error) {
	tmp, err := os.CreateTemp("", "chat-upload-*")
	if err != nil {
		return nil, err
	}
	spool := &spooledChatUpload{file: tmp}
	hasher := sha256.New()
	copied, err := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(src, maxBytes+1))
	if err != nil {
		spool.Close()
		return nil, err
	}
	if copied > maxBytes {
		spool.Close()
		return nil, errChatUploadTooLarge
	}
	spool.size = copied
	spool.sha256Hex = hex.EncodeToString(hasher.Sum(nil))
	return spool, nil
}

type chatFileMeta struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Mime        string    `json:"mime"`
	Size        int64     `json:"size"`
	Path        string    `json:"path"`
	ChannelID   string    `json:"channel_id"`
	UploadedBy  string    `json:"uploaded_by"`
	CreatedAt   time.Time `json:"created_at"`
	PreviewURL  string    `json:"url"`
	DownloadURL string    `json:"download_url"`
}

type chatDirectUploadTicket struct {
	Version   int    `json:"v"`
	FileID    string `json:"file_id"`
	Username  string `json:"username"`
	ChannelID string `json:"channel_id"`
	Filename  string `json:"filename"`
	MimeType  string `json:"mime_type"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
	UploadID  string `json:"upload_id,omitempty"`
	ExpiresAt int64  `json:"expires_at"`
}

func (s *Service) handleUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	channelID := strings.TrimSpace(r.URL.Query().Get("channel_id"))
	if channelID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "channel_id required"})
		return
	}
	contentType := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	if s.mattermostEnabled() && !isChatUploadMimeAllowed(contentType) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "invalid content-type"})
		return
	}
	if !s.mattermostEnabled() && !chatUploadMimeAllowed(contentType) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "只支持图片或视频附件"})
		return
	}
	spool, err := spoolChatUpload(r.Body)
	if err != nil {
		if errors.Is(err, errChatUploadTooLarge) {
			writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	defer spool.Close()
	if spool.size == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "empty upload body"})
		return
	}
	filename := decodeChatFilename(r.Header.Get("X-File-Name"), "attachment"+extensionFromMime(contentType))
	if s.mattermostEnabled() {
		client, identity, errPayload, ok := s.mattermostClientForRequest(r)
		if !ok {
			writeJSON(w, http.StatusOK, errPayload)
			return
		}
		if strings.TrimSpace(identity.UID) == "" {
			writeJSON(w, http.StatusOK, map[string]any{"error": "no mm uid in session"})
			return
		}
		if err := client.verifyMembership(r.Context(), channelID, identity.UID); err != nil || s.ensureMattermostChannelIDAccessible(r.Context(), client, channelID, identity.Username, identity.UID) != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": "你不是该频道的成员"})
			return
		}
		file, err := s.uploadChatFileToFileService(r.Context(), spool.file, spool.size, spool.sha256Hex, filename, contentType, identity.Username, channelID)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
			return
		}
		meta := chatAttachmentMetaFromMap(file)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "file_ids": []string{meta.ID}, "files": []chatAttachmentMeta{meta}})
		return
	}
	id := "file-" + randomChatHex(8)
	dir := filepath.Join(s.config.UploadDir, normalizeUsername(identity.Username))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	path := filepath.Join(dir, id+"-"+safeChatFilename(filename))
	if err := writeSpooledChatFile(path, spool); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	meta := chatFileMeta{
		ID:          id,
		Name:        filename,
		Mime:        contentType,
		Size:        spool.size,
		Path:        path,
		ChannelID:   channelID,
		UploadedBy:  normalizeUsername(identity.Username),
		CreatedAt:   time.Now().UTC(),
		PreviewURL:  "/api/chat/files/" + id,
		DownloadURL: "/api/chat/files/" + id + "?download=1",
	}
	if err := writeChatFileMeta(s.config.UploadDir, meta); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "file_ids": []string{id}, "files": []chatFileMeta{meta}})
}

func (s *Service) handleDirectUploadPresign(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if !s.mattermostEnabled() || !s.fileServiceConfigured() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "direct attachment transfer unavailable"})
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
	mimeType, err := normalizeDirectUploadMime(stringFrom(body, "mime_type"))
	sizeBytes := int64FromAny(body["size_bytes"], 0)
	sha256Hex, shaErr := normalizeDirectUploadSHA256(stringFrom(body, "sha256"))
	if err != nil || shaErr != nil || channelID == "" || len(channelID) > 200 || sizeBytes <= 0 || sizeBytes > chatUploadMaxBytes {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid attachment metadata"})
		return
	}
	if strings.TrimSpace(identity.UID) == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "no mm uid in session"})
		return
	}
	if err := client.verifyMembership(r.Context(), channelID, identity.UID); err != nil || s.ensureMattermostChannelIDAccessible(r.Context(), client, channelID, identity.Username, identity.UID) != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "你不是该频道的成员"})
		return
	}
	actor := normalizeUsername(identity.Username)
	createBody := map[string]any{
		"filename":      filename,
		"mime_type":     mimeType,
		"size_bytes":    sizeBytes,
		"owner":         actor,
		"scope_type":    "project",
		"scope_value":   channelID,
		"source_module": "chat-attachment",
		"source_ref":    "channel:" + channelID,
	}
	base := strings.TrimRight(strings.TrimSpace(s.config.FileServiceURL), "/")
	var created map[string]any
	if err := s.fileServiceJSON(r.Context(), http.MethodPost, base+"/v1/files/presign-upload", actor, "", "", createBody, &created); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	fileID := strings.TrimSpace(anyString(created["file_id"]))
	upload, _ := created["upload"].(map[string]any)
	if fileID == "" || strings.TrimSpace(anyString(upload["url"])) == "" {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "file-service returned incomplete upload contract"})
		return
	}
	expiresIn := int64FromAny(upload["expires_in"], 900)
	if expiresIn <= 0 || expiresIn > 3600 {
		expiresIn = 900
	}
	expiresAt := time.Now().UTC().Add(time.Duration(expiresIn) * time.Second)
	ticket, err := s.signDirectUploadTicket(chatDirectUploadTicket{
		Version: 1, FileID: fileID, Username: actor, ChannelID: channelID,
		Filename: filename, MimeType: mimeType, SizeBytes: sizeBytes, SHA256: sha256Hex, ExpiresAt: expiresAt.Unix(),
	})
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "direct attachment transfer unavailable"})
		return
	}
	upload["content_length"] = sizeBytes
	upload["expires_at"] = expiresAt.Format(time.RFC3339)
	upload["url"] = objectstore.PublicURL(anyString(upload["url"]))
	upload["host_class"] = chatTransferHostClass(anyString(upload["url"]))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "file_id": fileID, "commit_token": ticket, "upload": upload,
	})
}

func (s *Service) handleDirectUploadCommit(w http.ResponseWriter, r *http.Request, fileID string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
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
	fileID = strings.TrimSpace(fileID)
	ticket, err := s.verifyDirectUploadTicket(stringFrom(body, "commit_token"))
	channelID := strings.TrimSpace(stringFrom(body, "channel_id"))
	actor := normalizeUsername(identity.Username)
	if err != nil || ticket.FileID != fileID || ticket.Username != actor || ticket.ChannelID != channelID {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "upload authorization expired or invalid"})
		return
	}
	if strings.TrimSpace(identity.UID) == "" || client.verifyMembership(r.Context(), channelID, identity.UID) != nil || s.ensureMattermostChannelIDAccessible(r.Context(), client, channelID, identity.Username, identity.UID) != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "你不是该频道的成员"})
		return
	}
	sha256Hex, shaErr := normalizeDirectUploadSHA256(stringFrom(body, "sha256"))
	if shaErr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "sha256 required"})
		return
	}
	if !hmac.Equal([]byte(sha256Hex), []byte(ticket.SHA256)) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "uploaded object checksum mismatch"})
		return
	}
	sizeBytes := int64FromAny(body["size_bytes"], 0)
	if sizeBytes != ticket.SizeBytes {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "uploaded object size mismatch"})
		return
	}
	metadata, err := s.getFileServiceMetadata(r.Context(), fileID, actor, "project", channelID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "attachment not found"})
		return
	}
	file, _ := metadata["file"].(map[string]any)
	if !directUploadMetadataMatches(file, ticket) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "attachment scope mismatch"})
		return
	}
	etag := strings.Trim(strings.TrimSpace(stringFrom(body, "etag")), `"`)
	if len(etag) > 200 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid etag"})
		return
	}
	base := strings.TrimRight(strings.TrimSpace(s.config.FileServiceURL), "/")
	var committed map[string]any
	if err := s.fileServiceJSON(r.Context(), http.MethodPost, base+"/v1/files/"+url.PathEscape(fileID)+"/commit", actor, "project", channelID, map[string]any{
		"sha256": sha256Hex, "size_bytes": ticket.SizeBytes, "etag": etag,
	}, &committed); err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	committedFile, _ := committed["file"].(map[string]any)
	if committedFile == nil {
		metadata, err = s.getFileServiceMetadata(r.Context(), fileID, actor, "project", channelID)
		if err == nil {
			committedFile, _ = metadata["file"].(map[string]any)
		}
	}
	if committedFile == nil {
		committedFile = file
	}
	committedFile["channel_id"] = channelID
	meta := chatAttachmentMetaFromMap(committedFile)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "file_ids": []string{fileID}, "files": []chatAttachmentMeta{meta},
	})
}

func (s *Service) handleFileAuthorize(w http.ResponseWriter, r *http.Request, fileID string) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	client, identity, errPayload, ok := s.mattermostClientForRequest(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, errPayload)
		return
	}
	channelID := strings.TrimSpace(r.URL.Query().Get("channel_id"))
	if channelID == "" || strings.TrimSpace(identity.UID) == "" || client.verifyMembership(r.Context(), channelID, identity.UID) != nil || s.ensureMattermostChannelIDAccessible(r.Context(), client, channelID, identity.Username, identity.UID) != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "file not found"})
		return
	}
	download := strings.TrimSpace(r.URL.Query().Get("download")) == "1"
	variant := strings.TrimSpace(r.URL.Query().Get("variant"))
	proxyURL := chatFileProxyURL(fileID, channelID, download, variant)
	if !isFileServiceAttachmentID(fileID) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "download": map[string]any{
				"mode": "proxy", "method": "GET", "url": proxyURL, "host_class": "api_proxy",
			},
		})
		return
	}
	presigned, err := s.getFileServicePresignedDownloadVariant(r.Context(), fileID, identity.Username, "project", channelID, download, variant)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "file not found"})
		return
	}
	file, _ := presigned["file"].(map[string]any)
	direct, _ := presigned["download"].(map[string]any)
	if file == nil || direct == nil || !strings.EqualFold(anyString(file["scope_type"]), "project") ||
		!strings.EqualFold(anyString(file["scope_value"]), channelID) ||
		!strings.EqualFold(anyString(file["source_module"]), "chat-attachment") {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "file not found"})
		return
	}
	expiresIn := int64FromAny(direct["expires_in"], 300)
	direct["mode"] = "direct"
	direct["content_length"] = int64FromAny(direct["content_length"], int64FromAny(file["size_bytes"], 0))
	direct["sha256"] = firstString(anyString(direct["sha256"]), anyString(file["sha256"]))
	direct["etag"] = firstString(anyString(direct["etag"]), anyString(file["etag"]))
	direct["cache_key"] = firstString(anyString(direct["cache_key"]), anyString(file["cache_key"]))
	direct["accept_ranges"] = true
	mimeType := strings.ToLower(anyString(file["mime_type"]))
	streamingRecommended := chatTransferStreamingRecommended(mimeType)
	direct["content_type"] = mimeType
	direct["host_class"] = chatTransferHostClass(anyString(direct["url"]))
	direct["resume_supported"] = true
	direct["streaming_recommended"] = streamingRecommended
	direct["range_parallel_recommended"] = !streamingRecommended
	direct["expires_at"] = time.Now().UTC().Add(time.Duration(expiresIn) * time.Second).Format(time.RFC3339)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "file": file, "download": direct,
		"fallback": map[string]any{
			"mode": "proxy", "method": "GET", "url": proxyURL, "host_class": "api_proxy",
		},
	})
}

func chatTransferStreamingRecommended(mimeType string) bool {
	mimeType = strings.ToLower(strings.TrimSpace(mimeType))
	return strings.HasPrefix(mimeType, "video/") || strings.HasPrefix(mimeType, "audio/")
}

func chatTransferHostClass(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "unknown"
	}
	host := strings.ToLower(parsed.Hostname())
	switch {
	case host == "":
		return "unknown"
	default:
		return "object_storage"
	}
}

func normalizeDirectUploadMime(value string) (string, error) {
	value = strings.TrimSpace(value)
	mediaType, _, err := mime.ParseMediaType(value)
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if err != nil || mediaType == "" || !strings.Contains(mediaType, "/") || len(mediaType) > 120 || !isChatUploadMimeAllowed(mediaType) {
		return "", errors.New("invalid mime type")
	}
	return mediaType, nil
}

func normalizeDirectUploadSHA256(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	decoded, err := hex.DecodeString(value)
	if err != nil || len(decoded) != sha256.Size {
		return "", errors.New("invalid sha256")
	}
	return value, nil
}

func directUploadMetadataMatches(file map[string]any, ticket chatDirectUploadTicket) bool {
	return directUploadMetadataMatchesStatuses(file, ticket, "pending", "ready")
}

func multipartUploadMetadataMatches(file map[string]any, ticket chatDirectUploadTicket) bool {
	return directUploadMetadataMatchesStatuses(file, ticket, "pending", "multipart_completing", "multipart_completed", "ready")
}

func directUploadMetadataMatchesStatuses(file map[string]any, ticket chatDirectUploadTicket, allowedStatuses ...string) bool {
	statusAllowed := false
	for _, status := range allowedStatuses {
		statusAllowed = statusAllowed || strings.EqualFold(anyString(file["status"]), status)
	}
	return file != nil &&
		strings.EqualFold(anyString(file["owner"]), ticket.Username) &&
		strings.EqualFold(anyString(file["scope_type"]), "project") &&
		strings.EqualFold(anyString(file["scope_value"]), ticket.ChannelID) &&
		strings.EqualFold(anyString(file["source_module"]), "chat-attachment") &&
		strings.EqualFold(anyString(file["mime_type"]), ticket.MimeType) &&
		int64FromAny(file["size_bytes"], 0) == ticket.SizeBytes &&
		anyString(file["filename"]) == ticket.Filename && statusAllowed
}

func (s *Service) signDirectUploadTicket(ticket chatDirectUploadTicket) (string, error) {
	secret := []byte(firstString(s.config.SessionSecret, s.config.FileServiceToken))
	if len(secret) == 0 {
		return "", errors.New("upload signing secret is not configured")
	}
	payload, err := json.Marshal(ticket)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(encoded))
	return encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (s *Service) verifyDirectUploadTicket(token string) (chatDirectUploadTicket, error) {
	var ticket chatDirectUploadTicket
	parts := strings.Split(strings.TrimSpace(token), ".")
	secret := []byte(firstString(s.config.SessionSecret, s.config.FileServiceToken))
	if len(parts) != 2 || len(secret) == 0 {
		return ticket, errors.New("invalid ticket")
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ticket, errors.New("invalid ticket")
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(parts[0]))
	if !hmac.Equal(signature, mac.Sum(nil)) {
		return ticket, errors.New("invalid ticket")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || json.Unmarshal(payload, &ticket) != nil || ticket.Version != 1 || ticket.ExpiresAt <= time.Now().UTC().Unix() {
		return chatDirectUploadTicket{}, errors.New("expired ticket")
	}
	if ticket.FileID == "" || ticket.Username == "" || ticket.ChannelID == "" || ticket.Filename == "" ||
		ticket.MimeType == "" || ticket.SizeBytes <= 0 {
		return chatDirectUploadTicket{}, errors.New("invalid ticket")
	}
	if _, err := normalizeDirectUploadSHA256(ticket.SHA256); err != nil {
		return chatDirectUploadTicket{}, errors.New("invalid ticket")
	}
	return ticket, nil
}

func chatFileProxyURL(fileID string, channelID string, download bool, variant string) string {
	base := "/api/chat/files/" + url.PathEscape(strings.TrimSpace(fileID))
	if variant == "thumbnail" || variant == "preview" {
		base += "/" + variant
	}
	query := url.Values{"channel_id": []string{channelID}}
	if download {
		query.Set("download", "1")
	}
	return base + "?" + query.Encode()
}

func (s *Service) handleFile(w http.ResponseWriter, r *http.Request, fileID string) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "no session"})
		return
	}
	fileID = strings.Trim(strings.TrimSpace(fileID), "/")
	if s.mattermostEnabled() {
		s.handleMattermostFile(w, r, fileID)
		return
	}
	meta, ok, err := readChatFileMeta(s.config.UploadDir, fileID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !ok || !chatPathAllowed(s.config.UploadDir, meta.Path) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "file not found"})
		return
	}
	if err := s.ensureLocalChannelWritable(r.Context(), identity.Username, meta.ChannelID); err != nil {

		writeJSON(w, http.StatusNotFound, map[string]any{"error": "file not found"})
		return
	}
	fh, err := os.Open(meta.Path)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "file not found"})
		return
	}
	defer fh.Close()
	info, err := fh.Stat()
	if err != nil || info.IsDir() {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "file not found"})
		return
	}
	contentType := firstString(meta.Mime, mime.TypeByExtension(filepath.Ext(meta.Name)), "application/octet-stream")
	disposition := "inline"
	if strings.TrimSpace(r.URL.Query().Get("download")) != "" {
		disposition = "attachment"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", httpserve.ContentDisposition(disposition, meta.Name))
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, meta.Name, info.ModTime(), fh)
}

func (s *Service) handleTranslate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	channelID := strings.TrimSpace(stringFrom(body, "channel_id"))
	postID := strings.TrimSpace(stringFrom(body, "post_id"))
	targetLocale := strings.TrimSpace(stringFrom(body, "target_locale"))
	if channelID == "" || postID == "" || targetLocale == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "channel_id、post_id、target_locale 必填"})
		return
	}
	sourceText := firstString(stringFrom(body, "text"), stringFrom(body, "message"))
	dynamicRequest := channelID == dynamicTranslationChannelID && validDynamicTranslationPostID(postID) && strings.TrimSpace(sourceText) != ""
	if channelID == dynamicTranslationChannelID && !dynamicRequest {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": errChannelScopeUnavailable.Error()})
		return
	}
	if dynamicRequest && len(sourceText) > dynamicTranslationMaxTextBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "动态文本过长，无法翻译"})
		return
	}
	if !dynamicRequest && s.mattermostEnabled() {
		client, mmIdentity, errPayload, clientOK := s.mattermostClientForRequest(r)
		if !clientOK {
			writeJSON(w, http.StatusOK, errPayload)
			return
		}
		if strings.TrimSpace(mmIdentity.UID) == "" || client.verifyMembership(r.Context(), channelID, mmIdentity.UID) != nil || s.ensureMattermostChannelIDAccessible(r.Context(), client, channelID, identity.Username, mmIdentity.UID) != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": errChannelScopeUnavailable.Error()})
			return
		}
	} else if !dynamicRequest {
		if err := s.ensureLocalChannelWritable(r.Context(), identity.Username, channelID); err != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": errChannelScopeUnavailable.Error()})
			return
		}
	}
	if !dynamicRequest && sourceText == "" {
		sourceText = s.lookupMessageText(r, channelID, postID)
	}
	if strings.TrimSpace(sourceText) == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            false,
			"post_id":       postID,
			"target_locale": targetLocale,
			"error":         "这条消息没有可翻译的文本",
		})
		return
	}

	payload := map[string]any{
		"model": s.config.AIModel,
		"messages": []map[string]any{
			{"role": "system", "content": "你是翻译引擎。把用户消息翻译成" + translateTargetName(targetLocale) + "。只输出译文本身，不要解释、不要引号、不要保留原文。"},
			{"role": "user", "content": sourceText},
		},
		"stream":      false,
		"temperature": 0,
		"max_tokens":  2048,
	}
	result, err := s.postAICompletion(r.Context(), payload)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":              false,
			"post_id":         postID,
			"target_locale":   targetLocale,
			"translated_text": sourceText,
			"provider":        "go-chat-passthrough",
			"warning":         "翻译服务暂不可用：" + err.Error(),
		})
		return
	}
	translated := strings.TrimSpace(extractAIReply(result))
	if translated == "" {
		translated = sourceText
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"post_id":         postID,
		"target_locale":   targetLocale,
		"translated_text": translated,
		"cached":          false,
		"provider":        "jclaw-ai",
	})
}

func validDynamicTranslationPostID(postID string) bool {
	if !strings.HasPrefix(postID, "dynamic-") || len(postID) > dynamicTranslationMaxSyntheticID {
		return false
	}
	for _, char := range postID[len("dynamic-"):] {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') || char == '-' || char == '_' {
			continue
		}
		return false
	}
	return len(postID) > len("dynamic-")
}

func translateTargetName(locale string) string {
	switch strings.ToLower(strings.TrimSpace(locale)) {
	case "zh", "zh-cn", "zh-hans", "zh_cn":
		return "简体中文"
	case "zh-tw", "zh-hant":
		return "繁体中文"
	case "en", "en-us", "en-gb":
		return "英语"
	case "ja", "ja-jp":
		return "日语"
	case "ko", "ko-kr":
		return "韩语"
	default:
		return locale
	}
}

func (s *Service) handleTranscribe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}

	var (
		data []byte
		mime = strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])
		err  error
	)
	if strings.HasPrefix(mime, "audio/") || strings.HasPrefix(mime, "video/") || mime == "application/octet-stream" {
		data, err = io.ReadAll(io.LimitReader(r.Body, chatMaxAudioBytes+1))
		if err == nil && len(data) > chatMaxAudioBytes {
			err = errors.New("录音太长，请控制在 1 分钟以内")
		}
	} else {
		var body struct {
			FileID string `json:"file_id"`
		}
		if decodeErr := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); decodeErr != nil || strings.TrimSpace(body.FileID) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "需要音频内容或 file_id"})
			return
		}
		data, mime, err = s.downloadResourceFileAsUser(r.Context(), identity, body.FileID, chatMaxAudioBytes)
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "text": "", "error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	text, err := s.transcribeAudio(ctx, data, mime)
	if err != nil {
		log.Printf("[transcribe] user=%s failed: %v", normalizeUsername(identity.Username), err)
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "text": "", "error": "语音识别暂时不可用，请稍后再试"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "text": text, "provider": "openai_compatible"})
}

func (s *Service) lookupMessageText(r *http.Request, channelID string, postID string) string {
	channelID = strings.TrimSpace(channelID)
	postID = strings.TrimSpace(postID)
	if channelID == "" || postID == "" {
		return ""
	}
	messages, err := s.store.Messages(r.Context(), channelID, 0, 500)
	if err != nil {
		return ""
	}
	for _, message := range messages {
		if message.ID == postID {
			return message.Message
		}
	}
	return ""
}

func (s *Service) handleTaskAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if _, ok := s.sessionIdentity(r); !ok {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	postID := strings.TrimSpace(stringFrom(body, "post_id"))
	action := strings.TrimSpace(stringFrom(body, "action"))
	if postID == "" || action == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "post_id 和 action 必填"})
		return
	}
	taskID := firstString(stringFrom(body, "task_id"), postID)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"action":   action,
		"task_id":  taskID,
		"task_url": "/m/?open_task_id=" + url.QueryEscape(taskID),
		"ack":      "请到任务台进行状态更新。",
	})
}

func writeSpooledChatFile(path string, spool *spooledChatUpload) error {
	if _, err := spool.file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	dst, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, spool.file); err != nil {
		_ = dst.Close()
		_ = os.Remove(path)
		return err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func writeChatFileMeta(root string, meta chatFileMeta) error {
	if err := os.MkdirAll(filepath.Join(root, "_meta"), 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return os.WriteFile(filepath.Join(root, "_meta", meta.ID+".json"), body, 0o600)
}

func readChatFileMeta(root string, id string) (chatFileMeta, bool, error) {
	var meta chatFileMeta
	body, err := os.ReadFile(filepath.Join(root, "_meta", id+".json"))
	if err != nil {
		if os.IsNotExist(err) {
			return chatFileMeta{}, false, nil
		}
		return chatFileMeta{}, false, err
	}
	if err := json.Unmarshal(body, &meta); err != nil {
		return chatFileMeta{}, false, err
	}
	return meta, true, nil
}

func chatUploadMimeAllowed(contentType string) bool {
	return strings.HasPrefix(contentType, "image/") || strings.HasPrefix(contentType, "video/")
}

func decodeChatFilename(value string, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	if decoded, err := url.PathUnescape(value); err == nil && strings.TrimSpace(decoded) != "" {
		value = decoded
	}
	return safeChatFilename(value)
}

func extensionFromMime(contentType string) string {
	if exts, _ := mime.ExtensionsByType(contentType); len(exts) > 0 {
		return exts[0]
	}
	if strings.HasPrefix(contentType, "image/") {
		return ".jpg"
	}
	if strings.HasPrefix(contentType, "video/") {
		return ".mp4"
	}
	return ".bin"
}

func safeChatFilename(filename string) string {
	filename = filepath.Base(strings.TrimSpace(filename))
	if filename == "." || filename == "/" || filename == "" {
		return "attachment"
	}
	var b strings.Builder
	for _, ch := range filename {
		if ch == '-' || ch == '_' || ch == '.' || ch == '+' || ch >= '0' && ch <= '9' || ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch > 127 {
			b.WriteRune(ch)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func randomChatHex(bytes int) string {
	buf := make([]byte, bytes)
	if _, err := rand.Read(buf); err != nil {
		return strings.ReplaceAll(time.Now().UTC().Format("20060102-150405.000000000"), ".", "-")
	}
	return hex.EncodeToString(buf)
}

func chatPathAllowed(root string, path string) bool {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absPath)
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..")
}
