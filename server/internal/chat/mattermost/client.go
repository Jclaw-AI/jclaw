// Package mattermost implements chat.Backend using the REST and WebSocket
// API (v4) of an unmodified Mattermost server running as a separate program.
// No Mattermost source code is linked or included.
package mattermost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/chat"
)

// apiError is the error body Mattermost returns.
type apiError struct {
	ID         string `json:"id"`
	Message    string `json:"message"`
	StatusCode int    `json:"status_code"`
}

func (e *apiError) Error() string {
	return fmt.Sprintf("mattermost %d %s: %s", e.StatusCode, e.ID, e.Message)
}

// client is a minimal HTTP client for the Mattermost v4 API.
type client struct {
	base string // e.g. http://mattermost:8065
	http *http.Client
	// stream has no overall timeout, for file transfers.
	stream *http.Client
}

func newClient(base string) *client {
	return &client{
		base:   strings.TrimRight(base, "/"),
		http:   &http.Client{Timeout: 30 * time.Second},
		stream: &http.Client{},
	}
}

// mapErr converts a Mattermost error into a chat error, keeping the detail.
func mapErr(err error) error {
	var ae *apiError
	if !errors.As(err, &ae) {
		return err
	}
	switch ae.StatusCode {
	case http.StatusNotFound:
		return fmt.Errorf("%w: %s", chat.ErrNotFound, ae.Message)
	case http.StatusForbidden, http.StatusUnauthorized:
		return fmt.Errorf("%w: %s", chat.ErrForbidden, ae.Message)
	case http.StatusBadRequest:
		return fmt.Errorf("%w: %s", chat.ErrBadRequest, ae.Message)
	case http.StatusRequestEntityTooLarge:
		return fmt.Errorf("%w: %s", chat.ErrTooLarge, ae.Message)
	}
	return err
}

func (c *client) newRequest(ctx context.Context, method, path, token string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/api/v4"+path, body)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	return req, nil
}

func decodeError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	ae := &apiError{StatusCode: resp.StatusCode}
	if json.Unmarshal(body, ae) != nil || ae.ID == "" {
		ae.Message = strings.TrimSpace(string(body))
	}
	ae.StatusCode = resp.StatusCode
	return ae
}

// do sends a JSON request and decodes a JSON response into out (if non-nil).
// It returns the response headers for callers that need them.
func (c *client) do(ctx context.Context, method, path, token string, in, out any) (http.Header, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := c.newRequest(ctx, method, path, token, body)
	if err != nil {
		return nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return resp.Header, decodeError(resp)
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return resp.Header, fmt.Errorf("decode %s %s: %w", method, path, err)
		}
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
	}
	return resp.Header, nil
}

// --- wire types (only the fields JClaw uses) ---

type mmUser struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Email    string `json:"email"`
	Nickname string `json:"nickname"`
	DeleteAt int64  `json:"delete_at"`
}

type mmTeam struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type mmChannel struct {
	ID            string `json:"id"`
	TeamID        string `json:"team_id"`
	Type          string `json:"type"`
	Name          string `json:"name"`
	DisplayName   string `json:"display_name"`
	Purpose       string `json:"purpose"`
	LastPostAt    int64  `json:"last_post_at"`
	TotalMsgCount int64  `json:"total_msg_count"`
	DeleteAt      int64  `json:"delete_at"`
}

type mmChannelMember struct {
	ChannelID string `json:"channel_id"`
	MsgCount  int64  `json:"msg_count"`
}

type mmFileInfo struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	MimeType        string `json:"mime_type"`
	Size            int64  `json:"size"`
	HasPreviewImage bool   `json:"has_preview_image"`
}

type mmPost struct {
	ID        string   `json:"id"`
	ChannelID string   `json:"channel_id"`
	UserID    string   `json:"user_id"`
	RootID    string   `json:"root_id"`
	Message   string   `json:"message"`
	Type      string   `json:"type"`
	CreateAt  int64    `json:"create_at"`
	EditAt    int64    `json:"edit_at"`
	DeleteAt  int64    `json:"delete_at"`
	FileIDs   []string `json:"file_ids"`
	Metadata  struct {
		Files []mmFileInfo `json:"files"`
	} `json:"metadata"`
}

type mmPostList struct {
	Order []string           `json:"order"`
	Posts map[string]*mmPost `json:"posts"`
}

func toFile(f mmFileInfo) chat.File {
	return chat.File{ID: f.ID, Name: f.Name, MimeType: f.MimeType, Size: f.Size, HasPreview: f.HasPreviewImage}
}

func toPost(p *mmPost) chat.Post {
	out := chat.Post{
		ID:        p.ID,
		ChannelID: p.ChannelID,
		UserID:    p.UserID,
		Message:   p.Message,
		RootID:    p.RootID,
		CreateAt:  p.CreateAt,
		EditAt:    p.EditAt,
		Files:     []chat.File{},
	}
	if p.Type != "" {
		// Keep Mattermost's system_* type so clients can render it in
		// their own language; anything else is reported as "system".
		out.Type = "system"
		if strings.HasPrefix(p.Type, "system_") {
			out.Type = p.Type
		}
	}
	for _, f := range p.Metadata.Files {
		out.Files = append(out.Files, toFile(f))
	}
	return out
}

func channelType(t string) string {
	switch t {
	case "O":
		return chat.TypePublic
	case "P":
		return chat.TypePrivate
	case "D":
		return chat.TypeDirect
	default:
		return chat.TypeGroup
	}
}

// dmPeers extracts the other user from a direct channel name "<id>__<id>".
func dmPeers(name, self string) []string {
	parts := strings.Split(name, "__")
	var out []string
	for _, p := range parts {
		if p != "" && p != self {
			out = append(out, p)
		}
	}
	if len(out) == 0 && len(parts) == 2 { // conversation with oneself
		out = []string{self}
	}
	return out
}
