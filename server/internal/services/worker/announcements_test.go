package worker

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAnnouncementRoutesAreRegistered(t *testing.T) {
	svc := newPoolTestService(t)
	cases := []struct{ method, path string }{
		{http.MethodGet, "/api/announcements"},
		{http.MethodPost, "/api/announcements"},
		{http.MethodGet, "/api/announcements/unread-count"},
		{http.MethodGet, "/api/announcements/abc"},
		{http.MethodPatch, "/api/announcements/abc"},
		{http.MethodPost, "/api/announcements/abc/revoke"},
	}
	for _, tc := range cases {
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, httptest.NewRequest(tc.method, tc.path, nil))
		if res.Code == http.StatusNotFound {
			t.Errorf("%s %s 没有注册(404)", tc.method, tc.path)
		}
	}

	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/announcements-not-a-route", nil))
	if res.Code != http.StatusNotFound {
		t.Errorf("不存在的路径应 404, got=%d", res.Code)
	}
}

func TestAnnouncementTimeIsJSTNeverZulu(t *testing.T) {
	utc := time.Date(2026, 9, 17, 0, 30, 0, 0, time.UTC)
	got := utc.In(announcementJST).Format("2006-01-02T15:04:05+09:00")
	if !strings.HasSuffix(got, "+09:00") || strings.Contains(got, "Z") {
		t.Fatalf("时间戳必须带 +09:00 且不出 Z, got=%q", got)
	}

	if got != "2026-09-17T09:30:00+09:00" {
		t.Fatalf("时区换算不对, got=%q", got)
	}
}

func TestAnnouncementParseTime(t *testing.T) {
	if v, err := announcementParseTime(""); err != nil || v != nil {
		t.Fatalf("空值应返回 nil 而不是报错, v=%v err=%v", v, err)
	}
	parsed, err := announcementParseTime("2026-09-17T09:00:00+09:00")
	if err != nil {
		t.Fatalf("标准 RFC3339 应能解析: %v", err)
	}
	if at, ok := parsed.(time.Time); !ok || at.In(announcementJST).Hour() != 9 {
		t.Fatalf("解析结果不对: %v", parsed)
	}

	dayOnly, err := announcementParseTime("2026-09-17")
	if err != nil {
		t.Fatalf("只给日期也要能解析: %v", err)
	}
	if at := dayOnly.(time.Time); at.In(announcementJST).Format("2006-01-02T15:04:05") != "2026-09-17T00:00:00" {
		t.Fatalf("只给日期应按 JST 零点, got=%v", at)
	}

	if _, err := announcementParseTime("下周三"); err == nil {
		t.Fatal("无法解析的时间必须报错")
	}
}

func TestAnnouncementCursorRoundTrip(t *testing.T) {
	at := time.Date(2026, 9, 17, 9, 0, 0, 0, announcementJST)
	raw := formatAnnouncementCursor(true, at, "11111111-2222-3333-4444-555555555555")
	pinned, publish, id, err := parseAnnouncementCursor(raw)
	if err != nil {
		t.Fatalf("自己产的游标要能自己解析: %v", err)
	}
	if pinned != true {
		t.Errorf("pinned 丢了: %v", pinned)
	}
	if got := publish.(time.Time); !got.Equal(at) {
		t.Errorf("时间对不上: %v vs %v", got, at)
	}
	if id != "11111111-2222-3333-4444-555555555555" {
		t.Errorf("id 丢了: %v", id)
	}

	other := formatAnnouncementCursor(true, at, "99999999-2222-3333-4444-555555555555")
	if other == raw {
		t.Error("同一时间不同 id 的游标不该相同")
	}

	p, q, i, err := parseAnnouncementCursor("")
	if err != nil || p != nil || q != nil || i != nil {
		t.Fatalf("空游标应表示第一页, got=%v/%v/%v err=%v", p, q, i, err)
	}

	if _, _, _, err := parseAnnouncementCursor("garbage"); err == nil {
		t.Error("坏游标必须报错")
	}
}

func TestAnnouncementPushPolicy(t *testing.T) {
	decision := classifyFeedPush(FeedNotification{
		Kind: feedAnnouncementPublished, RefType: announcementRefType, RefID: "abc",
	})
	if decision.Action != "immediate" {
		t.Errorf("公告应立刻推, got=%s", decision.Action)
	}
	if decision.Priority == "critical" {
		t.Error("公告不该占 critical——那是审批/告警的位")
	}
	if decision.Source != "announcement" {
		t.Errorf("source=%s want=announcement", decision.Source)
	}
	if decision.TopicKey != "announcement:abc" {
		t.Errorf("topic_key=%s want=announcement:abc", decision.TopicKey)
	}

	fallback := classifyFeedPush(FeedNotification{Kind: "some_unknown_kind"})
	if fallback.Action != "window" || fallback.Source == "announcement" {
		t.Errorf("未知 kind 应落默认档, got=%+v", fallback)
	}
}

func TestAnnouncementURLCarriesID(t *testing.T) {
	url := announcementURL("abc-123")
	if !strings.Contains(url, "abc-123") {
		t.Fatalf("深链必须带公告 id, got=%q", url)
	}
	if !strings.HasPrefix(url, "/workbench-next/") {
		t.Fatalf("深链应指向工作台, got=%q", url)
	}
}
