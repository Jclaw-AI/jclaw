package mattermost

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"sync"

	"github.com/Jclaw-AI/jclaw/server/internal/chat"
)

// SystemUsername is the Mattermost admin account JClaw creates for itself.
const SystemUsername = "jclaw-system"

// TeamName is the single Mattermost team all JClaw users belong to.
const TeamName = "jclaw"

// State is what JClaw must remember about its Mattermost installation.
type State struct {
	AdminUserID   string `json:"admin_user_id"`
	AdminPassword string `json:"admin_password"`
	AdminToken    string `json:"admin_token"`
	TeamID        string `json:"team_id"`
}

// StateStore persists State (encrypted, in JClaw's database).
type StateStore interface {
	Load(ctx context.Context) (State, error)
	Save(ctx context.Context, s State) error
}

// Backend implements chat.Backend for Mattermost.
type Backend struct {
	c      *client
	store  StateStore
	log    *slog.Logger
	locale string

	mu    sync.Mutex
	state State
	ready bool
}

// New returns a Backend for the Mattermost server at baseURL.
// locale ("ja"/"en") names the default channels on first setup.
func New(baseURL string, store StateStore, locale string, log *slog.Logger) *Backend {
	return &Backend{c: newClient(baseURL), store: store, locale: locale, log: log}
}

var _ chat.Backend = (*Backend)(nil)

func randomSecret() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	// Mixed character classes satisfy any Mattermost password policy.
	return "Jc1!" + hex.EncodeToString(b)
}

// syntheticEmail gives every account a unique, undeliverable address.
// Mattermost requires an email; JClaw does not send any.
func syntheticEmail(jclawID string) string {
	return "u-" + jclawID + "@noreply.jclaw.invalid"
}

// Ping checks that Mattermost answers.
func (b *Backend) Ping(ctx context.Context) error {
	_, err := b.c.do(ctx, http.MethodGet, "/system/ping", "", nil, nil)
	return err
}

// Ready implements chat.Backend. The first successful call sets up
// Mattermost: an admin account, an access token and the team.
func (b *Backend) Ready(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ready {
		return nil
	}
	if err := b.bootstrap(ctx); err != nil {
		return fmt.Errorf("%w: %v", chat.ErrNotReady, err)
	}
	b.ready = true
	return nil
}

// Health reports a failure when Mattermost is down or not set up.
func (b *Backend) Health(ctx context.Context) error {
	if err := b.Ping(ctx); err != nil {
		return err
	}
	return b.Ready(ctx)
}

func (b *Backend) admin() (string, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state.AdminToken, b.state.TeamID
}

func isID(err error, id string) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.ID == id
}

func (b *Backend) bootstrap(ctx context.Context) error {
	st, err := b.store.Load(ctx)
	if err != nil {
		return err
	}
	save := func() error { b.state = st; return b.store.Save(ctx, st) }

	// 1. Admin account. The password is saved before the account is created,
	// so a crash in between can be recovered by logging in.
	if st.AdminPassword == "" {
		st.AdminPassword = randomSecret()
		if err := save(); err != nil {
			return err
		}
	}
	if st.AdminUserID == "" {
		var u mmUser
		_, err := b.c.do(ctx, http.MethodPost, "/users", "", map[string]string{
			"username": SystemUsername,
			"email":    SystemUsername + "@noreply.jclaw.invalid",
			"password": st.AdminPassword,
			"nickname": "JClaw",
		}, &u)
		switch {
		case err == nil:
		case isID(err, "api.user.create_user.no_open_server"):
			return errors.New("this Mattermost already has users that JClaw did not create; JClaw needs its own, empty Mattermost database")
		case isID(err, "app.user.save.username_exists.app_error"):
			// Created by an earlier, interrupted run; log in below.
		default:
			return fmt.Errorf("create admin: %w", err)
		}
	}

	// 2. A valid admin token (personal access token).
	if st.AdminToken != "" {
		var me mmUser
		if _, err := b.c.do(ctx, http.MethodGet, "/users/me", st.AdminToken, nil, &me); err != nil {
			b.log.Warn("stored Mattermost token rejected, creating a new one", "err", err)
			st.AdminToken = ""
		}
	}
	if st.AdminToken == "" {
		hdr, err := b.c.do(ctx, http.MethodPost, "/users/login", "", map[string]string{
			"login_id": SystemUsername, "password": st.AdminPassword,
		}, nil)
		if err != nil {
			return fmt.Errorf("admin login: %w", err)
		}
		session := hdr.Get("Token")
		var me mmUser
		if _, err := b.c.do(ctx, http.MethodGet, "/users/me", session, nil, &me); err != nil {
			return err
		}
		st.AdminUserID = me.ID
		var pat struct {
			Token string `json:"token"`
		}
		if _, err := b.c.do(ctx, http.MethodPost, "/users/"+me.ID+"/tokens", session,
			map[string]string{"description": "jclaw server"}, &pat); err != nil {
			return fmt.Errorf("create admin token: %w", err)
		}
		st.AdminToken = pat.Token
		if err := save(); err != nil {
			return err
		}
		_, _ = b.c.do(ctx, http.MethodPost, "/users/logout", session, nil, nil)
	}

	// 3. The team.
	if st.TeamID == "" {
		var t mmTeam
		_, err := b.c.do(ctx, http.MethodPost, "/teams", st.AdminToken, map[string]string{
			"name": TeamName, "display_name": "JClaw", "type": "I",
		}, &t)
		if err != nil {
			if _, err2 := b.c.do(ctx, http.MethodGet, "/teams/name/"+TeamName, st.AdminToken, nil, &t); err2 != nil {
				return fmt.Errorf("create team: %w", err)
			}
		}
		st.TeamID = t.ID
		b.renameDefaultChannels(ctx, st)
		if err := save(); err != nil {
			return err
		}
	}
	b.state = st
	b.log.Info("chat backend ready", "backend", "mattermost", "team_id", st.TeamID)
	return nil
}

// renameDefaultChannels gives Mattermost's two default channels local names.
func (b *Backend) renameDefaultChannels(ctx context.Context, st State) {
	names := map[string]string{"town-square": "General", "off-topic": "Random"}
	if b.locale == "ja" {
		names = map[string]string{"town-square": "全体", "off-topic": "雑談"}
	}
	for name, display := range names {
		var ch mmChannel
		if _, err := b.c.do(ctx, http.MethodGet, "/teams/"+st.TeamID+"/channels/name/"+name, st.AdminToken, nil, &ch); err != nil {
			continue
		}
		_, _ = b.c.do(ctx, http.MethodPut, "/channels/"+ch.ID+"/patch", st.AdminToken,
			map[string]string{"display_name": display}, nil)
	}
}

// EnsureUser implements chat.Backend.
func (b *Backend) EnsureUser(ctx context.Context, a chat.Account, cur *chat.Identity) (chat.Identity, error) {
	if err := b.Ready(ctx); err != nil {
		return chat.Identity{}, err
	}
	admin, team := b.admin()
	id := chat.Identity{}
	if cur != nil {
		id = *cur
	}

	if id.UserID == "" {
		var u mmUser
		_, err := b.c.do(ctx, http.MethodPost, "/users", admin, map[string]string{
			"username": a.Username,
			"email":    syntheticEmail(a.ID),
			"password": randomSecret(),
			"nickname": a.DisplayName,
		}, &u)
		if err != nil {
			// Adopt an account left by an interrupted earlier attempt, but
			// only if it carries this user's synthetic email.
			var existing mmUser
			if _, err2 := b.c.do(ctx, http.MethodGet, "/users/username/"+url.PathEscape(a.Username), admin, nil, &existing); err2 != nil ||
				existing.Email != syntheticEmail(a.ID) {
				return id, fmt.Errorf("create chat user: %w", mapErr(err))
			}
			u = existing
		}
		id.UserID = u.ID
		id.Token = ""
	}

	// Team membership is idempotent.
	if _, err := b.c.do(ctx, http.MethodPost, "/teams/"+team+"/members", admin,
		map[string]string{"team_id": team, "user_id": id.UserID}, nil); err != nil {
		return id, fmt.Errorf("add to team: %w", mapErr(err))
	}

	// Keep the display name in sync.
	if _, err := b.c.do(ctx, http.MethodPut, "/users/"+id.UserID+"/patch", admin,
		map[string]string{"nickname": a.DisplayName}, nil); err != nil {
		return id, fmt.Errorf("update chat profile: %w", mapErr(err))
	}

	if id.Token != "" {
		if _, err := b.c.do(ctx, http.MethodGet, "/users/me", id.Token, nil, nil); err != nil {
			id.Token = ""
		}
	}
	if id.Token == "" {
		var pat struct {
			Token string `json:"token"`
		}
		if _, err := b.c.do(ctx, http.MethodPost, "/users/"+id.UserID+"/tokens", admin,
			map[string]string{"description": "jclaw"}, &pat); err != nil {
			return id, fmt.Errorf("create chat token: %w", mapErr(err))
		}
		id.Token = pat.Token
	}
	return id, nil
}

// SetActive implements chat.Backend.
func (b *Backend) SetActive(ctx context.Context, userID string, active bool) error {
	if err := b.Ready(ctx); err != nil {
		return err
	}
	admin, _ := b.admin()
	_, err := b.c.do(ctx, http.MethodPut, "/users/"+userID+"/active", admin, map[string]bool{"active": active}, nil)
	return mapErr(err)
}

// ListChannels implements chat.Backend.
func (b *Backend) ListChannels(ctx context.Context, id chat.Identity) ([]chat.Channel, error) {
	if err := b.Ready(ctx); err != nil {
		return nil, err
	}
	_, team := b.admin()
	var chans []mmChannel
	if _, err := b.c.do(ctx, http.MethodGet, "/users/"+id.UserID+"/teams/"+team+"/channels", id.Token, nil, &chans); err != nil {
		return nil, mapErr(err)
	}
	var members []mmChannelMember
	if _, err := b.c.do(ctx, http.MethodGet, "/users/"+id.UserID+"/teams/"+team+"/channels/members", id.Token, nil, &members); err != nil {
		return nil, mapErr(err)
	}
	read := map[string]int64{}
	for _, m := range members {
		read[m.ChannelID] = m.MsgCount
	}
	out := make([]chat.Channel, 0, len(chans))
	for _, c := range chans {
		if c.DeleteAt != 0 {
			continue
		}
		ch := b.toChannel(c, id.UserID)
		ch.Member = true
		if n, ok := read[c.ID]; ok && c.TotalMsgCount > n {
			ch.Unread = c.TotalMsgCount - n
		}
		out = append(out, ch)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].DisplayName < out[j].DisplayName })
	return out, nil
}

func (b *Backend) toChannel(c mmChannel, self string) chat.Channel {
	ch := chat.Channel{
		ID:          c.ID,
		Type:        channelType(c.Type),
		Name:        c.Name,
		DisplayName: c.DisplayName,
		Purpose:     c.Purpose,
		LastPostAt:  c.LastPostAt,
	}
	if c.Type == "D" {
		ch.Peers = dmPeers(c.Name, self)
		ch.DisplayName = ""
	}
	return ch
}

// BrowseChannels implements chat.Backend: public channels the user has not joined.
func (b *Backend) BrowseChannels(ctx context.Context, id chat.Identity) ([]chat.Channel, error) {
	if err := b.Ready(ctx); err != nil {
		return nil, err
	}
	_, team := b.admin()
	var all []mmChannel
	if _, err := b.c.do(ctx, http.MethodGet, "/teams/"+team+"/channels?per_page=200", id.Token, nil, &all); err != nil {
		return nil, mapErr(err)
	}
	mine, err := b.ListChannels(ctx, id)
	if err != nil {
		return nil, err
	}
	joined := map[string]bool{}
	for _, c := range mine {
		joined[c.ID] = true
	}
	out := []chat.Channel{}
	for _, c := range all {
		if c.Type == "O" && c.DeleteAt == 0 && !joined[c.ID] {
			out = append(out, b.toChannel(c, id.UserID))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].DisplayName < out[j].DisplayName })
	return out, nil
}

// CreateChannel implements chat.Backend. The URL name is random because
// display names are often Japanese, which Mattermost names cannot contain.
func (b *Backend) CreateChannel(ctx context.Context, id chat.Identity, displayName, purpose string, private bool) (chat.Channel, error) {
	if err := b.Ready(ctx); err != nil {
		return chat.Channel{}, err
	}
	_, team := b.admin()
	typ := "O"
	if private {
		typ = "P"
	}
	suffix := make([]byte, 6)
	_, _ = rand.Read(suffix)
	var c mmChannel
	_, err := b.c.do(ctx, http.MethodPost, "/channels", id.Token, map[string]string{
		"team_id":      team,
		"name":         "c-" + hex.EncodeToString(suffix),
		"display_name": displayName,
		"purpose":      purpose,
		"type":         typ,
	}, &c)
	if err != nil {
		return chat.Channel{}, mapErr(err)
	}
	ch := b.toChannel(c, id.UserID)
	ch.Member = true
	return ch, nil
}

// JoinChannel implements chat.Backend.
func (b *Backend) JoinChannel(ctx context.Context, id chat.Identity, channelID string) error {
	if err := b.Ready(ctx); err != nil {
		return err
	}
	_, err := b.c.do(ctx, http.MethodPost, "/channels/"+url.PathEscape(channelID)+"/members", id.Token,
		map[string]string{"user_id": id.UserID}, nil)
	return mapErr(err)
}

// LeaveChannel implements chat.Backend.
func (b *Backend) LeaveChannel(ctx context.Context, id chat.Identity, channelID string) error {
	if err := b.Ready(ctx); err != nil {
		return err
	}
	_, err := b.c.do(ctx, http.MethodDelete, "/channels/"+url.PathEscape(channelID)+"/members/"+id.UserID, id.Token, nil, nil)
	return mapErr(err)
}

// OpenDirect implements chat.Backend.
func (b *Backend) OpenDirect(ctx context.Context, id chat.Identity, peerUserID string) (chat.Channel, error) {
	if err := b.Ready(ctx); err != nil {
		return chat.Channel{}, err
	}
	var c mmChannel
	if _, err := b.c.do(ctx, http.MethodPost, "/channels/direct", id.Token, []string{id.UserID, peerUserID}, &c); err != nil {
		return chat.Channel{}, mapErr(err)
	}
	ch := b.toChannel(c, id.UserID)
	ch.Member = true
	return ch, nil
}

// MarkRead implements chat.Backend.
func (b *Backend) MarkRead(ctx context.Context, id chat.Identity, channelID string) error {
	if err := b.Ready(ctx); err != nil {
		return err
	}
	_, err := b.c.do(ctx, http.MethodPost, "/channels/members/me/view", id.Token,
		map[string]string{"channel_id": channelID}, nil)
	return mapErr(err)
}

// Posts implements chat.Backend.
func (b *Backend) Posts(ctx context.Context, id chat.Identity, channelID, before string, limit int) ([]chat.Post, error) {
	if err := b.Ready(ctx); err != nil {
		return nil, err
	}
	q := url.Values{"per_page": {strconv.Itoa(limit)}}
	if before != "" {
		q.Set("before", before)
	}
	var list mmPostList
	if _, err := b.c.do(ctx, http.MethodGet, "/channels/"+url.PathEscape(channelID)+"/posts?"+q.Encode(), id.Token, nil, &list); err != nil {
		return nil, mapErr(err)
	}
	out := make([]chat.Post, 0, len(list.Order))
	for i := len(list.Order) - 1; i >= 0; i-- { // Mattermost returns newest first
		if p := list.Posts[list.Order[i]]; p != nil && p.DeleteAt == 0 {
			out = append(out, toPost(p))
		}
	}
	return out, nil
}

// CreatePost implements chat.Backend.
func (b *Backend) CreatePost(ctx context.Context, id chat.Identity, channelID, message string, fileIDs []string) (chat.Post, error) {
	if err := b.Ready(ctx); err != nil {
		return chat.Post{}, err
	}
	if fileIDs == nil {
		fileIDs = []string{}
	}
	var p mmPost
	if _, err := b.c.do(ctx, http.MethodPost, "/posts", id.Token, map[string]any{
		"channel_id": channelID, "message": message, "file_ids": fileIDs,
	}, &p); err != nil {
		return chat.Post{}, mapErr(err)
	}
	return toPost(&p), nil
}

// Channel implements chat.Backend.
func (b *Backend) Channel(ctx context.Context, id chat.Identity, channelID string) (chat.Channel, error) {
	if err := b.Ready(ctx); err != nil {
		return chat.Channel{}, err
	}
	var c mmChannel
	if _, err := b.c.do(ctx, http.MethodGet, "/channels/"+url.PathEscape(channelID), id.Token, nil, &c); err != nil {
		return chat.Channel{}, mapErr(err)
	}
	return b.toChannel(c, id.UserID), nil
}

// AddMember implements chat.Backend.
func (b *Backend) AddMember(ctx context.Context, channelID, userID string) error {
	if err := b.Ready(ctx); err != nil {
		return err
	}
	admin, _ := b.admin()
	_, err := b.c.do(ctx, http.MethodPost, "/channels/"+url.PathEscape(channelID)+"/members", admin,
		map[string]string{"user_id": userID}, nil)
	return mapErr(err)
}

// AllChannels implements chat.Backend.
func (b *Backend) AllChannels(ctx context.Context) ([]chat.AdminChannel, error) {
	if err := b.Ready(ctx); err != nil {
		return nil, err
	}
	admin, team := b.admin()
	var all []mmChannel
	for _, path := range []string{"/teams/" + team + "/channels?per_page=200", "/teams/" + team + "/channels/private?per_page=200"} {
		var chans []mmChannel
		if _, err := b.c.do(ctx, http.MethodGet, path, admin, nil, &chans); err != nil {
			return nil, mapErr(err)
		}
		all = append(all, chans...)
	}
	out := make([]chat.AdminChannel, 0, len(all))
	for _, c := range all {
		if c.DeleteAt != 0 {
			continue
		}
		var stats struct {
			MemberCount int64 `json:"member_count"`
		}
		_, _ = b.c.do(ctx, http.MethodGet, "/channels/"+c.ID+"/stats", admin, nil, &stats)
		out = append(out, chat.AdminChannel{
			ID: c.ID, Type: channelType(c.Type), DisplayName: c.DisplayName, Purpose: c.Purpose,
			Members: stats.MemberCount, Messages: c.TotalMsgCount, LastPostAt: c.LastPostAt,
			Default: c.Name == "town-square",
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].DisplayName < out[j].DisplayName })
	return out, nil
}

// ArchiveChannel implements chat.Backend.
func (b *Backend) ArchiveChannel(ctx context.Context, channelID string) error {
	if err := b.Ready(ctx); err != nil {
		return err
	}
	admin, _ := b.admin()
	_, err := b.c.do(ctx, http.MethodDelete, "/channels/"+url.PathEscape(channelID), admin, nil, nil)
	return mapErr(err)
}

// UpdatePost implements chat.Backend.
func (b *Backend) UpdatePost(ctx context.Context, id chat.Identity, postID, message string) error {
	if err := b.Ready(ctx); err != nil {
		return err
	}
	_, err := b.c.do(ctx, http.MethodPut, "/posts/"+url.PathEscape(postID)+"/patch", id.Token,
		map[string]string{"message": message}, nil)
	return mapErr(err)
}

// UploadFile implements chat.Backend. The body is streamed to Mattermost.
func (b *Backend) UploadFile(ctx context.Context, id chat.Identity, channelID, name string, body io.Reader) (chat.File, error) {
	if err := b.Ready(ctx); err != nil {
		return chat.File{}, err
	}
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		err := mw.WriteField("channel_id", channelID)
		if err == nil {
			var part io.Writer
			part, err = mw.CreateFormFile("files", name)
			if err == nil {
				_, err = io.Copy(part, body)
			}
		}
		if err == nil {
			err = mw.Close()
		}
		pw.CloseWithError(err)
	}()
	req, err := b.c.newRequest(ctx, http.MethodPost, "/files", id.Token, pr)
	if err != nil {
		return chat.File{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := b.c.stream.Do(req)
	if err != nil {
		return chat.File{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return chat.File{}, mapErr(decodeError(resp))
	}
	var out struct {
		FileInfos []mmFileInfo `json:"file_infos"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return chat.File{}, err
	}
	if len(out.FileInfos) != 1 {
		return chat.File{}, errors.New("unexpected upload response")
	}
	return toFile(out.FileInfos[0]), nil
}

// OpenFile implements chat.Backend.
func (b *Backend) OpenFile(ctx context.Context, id chat.Identity, fileID string, thumbnail bool) (*chat.FileContent, error) {
	if err := b.Ready(ctx); err != nil {
		return nil, err
	}
	var info mmFileInfo
	if _, err := b.c.do(ctx, http.MethodGet, "/files/"+url.PathEscape(fileID)+"/info", id.Token, nil, &info); err != nil {
		return nil, mapErr(err)
	}
	path := "/files/" + url.PathEscape(fileID)
	if thumbnail {
		if !info.HasPreviewImage {
			return nil, fmt.Errorf("%w: no thumbnail", chat.ErrNotFound)
		}
		path += "/thumbnail"
	}
	req, err := b.c.newRequest(ctx, http.MethodGet, path, id.Token, nil)
	if err != nil {
		return nil, err
	}
	resp, err := b.c.stream.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		return nil, mapErr(decodeError(resp))
	}
	fc := &chat.FileContent{Body: resp.Body, ContentType: resp.Header.Get("Content-Type"), Name: info.Name, Size: resp.ContentLength}
	if !thumbnail {
		fc.ContentType = info.MimeType
	}
	return fc, nil
}
