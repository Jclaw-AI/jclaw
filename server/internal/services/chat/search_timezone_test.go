package chat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

type fakeMattermostSearch struct {
	t        *testing.T
	posts    []mattermostPost
	channels map[string]string
	users    map[string]string
	searches []string
}

func (f *fakeMattermostSearch) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/teams/team-1/posts/search":
			var body struct {
				Terms   string `json:"terms"`
				Offset  int    `json:"time_zone_offset"`
				Page    int    `json:"page"`
				PerPage int    `json:"per_page"`
				IsOr    bool   `json:"is_or_search"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				f.t.Fatalf("decode search: %v", err)
			}
			f.searches = append(f.searches, fmt.Sprintf("%s @%d", body.Terms, body.Offset))
			writeJSON(w, http.StatusOK, f.search(body.Terms, body.Offset, body.Page))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v4/channels/") && strings.HasSuffix(r.URL.Path, "/posts"):
			channelID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v4/channels/"), "/posts")
			perPage, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
			writeJSON(w, http.StatusOK, f.before(channelID, r.URL.Query().Get("before"), perPage))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v4/channels/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/v4/channels/")
			writeJSON(w, http.StatusOK, mattermostChannel{ID: id, Name: f.channels[id], TeamID: "team-1"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/users/ids":
			profiles := make([]mattermostUserProfile, 0, len(f.users))
			for id, name := range f.users {
				profiles = append(profiles, mattermostUserProfile{ID: id, Username: name})
			}
			writeJSON(w, http.StatusOK, profiles)
		default:
			f.t.Fatalf("unexpected Mattermost request: %s %s", r.Method, r.URL.String())
		}
	})
}

func (f *fakeMattermostSearch) search(terms string, offsetSeconds int, page int) mattermostPostsResponse {
	zone := time.FixedZone("client", offsetSeconds)
	dayStart := func(value string) int64 {
		day, err := time.ParseInLocation("2006-01-02", value, zone)
		if err != nil {
			f.t.Fatalf("bad date %q in terms %q", value, terms)
		}
		return day.UnixMilli()
	}
	const dayMillis = int64(24 * time.Hour / time.Millisecond)
	lower, upper := int64(0), int64(1<<62)
	channelName, sender := "", ""
	var keywords []string
	for _, token := range strings.Fields(terms) {
		switch {
		case strings.HasPrefix(token, "on:"):
			start := dayStart(strings.TrimPrefix(token, "on:"))
			lower, upper = start, start+dayMillis
		case strings.HasPrefix(token, "after:"):
			lower = dayStart(strings.TrimPrefix(token, "after:")) + dayMillis
		case strings.HasPrefix(token, "before:"):
			upper = dayStart(strings.TrimPrefix(token, "before:"))
		case strings.HasPrefix(token, "in:"):
			channelName = strings.TrimPrefix(token, "in:")
		case strings.HasPrefix(token, "from:"):
			sender = strings.TrimPrefix(token, "from:")
		default:
			keywords = append(keywords, strings.ToLower(token))
		}
	}
	result := mattermostPostsResponse{Order: []string{}, Posts: map[string]mattermostPost{}}
	if page > 0 {
		return result
	}
	matched := make([]mattermostPost, 0)
	for _, post := range f.posts {
		if post.CreateAt < lower || post.CreateAt >= upper {
			continue
		}
		if channelName != "" && f.channels[post.ChannelID] != channelName {
			continue
		}
		if sender != "" && f.users[post.UserID] != sender {
			continue
		}
		words := strings.Fields(strings.ToLower(post.Message))
		ok := true
		for _, keyword := range keywords {
			found := false
			for _, word := range words {
				if word == keyword {
					found = true
				}
			}
			ok = ok && found
		}
		if ok {
			matched = append(matched, post)
		}
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].CreateAt > matched[j].CreateAt })
	if len(matched) > chatSearchMattermostResultCap {
		matched = matched[:chatSearchMattermostResultCap]
	}
	for _, post := range matched {
		result.Order = append(result.Order, post.ID)
		result.Posts[post.ID] = post
	}
	return result
}

func (f *fakeMattermostSearch) before(channelID, beforeID string, perPage int) mattermostPostsResponse {
	var pivot int64 = 1 << 62
	for _, post := range f.posts {
		if post.ID == beforeID {
			pivot = post.CreateAt
		}
	}
	inChannel := make([]mattermostPost, 0)
	for _, post := range f.posts {
		if post.ChannelID == channelID && post.CreateAt < pivot {
			inChannel = append(inChannel, post)
		}
	}
	sort.Slice(inChannel, func(i, j int) bool { return inChannel[i].CreateAt > inChannel[j].CreateAt })
	if perPage > 0 && len(inChannel) > perPage {
		inChannel = inChannel[:perPage]
	}
	result := mattermostPostsResponse{Order: []string{}, Posts: map[string]mattermostPost{}}
	for _, post := range inChannel {
		result.Order = append(result.Order, post.ID)
		result.Posts[post.ID] = post
	}
	return result
}

func timezoneSearchFixture() []mattermostPost {
	jst := func(month time.Month, day, hour, minute int) int64 {
		return time.Date(2026, month, day, hour, minute, 0, 0, chatSearchTimeZone).UnixMilli()
	}
	posts := []mattermostPost{
		{ID: "p-early", ChannelID: "ch-phone", UserID: "u-sun", Message: "8/13 凌晨压缩测试", CreateAt: jst(8, 13, 0, 30)},
		{ID: "p-zip-1", ChannelID: "ch-phone", UserID: "u-sun", Message: "我发的,确实压缩了,发你的这个视频压缩了", CreateAt: jst(8, 13, 12, 58)},
		{ID: "p-zip-2", ChannelID: "ch-phone", UserID: "u-bot", Message: "📞 **通话纪要** 视频压缩后分辨率太低", CreateAt: jst(8, 13, 13, 6)},
		{ID: "p-talk", ChannelID: "ch-phone", UserID: "u-zhang", Message: "zhangsan 你怎么不说话", CreateAt: jst(8, 13, 15, 59)},
		{ID: "p-night", ChannelID: "ch-ops", UserID: "u-aki", Message: "OK。明天再测试", CreateAt: jst(8, 13, 21, 3)},
		{ID: "p-midnight", ChannelID: "ch-ops", UserID: "u-aki", Message: "零点后压缩包已上传", CreateAt: jst(8, 14, 0, 42)},
		{ID: "p-0814-zip", ChannelID: "ch-phone", UserID: "u-sun", Message: "第二版压缩好了", CreateAt: jst(8, 14, 9, 0)},
		{ID: "p-prev-day", ChannelID: "ch-phone", UserID: "u-sun", Message: "前一天的压缩", CreateAt: jst(8, 12, 12, 0)},
		{ID: "p-next-next", ChannelID: "ch-phone", UserID: "u-sun", Message: "后天的压缩", CreateAt: jst(8, 15, 12, 0)},
	}

	for i := 0; i < 150; i++ {
		channel := "ch-ops"
		if i%2 == 0 {
			channel = "ch-phone"
		}
		posts = append(posts, mattermostPost{
			ID: fmt.Sprintf("noise-%03d", i), ChannelID: channel, UserID: "u-bot",
			Message: "JClaw 任务跟踪 请回复当前状态", CreateAt: jst(8, 14, 5, 0) + int64(i)*7*60*1000,
		})
	}
	return posts
}

func runTimezoneSearch(t *testing.T, svc *Service, query, channelID string, from, to int64) []chatSearchHit {
	t.Helper()
	all := make([]chatSearchHit, 0)
	cursor := ""
	for pages := 0; pages < 30; pages++ {
		payload := map[string]any{"query": query, "from": from, "to": to, "limit": 20, "cursor": cursor}
		if channelID != "" {
			payload["channel_id"] = channelID
		}
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/chat/search", bytes.NewReader(raw))
		req.AddCookie(&http.Cookie{Name: "MMAUTHTOKEN", Value: "user-token"})
		addChatSession(t, req, "alice", "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		var body struct {
			Items      []chatSearchHit `json:"items"`
			NextCursor string          `json:"next_cursor"`
			Error      string          `json:"error"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v body=%s", err, res.Body.String())
		}
		if body.Error != "" {
			t.Fatalf("search error %q", body.Error)
		}
		all = append(all, body.Items...)
		if body.NextCursor == "" {
			return all
		}
		cursor = body.NextCursor
	}
	t.Fatalf("cursor never ended")
	return nil
}

func TestChatSearchClientTimezoneRangesReturnExactWindow(t *testing.T) {
	fixture := timezoneSearchFixture()
	zones := []struct {
		name   string
		offset int
	}{{"UTC+8", 8 * 3600}, {"UTC-5", -5 * 3600}, {"UTC+9", 9 * 3600}}
	for _, zone := range zones {
		loc := time.FixedZone(zone.name, zone.offset)
		from := time.Date(2026, 8, 13, 0, 0, 0, 0, loc).UnixMilli()
		to := time.Date(2026, 8, 14, 0, 0, 0, 0, loc).UnixMilli() - 1
		for _, query := range []string{"压缩", ""} {
			for _, channelID := range []string{"", "ch-phone"} {
				name := fmt.Sprintf("%s/query=%q/channel=%q", zone.name, query, channelID)
				t.Run(name, func(t *testing.T) {
					fake := &fakeMattermostSearch{t: t, posts: fixture,
						channels: map[string]string{"ch-phone": "phone-room", "ch-ops": "ops-room"},
						users:    map[string]string{"u-sun": "sunqinxue", "u-bot": "jclaw", "u-zhang": "zhangsan", "u-aki": "aki"}}
					mm := httptest.NewServer(fake.handler())
					defer mm.Close()
					svc, err := New(Config{ChatFile: filepath.Join(t.TempDir(), "chat.json"), SessionSecret: "test-secret", MattermostAPIURL: mm.URL, MattermostTeamID: "team-1"})
					if err != nil {
						t.Fatal(err)
					}
					want := map[string]bool{}
					for _, post := range fixture {
						if post.CreateAt < from || post.CreateAt > to {
							continue
						}
						if channelID != "" && post.ChannelID != channelID {
							continue
						}
						if query != "" && !strings.Contains(post.Message, query) {
							continue
						}
						want[post.ID] = true
					}
					if len(want) == 0 {
						t.Fatalf("fixture gives no expected hits")
					}
					got := runTimezoneSearch(t, svc, query, channelID, from, to)
					seen := map[string]bool{}
					for _, item := range got {
						if seen[item.PostID] {
							t.Fatalf("duplicate %s", item.PostID)
						}
						seen[item.PostID] = true
						if !want[item.PostID] {
							t.Fatalf("unexpected hit %s (%d) outside window [%d,%d]; searches=%q", item.PostID, item.CreateAt, from, to, fake.searches)
						}
					}
					if len(seen) != len(want) {
						missing := []string{}
						for id := range want {
							if !seen[id] {
								missing = append(missing, id)
							}
						}
						sort.Strings(missing)
						t.Fatalf("missing %d hits %v (got %d); searches=%q", len(missing), missing, len(seen), fake.searches)
					}
					for i := 1; i < len(got); i++ {
						if got[i].CreateAt > got[i-1].CreateAt {
							t.Fatalf("results not newest-first at %d", i)
						}
					}

					for _, terms := range fake.searches {
						if !strings.HasSuffix(terms, fmt.Sprintf("@%d", zone.offset)) || !strings.Contains(terms, "on:2026-08-13") {
							t.Fatalf("terms %q not aligned to client day", terms)
						}
					}
				})
			}
		}
	}
}

func TestChatSearchArbitraryMillisecondRangeUsesCoveringJSTDays(t *testing.T) {
	fixture := timezoneSearchFixture()
	from := time.Date(2026, 8, 13, 10, 30, 0, 123e6, chatSearchTimeZone).UnixMilli()
	to := time.Date(2026, 8, 14, 9, 30, 0, 0, chatSearchTimeZone).UnixMilli()
	if zone := chatSearchDayZone(from, to); zone != chatSearchTimeZone {
		t.Fatalf("zone = %v, want JST", zone)
	}
	if got := mattermostSearchTerms(chatSearchFilter{Query: "压缩", From: from, To: to}, true); got != "压缩 after:2026-08-12 before:2026-08-15" {
		t.Fatalf("terms = %q", got)
	}
	fake := &fakeMattermostSearch{t: t, posts: fixture,
		channels: map[string]string{"ch-phone": "phone-room", "ch-ops": "ops-room"},
		users:    map[string]string{"u-sun": "sunqinxue", "u-bot": "jclaw", "u-zhang": "zhangsan", "u-aki": "aki"}}
	mm := httptest.NewServer(fake.handler())
	defer mm.Close()
	svc, err := New(Config{ChatFile: filepath.Join(t.TempDir(), "chat.json"), SessionSecret: "test-secret", MattermostAPIURL: mm.URL, MattermostTeamID: "team-1"})
	if err != nil {
		t.Fatal(err)
	}
	got := runTimezoneSearch(t, svc, "压缩", "", from, to)
	ids := []string{}
	for _, item := range got {
		ids = append(ids, item.PostID)
	}

	joined := strings.Join(ids, ",")
	if !strings.Contains(joined, "p-zip-2") || !strings.Contains(joined, "p-zip-1") || strings.Contains(joined, "p-early") || strings.Contains(joined, "p-prev-day") {
		t.Fatalf("hits = %v searches=%q", ids, fake.searches)
	}
	wantSearches := []string{"压缩 after:2026-08-12 before:2026-08-15 @32400", "on:2026-08-14 @32400", "on:2026-08-13 @32400"}
	if strings.Join(fake.searches, "|") != strings.Join(wantSearches, "|") {
		t.Fatalf("searches = %q", fake.searches)
	}
}

func TestChatSearchDayZoneInference(t *testing.T) {
	cases := []struct {
		name     string
		from, to int64
		offset   int
	}{
		{"china day", time.Date(2026, 8, 13, 0, 0, 0, 0, time.FixedZone("", 8*3600)).UnixMilli(), time.Date(2026, 8, 14, 0, 0, 0, 0, time.FixedZone("", 8*3600)).UnixMilli() - 1, 8 * 3600},
		{"new york day, second precision", time.Date(2026, 8, 13, 0, 0, 0, 0, time.FixedZone("", -5*3600)).UnixMilli(), time.Date(2026, 8, 13, 23, 59, 59, 0, time.FixedZone("", -5*3600)).UnixMilli(), -5 * 3600},
		{"india multi-day", time.Date(2026, 8, 1, 0, 0, 0, 0, time.FixedZone("", 19800)).UnixMilli(), time.Date(2026, 9, 1, 0, 0, 0, 0, time.FixedZone("", 19800)).UnixMilli() - 1, 19800},
		{"jst day", time.Date(2026, 8, 13, 0, 0, 0, 0, chatSearchTimeZone).UnixMilli(), time.Date(2026, 8, 14, 0, 0, 0, 0, chatSearchTimeZone).UnixMilli() - 1, 9 * 3600},
		{"unaligned end falls back to JST", time.Date(2026, 8, 13, 0, 0, 0, 0, time.FixedZone("", 8*3600)).UnixMilli(), time.Date(2026, 8, 13, 18, 0, 0, 0, time.FixedZone("", 8*3600)).UnixMilli(), 9 * 3600},
		{"open-ended", 0, time.Date(2026, 8, 14, 0, 0, 0, 0, time.FixedZone("", 8*3600)).UnixMilli() - 1, 9 * 3600},
		{"tiny legacy millis", 1700, 1900, 9 * 3600},
	}
	for _, tc := range cases {
		if got := chatSearchZoneOffsetSeconds(chatSearchDayZone(tc.from, tc.to)); got != tc.offset {
			t.Errorf("%s: offset = %d, want %d", tc.name, got, tc.offset)
		}
	}
}
