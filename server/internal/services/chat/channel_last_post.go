package chat

import (
	"context"
	"database/sql"
	"log"
	"strings"
	"time"
)

const (
	channelLastPostTimeout = 800 * time.Millisecond
	channelLastPostMaxRune = 80
	channelAttachmentLabel = "[附件]"
)

const channelLastPostsSQL = `/* chat:channel_last_posts */
SELECT c.id, p.message, (p.fileids IS NOT NULL AND p.fileids NOT IN ('', '[]', 'null')) OR (p.props::jsonb ? 'jclaw_files')
FROM unnest($1::text[]) AS c(id)
CROSS JOIN LATERAL (
  SELECT message, fileids, props FROM posts
  WHERE channelid = c.id AND deleteat = 0 AND type NOT LIKE 'system\_%'
  ORDER BY createat DESC LIMIT 1
) p`

type channelLastPost struct {
	Message  string
	HasFiles bool
}

func (s *Service) channelLastPostsDB() *sql.DB {
	if s.mmVersionDBOverride != nil {
		return s.mmVersionDBOverride
	}
	return s.mattermostSearchDB()
}

func queryChannelLastPosts(ctx context.Context, db *sql.DB, channelIDs []string) (map[string]channelLastPost, error) {
	out := map[string]channelLastPost{}
	if db == nil || len(channelIDs) == 0 {
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, channelLastPostTimeout)
	defer cancel()
	rows, err := db.QueryContext(ctx, channelLastPostsSQL, "{"+strings.Join(channelIDs, ",")+"}")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id      string
			message sql.NullString
			files   sql.NullBool
		)
		if err := rows.Scan(&id, &message, &files); err != nil {
			return nil, err
		}
		out[id] = channelLastPost{Message: message.String, HasFiles: files.Valid && files.Bool}
	}
	return out, rows.Err()
}

func channelLastPostPreview(post channelLastPost) string {
	text := strings.Join(strings.Fields(post.Message), " ")
	if text == "" {
		if post.HasFiles {
			return channelAttachmentLabel
		}
		return ""
	}
	if r := []rune(text); len(r) > channelLastPostMaxRune {
		return string(r[:channelLastPostMaxRune]) + "…"
	}
	return text
}

func (s *Service) fillChannelLastPostPreviews(ctx context.Context, summary *ChannelSummary) bool {
	if summary == nil || len(summary.Channels) == 0 {
		return true
	}
	ids := make([]string, 0, len(summary.Channels))
	for _, channel := range summary.Channels {
		if isMattermostIDLike(channel.ID) {
			ids = append(ids, channel.ID)
		}
	}
	posts, err := queryChannelLastPosts(ctx, s.channelLastPostsDB(), ids)
	if err != nil {
		log.Printf("[jclaw-chat] channel last-post preview failed channels=%d error=%v", len(ids), err)
		for i := range summary.Channels {
			summary.Channels[i].Preview = ""
		}
		return false
	}
	for i := range summary.Channels {
		summary.Channels[i].Preview = channelLastPostPreview(posts[summary.Channels[i].ID])
	}
	return true
}

func isMattermostIDLike(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}
