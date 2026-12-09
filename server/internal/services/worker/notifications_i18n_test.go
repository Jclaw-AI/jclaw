package worker

import (
	"net/http/httptest"
	"testing"
)

func TestNotifTextsCoverEveryKindInEveryLocale(t *testing.T) {
	for locale := range notifTexts {
		for _, kind := range allFeedKinds {
			if _, ok := notifTexts[locale][feedTitleKey(kind)]; !ok {
				t.Errorf("%s 缺 %s 的标题", locale, kind)
			}
		}
	}

	base := notifTexts[notifDefaultLocale]
	for locale, dict := range notifTexts {
		if len(dict) != len(base) {
			t.Errorf("%s 词条数 %d ≠ zh-CN %d", locale, len(dict), len(base))
		}
		for key := range base {
			if _, ok := dict[key]; !ok {
				t.Errorf("%s 缺 %s", locale, key)
			}
		}
	}
}

func TestFeedKindsForCategoryRoundTrips(t *testing.T) {
	seen := map[string]bool{}
	for _, cat := range []string{notifCatTask, notifCatPlan, notifCatAnnouncement, notifCatOps, notifCatDigest, notifCatCall} {
		for _, kind := range feedKindsForCategory(cat) {
			if seen[kind] {
				t.Errorf("%s 出现在两个分类里", kind)
			}
			seen[kind] = true
		}
	}
	for _, kind := range allFeedKinds {
		if !seen[kind] {
			t.Errorf("%s 不在任何分类的 kind 集里", kind)
		}
	}
	if len(feedKindsForCategory("nonsense")) != 0 {
		t.Error("未知分类应返回空集")
	}
}

func TestNotifLocaleFromRequest(t *testing.T) {
	cases := []struct {
		query, header, accept, want string
	}{
		{"", "", "", "zh-CN"},
		{"", "", "ja,en;q=0.8", "ja-JP"},
		{"", "", "zh-Hant-TW", "zh-TW"},
		{"", "", "en-GB,en;q=0.9", "en-US"},
		{"", "ja-JP", "en-US", "ja-JP"},
		{"en-US", "ja-JP", "zh-CN", "en-US"},
		{"", "", "fr-FR", "zh-CN"},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/api/notifications?lang="+c.query, nil)
		if c.header != "" {
			r.Header.Set("X-JClaw-Locale", c.header)
		}
		if c.accept != "" {
			r.Header.Set("Accept-Language", c.accept)
		}
		if got := notifLocaleFromRequest(r); got != c.want {
			t.Errorf("query=%q header=%q accept=%q → %s，期望 %s", c.query, c.header, c.accept, got, c.want)
		}
	}
}

func TestInterpolateNotifTextNeverLeaksBraces(t *testing.T) {
	got := interpolateNotifText("{actor} 给你派了任务：{task_title}", map[string]string{"actor": "田中 美咲"})
	if got != "田中 美咲 给你派了任务" {
		t.Errorf("缺参数应清掉空壳，得到 %q", got)
	}
	if got := interpolateNotifText("有 {count} 条", map[string]string{"count": "3"}); got != "有 3 条" {
		t.Errorf("got %q", got)
	}
}

func TestFeedbackNotifLabelsFollowLocale(t *testing.T) {
	dc := &feedDecorationContext{}
	updated := NotificationFeedItem{
		Kind: feedFeedbackUpdated, Title: feedTitleKey(feedFeedbackUpdated), Body: "notif.kind." + feedFeedbackUpdated + ".body",
		RefType: "feedback", RefID: "fb-x",
		Payload: map[string]any{"status": "resolved", "status_label": "已解决", "reply": "ok"},
	}
	cases := map[string]string{
		"ja-JP": "フィードバックの対応状況：解決済み",
		"en-US": "Update on your feedback: Resolved",
		"zh-TW": "你的回饋有進展：已解決",
		"zh-CN": "你的反馈有进展：已解决",
	}
	for locale, want := range cases {
		if title, _, _, _ := dc.renderNotifText(locale, updated); title != want {
			t.Fatalf("%s title = %q, want %q", locale, title, want)
		}
	}
	submitted := NotificationFeedItem{
		Kind: feedFeedbackSubmitted, Title: feedTitleKey(feedFeedbackSubmitted), Body: "notif.kind." + feedFeedbackSubmitted + ".body",
		RefType: "feedback", RefID: "fb-x",
		Payload: map[string]any{"category": "suggestion", "category_label": "建议", "preview": "通知"},
	}
	if _, body, _, _ := dc.renderNotifText("ja-JP", submitted); body != "【要望】通知" {
		t.Fatalf("ja body = %q", body)
	}

	legacy := updated
	legacy.Payload = map[string]any{"status_label": "已解决"}
	if title, _, _, _ := dc.renderNotifText("ja-JP", legacy); title != "フィードバックの対応状況：已解决" {
		t.Fatalf("legacy title = %q", title)
	}
}
