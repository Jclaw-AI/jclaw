package chat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

func (s *Service) handleForward(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, valid := readJSONMap(w, r)
	if !valid {
		return
	}
	sourcePostID := strings.TrimSpace(stringFrom(body, "source_post_id"))
	if sourcePostID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "source_post_id 必填"})
		return
	}
	targetChannelID := strings.TrimSpace(stringFrom(body, "target_channel_id"))
	targetUsername := normalizeUsername(stringFrom(body, "target_username"))
	if targetChannelID == "" && targetUsername == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "target_channel_id 或 target_username 至少提供一个"})
		return
	}
	comment := strings.TrimSpace(stringFrom(body, "comment"))
	if len(comment) > 4000 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "附言太长（>4000 字符）"})
		return
	}
	if !s.mattermostEnabled() {
		writeJSON(w, http.StatusOK, map[string]any{"error": "转发暂仅在 Mattermost 模式下可用"})
		return
	}
	client, identity, errPayload, ok := s.mattermostClientForRequest(r)
	if !ok {
		writeJSON(w, http.StatusOK, errPayload)
		return
	}

	if rst := s.restrictionFor(r.Context(), identity.Username); rst.NoGroupPost && targetChannelID != "" {
		if ch, chErr := client.channel(r.Context(), targetChannelID); chErr == nil && groupPostBlocked(rst, ch.Type) {
			writeJSON(w, http.StatusOK, map[string]any{"error": "管理员已限制你在群聊发言（一对一私聊不受限）"})
			return
		}
	}

	var source mattermostPost
	if err := client.doJSON(r.Context(), http.MethodGet, "/posts/"+url.PathEscape(sourcePostID), nil, &source); err != nil {
		writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
		return
	}
	sourceChannelID := strings.TrimSpace(source.ChannelID)
	if err := s.ensureMattermostChannelIDAccessible(r.Context(), client, sourceChannelID, identity.Username, identity.UID); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": errChannelScopeUnavailable.Error()})
		return
	}

	if targetChannelID == "" {
		if targetUsername == identity.Username {
			writeJSON(w, http.StatusOK, map[string]any{"error": "不能转发给自己"})
			return
		}
		targetUserID := ""
		if s.isBotUsername(targetUsername) {
			targetUserID = strings.TrimSpace(s.config.MattermostBotUserID)
			if targetUserID == "" {
				writeJSON(w, http.StatusOK, map[string]any{"error": "JCLAW_BOT_USER_ID not configured"})
				return
			}
		} else {
			contact, found, err := s.contactVisibleTo(r.Context(), identity.Username, targetUsername)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			if !found || !contact.Active {
				writeJSON(w, http.StatusOK, map[string]any{"error": "转发对象不存在或已离职"})
				return
			}
			targetUserID = strings.TrimSpace(contact.MattermostUserID)
		}
		if strings.TrimSpace(identity.UID) == "" || targetUserID == "" {
			writeJSON(w, http.StatusOK, map[string]any{"error": "Mattermost 用户 ID 缺失"})
			return
		}
		channel, err := client.directChannel(r.Context(), identity.UID, targetUserID)
		if err != nil {
			writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
			return
		}
		targetChannelID = channel.ID
	}
	if targetChannelID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "无法解析转发目标频道"})
		return
	}

	if strings.TrimSpace(identity.UID) != "" {
		if err := client.verifyMembership(r.Context(), targetChannelID, identity.UID); err != nil || s.ensureMattermostChannelIDAccessible(r.Context(), client, targetChannelID, identity.Username, identity.UID) != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": "你不是目标频道的成员"})
			return
		}
	}

	restricted, err := s.companyRestricted(r.Context(), identity)
	if companyGateFailed(w, err, "") {
		return
	}
	if restricted {
		targetChannel, err := client.channel(r.Context(), targetChannelID)
		if err != nil {
			writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
			return
		}
		if companyGateFailed(w, s.ensureDirectPeerSameCompany(r.Context(), identity, channelRecordFromMattermost(targetChannel)), "不能转发给其他公司的人") {
			return
		}
		if companyGateFailed(w, s.ensureGroupMessageSameCompany(r.Context(), identity, targetChannel.Type, func() ([]string, error) {
			profiles, err := client.channelMembers(r.Context(), targetChannel.ID)
			return mattermostProfileUsernames(profiles), err
		}), "这个小群里有其他公司的成员,已变为只读,不能转发进去") {
			return
		}
	}

	newFiles := []map[string]any{}
	for _, entry := range jclawFilesFromProps(source.Props) {
		fileID := strings.TrimSpace(anyString(entry["file_id"]))
		if fileID == "" {
			continue
		}
		srcChannel := firstString(anyString(entry["scope_value"]), anyString(entry["channel_id"]), sourceChannelID)
		meta, err := s.forwardCopyFileServiceAttachment(r.Context(), identity.Username, fileID, srcChannel, targetChannelID)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": "转发附件失败：" + err.Error()})
			return
		}
		newFiles = append(newFiles, meta)
	}
	for _, fileID := range source.FileIDs {
		fileID = strings.TrimSpace(fileID)
		if fileID == "" || isFileServiceAttachmentID(fileID) {
			continue
		}
		meta, err := s.forwardCopyLegacyMattermostFile(r.Context(), client, identity.Username, fileID, targetChannelID)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": "转发附件失败：" + err.Error()})
			return
		}
		newFiles = append(newFiles, meta)
	}

	message := strings.TrimSpace(source.Message)
	if comment != "" {
		if message != "" {
			message = comment + "\n\n" + message
		} else {
			message = comment
		}
	}
	props := map[string]any{
		"jclaw_forwarded_from": map[string]any{
			"source_post_id":    sourcePostID,
			"source_channel_id": sourceChannelID,
			"source_user_id":    strings.TrimSpace(source.UserID),
		},
	}
	if len(newFiles) > 0 {
		order := make([]string, 0, len(newFiles))
		for _, f := range newFiles {
			order = append(order, anyString(f["file_id"]))
		}
		props["jclaw_files"] = newFiles
		props["jclaw_attachment_order"] = order
		if message == "" {
			message = "​"
		}
	}
	if message == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "空消息无法转发"})
		return
	}

	post, err := client.send(r.Context(), targetChannelID, message, "", nil, props)
	if err != nil {
		writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"post": map[string]any{"id": post.ID, "create_at": post.CreateAt, "channel_id": firstString(post.ChannelID, targetChannelID)},
	})
}

func jclawFilesFromProps(props map[string]any) []map[string]any {
	if props == nil {
		return nil
	}
	raw, ok := props["jclaw_files"].([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func (s *Service) forwardCopyFileServiceAttachment(ctx context.Context, actor string, fileID string, sourceChannelID string, targetChannelID string) (map[string]any, error) {
	presigned, err := s.getFileServicePresignedDownload(ctx, fileID, actor, "project", sourceChannelID, true)
	if err != nil {
		return nil, err
	}
	download, _ := presigned["download"].(map[string]any)
	downloadURL := strings.TrimSpace(fmt.Sprint(download["url"]))
	if downloadURL == "" {
		return nil, errors.New("源附件下载地址缺失")
	}
	file, _ := presigned["file"].(map[string]any)
	filename := firstString(anyString(file["filename"]), fileID)
	contentType := firstString(anyString(file["mime_type"]), "application/octet-stream")
	res, err := fetchProxyURL(ctx, downloadURL, "")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	spool, err := spoolChatUpload(res.Body)
	if err != nil {
		return nil, err
	}
	defer spool.Close()
	return s.uploadChatFileToFileService(ctx, spool.file, spool.size, spool.sha256Hex, filename, contentType, actor, targetChannelID)
}

func (s *Service) forwardCopyLegacyMattermostFile(ctx context.Context, client mattermostUserClient, actor string, fileID string, targetChannelID string) (map[string]any, error) {
	var info mattermostFileInfo
	_ = client.doJSON(ctx, http.MethodGet, "/files/"+url.PathEscape(fileID)+"/info", nil, &info)
	res, err := client.doRaw(ctx, http.MethodGet, "/files/"+url.PathEscape(fileID), nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	spool, err := spoolChatUpload(res.Body)
	if err != nil {
		return nil, err
	}
	defer spool.Close()
	filename := firstString(strings.TrimSpace(info.Name), fileID)
	contentType := firstString(strings.TrimSpace(info.MimeType), strings.TrimSpace(res.Header.Get("Content-Type")), "application/octet-stream")
	return s.uploadChatFileToFileService(ctx, spool.file, spool.size, spool.sha256Hex, filename, contentType, actor, targetChannelID)
}
