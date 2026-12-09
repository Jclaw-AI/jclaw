package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

type scopedContactDirectoryStub struct {
	visible []ContactRecord
}

func (d scopedContactDirectoryStub) List(context.Context) ([]ContactRecord, error) {
	return d.visible, nil
}

func (d scopedContactDirectoryStub) Get(_ context.Context, username string) (ContactRecord, bool, error) {
	for _, contact := range d.visible {
		if contact.Username == normalizeUsername(username) {
			return contact, true, nil
		}
	}
	return ContactRecord{}, false, nil
}

func (d scopedContactDirectoryStub) ListVisibleTo(context.Context, string) ([]ContactRecord, error) {
	return d.visible, nil
}

func (d scopedContactDirectoryStub) GetVisibleTo(ctx context.Context, _ string, username string) (ContactRecord, bool, error) {
	return d.Get(ctx, username)
}

func TestResolveChannelPeerRecordsHidesUnknownAndKeepsInactiveHistory(t *testing.T) {
	summary := ChannelSummary{
		Channels: []ChannelRecord{
			{ID: "active", Name: "mm-self__mm-active", Type: "D", Unread: 2, MentionCount: 1},
			{ID: "inactive", Name: "mm-self__mm-inactive", Type: "D", Unread: 3},
			{ID: "unknown", Name: "mm-self__opaque-placeholder", Type: "D", Unread: 9, MentionCount: 4},
			{ID: "assistant", Name: "mm-self__mm-jclaw", Type: "D", Unread: 1},
			{ID: "group", Name: "project", DisplayName: "Project", Type: "P", Unread: 4},
		},
		Count:         5,
		TotalUnread:   19,
		TotalMentions: 5,
	}
	contacts := []ContactRecord{
		{Username: "alice", DisplayName: "Alice", MattermostUserID: "mm-active", Active: true},
		{Username: "former", DisplayName: "Former Employee", MattermostUserID: "mm-inactive", Active: false},
	}

	got := resolveChannelPeerRecords(summary, contacts, "self", "mm-self", "mm-jclaw")
	if got.Count != 4 || len(got.Channels) != 4 {
		t.Fatalf("visible channel count = %d/%d, want 4: %#v", got.Count, len(got.Channels), got.Channels)
	}
	if got.TotalUnread != 7 || got.TotalMentions != 1 {
		t.Fatalf("visible totals = unread %d mentions %d, want 7/1", got.TotalUnread, got.TotalMentions)
	}
	if got.Channels[0].Name != "alice" || got.Channels[0].Peer == nil || got.Channels[0].Peer.Status != "active" {
		t.Fatalf("active peer was not resolved and sanitized: %#v", got.Channels[0])
	}
	if got.Channels[1].Name != "former" || got.Channels[1].Peer == nil || got.Channels[1].Peer.Status != "inactive" || got.Channels[1].Peer.Active {
		t.Fatalf("inactive peer history was not retained: %#v", got.Channels[1])
	}
	if got.Channels[1].Unread != 0 || got.Channels[1].MentionCount != 0 {
		t.Fatalf("inactive peer unread state was not cleared: %#v", got.Channels[1])
	}
	if got.Channels[2].Name != "jclaw-assistant" || got.Channels[2].Peer == nil || got.Channels[2].Peer.Status != "service" {
		t.Fatalf("assistant peer was not resolved: %#v", got.Channels[2])
	}
	for _, channel := range got.Channels {
		if channel.ID == "unknown" || channel.Name == "mm-self__opaque-placeholder" {
			t.Fatalf("unknown direct channel leaked into response: %#v", channel)
		}
	}
}

func TestResolveChannelPeerRecordsSupportsLocalUsernameMembers(t *testing.T) {
	summary := ChannelSummary{Channels: []ChannelRecord{{
		ID:      "direct:alice:bob",
		Name:    "direct:alice:bob",
		Type:    "direct",
		Members: []string{"alice", "bob"},
	}}}
	contacts := []ContactRecord{{Username: "bob", DisplayName: "Bob", Active: true}}

	got := resolveChannelPeerRecords(summary, contacts, "alice", "", "")
	if got.Count != 1 || got.Channels[0].Name != "bob" || got.Channels[0].Peer == nil {
		t.Fatalf("local direct peer = %#v", got)
	}
}

func TestMattermostChannelAccessRejectsMixedVisibilityGroup(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/channels/group-1/members":
			writeJSON(w, http.StatusOK, []mattermostChannelMemberRecord{{UserID: "mm-alice"}, {UserID: "mm-hidden-test"}})
		case r.Method == http.MethodPost && r.URL.Path == "/users/ids":
			writeJSON(w, http.StatusOK, []mattermostUserProfile{
				{ID: "mm-alice", Username: "alice"},
				{ID: "mm-hidden-test", Username: "hidden-test"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	svc := &Service{
		people: scopedContactDirectoryStub{visible: []ContactRecord{{Username: "alice", MattermostUserID: "mm-alice", Active: true}}},
	}
	client := mattermostUserClient{apiBase: server.URL, token: "token", client: server.Client()}
	err := svc.ensureMattermostChannelAccessible(context.Background(), client, mattermostChannel{ID: "group-1", Type: "P"}, "alice", "mm-alice")
	if err != errChannelScopeUnavailable {
		t.Fatalf("error = %v, want %v", err, errChannelScopeUnavailable)
	}
}

func TestFilterMattermostChannelSummaryKeepsInactiveEmployeeHistoryAndDropsMixedScope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/channels/employee-history":
			writeJSON(w, http.StatusOK, mattermostChannel{ID: "employee-history", Type: "P"})
		case r.Method == http.MethodGet && r.URL.Path == "/channels/mixed-scope":
			writeJSON(w, http.StatusOK, mattermostChannel{ID: "mixed-scope", Type: "P"})
		case r.Method == http.MethodGet && r.URL.Path == "/channels/employee-history/members":
			writeJSON(w, http.StatusOK, []mattermostChannelMemberRecord{{UserID: "mm-alice"}, {UserID: "mm-former"}})
		case r.Method == http.MethodGet && r.URL.Path == "/channels/mixed-scope/members":
			writeJSON(w, http.StatusOK, []mattermostChannelMemberRecord{{UserID: "mm-alice"}, {UserID: "mm-test"}})
		case r.Method == http.MethodPost && r.URL.Path == "/users/ids":
			var ids []string
			_ = json.NewDecoder(r.Body).Decode(&ids)
			profiles := make([]mattermostUserProfile, 0, len(ids))
			for _, id := range ids {
				switch id {
				case "mm-alice":
					profiles = append(profiles, mattermostUserProfile{ID: id, Username: "alice"})
				case "mm-former":
					profiles = append(profiles, mattermostUserProfile{ID: id, Username: "former"})
				case "mm-test":
					profiles = append(profiles, mattermostUserProfile{ID: id, Username: "hidden-test"})
				}
			}
			writeJSON(w, http.StatusOK, profiles)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	svc := &Service{people: scopedContactDirectoryStub{visible: []ContactRecord{
		{Username: "alice", MattermostUserID: "mm-alice", Active: true},
		{Username: "former", MattermostUserID: "mm-former", Active: false},
	}}}
	client := mattermostUserClient{apiBase: server.URL, token: "token", client: server.Client()}
	got := svc.filterMattermostChannelSummary(context.Background(), client, ChannelSummary{
		Channels: []ChannelRecord{
			{ID: "employee-history", Type: "P", Unread: 2, MentionCount: 1},
			{ID: "mixed-scope", Type: "P", Unread: 9, MentionCount: 4},
		},
		Count: 2, TotalUnread: 11, TotalMentions: 5,
	}, "alice", "mm-alice", newChannelAccessMemo())
	if len(got.Channels) != 1 || got.Channels[0].ID != "employee-history" {
		t.Fatalf("filtered channels = %#v", got.Channels)
	}
	if got.Count != 1 || got.TotalUnread != 2 || got.TotalMentions != 1 {
		t.Fatalf("filtered totals = count %d unread %d mentions %d", got.Count, got.TotalUnread, got.TotalMentions)
	}
}
