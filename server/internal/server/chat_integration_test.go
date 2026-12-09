package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/chat"
	"github.com/Jclaw-AI/jclaw/server/internal/secret"
)

// fakeChat is an in-memory chat.Backend for handler tests.
type fakeChat struct {
	mu       sync.Mutex
	accounts map[string]chat.Account // chat user id -> account
	active   map[string]bool
	ensures  int
	channels map[string]*chat.Channel
	members  map[string]map[string]bool // channel -> chat user ids
	posts    map[string][]chat.Post
	files    map[string]string
	subs     []chan chat.Event
	seq      int
}

func newFakeChat() *fakeChat {
	return &fakeChat{
		accounts: map[string]chat.Account{}, active: map[string]bool{},
		channels: map[string]*chat.Channel{}, members: map[string]map[string]bool{},
		posts: map[string][]chat.Post{}, files: map[string]string{},
	}
}

func (f *fakeChat) id(prefix string) string { f.seq++; return fmt.Sprintf("%s%d", prefix, f.seq) }

func (f *fakeChat) Ready(context.Context) error { return nil }

func (f *fakeChat) EnsureUser(_ context.Context, a chat.Account, cur *chat.Identity) (chat.Identity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensures++
	uid := ""
	if cur != nil {
		uid = cur.UserID
	} else {
		uid = f.id("u")
	}
	f.accounts[uid] = a
	f.active[uid] = a.Active
	return chat.Identity{UserID: uid, Token: "tok-" + uid}, nil
}

func (f *fakeChat) SetActive(_ context.Context, uid string, active bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.active[uid] = active
	return nil
}

func (f *fakeChat) member(cid, uid string) bool { return f.members[cid][uid] }

func (f *fakeChat) ListChannels(_ context.Context, id chat.Identity) ([]chat.Channel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []chat.Channel
	for cid, c := range f.channels {
		if f.member(cid, id.UserID) {
			cc := *c
			cc.Member = true
			if c.Type == chat.TypeDirect {
				for u := range f.members[cid] {
					if u != id.UserID {
						cc.Peers = []string{u}
					}
				}
			}
			out = append(out, cc)
		}
	}
	return out, nil
}

func (f *fakeChat) BrowseChannels(_ context.Context, id chat.Identity) ([]chat.Channel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []chat.Channel
	for cid, c := range f.channels {
		if c.Type == chat.TypePublic {
			cc := *c
			cc.Member = f.member(cid, id.UserID)
			out = append(out, cc)
		}
	}
	return out, nil
}

func (f *fakeChat) CreateChannel(_ context.Context, id chat.Identity, name, purpose string, private bool) (chat.Channel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := chat.TypePublic
	if private {
		t = chat.TypePrivate
	}
	c := &chat.Channel{ID: f.id("c"), Type: t, Name: "c-x", DisplayName: name, Purpose: purpose, Member: true}
	f.channels[c.ID] = c
	f.members[c.ID] = map[string]bool{id.UserID: true}
	return *c, nil
}

func (f *fakeChat) JoinChannel(_ context.Context, id chat.Identity, cid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.channels[cid]
	if !ok || c.Type != chat.TypePublic {
		return chat.ErrNotFound
	}
	f.members[cid][id.UserID] = true
	return nil
}

func (f *fakeChat) LeaveChannel(_ context.Context, id chat.Identity, cid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.members[cid], id.UserID)
	return nil
}

func (f *fakeChat) OpenDirect(_ context.Context, id chat.Identity, peer string) (chat.Channel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for cid, c := range f.channels {
		if c.Type == chat.TypeDirect && f.member(cid, id.UserID) && f.member(cid, peer) {
			return *c, nil
		}
	}
	c := &chat.Channel{ID: f.id("d"), Type: chat.TypeDirect, Member: true, Peers: []string{peer}}
	f.channels[c.ID] = c
	f.members[c.ID] = map[string]bool{id.UserID: true, peer: true}
	return *c, nil
}

func (f *fakeChat) MarkRead(context.Context, chat.Identity, string) error { return nil }

func (f *fakeChat) Channel(_ context.Context, id chat.Identity, cid string) (chat.Channel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.channels[cid]
	if !ok {
		return chat.Channel{}, chat.ErrNotFound
	}
	cc := *c
	cc.Member = f.member(cid, id.UserID)
	if c.Type == chat.TypeDirect {
		cc.Peers = nil
		for u := range f.members[cid] {
			if u != id.UserID {
				cc.Peers = append(cc.Peers, u)
			}
		}
	}
	return cc, nil
}

func (f *fakeChat) AllChannels(context.Context) ([]chat.AdminChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []chat.AdminChannel
	for id, c := range f.channels {
		if c.Type == chat.TypePublic || c.Type == chat.TypePrivate {
			out = append(out, chat.AdminChannel{ID: id, Type: c.Type, DisplayName: c.DisplayName, Members: int64(len(f.members[id])), Messages: int64(len(f.posts[id]))})
		}
	}
	return out, nil
}

func (f *fakeChat) ArchiveChannel(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.channels[id]; !ok {
		return chat.ErrNotFound
	}
	delete(f.channels, id)
	return nil
}

func (f *fakeChat) AddMember(_ context.Context, cid, uid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.channels[cid]; !ok {
		return chat.ErrNotFound
	}
	f.members[cid][uid] = true
	return nil
}

func (f *fakeChat) UpdatePost(_ context.Context, id chat.Identity, pid, msg string) error {
	f.mu.Lock()
	var updated *chat.Post
	for cid, ps := range f.posts {
		for i := range ps {
			if ps[i].ID == pid {
				if ps[i].UserID != id.UserID {
					f.mu.Unlock()
					return chat.ErrForbidden
				}
				f.posts[cid][i].Message = msg
				f.posts[cid][i].EditAt = time.Now().UnixMilli()
				p := f.posts[cid][i]
				updated = &p
			}
		}
	}
	subs := append([]chan chat.Event(nil), f.subs...)
	f.mu.Unlock()
	if updated == nil {
		return chat.ErrNotFound
	}
	for _, s := range subs {
		select {
		case s <- chat.Event{Type: chat.EventPostUpdated, ChannelID: updated.ChannelID, Post: updated}:
		default:
		}
	}
	return nil
}

func (f *fakeChat) Posts(_ context.Context, id chat.Identity, cid, _ string, _ int) ([]chat.Post, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.member(cid, id.UserID) {
		return nil, chat.ErrForbidden
	}
	return f.posts[cid], nil
}

func (f *fakeChat) CreatePost(_ context.Context, id chat.Identity, cid, msg string, fileIDs []string) (chat.Post, error) {
	f.mu.Lock()
	if !f.member(cid, id.UserID) {
		f.mu.Unlock()
		return chat.Post{}, chat.ErrForbidden
	}
	p := chat.Post{ID: f.id("p"), ChannelID: cid, UserID: id.UserID, Message: msg, CreateAt: time.Now().UnixMilli()}
	for _, fid := range fileIDs {
		p.Files = append(p.Files, chat.File{ID: fid, Name: "x"})
	}
	f.posts[cid] = append(f.posts[cid], p)
	subs := append([]chan chat.Event(nil), f.subs...)
	f.mu.Unlock()
	for _, s := range subs {
		pp := p
		select {
		case s <- chat.Event{Type: chat.EventPostCreated, ChannelID: cid, Post: &pp}:
		default:
		}
	}
	return p, nil
}

func (f *fakeChat) UploadFile(_ context.Context, _ chat.Identity, _ string, name string, body io.Reader) (chat.File, error) {
	b, err := io.ReadAll(body)
	if err != nil {
		return chat.File{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.id("f")
	f.files[id] = name + "\x00" + string(b)
	return chat.File{ID: id, Name: name, Size: int64(len(b))}, nil
}

func (f *fakeChat) OpenFile(_ context.Context, _ chat.Identity, fid string, _ bool) (*chat.FileContent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.files[fid]
	if !ok {
		return nil, chat.ErrNotFound
	}
	name, body, _ := strings.Cut(v, "\x00")
	ct := "text/html"
	if strings.HasSuffix(name, ".png") {
		ct = "image/png"
	}
	return &chat.FileContent{Body: io.NopCloser(strings.NewReader(body)), ContentType: ct, Name: name, Size: int64(len(body))}, nil
}

func (f *fakeChat) Subscribe(ctx context.Context, _ chat.Identity) (<-chan chat.Event, error) {
	ch := make(chan chat.Event, 8)
	f.mu.Lock()
	f.subs = append(f.subs, ch)
	f.mu.Unlock()
	return ch, nil
}

func newChatServer(t *testing.T) (string, *fakeChat, *client, *client) {
	t.Helper()
	return newChatServerWith(t, nil)
}

func newChatServerWith(t *testing.T, extra func(*Server)) (string, *fakeChat, *client, *client) {
	t.Helper()
	fc := newFakeChat()
	box, _ := secret.New("test-secret-key-0123456789")
	ts := newTestServerWith(t, "", func(s *Server) {
		s.Chat, s.Box = fc, box
		if extra != nil {
			extra(s)
		}
	})
	admin := newClient(t, ts)
	if code, body := admin.do("POST", "/api/setup", map[string]any{
		"username": "taro", "display_name": "山田 太郎", "password": "a-long-enough-password",
	}); code != 201 {
		t.Fatalf("setup: %d %v", code, body)
	}
	if code, body := admin.do("POST", "/api/admin/users", map[string]any{
		"username": "hanako", "display_name": "佐藤 花子", "password": "another-long-password",
	}); code != 201 {
		t.Fatalf("create user: %d %v", code, body)
	}
	member := newClient(t, ts)
	if code, _ := member.do("POST", "/api/auth/login", map[string]any{"username": "hanako", "password": "another-long-password"}); code != 200 {
		t.Fatal("member login failed")
	}
	return ts.URL, fc, admin, member
}

func TestChatChannelsAndPosts(t *testing.T) {
	_, fc, admin, member := newChatServer(t)

	code, body := admin.do("POST", "/api/chat/channels", map[string]any{"display_name": "開発", "purpose": "dev"})
	if code != 201 {
		t.Fatalf("create channel: %d %v", code, body)
	}
	cid := body["channel"].(map[string]any)["id"].(string)

	if code, body := admin.do("POST", "/api/chat/channels", map[string]any{"display_name": "  "}); code != 400 || errCode(body) != "invalid_channel_name" {
		t.Fatalf("blank channel: %d %v", code, body)
	}

	// The member cannot read until they join.
	if code, _ := member.do("GET", "/api/chat/channels/"+cid+"/posts", nil); code != 403 {
		t.Fatalf("posts before join: %d", code)
	}
	code, body = member.do("GET", "/api/chat/channels/browse", nil)
	if code != 200 || len(body["channels"].([]any)) != 1 {
		t.Fatalf("browse: %d %v", code, body)
	}
	if code, _ := member.do("POST", "/api/chat/channels/"+cid+"/join", nil); code != 204 {
		t.Fatalf("join: %d", code)
	}

	code, body = member.do("POST", "/api/chat/channels/"+cid+"/posts", map[string]any{"message": "こんにちは\n"})
	if code != 201 {
		t.Fatalf("post: %d %v", code, body)
	}
	post := body["post"].(map[string]any)
	if post["message"] != "こんにちは" || post["user"].(map[string]any)["username"] != "hanako" {
		t.Fatalf("post body: %v", post)
	}
	if _, leaked := post["user_id"]; leaked {
		t.Fatal("chat user id must not be exposed")
	}
	if code, body := member.do("POST", "/api/chat/channels/"+cid+"/posts", map[string]any{"message": " "}); code != 400 || errCode(body) != "empty_message" {
		t.Fatalf("empty post: %d %v", code, body)
	}
	if code, _ := member.do("POST", "/api/chat/channels/"+cid+"/posts", map[string]any{"message": strings.Repeat("あ", MaxMessageRunes+1)}); code != 400 {
		t.Fatalf("long post: %d", code)
	}

	code, body = admin.do("GET", "/api/chat/channels/"+cid+"/posts", nil)
	if code != 200 || len(body["posts"].([]any)) != 1 {
		t.Fatalf("list posts: %d %v", code, body)
	}

	// Identities are provisioned once and reused.
	fc.mu.Lock()
	ensures := fc.ensures
	fc.mu.Unlock()
	if ensures != 2 {
		t.Fatalf("EnsureUser called %d times, want 2", ensures)
	}
}

func TestChatDirectMessages(t *testing.T) {
	_, _, admin, member := newChatServer(t)
	_, body := admin.do("GET", "/api/chat/users", nil)
	var hanako string
	for _, u := range body["users"].([]any) {
		if u.(map[string]any)["username"] == "hanako" {
			hanako = u.(map[string]any)["id"].(string)
		}
	}
	code, body := admin.do("POST", "/api/chat/direct", map[string]any{"user_id": hanako})
	if code != 200 || body["channel"].(map[string]any)["peer"].(map[string]any)["username"] != "hanako" {
		t.Fatalf("direct: %d %v", code, body)
	}
	if code, _ := admin.do("POST", "/api/chat/direct", map[string]any{"user_id": "00000000-0000-0000-0000-000000000000"}); code != 404 {
		t.Fatalf("direct unknown: %d", code)
	}
	code, body = member.do("GET", "/api/chat/channels", nil)
	chans := body["channels"].([]any)
	if code != 200 || len(chans) != 1 || chans[0].(map[string]any)["peer"].(map[string]any)["username"] != "taro" {
		t.Fatalf("member channels: %d %v", code, body)
	}
}

func TestChatStatusSync(t *testing.T) {
	_, fc, admin, member := newChatServer(t)
	member.do("GET", "/api/chat/channels", nil) // provision
	_, body := admin.do("GET", "/api/admin/users", nil)
	var id string
	for _, u := range body["users"].([]any) {
		if u.(map[string]any)["username"] == "hanako" {
			id = u.(map[string]any)["id"].(string)
		}
	}
	if code, _ := admin.do("PATCH", "/api/admin/users/"+id, map[string]any{"status": "disabled", "display_name": "花子"}); code != 200 {
		t.Fatalf("disable: %d", code)
	}
	fc.mu.Lock()
	defer fc.mu.Unlock()
	for uid, a := range fc.accounts {
		if a.Username == "hanako" && (fc.active[uid] || a.DisplayName != "花子") {
			t.Fatalf("chat account not synced: active=%v name=%q", fc.active[uid], a.DisplayName)
		}
	}
}

func TestChatFiles(t *testing.T) {
	base, _, admin, _ := newChatServer(t)
	_, body := admin.do("POST", "/api/chat/channels", map[string]any{"display_name": "files"})
	cid := body["channel"].(map[string]any)["id"].(string)

	upload := func(name, content string) (int, map[string]any) {
		pr, pw := io.Pipe()
		mw := multipart.NewWriter(pw)
		go func() {
			w, _ := mw.CreateFormFile("file", name)
			_, _ = io.WriteString(w, content)
			_ = mw.Close()
			_ = pw.Close()
		}()
		req, _ := http.NewRequest("POST", base+"/api/chat/channels/"+cid+"/files", pr)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set(CSRFHeader, "1")
		resp, err := admin.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out := map[string]any{}
		_ = jsonDecode(resp.Body, &out)
		return resp.StatusCode, out
	}

	code, body := upload("evil.html", "<script>alert(1)</script>")
	if code != 201 {
		t.Fatalf("upload: %d %v", code, body)
	}
	fid := body["file"].(map[string]any)["id"].(string)
	resp, err := admin.http.Get(base + "/api/chat/files/" + fid)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Header.Get("Content-Type") != "application/octet-stream" ||
		!strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") ||
		!strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("unsafe file headers: %v", resp.Header)
	}

	_, body = upload("a.png", "png")
	resp, _ = admin.http.Get(base + "/api/chat/files/" + body["file"].(map[string]any)["id"].(string))
	resp.Body.Close()
	if resp.Header.Get("Content-Type") != "image/png" || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "inline") {
		t.Fatalf("image headers: %v", resp.Header)
	}
}

func TestChatEvents(t *testing.T) {
	base, _, admin, _ := newChatServer(t)
	_, body := admin.do("POST", "/api/chat/channels", map[string]any{"display_name": "live"})
	cid := body["channel"].(map[string]any)["id"].(string)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", base+"/api/chat/events", nil)
	resp, err := admin.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("content type %q", resp.Header.Get("Content-Type"))
	}
	go admin.do("POST", "/api/chat/channels/"+cid+"/posts", map[string]any{"message": "live!"})
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, `"live!"`) && strings.Contains(line, `"username":"taro"`) {
			return
		}
	}
	t.Fatalf("no event received: %v", sc.Err())
}

func TestChatDisabled(t *testing.T) {
	ts := newTestServer(t, "")
	c := newClient(t, ts)
	c.do("POST", "/api/setup", map[string]any{"username": "taro", "password": "a-long-enough-password"})
	if code, body := c.do("GET", "/api/chat/channels", nil); code != 503 || errCode(body) != "chat_disabled" {
		t.Fatalf("chat disabled: %d %v", code, body)
	}
}

func jsonDecode(r io.Reader, v any) error { return json.NewDecoder(r).Decode(v) }

func TestAdminChannels(t *testing.T) {
	_, _, admin, member := newChatServer(t)
	_, body := member.do("POST", "/api/chat/channels", map[string]any{"display_name": "secret", "private": true})
	cid := body["channel"].(map[string]any)["id"].(string)

	if code, _ := member.do("GET", "/api/admin/channels", nil); code != 403 {
		t.Fatalf("member lists all channels: %d", code)
	}
	code, body := admin.do("GET", "/api/admin/channels", nil)
	list, _ := body["channels"].([]any)
	if code != 200 || len(list) != 1 || list[0].(map[string]any)["type"] != chat.TypePrivate {
		t.Fatalf("admin channels: %d %v", code, body)
	}
	if code, _ := admin.do("POST", "/api/admin/channels/"+cid+"/archive", nil); code != 204 {
		t.Fatalf("archive: %d", code)
	}
	if _, body := admin.do("GET", "/api/admin/channels", nil); len(body["channels"].([]any)) != 0 {
		t.Fatalf("archived channel still listed: %v", body)
	}
}
