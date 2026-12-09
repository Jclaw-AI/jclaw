// Package chat defines the chat backend JClaw talks to. The HTTP API and the
// web UI depend only on this interface; internal/chat/mattermost implements it
// on top of an unmodified Mattermost server reached over its network API.
package chat

import (
	"context"
	"errors"
	"io"
)

// Errors a Backend may return (wrapped).
var (
	ErrNotReady   = errors.New("chat backend is not ready")
	ErrNotFound   = errors.New("not found")
	ErrForbidden  = errors.New("forbidden")
	ErrBadRequest = errors.New("bad request")
	ErrTooLarge   = errors.New("file too large")
)

// Channel types.
const (
	TypePublic  = "public"
	TypePrivate = "private"
	TypeDirect  = "direct"
	TypeGroup   = "group"
)

// Identity is a JClaw user's account on the chat backend.
type Identity struct {
	UserID string // backend user ID
	Token  string // backend access token acting as that user
}

// Account is what the backend needs to know about a JClaw user.
type Account struct {
	ID          string // JClaw user ID
	Username    string
	DisplayName string
	Active      bool
}

// Channel is a conversation the user can see.
type Channel struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Purpose     string `json:"purpose"`
	LastPostAt  int64  `json:"last_post_at"`
	Unread      int64  `json:"unread"`
	Member      bool   `json:"member"`
	// Peers are the backend user IDs of the other members of a direct or
	// group conversation. The API layer maps them to JClaw users.
	Peers []string `json:"-"`
}

// File is an attachment.
type File struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	MimeType   string `json:"mime_type"`
	Size       int64  `json:"size"`
	HasPreview bool   `json:"has_preview"`
}

// Post is a message. Times are Unix milliseconds.
type Post struct {
	ID        string `json:"id"`
	ChannelID string `json:"channel_id"`
	UserID    string `json:"-"` // backend user ID; mapped by the API layer
	Message   string `json:"message"`
	Type      string `json:"type"` // "" for normal messages, otherwise a system_* type
	RootID    string `json:"root_id"`
	CreateAt  int64  `json:"create_at"`
	EditAt    int64  `json:"edit_at"`
	Files     []File `json:"files"`
}

// AdminChannel is a channel as seen by administrators.
type AdminChannel struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	DisplayName string `json:"display_name"`
	Purpose     string `json:"purpose"`
	Members     int64  `json:"members"`
	Messages    int64  `json:"messages"`
	LastPostAt  int64  `json:"last_post_at"`
	Default     bool   `json:"default"`
}

// Event types delivered by Subscribe.
const (
	EventPostCreated    = "post_created"
	EventPostUpdated    = "post_updated"
	EventPostDeleted    = "post_deleted"
	EventChannelsChange = "channels_changed" // membership or channel list changed
	EventChannelViewed  = "channel_viewed"
)

// Event is a realtime update for one user.
type Event struct {
	Type      string
	ChannelID string
	Post      *Post
}

// FileContent is an opened attachment.
type FileContent struct {
	Body        io.ReadCloser
	ContentType string
	Name        string
	Size        int64
}

// Backend is a chat server. Every per-user call acts with that user's own
// identity, so the backend enforces channel permissions.
type Backend interface {
	// Ready reports whether the backend is set up and usable.
	Ready(ctx context.Context) error
	// EnsureUser creates or updates the backend account for a JClaw user.
	// cur is the stored identity, if any.
	EnsureUser(ctx context.Context, a Account, cur *Identity) (Identity, error)
	// SetActive enables or disables a backend account.
	SetActive(ctx context.Context, userID string, active bool) error

	ListChannels(ctx context.Context, id Identity) ([]Channel, error)
	BrowseChannels(ctx context.Context, id Identity) ([]Channel, error)
	CreateChannel(ctx context.Context, id Identity, displayName, purpose string, private bool) (Channel, error)
	JoinChannel(ctx context.Context, id Identity, channelID string) error
	LeaveChannel(ctx context.Context, id Identity, channelID string) error
	OpenDirect(ctx context.Context, id Identity, peerUserID string) (Channel, error)
	MarkRead(ctx context.Context, id Identity, channelID string) error
	// Channel returns one channel the identity can see.
	Channel(ctx context.Context, id Identity, channelID string) (Channel, error)
	// AddMember adds a user to a channel with administrator rights.
	AddMember(ctx context.Context, channelID, userID string) error
	// AllChannels lists every public and private channel (administration).
	AllChannels(ctx context.Context) ([]AdminChannel, error)
	// ArchiveChannel archives a channel (administration).
	ArchiveChannel(ctx context.Context, channelID string) error
	// UpdatePost replaces the text of the identity's own post.
	UpdatePost(ctx context.Context, id Identity, postID, message string) error

	// Posts returns up to limit posts older than before (all if empty),
	// oldest first.
	Posts(ctx context.Context, id Identity, channelID, before string, limit int) ([]Post, error)
	CreatePost(ctx context.Context, id Identity, channelID, message string, fileIDs []string) (Post, error)

	UploadFile(ctx context.Context, id Identity, channelID, name string, body io.Reader) (File, error)
	OpenFile(ctx context.Context, id Identity, fileID string, thumbnail bool) (*FileContent, error)

	// Subscribe streams events for the user until ctx is cancelled.
	Subscribe(ctx context.Context, id Identity) (<-chan Event, error)
}
