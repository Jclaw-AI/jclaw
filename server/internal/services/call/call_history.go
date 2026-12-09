package call

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (s *Service) handleCallHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	auth, ok := s.resolveCallBridgeAuth(w, r)
	if !ok {
		return
	}
	limit := intFromQuery(r.URL.Query().Get("limit"), 50)

	mine := strings.TrimSpace(r.URL.Query().Get("mine")) == "1" || strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("mine")), "true")
	channelID := strings.TrimSpace(firstString(r.URL.Query().Get("channelId"), r.URL.Query().Get("channel_id")))
	offset := intFromQuery(r.URL.Query().Get("offset"), 0)
	cacheKey := strings.Join([]string{"history", auth.Mode, normalizeUsername(auth.Username), channelID, strconv.FormatBool(mine), strconv.Itoa(limit), strconv.Itoa(offset)}, "|")
	userPath := mine || (channelID == "" && strings.TrimSpace(auth.Username) != "")

	var channelMembers []string
	channelMembersLoaded := false
	if !userPath && channelID != "" && auth.Mode == "session" {
		identity, ok := s.sessionIdentity(r)
		if !ok || normalizeUsername(identity.Username) != normalizeUsername(auth.Username) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
			return
		}
		members, err := s.callChannelScopeMembers(r.Context(), r, identity, channelID)
		if err == nil {
			channelMembers, channelMembersLoaded = members, true
		}
	}
	version := ""
	if boolEnv("JCLAW_CALL_HISTORY_ETAG", true) && (userPath || channelID != "") && (channelMembersLoaded || auth.Mode != "session" || userPath) {
		version = s.callHistoryVersion(r.Context(), channelMembers)
		if s.historyFast.TryNotModified(w, r, cacheKey, version) {
			return
		}
	}

	if s.historyCache != nil {
		if payload, hit := s.historyCache.get(cacheKey); hit {
			s.writeCallHistoryJSON(w, r, payload, cacheKey, "")
			return
		}
	}
	if userPath {
		if strings.TrimSpace(auth.Username) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "mine requires a user session"})
			return
		}
		sessions, total, err := s.store.ListUserHistory(r.Context(), auth.Username, limit)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if auth.Mode == "session" {
			filtered := make([]CallHistorySession, 0, len(sessions))
			for _, session := range sessions {
				if !callHistoryIncludesUser(session, auth.Username) {
					continue
				}
				if err := s.validateCallScope(r.Context(), session.InitiatorUsername, auth.Username); err != nil {

					var lookupErr callScopeLookupError
					if errors.As(err, &lookupErr) {
						version = ""
					}
					continue
				}
				filtered = append(filtered, session)
			}
			sessions = filtered
			total = len(filtered)
		}
		payload := map[string]any{"ok": true, "authMode": auth.Mode, "scope": "user", "total": total, "sessions": sessions}
		if s.historyCache != nil {
			s.historyCache.set(cacheKey, payload)
		}
		s.writeCallHistoryJSON(w, r, payload, cacheKey, version)
		return
	}
	if channelID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "channelId required"})
		return
	}
	if auth.Mode == "session" {
		identity, _ := s.sessionIdentity(r)
		var err error
		if channelMembersLoaded {
			_, err = s.validateCallChannelScopeMembers(r.Context(), identity, channelID, auth.Username, channelMembers)
		} else {
			_, err = s.validateCallChannelScope(r.Context(), r, identity, channelID, auth.Username)
		}
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "not found"})
			return
		}
	}
	sessions, total, err := s.store.ListHistory(r.Context(), channelID, limit, offset)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	payload := map[string]any{"ok": true, "authMode": auth.Mode, "total": total, "sessions": sessions}
	if s.historyCache != nil {
		s.historyCache.set(cacheKey, payload)
	}
	s.writeCallHistoryJSON(w, r, payload, cacheKey, version)
}

func (s *Service) writeCallHistoryJSON(w http.ResponseWriter, r *http.Request, payload any, fastKey, version string) {
	if boolEnv("JCLAW_CALL_HISTORY_ETAG", true) {
		s.historyFast.WriteRemembered(w, r, http.StatusOK, payload, fastKey, version, time.Time{})
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Service) handleCallHistoryNested(w http.ResponseWriter, r *http.Request) {

	if r.Method != http.MethodGet &&
		!(r.Method == http.MethodPost && strings.HasSuffix(strings.TrimRight(r.URL.Path, "/"), "/summary/retry")) {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	auth, ok := s.resolveCallBridgeAuth(w, r)
	if !ok {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/calls/"), "/")
	if rest == "" {
		http.NotFound(w, r)
		return
	}
	callSessionID, action := parseCallHistoryPath(rest)
	recording := action == callHistoryActionRecording || action == callHistoryActionRecordingStream
	stream := action == callHistoryActionRecordingStream
	session, found, err := s.store.GetHistory(r.Context(), callSessionID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "not found"})
		return
	}

	if auth.Username != "" && !callHistoryIncludesUser(session, auth.Username) {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "not found"})
		return
	}
	if !recording {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "authMode": auth.Mode, "session": session})
		return
	}
	if stream {
		s.handleCallRecordingStream(w, r, session)
		return
	}
	result, err := s.getCallRecordingDownload(r.Context(), session, strings.TrimSpace(r.URL.Query().Get("download")) == "1")
	if err != nil {
		writeJSON(w, callHistoryErrorStatus(err), map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "authMode": auth.Mode, "file": result["file"], "download": result["download"]})
}

func (s *Service) recordCallHistoryFromRecording(ctx context.Context, session RecordingSession, recording map[string]any, transcript string) (CallHistorySession, error) {
	id := firstString(session.CallSessionID, session.CallID, session.RootPostID, session.RoomName, session.SessionID)
	if id == "" {
		return CallHistorySession{}, errors.New("call session id required")
	}
	startedAt, endedAt := s.recordingHistoryWindow(ctx, session, id)
	recordingFileID := stringFromAny(recording["fileId"])
	recordingStatus := strings.TrimSpace(stringFromAny(recording["status"]))
	recordingDetail := strings.TrimSpace(stringFromAny(recording["detail"]))
	recordingError := strings.TrimSpace(stringFromAny(recording["error"]))
	if recordingFileID == "" && recordingStatus == "" {
		recordingStatus, recordingDetail, recordingError = missingRecordingOutcome(s.recordingOutcomeSession(session), callDurationSeconds(startedAt, endedAt))
		if recordingStatus == "" {
			if s.isShortAnsweredCall(ctx, session, callDurationSeconds(startedAt, endedAt)) {

				recordingStatus, recordingDetail, recordingError = recordingStatusSkipped, recordingDetailCallTooShort, ""
			} else {

				recordingStatus = recordingStatusFailed
				recordingDetail = s.recordingArchiveFailureDetail(session)
				recordingError = recordingDetail
			}
		}
	}
	history := CallHistorySession{
		ID:                    id,
		RoomName:              session.RoomName,
		ChannelID:             session.ChannelID,
		RootPostID:            session.RootPostID,
		InitiatorUserID:       firstString(session.RequesterUserID, session.InitiatedByUserID),
		InitiatorUsername:     firstString(session.RequesterUsername, session.InitiatedByUsername),
		InvitedUsernames:      session.InvitedUsernames,
		StartedAt:             startedAt,
		EndedAt:               endedAt,
		Status:                "completed",
		RecordingFileID:       recordingFileID,
		RecordingStatus:       recordingStatus,
		RecordingStatusDetail: recordingDetail,
		RecordingError:        recordingError,
		Transcript:            transcript,
	}
	if bytesValue := int64FromAny(recording["sizeBytes"]); bytesValue > 0 {
		history.RecordingBytes = &bytesValue
	}
	if duration := callDurationSeconds(startedAt, endedAt); duration != nil {
		history.DurationSeconds = duration
	}
	return s.store.UpsertHistory(ctx, history)
}

func (s *Service) recordingHistoryWindow(ctx context.Context, session RecordingSession, id string) (string, string) {
	startedAt := strings.TrimSpace(session.RecordingRequestedAt)
	endedAt := strings.TrimSpace(session.RecordingStopRequestedAt)
	if (startedAt == "" || endedAt == "") && s.store != nil {
		if existing, found, err := s.store.GetHistory(ctx, id); err == nil && found {
			if startedAt == "" {
				startedAt = strings.TrimSpace(existing.StartedAt)
			}
			if endedAt == "" && !callStatusActive(existing.Status) {
				endedAt = strings.TrimSpace(existing.EndedAt)
			}
		}
	}
	startedAt = firstString(startedAt, session.CreatedAt)
	endedAt = firstString(endedAt, session.UpdatedAt, time.Now().UTC().Format(time.RFC3339Nano))
	return startedAt, endedAt
}

func (s *Service) recordingArchiveFailureDetail(session RecordingSession) string {
	if strings.TrimSpace(session.RecordingPath) == "" {
		return "recording_path_empty"
	}
	if !s.fileServiceConfigured() {
		return "file_service_not_configured"
	}
	return "recording_upload_failed"
}

func (s *Service) transferRecordingToFileService(ctx context.Context, hostPath string, session RecordingSession) map[string]any {
	if !s.fileServiceConfigured() || strings.TrimSpace(hostPath) == "" {
		return nil
	}
	body, err := s.readRecordingArchive(ctx, hostPath)
	if err != nil || len(body) == 0 {
		if err != nil {
			log.Printf("call recording archive read failed room=%s path=%s: %v", session.RoomName, recordingPathForLog(hostPath), err)
		}
		return nil
	}
	channelID := strings.TrimSpace(session.ChannelID)
	scopeType := "private"
	if channelID != "" {
		scopeType = "project"
	}
	filename := filepath.Base(hostPath)
	actor := s.fileServiceActor()
	created, err := s.fileServiceJSON(ctx, http.MethodPost, "/v1/files/presign-upload", actor, "", "", map[string]any{
		"filename":      filename,
		"mime_type":     "video/mp4",
		"size_bytes":    len(body),
		"owner":         actor,
		"scope_type":    scopeType,
		"scope_value":   channelID,
		"source_module": "call-recording",
		"source_ref":    firstString(session.CallSessionID, session.CallID, session.SessionID),
	})
	if err != nil {
		return nil
	}
	fileID := stringFromAny(created["file_id"])
	upload, _ := created["upload"].(map[string]any)
	uploadURL := stringFromAny(upload["url"])
	if fileID == "" || uploadURL == "" {
		return nil
	}
	putReq, err := http.NewRequestWithContext(ctx, firstString(stringFromAny(upload["method"]), http.MethodPut), uploadURL, bytes.NewReader(body))
	if err != nil {
		return nil
	}
	putReq.Header.Set("Content-Type", "video/mp4")
	if headers, ok := upload["headers"].(map[string]any); ok {
		for key, value := range headers {
			if strings.TrimSpace(key) != "" {
				putReq.Header.Set(key, stringFromAny(value))
			}
		}
	}
	putRes, err := (&http.Client{Timeout: 2 * time.Minute}).Do(putReq)
	if err != nil {
		return nil
	}
	defer putRes.Body.Close()
	_, _ = io.Copy(io.Discard, putRes.Body)
	if putRes.StatusCode < 200 || putRes.StatusCode >= 300 {
		return nil
	}
	hash := sha256.Sum256(body)
	committed, err := s.fileServiceJSON(ctx, http.MethodPost, "/v1/files/"+url.PathEscape(fileID)+"/commit", actor, "", "", map[string]any{
		"sha256":     hex.EncodeToString(hash[:]),
		"size_bytes": len(body),
		"etag":       strings.Trim(putRes.Header.Get("ETag"), `"`),
	})
	if err != nil {
		return nil
	}
	return map[string]any{
		"fileId":    firstString(stringFromAny(committed["file_id"]), fileID),
		"status":    firstString(stringFromAny(committed["status"]), "ready"),
		"sizeBytes": int64(len(body)),
	}
}

const maxRecordingArchiveBytes = 512 << 20

func (s *Service) readRecordingArchive(_ context.Context, source string) ([]byte, error) {
	info, err := os.Stat(source)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxRecordingArchiveBytes {
		return nil, fmt.Errorf("recording exceeds %d bytes", maxRecordingArchiveBytes)
	}
	return os.ReadFile(source)
}

func recordingPathForLog(source string) string {
	return source
}

func (s *Service) getCallRecordingDownload(ctx context.Context, session CallHistorySession, download bool) (map[string]any, error) {
	if strings.TrimSpace(session.RecordingFileID) == "" {
		return nil, statusError{Status: http.StatusNotFound, Message: "该通话没有可下载的录音"}
	}
	if !s.fileServiceConfigured() {
		return nil, statusError{Status: http.StatusServiceUnavailable, Message: "file-service not configured"}
	}
	scopeType := ""
	scopeValue := ""
	if session.ChannelID != "" {
		scopeType = "project"
		scopeValue = session.ChannelID
	}
	path := "/v1/files/" + url.PathEscape(session.RecordingFileID) + "/presign-download"
	if download {
		path += "?download=1"
	}
	return s.fileServiceJSON(ctx, http.MethodGet, path, s.fileServiceActor(), scopeType, scopeValue, nil)
}

func (s *Service) handleCallRecordingStream(w http.ResponseWriter, r *http.Request, session CallHistorySession) {
	result, err := s.getCallRecordingDownload(r.Context(), session, false)
	if err != nil {
		http.Error(w, err.Error(), callHistoryErrorStatus(err))
		return
	}
	download, _ := result["download"].(map[string]any)
	sourceURL := strings.TrimSpace(stringFromAny(download["url"]))
	if sourceURL == "" {
		http.Error(w, "no recording", http.StatusNotFound)
		return
	}
	file, _ := result["file"].(map[string]any)
	fileID := firstString(stringFromAny(file["file_id"]), stringFromAny(file["id"]), session.RecordingFileID, session.ID)
	mp3Path, err := s.callRecordingMP3Path(r.Context(), sourceURL, fileID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	fh, err := os.Open(mp3Path)
	if err != nil {
		http.Error(w, "read failed", http.StatusInternalServerError)
		return
	}
	defer fh.Close()
	stat, err := fh.Stat()
	if err != nil {
		http.Error(w, "read failed", http.StatusInternalServerError)
		return
	}
	etag := `"` + safeCallRecordingCacheID(fileID) + `-mp3"`
	cacheControl := "private, max-age=86400"
	if strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", cacheControl)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename=%q", safeCallRecordingCacheID(fileID)+".mp3"))
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", cacheControl)
	http.ServeContent(w, r, safeCallRecordingCacheID(fileID)+".mp3", stat.ModTime(), fh)
}

func (s *Service) callRecordingMP3Path(ctx context.Context, sourceURL string, fileID string) (string, error) {
	safeID := safeCallRecordingCacheID(firstString(fileID, "recording"))
	cacheDir := filepath.Join(os.TempDir(), "jclaw-call-mp3")
	mp3Path := filepath.Join(cacheDir, safeID+".mp3")
	if info, err := os.Stat(mp3Path); err == nil && info.Size() > 0 {
		return mp3Path, nil
	}
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return "", err
	}
	tmpSrc, err := os.CreateTemp(cacheDir, safeID+"-*.src")
	if err != nil {
		return "", err
	}
	tmpSrcPath := tmpSrc.Name()
	defer func() { _ = os.Remove(tmpSrcPath) }()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	if err != nil {
		_ = tmpSrc.Close()
		return "", err
	}
	res, err := (&http.Client{Timeout: 2 * time.Minute}).Do(req)
	if err != nil {
		_ = tmpSrc.Close()
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, res.Body)
		_ = tmpSrc.Close()
		return "", fmt.Errorf("recording fetch failed")
	}
	if _, err := io.Copy(tmpSrc, res.Body); err != nil {
		_ = tmpSrc.Close()
		return "", err
	}
	if err := tmpSrc.Close(); err != nil {
		return "", err
	}
	transcodeCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(transcodeCtx, "ffmpeg", "-y", "-i", tmpSrcPath, "-vn", "-acodec", "libmp3lame", "-ab", "96k", mp3Path)
	if err := cmd.Run(); err != nil {
		_ = os.Remove(mp3Path)
		return "", fmt.Errorf("transcode failed: %w", err)
	}
	if info, err := os.Stat(mp3Path); err != nil || info.Size() == 0 {
		_ = os.Remove(mp3Path)
		return "", errors.New("transcode produced empty mp3")
	}
	return mp3Path, nil
}

func safeCallRecordingCacheID(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "recording"
	}
	var b strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('_')
	}
	if b.Len() == 0 {
		return "recording"
	}
	return b.String()
}

func (s *Service) fileServiceJSON(ctx context.Context, method string, apiPath string, actor string, scopeType string, scopeValue string, payload any) (map[string]any, error) {
	base := strings.TrimRight(strings.TrimSpace(s.config.FileServiceURL), "/")
	if base == "" || strings.TrimSpace(s.config.FileServiceToken) == "" {
		return nil, errors.New("file-service not configured")
	}
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+apiPath, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-JClaw-Service-Token", strings.TrimSpace(s.config.FileServiceToken))
	req.Header.Set("X-JClaw-Actor", s.fileServiceActor())
	if actor != "" {
		req.Header.Set("X-JClaw-Actor", normalizeUsername(actor))
	}
	if scopeType != "" {
		req.Header.Set("X-JClaw-Scope-Type", strings.ToLower(scopeType))
	}
	if scopeValue != "" {
		req.Header.Set("X-JClaw-Scope-Value", strings.ToLower(scopeValue))
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	resBody, _ := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	out := map[string]any{}
	if len(bytes.TrimSpace(resBody)) > 0 {
		_ = json.Unmarshal(resBody, &out)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 || out["ok"] == false {
		msg := firstString(stringFromAny(out["error"]), strings.TrimSpace(string(resBody)), fmt.Sprintf("file-service %d", res.StatusCode))
		return nil, statusError{Status: res.StatusCode, Message: msg}
	}
	return out, nil
}

func (s *Service) fileServiceConfigured() bool {
	return strings.TrimSpace(s.config.FileServiceURL) != "" && strings.TrimSpace(s.config.FileServiceToken) != ""
}

func (s *Service) fileServiceActor() string {
	return normalizeUsername(firstString(s.config.FileServiceActor, "gateway"))
}

func intFromQuery(value string, fallback int) int {
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return fallback
	}
	return parsed
}

func callDurationSeconds(startedAt string, endedAt string) *int {
	start, err := parseFlexibleTime(startedAt)
	if err != nil {
		return nil
	}
	end, err := parseFlexibleTime(endedAt)
	if err != nil || end.Before(start) {
		return nil
	}
	out := int(end.Sub(start).Seconds())
	return &out
}

func parseFlexibleTime(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, errors.New("empty time")
	}
	if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return parsed, nil
	}
	return time.Parse(time.RFC3339, value)
}

func callHistoryErrorStatus(err error) int {
	return errorStatus(err)
}

const (
	callHistoryActionDetail          = "detail"
	callHistoryActionRecording       = "recording"
	callHistoryActionRecordingStream = "recording_stream"
)

func parseCallHistoryPath(rest string) (callSessionID string, action string) {
	rest = strings.Trim(strings.TrimSpace(rest), "/")
	switch {
	case strings.HasSuffix(rest, "/recording/stream"):
		return strings.TrimSuffix(rest, "/recording/stream"), callHistoryActionRecordingStream
	case strings.HasSuffix(rest, "/recording"):
		return strings.TrimSuffix(rest, "/recording"), callHistoryActionRecording
	}
	return rest, callHistoryActionDetail
}
