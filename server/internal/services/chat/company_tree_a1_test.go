package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

var a1TestTinaCompany = companyTestSubY

func newA1BoundaryService(t *testing.T, cfg Config) *Service {
	t.Helper()
	if cfg.MattermostTeamID == "" {
		cfg.MattermostTeamID = "team-hq"
	}
	svc := &Service{config: cfg}
	svc.boundary = orgboundary.NewStatic(
		map[string]string{
			"alice": orgboundary.HQCompanyID, "bob": orgboundary.HQCompanyID, "vic": orgboundary.HQCompanyID,
			"tina": a1TestTinaCompany, "sam": companyTestSubX,
		},
		[]orgboundary.Company{
			{ID: companyTestSubX, Code: "subx", Name: "子公司X", Kind: "branch"},
			{ID: companyTestSubY, Code: "suby", Name: "子公司Y", Kind: "subsidiary", MMTeamID: "team-y"},
		},
		func(v orgboundary.Viewer) bool { return normalizeUsername(v.Username) == "vic" })
	return svc
}

func TestCompanyTreeA1FanoutSkipsOtherCompanyPublicChannelMembers(t *testing.T) {
	received := make(chan map[string]any, 2)
	activity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		received <- body
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))
	defer activity.Close()
	channels := map[string]map[string]any{
		"hq-square":     {"id": "hq-square", "team_id": "team-hq", "type": "O"},
		"dm-alice-tina": {"id": "dm-alice-tina", "team_id": "", "type": "D"},
	}
	mattermost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/members"):
			writeJSON(w, http.StatusOK, []map[string]any{{"user_id": "mm-alice"}, {"user_id": "mm-bob"}, {"user_id": "mm-tina"}, {"user_id": "mm-sam"}})
		case r.URL.Path == "/users/ids":
			writeJSON(w, http.StatusOK, []map[string]any{
				{"id": "mm-alice", "username": "alice"}, {"id": "mm-bob", "username": "bob"},
				{"id": "mm-tina", "username": "tina"}, {"id": "mm-sam", "username": "sam"},
			})
		case strings.HasPrefix(r.URL.Path, "/channels/"):
			channel, ok := channels[strings.TrimPrefix(r.URL.Path, "/channels/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			writeJSON(w, http.StatusOK, channel)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mattermost.Close()
	svc := newA1BoundaryService(t, Config{EventsURL: activity.URL, InternalEventToken: "event-token"})
	client := mattermostUserClient{apiBase: mattermost.URL, token: "user-token", client: mattermost.Client()}
	recipientsOf := func(channelID string) []string {
		t.Helper()
		svc.fanoutMattermostChatMessage(client, channelID, "alice", "hello", false, "post-"+channelID, 1780000000123, "")
		<-received
		select {
		case body := <-received:
			out := []string{}
			for _, r := range body["recipients"].([]any) {
				out = append(out, r.(string))
			}
			return out
		case <-time.After(time.Second):
			return nil
		}
	}
	if got := strings.Join(recipientsOf("hq-square"), ","); got != "bob" {
		t.Fatalf("本部全员群 recipients = %q, want bob(tina/sam 是别家公司)", got)
	}

	if got := strings.Join(recipientsOf("dm-alice-tina"), ","); !strings.Contains(got, "tina") {
		t.Fatalf("私聊 recipients = %q, want 含 tina", got)
	}

	event := func(channelType, teamID string) mattermostWebSocketEvent {
		post, _ := json.Marshal(map[string]any{"id": "p1", "channel_id": "c1", "user_id": "mm-alice", "message": "hi"})
		return mattermostWebSocketEvent{Event: "posted", Data: map[string]any{
			"post": string(post), "channel_type": channelType, "team_id": teamID, "sender_name": "@alice",
		}}
	}
	if _, ok := svc.chatPushFrameFromEvent(context.Background(), event("O", "team-hq"), "tina", "mm-tina"); ok {
		t.Fatal("tina 不应收到本部全员群的推送帧")
	}
	if _, ok := svc.chatPushFrameFromEvent(context.Background(), event("O", "team-y"), "tina", "mm-tina"); !ok {
		t.Fatal("tina 应收到本公司全员群的推送帧")
	}
	if _, ok := svc.chatPushFrameFromEvent(context.Background(), event("O", "team-hq"), "bob", "mm-bob"); !ok {
		t.Fatal("bob(本部)应收到本部全员群的推送帧")
	}
	if _, ok := svc.chatPushFrameFromEvent(context.Background(), event("D", ""), "tina", "mm-tina"); !ok {
		t.Fatal("私聊推送帧不受公司闸影响")
	}
}

func TestCompanyTreeA1ChannelCreateUsesCompanyTeam(t *testing.T) {
	svc := newA1BoundaryService(t, Config{})
	ctx := context.Background()
	cases := []struct {
		user, company, want string
		wantErr             error
	}{
		{user: "alice", want: "team-hq"},
		{user: "tina", want: "team-y"},
		{user: "sam", wantErr: errors.New("no team")},
		{user: "tina", company: orgboundary.HQCompanyID, wantErr: errCrossCompany},
		{user: "vic", company: "suby", want: "team-y"},
		{user: "vic", company: companyTestSubX, wantErr: errors.New("no team")},
	}
	for _, c := range cases {
		team, err := svc.channelCreateTeam(ctx, requestauth.Identity{Username: c.user}, c.company)
		if c.wantErr != nil {
			if err == nil || (errors.Is(c.wantErr, errCrossCompany) && !errors.Is(err, errCrossCompany)) {
				t.Fatalf("%s company=%q team=%q err=%v, want error %v", c.user, c.company, team, err, c.wantErr)
			}
			continue
		}
		if err != nil || team != c.want {
			t.Fatalf("%s company=%q team=%q err=%v, want %q", c.user, c.company, team, err, c.want)
		}
	}
}

func TestCompanyTreeA1LegacyGroupUpgradeUsesActorTeam(t *testing.T) {
	var gotTeam string
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/convert_to_channel") {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotTeam, _ = body["team_id"].(string)
			writeJSON(w, http.StatusOK, map[string]any{"id": "legacy-g", "type": "P"})
			return
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/channels/legacy-g") {
			writeJSON(w, http.StatusOK, map[string]any{"id": "legacy-g", "type": "P"})
			return
		}
		http.NotFound(w, r)
	}))
	defer mm.Close()
	svc := newA1BoundaryService(t, Config{})
	client := mattermostUserClient{apiBase: mm.URL + "/api/v4", token: "unit-token", client: mm.Client()}
	if _, err := svc.upgradeLegacyMattermostGroup(context.Background(), client, mattermostChannel{ID: "legacy-g", Type: "G", DisplayName: "旧小群"}, "tina"); err != nil {
		t.Fatal(err)
	}
	if gotTeam != "team-y" {
		t.Fatalf("legacy upgrade team = %q, want team-y(tina 的公司)", gotTeam)
	}
}
