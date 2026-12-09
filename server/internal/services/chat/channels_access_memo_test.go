package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type countingScopeDirectory struct {
	scopedContactDirectoryStub
	mu    sync.Mutex
	calls map[string]int
}

func (d *countingScopeDirectory) SharesScope(_ context.Context, _ string, target string) (bool, error) {
	d.mu.Lock()
	d.calls[target]++
	d.mu.Unlock()
	return target != "hidden", nil
}

func TestFilterMattermostChannelSummaryReusesMembersAndScopeWithinRequest(t *testing.T) {
	var channelGets, memberGets atomic.Int32
	members := map[string][]string{
		"g1": {"mm-alice", "mm-bob", "mm-carol"},
		"g2": {"mm-alice", "mm-bob", "mm-carol"},
		"g3": {"mm-alice", "mm-bob", "mm-hidden"},
		"g4": {"mm-alice", "mm-carol"},
	}
	names := map[string]string{"mm-alice": "alice", "mm-bob": "bob", "mm-carol": "carol", "mm-hidden": "hidden"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/members"):
			memberGets.Add(1)
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/channels/"), "/members")
			records := []mattermostChannelMemberRecord{}
			for _, uid := range members[id] {
				records = append(records, mattermostChannelMemberRecord{UserID: uid})
			}
			writeJSON(w, http.StatusOK, records)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/channels/"):
			channelGets.Add(1)
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/users/ids":
			var ids []string
			_ = json.NewDecoder(r.Body).Decode(&ids)
			profiles := []mattermostUserProfile{}
			for _, id := range ids {
				profiles = append(profiles, mattermostUserProfile{ID: id, Username: names[id]})
			}
			writeJSON(w, http.StatusOK, profiles)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	dir := &countingScopeDirectory{calls: map[string]int{}}
	svc := &Service{people: dir}
	client := mattermostUserClient{apiBase: server.URL, token: "token", client: server.Client()}
	memo := newChannelAccessMemo()
	got := svc.filterMattermostChannelSummary(context.Background(), client, ChannelSummary{
		Channels: []ChannelRecord{
			{ID: "d1", Type: "D", Unread: 1},
			{ID: "g1", Type: "P", Unread: 2},
			{ID: "g2", Type: "G", Unread: 3},
			{ID: "g3", Type: "P", Unread: 4, MentionCount: 1},
			{ID: "g4", Type: "O", TeamID: "team", Unread: 5},
		},
	}, "alice", "mm-alice", memo)

	ids := []string{}
	for _, channel := range got.Channels {
		ids = append(ids, channel.ID)
	}
	if strings.Join(ids, ",") != "d1,g1,g2,g4" {
		t.Fatalf("channels = %v, want d1,g1,g2,g4 (原顺序,g3 含不可见成员被剔除)", ids)
	}
	if got.Count != 4 || got.TotalUnread != 11 || got.TotalMentions != 0 {
		t.Fatalf("totals = count %d unread %d mentions %d", got.Count, got.TotalUnread, got.TotalMentions)
	}
	if n := channelGets.Load(); n != 0 {
		t.Fatalf("GET /channels/{id} = %d, want 0(类型和 team 列表里已有)", n)
	}
	if n := memberGets.Load(); n != 4 {
		t.Fatalf("member fetches = %d, want 4(每个非私聊频道一次)", n)
	}
	for user, n := range dir.calls {
		if n != 1 {
			t.Fatalf("SharesScope(%s) = %d 次, want 1(同一请求内复用)", user, n)
		}
	}
	if len(dir.calls) != 3 {
		t.Fatalf("SharesScope users = %v, want bob/carol/hidden", dir.calls)
	}

	if _, err := memo.channelMembers(context.Background(), client, "g1"); err != nil {
		t.Fatal(err)
	}
	if n := memberGets.Load(); n != 4 {
		t.Fatalf("member fetches after reuse = %d, want 4", n)
	}
}
