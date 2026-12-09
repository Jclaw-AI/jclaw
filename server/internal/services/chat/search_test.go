package chat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChatSearchUsesUserTokenFiltersAndPaginates(t *testing.T) {
	searchCalls := 0
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer user-token" {
			t.Fatalf("authorization = %q, want user token", r.Header.Get("Authorization"))
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-1":
			writeJSON(w, http.StatusOK, mattermostChannel{ID: "channel-1", Name: "budget-room", TeamID: "team-1"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/teams/team-1/posts/search":
			searchCalls++
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode search body: %v", err)
			}
			if body["terms"] == "has:files" {
				writeJSON(w, http.StatusOK, mattermostPostsResponse{Order: []string{}, Posts: map[string]mattermostPost{}})
				return
			}

			if body["terms"] != "预算 in:budget-room from:alice on:1970-01-01" || body["is_or_search"] != false || body["page"] != float64(0) || body["per_page"] != float64(100) || body["time_zone_offset"] != float64(32400) {
				t.Fatalf("search body = %#v", body)
			}
			writeJSON(w, http.StatusOK, mattermostPostsResponse{
				Order: []string{"post-1", "post-custom", "post-2", "post-deleted", "post-system"},
				Posts: map[string]mattermostPost{
					"post-1": {
						ID: "post-1", ChannelID: "channel-1", UserID: "user-alice",
						Message: "  预算需要确认  ", CreateAt: 1800,
					},
					"post-2": {
						ID: "post-2", ChannelID: "channel-2", UserID: "user-bob",
						Message: "其他预算", CreateAt: 1750,
					},
					"post-custom": {
						ID: "post-custom", ChannelID: "channel-1", UserID: "user-alice",
						Message: "自定义预算卡片", CreateAt: 1790, Type: "custom_jclaw_card",
					},
					"post-deleted": {
						ID: "post-deleted", ChannelID: "channel-1", UserID: "user-alice",
						Message: "已删除预算", CreateAt: 1720, DeleteAt: 1800,
					},
					"post-system": {
						ID: "post-system", ChannelID: "channel-1", UserID: "user-alice",
						Message: "系统预算", CreateAt: 1700, Type: "system_join_channel",
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/users/ids":
			writeJSON(w, http.StatusOK, []mattermostUserProfile{
				{ID: "user-alice", Username: "alice", DisplayName: "Alice"},
				{ID: "user-bob", Username: "bob", DisplayName: "Bob"},
			})
		default:
			t.Fatalf("unexpected Mattermost request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer mm.Close()

	svc, err := New(Config{
		ChatFile:         filepath.Join(t.TempDir(), "chat.json"),
		SessionSecret:    "test-secret",
		MattermostAPIURL: mm.URL,
		MattermostTeamID: "team-1",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	body := []byte(`{"query":"预算","channel_id":"channel-1","sender":"alice","from":1700,"to":1900,"limit":20}`)
	req := httptest.NewRequest(http.MethodPost, "/api/chat/search", bytes.NewReader(body))
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	addChatSession(t, req, "alice", "system_user")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("search status=%d body=%s", res.Code, res.Body.String())
	}
	var payload struct {
		Items      []chatSearchHit `json:"items"`
		NextCursor string          `json:"next_cursor"`
		HasMore    bool            `json:"has_more"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode search response: %v", err)
	}
	if len(payload.Items) != 2 || payload.Items[0].PostID != "post-1" || payload.Items[0].Message != "预算需要确认" || payload.Items[1].PostID != "post-custom" {
		t.Fatalf("search items = %#v", payload.Items)
	}
	if payload.Items[0].Username != "alice" || payload.Items[0].DisplayName != "Alice" {
		t.Fatalf("search identity = %#v", payload.Items[0])
	}
	if payload.HasMore || payload.NextCursor != "" {
		t.Fatalf("unexpected cursor: has_more=%v cursor=%q", payload.HasMore, payload.NextCursor)
	}
	if searchCalls != 1 {
		t.Fatalf("search calls = %d, want 1", searchCalls)
	}
}

func TestChatSearchFallsBackToVisibleChannelScanForCJK(t *testing.T) {
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer user-token" {
			t.Fatalf("authorization = %q, want user token", r.Header.Get("Authorization"))
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-1":
			writeJSON(w, http.StatusOK, mattermostChannel{ID: "channel-1", Name: "ali-room", TeamID: "team-1"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/teams/team-1/posts/search":
			writeJSON(w, http.StatusOK, mattermostPostsResponse{Order: []string{}, Posts: map[string]mattermostPost{}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-1/posts":
			writeJSON(w, http.StatusOK, mattermostPostsResponse{
				Order: []string{"post-ali"},
				Posts: map[string]mattermostPost{
					"post-ali": {ID: "post-ali", ChannelID: "channel-1", UserID: "user-alice", Message: "阿里好像有欠费了", CreateAt: 1786112345000},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/users/ids":
			writeJSON(w, http.StatusOK, []mattermostUserProfile{{ID: "user-alice", Username: "alice", DisplayName: "Alice"}})
		default:
			t.Fatalf("unexpected Mattermost request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer mm.Close()

	svc, err := New(Config{
		ChatFile: filepath.Join(t.TempDir(), "chat.json"), SessionSecret: "test-secret",
		MattermostAPIURL: mm.URL, MattermostTeamID: "team-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/chat/search", bytes.NewReader([]byte(`{"query":"阿里","channel_id":"channel-1","limit":20}`)))
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	addChatSession(t, req, "alice", "system_user")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)

	var payload struct {
		Items []chatSearchHit `json:"items"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Items) != 1 || payload.Items[0].PostID != "post-ali" || payload.Items[0].Message != "阿里好像有欠费了" {
		t.Fatalf("items = %#v body=%s", payload.Items, res.Body.String())
	}
}

func TestChatSearchFindsVoiceAttachmentByFilenameAndType(t *testing.T) {
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer user-token" {
			t.Fatalf("authorization = %q, want user token", r.Header.Get("Authorization"))
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-voice":
			writeJSON(w, http.StatusOK, mattermostChannel{ID: "channel-voice", Name: "voice-room", TeamID: "team-1"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-voice/posts":
			if r.URL.Query().Get("page") != "0" || r.URL.Query().Get("per_page") != "100" {
				t.Fatalf("query = %v", r.URL.Query())
			}
			writeJSON(w, http.StatusOK, mattermostPostsResponse{
				Order: []string{"voice-post"},
				Posts: map[string]mattermostPost{
					"voice-post": {
						ID: "voice-post", ChannelID: "channel-voice", UserID: "user-alice",
						Message: "\u200b", CreateAt: 1785383495417,
						Props: map[string]any{"jclaw_files": []any{map[string]any{
							"id": "fil_voice", "name": "voice-2s-1785383495417.m4a",
							"mime_type": "audio/mp4", "channel_id": "channel-voice",
						}}},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/users/ids":
			writeJSON(w, http.StatusOK, []mattermostUserProfile{{ID: "user-alice", Username: "alice", DisplayName: "Alice"}})
		default:
			t.Fatalf("unexpected Mattermost request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer mm.Close()

	svc, err := New(Config{
		ChatFile: filepath.Join(t.TempDir(), "chat.json"), SessionSecret: "test-secret",
		MattermostAPIURL: mm.URL, MattermostTeamID: "team-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	requestBody := []byte(`{"query":"voice","type":"audio","channel_id":"channel-voice","sender":"alice","limit":20}`)
	req := httptest.NewRequest(http.MethodPost, "/api/chat/search", bytes.NewReader(requestBody))
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	addChatSession(t, req, "alice", "system_user")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)

	var payload struct {
		Items []chatSearchHit `json:"items"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Items) != 1 || payload.Items[0].PostID != "voice-post" || payload.Items[0].MatchSource != "attachment" {
		t.Fatalf("items = %#v body=%s", payload.Items, res.Body.String())
	}
	if len(payload.Items[0].Attachments) != 1 || payload.Items[0].Attachments[0].Kind != "audio" {
		t.Fatalf("attachments = %#v", payload.Items[0].Attachments)
	}
}

func TestChatSearchCursorContinuesWithinMattermostPage(t *testing.T) {
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/teams/team-1/posts/search":
			writeJSON(w, http.StatusOK, mattermostPostsResponse{
				Order: []string{"post-1", "post-2"},
				Posts: map[string]mattermostPost{
					"post-1": {ID: "post-1", ChannelID: "channel-1", UserID: "user-1", Message: "预算一", CreateAt: 2},
					"post-2": {ID: "post-2", ChannelID: "channel-1", UserID: "user-1", Message: "预算二", CreateAt: 1},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/users/ids":
			writeJSON(w, http.StatusOK, []mattermostUserProfile{{ID: "user-1", Username: "alice"}})
		default:
			t.Fatalf("unexpected Mattermost request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer mm.Close()

	svc, err := New(Config{
		ChatFile: filepath.Join(t.TempDir(), "chat.json"), SessionSecret: "test-secret",
		MattermostAPIURL: mm.URL, MattermostTeamID: "team-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	search := func(cursor string) (chatSearchHit, string, bool) {
		requestBody, _ := json.Marshal(map[string]any{"query": "预算", "limit": 1, "cursor": cursor})
		req := httptest.NewRequest(http.MethodPost, "/api/chat/search", bytes.NewReader(requestBody))
		req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
		addChatSession(t, req, "alice", "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		var payload struct {
			Items      []chatSearchHit `json:"items"`
			NextCursor string          `json:"next_cursor"`
			HasMore    bool            `json:"has_more"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil || len(payload.Items) != 1 {
			t.Fatalf("search response status=%d body=%s err=%v", res.Code, res.Body.String(), err)
		}
		return payload.Items[0], payload.NextCursor, payload.HasMore
	}
	first, cursor, hasMore := search("")
	if first.PostID != "post-1" || !hasMore || cursor == "" {
		t.Fatalf("first page = %#v cursor=%q hasMore=%v", first, cursor, hasMore)
	}
	second, cursor, hasMore := search(cursor)
	if second.PostID != "post-2" || hasMore || cursor != "" {
		t.Fatalf("second page = %#v cursor=%q hasMore=%v", second, cursor, hasMore)
	}
}

func TestChatMessagesAroundReturnsOrderedContext(t *testing.T) {
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer user-token" {
			t.Fatalf("authorization = %q, want user token", r.Header.Get("Authorization"))
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/posts/post-target":
			writeJSON(w, http.StatusOK, mattermostPost{ID: "post-target", ChannelID: "channel-1", UserID: "user-1", Message: "target", CreateAt: 200})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-1/posts" && r.URL.Query().Get("before") == "post-target":
			if r.URL.Query().Get("per_page") != "2" {
				t.Fatalf("before query = %v", r.URL.Query())
			}
			writeJSON(w, http.StatusOK, mattermostPostsResponse{
				Order: []string{"post-old"},
				Posts: map[string]mattermostPost{"post-old": {ID: "post-old", ChannelID: "channel-1", UserID: "user-1", Message: "old", CreateAt: 100}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-1/posts" && r.URL.Query().Get("after") == "post-target":
			if r.URL.Query().Get("per_page") != "2" {
				t.Fatalf("after query = %v", r.URL.Query())
			}
			writeJSON(w, http.StatusOK, mattermostPostsResponse{
				Order: []string{"post-new"},
				Posts: map[string]mattermostPost{"post-new": {ID: "post-new", ChannelID: "channel-1", UserID: "user-1", Message: "new", CreateAt: 300}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/users/ids":
			writeJSON(w, http.StatusOK, []mattermostUserProfile{{ID: "user-1", Username: "alice", DisplayName: "Alice"}})
		default:
			t.Fatalf("unexpected Mattermost request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer mm.Close()

	svc, err := New(Config{
		ChatFile: filepath.Join(t.TempDir(), "chat.json"), SessionSecret: "test-secret",
		MattermostAPIURL: mm.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/chat/messages/around?channel_id=channel-1&post_id=post-target&before=2&after=2", nil)
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	addChatSession(t, req, "alice", "system_user")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("around status=%d body=%s", res.Code, res.Body.String())
	}
	var payload struct {
		Posts    []map[string]any `json:"posts"`
		TargetID string           `json:"target_id"`
		HasOlder bool             `json:"has_older"`
		HasNewer bool             `json:"has_newer"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode around response: %v", err)
	}
	if payload.TargetID != "post-target" || len(payload.Posts) != 3 {
		t.Fatalf("around payload = %#v", payload)
	}
	ids := []string{payload.Posts[0]["id"].(string), payload.Posts[1]["id"].(string), payload.Posts[2]["id"].(string)}
	if strings.Join(ids, ",") != "post-old,post-target,post-new" {
		t.Fatalf("post order = %v", ids)
	}
	if payload.HasOlder || payload.HasNewer {
		t.Fatalf("unexpected more flags: older=%v newer=%v", payload.HasOlder, payload.HasNewer)
	}
}

func TestChatSearchDateOnlyUsesMattermostDateModifiers(t *testing.T) {

	dayStart := time.Date(2026, 9, 15, 0, 0, 0, 0, chatSearchTimeZone).UnixMilli()
	dayEnd := time.Date(2026, 9, 16, 0, 0, 0, 0, chatSearchTimeZone).UnixMilli() - 1
	var seenTerms []string
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-1":
			writeJSON(w, http.StatusOK, mattermostChannel{ID: "channel-1", Name: "ops-room", TeamID: "team-1"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/teams/team-1/posts/search":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			seenTerms = append(seenTerms, body["terms"].(string))
			if body["time_zone_offset"] != float64(32400) {
				t.Fatalf("time_zone_offset = %v, want 32400 (JST)", body["time_zone_offset"])
			}
			writeJSON(w, http.StatusOK, mattermostPostsResponse{
				Order: []string{"p-late", "p-in-2", "p-in-1", "p-early"},
				Posts: map[string]mattermostPost{

					"p-late":  {ID: "p-late", ChannelID: "channel-1", UserID: "u-a", Message: "次日凌晨", CreateAt: dayEnd + 1},
					"p-in-2":  {ID: "p-in-2", ChannelID: "channel-1", UserID: "u-a", Message: "当天晚上", CreateAt: dayEnd - 1000},
					"p-in-1":  {ID: "p-in-1", ChannelID: "channel-1", UserID: "u-b", Message: "当天早上", CreateAt: dayStart + 1000},
					"p-early": {ID: "p-early", ChannelID: "channel-1", UserID: "u-a", Message: "前一天", CreateAt: dayStart - 1},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/users/ids":
			writeJSON(w, http.StatusOK, []mattermostUserProfile{{ID: "u-a", Username: "alice"}, {ID: "u-b", Username: "bob"}})
		default:
			t.Fatalf("unexpected Mattermost request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer mm.Close()
	svc, err := New(Config{ChatFile: filepath.Join(t.TempDir(), "chat.json"), SessionSecret: "test-secret", MattermostAPIURL: mm.URL, MattermostTeamID: "team-1"})
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"query":"","channel_id":"channel-1","from":%d,"to":%d,"limit":20}`, dayStart, dayEnd)
	req := httptest.NewRequest(http.MethodPost, "/api/chat/search", bytes.NewReader([]byte(body)))
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	addChatSession(t, req, "alice", "system_user")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	var payload struct {
		Items      []chatSearchHit `json:"items"`
		NextCursor string          `json:"next_cursor"`
		Error      string          `json:"error"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Error != "" {
		t.Fatalf("error = %q body=%s", payload.Error, res.Body.String())
	}
	if len(seenTerms) != 1 || seenTerms[0] != "in:ops-room on:2026-09-15" {
		t.Fatalf("terms = %q", seenTerms)
	}
	if len(payload.Items) != 2 || payload.Items[0].PostID != "p-in-2" || payload.Items[1].PostID != "p-in-1" {
		t.Fatalf("items = %#v", payload.Items)
	}
	if payload.NextCursor != "" {
		t.Fatalf("unexpected cursor %q", payload.NextCursor)
	}
}

func TestChatSearchMultiDayRangeUsesAfterBefore(t *testing.T) {
	from := time.Date(2026, 9, 1, 0, 0, 0, 0, chatSearchTimeZone).UnixMilli()
	to := time.Date(2026, 9, 30, 23, 59, 59, 0, chatSearchTimeZone).UnixMilli()
	filter := chatSearchFilter{From: from, To: to, Sender: "alice"}
	if got := mattermostSearchTerms(filter, false); got != "from:alice after:2026-08-31 before:2026-10-01" {
		t.Fatalf("terms = %q", got)
	}
	if got := mattermostSearchTerms(chatSearchFilter{Query: "预算", From: from}, true); got != "预算 after:2026-08-31" {
		t.Fatalf("terms = %q", got)
	}

	if got := mattermostSearchTerms(chatSearchFilter{Sender: "abcdefghijklmnopqrstuvwxyz"}, false); got != "" {
		t.Fatalf("terms = %q", got)
	}
}

func TestChatSearchCJKWithDateFallsBackToDateWindowSubstring(t *testing.T) {
	day := time.Date(2025, 3, 3, 0, 0, 0, 0, chatSearchTimeZone)
	from, to := day.UnixMilli(), day.AddDate(0, 0, 1).UnixMilli()-1
	var seenTerms []string
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/teams/team-1/posts/search":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			terms := body["terms"].(string)
			seenTerms = append(seenTerms, terms)
			if strings.HasPrefix(terms, "阿里") {
				writeJSON(w, http.StatusOK, mattermostPostsResponse{Order: []string{}, Posts: map[string]mattermostPost{}})
				return
			}
			writeJSON(w, http.StatusOK, mattermostPostsResponse{
				Order: []string{"p-2", "p-1"},
				Posts: map[string]mattermostPost{
					"p-2": {ID: "p-2", ChannelID: "channel-9", UserID: "u-a", Message: "今天天气不错", CreateAt: from + 5000},
					"p-1": {ID: "p-1", ChannelID: "channel-8", UserID: "u-a", Message: "阿里好像有欠费了", CreateAt: from + 1000},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/users/ids":
			writeJSON(w, http.StatusOK, []mattermostUserProfile{{ID: "u-a", Username: "alice"}})
		default:
			t.Fatalf("unexpected Mattermost request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer mm.Close()
	svc, err := New(Config{ChatFile: filepath.Join(t.TempDir(), "chat.json"), SessionSecret: "test-secret", MattermostAPIURL: mm.URL, MattermostTeamID: "team-1"})
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"query":"阿里","from":%d,"to":%d,"limit":20}`, from, to)
	req := httptest.NewRequest(http.MethodPost, "/api/chat/search", bytes.NewReader([]byte(body)))
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	addChatSession(t, req, "alice", "system_user")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	var payload struct {
		Items []chatSearchHit `json:"items"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(seenTerms) != 2 || seenTerms[0] != "阿里 on:2025-03-03" || seenTerms[1] != "on:2025-03-03" {
		t.Fatalf("terms = %q", seenTerms)
	}
	if len(payload.Items) != 1 || payload.Items[0].PostID != "p-1" {
		t.Fatalf("items = %#v body=%s", payload.Items, res.Body.String())
	}
}

func TestChatSearchDateWindowContinuesPastMattermostCapByWalkingChannel(t *testing.T) {
	day := time.Date(2026, 8, 20, 0, 0, 0, 0, chatSearchTimeZone)
	from, to := day.UnixMilli(), day.AddDate(0, 0, 1).UnixMilli()-1
	searchPage := mattermostPostsResponse{Order: []string{}, Posts: map[string]mattermostPost{}}
	for i := 0; i < 100; i++ {
		id := fmt.Sprintf("s%03d", i)
		searchPage.Order = append(searchPage.Order, id)
		searchPage.Posts[id] = mattermostPost{ID: id, ChannelID: "channel-1", UserID: "u-a", Message: "late " + id, CreateAt: to - int64(i)*1000}
	}
	oldestFromSearch := "s099"
	var beforeParams []string
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-1":
			writeJSON(w, http.StatusOK, mattermostChannel{ID: "channel-1", Name: "busy-room", TeamID: "team-1"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/teams/team-1/posts/search":
			writeJSON(w, http.StatusOK, searchPage)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/channel-1/posts":
			beforeParams = append(beforeParams, r.URL.Query().Get("before"))
			writeJSON(w, http.StatusOK, mattermostPostsResponse{
				Order: []string{"w-1", "w-2", "w-prev-day"},
				Posts: map[string]mattermostPost{
					"w-1":        {ID: "w-1", ChannelID: "channel-1", UserID: "u-a", Message: "morning one", CreateAt: from + 2000},
					"w-2":        {ID: "w-2", ChannelID: "channel-1", UserID: "u-a", Message: "morning two", CreateAt: from + 1000},
					"w-prev-day": {ID: "w-prev-day", ChannelID: "channel-1", UserID: "u-a", Message: "yesterday", CreateAt: from - 1},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/users/ids":
			writeJSON(w, http.StatusOK, []mattermostUserProfile{{ID: "u-a", Username: "alice"}})
		default:
			t.Fatalf("unexpected Mattermost request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer mm.Close()
	svc, err := New(Config{ChatFile: filepath.Join(t.TempDir(), "chat.json"), SessionSecret: "test-secret", MattermostAPIURL: mm.URL, MattermostTeamID: "team-1"})
	if err != nil {
		t.Fatal(err)
	}
	search := func(cursor string) (items []chatSearchHit, next string) {
		body := fmt.Sprintf(`{"query":"","channel_id":"channel-1","from":%d,"to":%d,"limit":50,"cursor":%q}`, from, to, cursor)
		req := httptest.NewRequest(http.MethodPost, "/api/chat/search", bytes.NewReader([]byte(body)))
		req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
		addChatSession(t, req, "alice", "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		var payload struct {
			Items      []chatSearchHit `json:"items"`
			NextCursor string          `json:"next_cursor"`
			Error      string          `json:"error"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Error != "" {
			t.Fatalf("error = %q", payload.Error)
		}
		return payload.Items, payload.NextCursor
	}

	items, next := search("")
	if len(items) != 50 || next == "" {
		t.Fatalf("page1 items=%d next=%q", len(items), next)
	}

	items, next = search(next)
	if len(items) != 50 || next == "" {
		t.Fatalf("page2 items=%d next=%q", len(items), next)
	}
	cursor, err := decodeChatSearchCursor(next)
	if err != nil || cursor.Mode != chatSearchModeWalk || cursor.Before != oldestFromSearch {
		t.Fatalf("cursor = %#v err=%v", cursor, err)
	}

	items, next = search(next)
	if len(beforeParams) != 1 || beforeParams[0] != oldestFromSearch {
		t.Fatalf("before params = %q", beforeParams)
	}
	if len(items) != 2 || items[0].PostID != "w-1" || items[1].PostID != "w-2" || next != "" {
		t.Fatalf("page3 items=%#v next=%q", items, next)
	}
}

func TestChatSearchRejectsEmptyQueryWithoutFilters(t *testing.T) {
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected Mattermost request: %s %s", r.Method, r.URL.String())
	}))
	defer mm.Close()
	svc, err := New(Config{ChatFile: filepath.Join(t.TempDir(), "chat.json"), SessionSecret: "test-secret", MattermostAPIURL: mm.URL, MattermostTeamID: "team-1"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/chat/search", bytes.NewReader([]byte(`{"query":"   ","limit":20}`)))
	req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
	addChatSession(t, req, "alice", "system_user")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if !strings.Contains(res.Body.String(), "query or filter required") {
		t.Fatalf("body = %s", res.Body.String())
	}
}
