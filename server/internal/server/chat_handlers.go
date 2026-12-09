package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Jclaw-AI/jclaw/server/internal/assistant"
	"github.com/Jclaw-AI/jclaw/server/internal/chat"
	"github.com/Jclaw-AI/jclaw/server/internal/users"
)

// MaxMessageRunes is the longest message JClaw accepts.
const MaxMessageRunes = 16000

func (s *Server) registerChat(mux *http.ServeMux) {
	mux.Handle("GET /api/chat/users", s.requireUser(s.handleChatUsers))
	mux.Handle("GET /api/chat/channels", s.requireChat(s.handleListChannels))
	mux.Handle("GET /api/chat/channels/browse", s.requireChat(s.handleBrowseChannels))
	mux.Handle("POST /api/chat/channels", s.requireChat(s.handleCreateChannel))
	mux.Handle("POST /api/chat/channels/{id}/join", s.requireChat(s.handleJoinChannel))
	mux.Handle("POST /api/chat/channels/{id}/leave", s.requireChat(s.handleLeaveChannel))
	mux.Handle("POST /api/chat/channels/{id}/read", s.requireChat(s.handleMarkRead))
	mux.Handle("GET /api/chat/channels/{id}/posts", s.requireChat(s.handleListPosts))
	mux.Handle("POST /api/chat/channels/{id}/posts", s.requireChat(s.handleCreatePost))
	mux.Handle("POST /api/chat/channels/{id}/files", s.requireChat(s.handleUploadFile))
	mux.Handle("GET /api/chat/files/{id}", s.requireChat(s.handleGetFile))
	mux.Handle("POST /api/chat/direct", s.requireChat(s.handleOpenDirect))
	mux.Handle("GET /api/chat/events", s.requireChat(s.handleEvents))
}

type identityKey struct{}

func chatIdentity(r *http.Request) chat.Identity {
	id, _ := r.Context().Value(identityKey{}).(chat.Identity)
	return id
}

// requireChat authenticates the user and resolves (creating if needed) their
// chat backend identity.
func (s *Server) requireChat(h http.HandlerFunc) http.Handler {
	return s.requireUser(func(w http.ResponseWriter, r *http.Request) {
		if s.Chat == nil {
			writeError(w, http.StatusServiceUnavailable, "chat_disabled", "chat backend is not configured")
			return
		}
		id, err := s.chatIdentityFor(r.Context(), currentUser(r), false)
		if err != nil {
			s.chatError(w, r, err)
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), identityKey{}, id)))
	})
}

// chatIdentityFor returns the stored identity, provisioning it on first use
// or when refresh is true.
func (s *Server) chatIdentityFor(ctx context.Context, u *users.User, refresh bool) (chat.Identity, error) {
	var cur *chat.Identity
	if u.ChatUserID != nil {
		cur = &chat.Identity{UserID: *u.ChatUserID}
		if u.ChatToken != nil {
			if tok, err := s.Box.Open(*u.ChatToken); err == nil {
				cur.Token = tok
			}
		}
		if cur.Token != "" && !refresh {
			return *cur, nil
		}
	}
	id, err := s.Chat.EnsureUser(ctx, chat.Account{
		ID: u.ID, Username: u.Username, DisplayName: displayName(u), Active: u.Status == users.StatusActive,
	}, cur)
	if err != nil {
		return chat.Identity{}, err
	}
	sealed, err := s.Box.Seal(id.Token)
	if err != nil {
		return chat.Identity{}, err
	}
	if err := s.Users.SetChatIdentity(ctx, u.ID, id.UserID, sealed); err != nil {
		return chat.Identity{}, err
	}
	u.ChatUserID, u.ChatToken = &id.UserID, &sealed
	return id, nil
}

func displayName(u *users.User) string {
	if u.DisplayName != "" {
		return u.DisplayName
	}
	return u.Username
}

// syncChatProfile pushes profile and status changes to the chat backend.
// Failures are logged, not returned: the JClaw change already succeeded.
func (s *Server) syncChatProfile(ctx context.Context, u *users.User) {
	if s.Chat == nil || u.ChatUserID == nil {
		return
	}
	if _, err := s.chatIdentityFor(ctx, u, true); err != nil {
		s.Log.Warn("chat profile sync failed", "user", u.Username, "err", err)
	}
	if err := s.Chat.SetActive(ctx, *u.ChatUserID, u.Status == users.StatusActive); err != nil {
		s.Log.Warn("chat status sync failed", "user", u.Username, "err", err)
	}
}

func (s *Server) chatError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, chat.ErrNotReady):
		s.Log.Warn("chat not ready", "err", err)
		writeError(w, http.StatusServiceUnavailable, "chat_unavailable", "chat server is starting or unavailable")
	case errors.Is(err, chat.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "not found")
	case errors.Is(err, chat.ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "not allowed")
	case errors.Is(err, chat.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", "file is too large")
	case errors.Is(err, chat.ErrBadRequest):
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
	default:
		s.internalError(w, r, err)
	}
}

// --- users ---

type userSummary struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Bot         bool   `json:"bot,omitempty"`
}

// aiUserID is the id clients use for the assistant.
const aiUserID = "ai"

var aiSummary = &userSummary{ID: aiUserID, Username: assistant.Username, DisplayName: assistant.DisplayName, Bot: true}

// chatSummaries maps chat user ids to JClaw user summaries, including the
// assistant.
func (s *Server) chatSummaries(ctx context.Context, ids []string) (map[string]*userSummary, error) {
	m, err := s.Users.ByChatUserIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*userSummary, len(m)+1)
	for id, u := range m {
		out[id] = summary(u)
	}
	if s.AI != nil {
		if id := s.AI.ChatUserID(); id != "" {
			out[id] = aiSummary
		}
	}
	return out, nil
}

func summary(u *users.User) *userSummary {
	if u == nil {
		return nil
	}
	return &userSummary{ID: u.ID, Username: u.Username, DisplayName: u.DisplayName}
}

func (s *Server) handleChatUsers(w http.ResponseWriter, r *http.Request) {
	list, err := s.Users.List(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := []*userSummary{}
	if s.AI != nil {
		out = append(out, aiSummary)
	}
	for _, u := range list {
		if u.Status == users.StatusActive {
			out = append(out, summary(u))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out})
}

// --- channels ---

type channelOut struct {
	chat.Channel
	Peer *userSummary `json:"peer"`
}

func (s *Server) channelsOut(ctx context.Context, chans []chat.Channel) ([]channelOut, error) {
	var ids []string
	for _, c := range chans {
		ids = append(ids, c.Peers...)
	}
	m, err := s.chatSummaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]channelOut, 0, len(chans))
	for _, c := range chans {
		co := channelOut{Channel: c}
		if len(c.Peers) > 0 {
			co.Peer = m[c.Peers[0]]
			if co.Peer == nil {
				continue // conversation with a non-JClaw account (e.g. the system user)
			}
		}
		out = append(out, co)
	}
	return out, nil
}

func (s *Server) handleListChannels(w http.ResponseWriter, r *http.Request) {
	chans, err := s.Chat.ListChannels(r.Context(), chatIdentity(r))
	if err != nil {
		s.chatError(w, r, err)
		return
	}
	out, err := s.channelsOut(r.Context(), chans)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": out})
}

func (s *Server) handleBrowseChannels(w http.ResponseWriter, r *http.Request) {
	chans, err := s.Chat.BrowseChannels(r.Context(), chatIdentity(r))
	if err != nil {
		s.chatError(w, r, err)
		return
	}
	out, _ := s.channelsOut(r.Context(), chans)
	writeJSON(w, http.StatusOK, map[string]any{"channels": out})
}

type createChannelInput struct {
	DisplayName string `json:"display_name"`
	Purpose     string `json:"purpose"`
	Private     bool   `json:"private"`
}

func (s *Server) handleCreateChannel(w http.ResponseWriter, r *http.Request) {
	var in createChannelInput
	if !decode(w, r, &in) {
		return
	}
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	in.Purpose = strings.TrimSpace(in.Purpose)
	if n := utf8.RuneCountInString(in.DisplayName); n == 0 || n > 64 {
		writeError(w, http.StatusBadRequest, "invalid_channel_name", "channel name must be 1-64 characters")
		return
	}
	if utf8.RuneCountInString(in.Purpose) > 250 {
		writeError(w, http.StatusBadRequest, "invalid_purpose", "purpose must be at most 250 characters")
		return
	}
	c, err := s.Chat.CreateChannel(r.Context(), chatIdentity(r), in.DisplayName, in.Purpose, in.Private)
	if err != nil {
		s.chatError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"channel": channelOut{Channel: c}})
}

func (s *Server) handleJoinChannel(w http.ResponseWriter, r *http.Request) {
	if err := s.Chat.JoinChannel(r.Context(), chatIdentity(r), r.PathValue("id")); err != nil {
		s.chatError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleLeaveChannel(w http.ResponseWriter, r *http.Request) {
	if err := s.Chat.LeaveChannel(r.Context(), chatIdentity(r), r.PathValue("id")); err != nil {
		s.chatError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMarkRead(w http.ResponseWriter, r *http.Request) {
	if err := s.Chat.MarkRead(r.Context(), chatIdentity(r), r.PathValue("id")); err != nil {
		s.chatError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type directInput struct {
	UserID string `json:"user_id"`
}

func (s *Server) handleOpenDirect(w http.ResponseWriter, r *http.Request) {
	var in directInput
	if !decode(w, r, &in) {
		return
	}
	if in.UserID == aiUserID && s.AI != nil {
		ai, err := s.AI.Identity(r.Context())
		if err != nil {
			s.chatError(w, r, err)
			return
		}
		c, err := s.Chat.OpenDirect(r.Context(), chatIdentity(r), ai.UserID)
		if err != nil {
			s.chatError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"channel": channelOut{Channel: c, Peer: aiSummary}})
		return
	}
	peer, err := s.Users.ByID(r.Context(), in.UserID)
	if err != nil || peer.Status != users.StatusActive {
		writeError(w, http.StatusNotFound, "user_not_found", "user not found")
		return
	}
	peerID, err := s.chatIdentityFor(r.Context(), peer, false)
	if err != nil {
		s.chatError(w, r, err)
		return
	}
	c, err := s.Chat.OpenDirect(r.Context(), chatIdentity(r), peerID.UserID)
	if err != nil {
		s.chatError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel": channelOut{Channel: c, Peer: summary(peer)}})
}

// --- posts ---

type postOut struct {
	chat.Post
	User *userSummary `json:"user"`
}

func (s *Server) postsOut(ctx context.Context, posts []chat.Post) ([]postOut, error) {
	ids := make([]string, 0, len(posts))
	for _, p := range posts {
		ids = append(ids, p.UserID)
	}
	m, err := s.chatSummaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]postOut, 0, len(posts))
	for _, p := range posts {
		out = append(out, postOut{Post: p, User: m[p.UserID]})
	}
	return out, nil
}

func (s *Server) handleListPosts(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	posts, err := s.Chat.Posts(r.Context(), chatIdentity(r), r.PathValue("id"), r.URL.Query().Get("before"), limit)
	if err != nil {
		s.chatError(w, r, err)
		return
	}
	out, err := s.postsOut(r.Context(), posts)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"posts": out, "has_more": len(posts) >= limit})
}

type createPostInput struct {
	Message string   `json:"message"`
	FileIDs []string `json:"file_ids"`
}

func (s *Server) handleCreatePost(w http.ResponseWriter, r *http.Request) {
	var in createPostInput
	if !decode(w, r, &in) {
		return
	}
	in.Message = strings.TrimRight(in.Message, " \t\r\n")
	if in.Message == "" && len(in.FileIDs) == 0 {
		writeError(w, http.StatusBadRequest, "empty_message", "message is empty")
		return
	}
	if utf8.RuneCountInString(in.Message) > MaxMessageRunes || len(in.FileIDs) > 10 {
		writeError(w, http.StatusBadRequest, "message_too_long", "message is too long")
		return
	}
	p, err := s.Chat.CreatePost(r.Context(), chatIdentity(r), r.PathValue("id"), in.Message, in.FileIDs)
	if err != nil {
		s.chatError(w, r, err)
		return
	}
	out, _ := s.postsOut(r.Context(), []chat.Post{p})
	writeJSON(w, http.StatusCreated, map[string]any{"post": out[0]})
	s.maybeAskAI(chatIdentity(r), currentUser(r), p)
}

// maybeAskAI hands a new post to the assistant when it is a DM to the
// assistant or mentions it in a channel.
func (s *Server) maybeAskAI(me chat.Identity, u *users.User, p chat.Post) {
	if s.AI == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		ai, err := s.AI.Identity(ctx)
		if err != nil {
			s.Log.Warn("assistant unavailable", "err", err)
			return
		}
		c, err := s.Chat.Channel(ctx, me, p.ChannelID)
		if err != nil {
			s.Log.Warn("assistant channel lookup failed", "err", err)
			return
		}
		if !assistant.ShouldReply(c, ai.UserID, p.Message) {
			return
		}
		ok, _ := s.Limiter.Allow(ctx, "ai:"+u.ID, 60, time.Hour)
		s.AI.Reply(p.ChannelID, !ok)
	}()
}

// --- files ---

func (s *Server) handleUploadFile(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, s.Cfg.MaxUploadMB<<20+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "multipart body required")
		return
	}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			writeError(w, http.StatusBadRequest, "bad_request", "no file part")
			return
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid multipart body")
			return
		}
		if part.FormName() != "file" || part.FileName() == "" {
			continue
		}
		name := strings.TrimSpace(part.FileName())
		if utf8.RuneCountInString(name) > 200 {
			writeError(w, http.StatusBadRequest, "bad_request", "file name too long")
			return
		}
		limited := &limitReader{r: part, n: s.Cfg.MaxUploadMB << 20}
		f, err := s.Chat.UploadFile(r.Context(), chatIdentity(r), r.PathValue("id"), name, limited)
		if limited.exceeded {
			writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", fmt.Sprintf("files are limited to %d MB", s.Cfg.MaxUploadMB))
			return
		}
		if err != nil {
			s.chatError(w, r, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"file": f})
		return
	}
}

// limitReader fails once more than n bytes have been read.
type limitReader struct {
	r        io.Reader
	n        int64
	exceeded bool
}

func (l *limitReader) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	l.n -= int64(n)
	if l.n < 0 {
		l.exceeded = true
		return n, errors.New("file too large")
	}
	return n, err
}

// inlineSafe lists types the browser may render inline. Everything else is
// downloaded, so uploaded HTML or SVG can never run scripts on our origin.
var inlineSafe = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true,
}

func (s *Server) handleGetFile(w http.ResponseWriter, r *http.Request) {
	thumb := r.URL.Query().Get("thumbnail") == "1"
	f, err := s.Chat.OpenFile(r.Context(), chatIdentity(r), r.PathValue("id"), thumb)
	if err != nil {
		s.chatError(w, r, err)
		return
	}
	defer f.Body.Close()
	ct := f.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	disposition := "attachment"
	if inlineSafe[strings.ToLower(strings.TrimSpace(strings.Split(ct, ";")[0]))] {
		disposition = "inline"
	} else {
		ct = "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": f.Name}))
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Cache-Control", "private, max-age=3600")
	if f.Size > 0 && !thumb {
		h.Set("Content-Length", strconv.FormatInt(f.Size, 10))
	}
	_, _ = io.Copy(w, f.Body)
}

// --- realtime ---

// handleEvents streams chat events as Server-Sent Events. When the backend
// connection ends the stream closes and the browser's EventSource reconnects.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "internal", "streaming unsupported")
		return
	}
	ctx := r.Context()
	events, err := s.Chat.Subscribe(ctx, chatIdentity(r))
	if err != nil {
		s.chatError(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "retry: 3000\n\n")
	flusher.Flush()

	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case ev, ok := <-events:
			if !ok {
				return
			}
			payload := map[string]any{"type": ev.Type, "channel_id": ev.ChannelID}
			if ev.Post != nil {
				out, err := s.postsOut(ctx, []chat.Post{*ev.Post})
				if err == nil {
					payload["post"] = out[0]
				}
			}
			b, _ := json.Marshal(payload)
			fmt.Fprintf(w, "data: %s\n\n", b)
			flusher.Flush()
		}
	}
}
