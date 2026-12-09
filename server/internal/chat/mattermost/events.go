package mattermost

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/Jclaw-AI/jclaw/server/internal/chat"
)

type wsEvent struct {
	Event     string                     `json:"event"`
	Data      map[string]json.RawMessage `json:"data"`
	Broadcast struct {
		ChannelID string `json:"channel_id"`
	} `json:"broadcast"`
}

// Subscribe implements chat.Backend. It opens a Mattermost WebSocket as the
// user and translates events. The channel closes when ctx ends or the
// connection drops; callers reconnect by subscribing again.
func (b *Backend) Subscribe(ctx context.Context, id chat.Identity) (<-chan chat.Event, error) {
	if err := b.Ready(ctx); err != nil {
		return nil, err
	}
	wsURL := "ws" + strings.TrimPrefix(b.c.base, "http") + "/api/v4/websocket"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+id.Token)
	dialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	conn, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{HTTPHeader: hdr})
	cancel()
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(4 << 20)

	out := make(chan chat.Event, 32)
	go func() {
		defer close(out)
		defer conn.Close(websocket.StatusNormalClosure, "")
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var ev wsEvent
			if json.Unmarshal(data, &ev) != nil {
				continue
			}
			e, ok := translate(ev)
			if !ok {
				continue
			}
			select {
			case out <- e:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// translate maps a Mattermost WebSocket event to a chat.Event.
func translate(ev wsEvent) (chat.Event, bool) {
	switch ev.Event {
	case "posted", "post_edited", "post_deleted":
		// data.post is a JSON-encoded string.
		var raw string
		if json.Unmarshal(ev.Data["post"], &raw) != nil {
			return chat.Event{}, false
		}
		var p mmPost
		if json.Unmarshal([]byte(raw), &p) != nil {
			return chat.Event{}, false
		}
		post := toPost(&p)
		t := map[string]string{
			"posted": chat.EventPostCreated, "post_edited": chat.EventPostUpdated, "post_deleted": chat.EventPostDeleted,
		}[ev.Event]
		return chat.Event{Type: t, ChannelID: p.ChannelID, Post: &post}, true
	case "channel_viewed":
		var cid string
		_ = json.Unmarshal(ev.Data["channel_id"], &cid)
		return chat.Event{Type: chat.EventChannelViewed, ChannelID: cid}, true
	case "channel_created", "channel_updated", "channel_deleted", "direct_added", "group_added",
		"user_added", "user_removed", "added_to_team", "leave_team":
		return chat.Event{Type: chat.EventChannelsChange, ChannelID: ev.Broadcast.ChannelID}, true
	}
	return chat.Event{}, false
}
