package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestExistingDirectChannelUsesGetOnlyAndMatchesExactPair(t *testing.T) {
	methods := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method+" "+r.URL.Path)
		if r.Method != http.MethodGet {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/users/me/teams/team-1/channels":
			_ = json.NewEncoder(w).Encode([]mattermostChannel{
				{ID: "dm-wrong", Name: "boss__other", Type: "D"},
				{ID: "dm-right", Name: "peer__boss", Type: "D", LastPostAt: 1234, TotalMsgCount: 12},
			})
		case "/users/me/teams/team-1/channels/members":
			_ = json.NewEncoder(w).Encode([]mattermostChannelMember{{ChannelID: "dm-right", MsgCount: 9, MentionCount: 2}})
		default:
			http.Error(w, "unexpected request", http.StatusBadRequest)
		}
	}))
	defer server.Close()

	client := mattermostUserClient{apiBase: server.URL, token: "token", client: server.Client()}
	channel, err := client.existingDirectChannel(context.Background(), "team-1", "boss", "peer")
	if err != nil || channel.ID != "dm-right" || channel.LastPostAt != 1234 || channel.Unread != 3 || channel.MentionCount != 2 {
		t.Fatalf("channel=%#v err=%v", channel, err)
	}
	if len(methods) != 2 || methods[0] != "GET /users/me/teams/team-1/channels" ||
		methods[1] != "GET /users/me/teams/team-1/channels/members" {
		t.Fatalf("read path issued a mutation: %v", methods)
	}
}

func TestExistingDirectChannelNeverCreatesMissingDM(t *testing.T) {
	method := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		_ = json.NewEncoder(w).Encode([]mattermostChannel{{ID: "unrelated", Name: "boss__other", Type: "D"}})
	}))
	defer server.Close()

	client := mattermostUserClient{apiBase: server.URL, token: "token", client: server.Client()}
	if _, err := client.existingDirectChannel(context.Background(), "team-1", "boss", "peer"); err == nil {
		t.Fatal("missing DM must fail instead of creating a channel")
	}
	if method != http.MethodGet {
		t.Fatalf("missing DM path issued method %q", method)
	}
}
