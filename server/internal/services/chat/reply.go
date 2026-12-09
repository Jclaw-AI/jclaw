package chat

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

const zeroWidthSpace = string(rune(0x200b))

func (s *Service) attachReplyTo(ctx context.Context, client mattermostUserClient, channelID, replyTo string, props map[string]any) {
	replyTo = strings.TrimSpace(replyTo)
	if replyTo == "" || props == nil {
		return
	}
	var source mattermostPost
	if err := client.doJSON(ctx, http.MethodGet, "/posts/"+url.PathEscape(replyTo), nil, &source); err != nil {
		return
	}
	if !strings.EqualFold(strings.TrimSpace(source.ChannelID), strings.TrimSpace(channelID)) {
		return
	}
	entry := map[string]any{
		"source_post_id": replyTo,
		"author_id":      strings.TrimSpace(source.UserID),
		"snippet":        replyToSnippet(source),
	}

	if uid := strings.TrimSpace(source.UserID); uid != "" {
		if profiles, err := client.usersByIDs(ctx, []string{uid}); err == nil && len(profiles) > 0 {
			p := profiles[0]
			if name := firstString(strings.TrimSpace(p.DisplayName), strings.TrimSpace(p.Username)); name != "" {
				entry["author_name"] = name
			}
			if u := strings.TrimSpace(p.Username); u != "" {
				entry["author_username"] = u
			}
		}
	}
	props["jclaw_reply_to"] = entry
}

func replyToSnippet(source mattermostPost) string {
	msg := strings.TrimSpace(strings.ReplaceAll(source.Message, zeroWidthSpace, ""))
	if msg != "" {
		return truncateRunes(msg, 80)
	}
	for _, f := range jclawFilesFromProps(source.Props) {
		switch mime := strings.ToLower(anyString(f["mime_type"])); {
		case strings.HasPrefix(mime, "image/"):
			return "[图片]"
		case strings.HasPrefix(mime, "audio/"):
			return "[语音]"
		case strings.HasPrefix(mime, "video/"):
			return "[视频]"
		}
		return "[文件]"
	}
	if len(source.FileIDs) > 0 {
		return "[文件]"
	}
	return ""
}
