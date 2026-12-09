package worker

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestPushLocaleForDevice(t *testing.T) {
	cases := map[string]string{
		"":           "zh-CN",
		"   ":        "zh-CN",
		"fr-FR":      "zh-CN",
		"garbage":    "zh-CN",
		"zh-CN":      "zh-CN",
		"zh-Hans-CN": "zh-CN",
		"zh":         "zh-CN",
		"zh-TW":      "zh-TW",
		"zh_TW":      "zh-TW",
		"zh-Hant-TW": "zh-TW",
		"zh-HK":      "zh-TW",
		"zh_MO":      "zh-TW",
		"ja":         "ja-JP",
		"ja_JP":      "ja-JP",
		"JA-jp":      "ja-JP",
		"en":         "en-US",
		"en-GB":      "en-US",
		"en_US":      "en-US",
	}
	for in, want := range cases {
		if got := pushLocaleForDevice(in); got != want {
			t.Errorf("pushLocaleForDevice(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLocalizePushPayload(t *testing.T) {
	base := PushPayload{
		Title: "新任务", Body: "写周报", Kind: "task-assigned",
		Localized: map[string]PushText{
			"ja-JP": {Title: "タスク", Body: "週報"},
			"en-US": {Title: "New task"},
		},
	}
	if got := localizePushPayload(base, "ja-JP"); got.Title != "タスク" || got.Body != "週報" || got.Kind != "task-assigned" {
		t.Fatalf("ja-JP = %+v", got)
	}

	if got := localizePushPayload(base, "en-US"); got.Title != "New task" || got.Body != "" {
		t.Fatalf("en-US = %+v", got)
	}
	for _, loc := range []string{"zh-CN", "zh-TW"} {
		if got := localizePushPayload(base, loc); got.Title != "新任务" || got.Body != "写周报" {
			t.Fatalf("%s should keep the zh-CN text, got %+v", loc, got)
		}
	}
	if base.Title != "新任务" || base.Body != "写周报" {
		t.Fatalf("original payload mutated: %+v", base)
	}
	plain := PushPayload{Title: "a", Body: "b"}
	if got := localizePushPayload(plain, "en-US"); got.Title != "a" || got.Body != "b" {
		t.Fatalf("no Localized should be passthrough, got %+v", got)
	}
}

func TestRenderPushTextsSkipsDefaultLocale(t *testing.T) {
	seen := []string{}
	out := renderPushTexts(func(locale string) (PushText, bool) {
		seen = append(seen, locale)
		return PushText{Title: "t-" + locale}, locale != "zh-TW"
	})
	if strings.Join(seen, ",") != "zh-TW,ja-JP,en-US" {
		t.Fatalf("rendered locales = %v", seen)
	}
	if _, ok := out["zh-CN"]; ok {
		t.Fatal("zh-CN must stay as payload Title/Body, not in Localized")
	}
	if _, ok := out["zh-TW"]; ok || out["en-US"].Title != "t-en-US" || len(out) != 2 {
		t.Fatalf("out = %+v", out)
	}
	if renderPushTexts(func(string) (PushText, bool) { return PushText{}, false }) != nil {
		t.Fatal("all-failed render should return nil")
	}
}

func TestRenderFeedPushTextUsesFeedDictionary(t *testing.T) {
	dc := &feedDecorationContext{names: map[string]string{"aki": "Aki Tanaka"}}
	item := feedPushItem(FeedNotification{
		Kind: feedTaskAssigned, Title: feedTitleKey(feedTaskAssigned), Actor: "aki",
		Payload: map[string]any{"task_id": "t1", "task_title": "Weekly report", "actor": "aki"},
	})
	got, ok := renderFeedPushText(dc, "en-US", item)
	if !ok || got.Title != "Aki Tanaka assigned you a task: Weekly report" {
		t.Fatalf("en-US = %+v ok=%v", got, ok)
	}
	got, ok = renderFeedPushText(dc, "ja-JP", item)
	if !ok || !strings.Contains(got.Title, "Aki Tanaka") || !strings.Contains(got.Title, "Weekly report") || !strings.Contains(got.Title, "割り当て") {
		t.Fatalf("ja-JP = %+v ok=%v", got, ok)
	}

	legacy := feedPushItem(FeedNotification{Kind: feedTaskUpdated, Title: "任务有更新"})
	if _, ok := renderFeedPushText(dc, "en-US", legacy); ok {
		t.Fatal("non-key title must not be localized")
	}

	unknown := feedPushItem(FeedNotification{Kind: "no_such_kind", Title: feedTitleKey("no_such_kind")})
	if _, ok := renderFeedPushText(dc, "en-US", unknown); ok {
		t.Fatal("unknown kind must not be localized")
	}
}

func TestRenderFeedPushTextSlotUsesPushKeysWithoutClockTime(t *testing.T) {
	dc := &feedDecorationContext{}
	item := feedPushItem(FeedNotification{
		Kind: feedPlanSlotDue, Title: feedTitleKey(feedPlanSlotDue),
		Payload: map[string]any{"task_id": "t1", "task_title": "Fix login", "slot_start": "09:00", "slot_end": "11:00", "estimate_hours": 2.0},
	})
	for _, loc := range notifPushExtraLocales {
		got, ok := renderFeedPushText(dc, loc, item)
		if !ok {
			t.Fatalf("%s not rendered", loc)
		}
		all := got.Title + got.Body
		if strings.Contains(all, "09:00") || strings.Contains(all, "11:00") {
			t.Fatalf("%s push must not carry slot clock time: %+v", loc, got)
		}
		if !strings.Contains(got.Body, "Fix login") || !strings.Contains(got.Body, "2") {
			t.Fatalf("%s body should carry title + hours: %+v", loc, got)
		}
	}
	got, _ := renderFeedPushText(dc, "en-US", item)
	if got.Title != "Time's up — please report progress" || got.Body != "Fix login (est. 2h)" {
		t.Fatalf("en-US = %+v", got)
	}

	params := map[string]string{"task_title": "修登录", "hours_label": slotHoursLabel(map[string]any{"estimate_hours": 2.0})}
	for _, kind := range []string{feedPlanSlotSoon, feedPlanSlotStart, feedPlanSlotDue, feedPlanSlotOverdue} {
		wantTitle, wantBody, _ := slotFeedPush(kind, "修登录", params["hours_label"])
		title, _ := notifText("zh-CN", "notif.push."+kind+".title", params)
		body, _ := notifText("zh-CN", "notif.push."+kind+".body", params)
		if title != wantTitle || body != wantBody {
			t.Fatalf("zh-CN %s drifted: %q/%q vs code %q/%q", kind, title, body, wantTitle, wantBody)
		}
	}
}

func TestRenderFeedPushTextDigestKeepsConvergedCount(t *testing.T) {
	item := feedPushItem(FeedNotification{
		Kind: feedDailySummary, Title: feedTitleKey(feedDailySummary), Body: "notif.kind." + feedDailySummary + ".body",
		Payload: map[string]any{"completed_count": 3, "overdue_count": 1, "converged_notification_count": 4},
	})
	got, ok := renderFeedPushText(&feedDecorationContext{}, "en-US", item)
	if !ok || got.Title != "Today's summary" || got.Body != "3 done · 1 unfinished · plus 4 more updates" {
		t.Fatalf("en-US digest = %+v ok=%v", got, ok)
	}
}

func TestKeyedPushTexts(t *testing.T) {
	out := convergedPushTexts(5)
	if out["en-US"].Body != "You have 5 task updates. Tap to view" || out["ja-JP"].Title != "タスク更新のまとめ" {
		t.Fatalf("converged = %+v", out)
	}
	if _, ok := out["zh-CN"]; ok {
		t.Fatal("zh-CN must not be in Localized")
	}
	rem := keyedPushTexts("notif.push.reminder.title", "", nil, "买牛奶")
	if rem["en-US"].Title != "JClaw reminder" || rem["en-US"].Body != "买牛奶" {
		t.Fatalf("reminder body must be the user's own text: %+v", rem)
	}

	if p := convergedPushPayload(5); p.Title != mustNotifText("zh-CN", "notif.push.converged.title") ||
		p.Body != func() string {
			s, _ := notifText("zh-CN", "notif.push.converged.body", map[string]string{"count": "5"})
			return s
		}() {
		t.Fatalf("zh-CN converged drifted: %+v", p)
	}
}

func TestPushDictionaryHasEveryPushKeyInAllLocales(t *testing.T) {
	for key := range notifPushTexts["zh-CN"] {
		for _, loc := range notifPushExtraLocales {
			if _, ok := notifTexts[loc][key]; !ok {
				t.Errorf("%s missing %s", loc, key)
			}
		}
	}
}

func TestFilePushDeviceStoreKeepsLocale(t *testing.T) {
	store := NewFilePushDeviceStore(filepath.Join(t.TempDir(), "push.json"))
	ctx := context.Background()
	if _, err := store.Register(ctx, PushRegistration{Username: "aki", DeviceToken: strings.Repeat("ab", 32), Platform: "ios", Provider: "apns", Environment: "production", Locale: "ja-JP"}); err != nil {
		t.Fatal(err)
	}
	tokens, err := store.TokensForUser(ctx, "aki")
	if err != nil || len(tokens) != 1 || tokens[0].Locale != "ja-JP" {
		t.Fatalf("tokens = %+v err=%v", tokens, err)
	}
}

func TestLocalizeDispatchPush(t *testing.T) {
	dispatch := func(body map[string]any) PushPayload {
		return localizeDispatchPush(body, pushPayloadFromBody(body))
	}

	call := dispatch(map[string]any{
		"title": "山田 太郎", "body": "山田 太郎 邀请你语音通话", "kind": "incoming-call",
		"data": map[string]any{"caller": "yamada", "caller_display": "山田 太郎"},
	})
	if got := call.Localized["ja-JP"]; got.Title != "山田 太郎" || got.Body != "山田 太郎 さんから音声通話の着信です" {
		t.Fatalf("incoming-call ja = %+v", got)
	}
	if call.Body != "山田 太郎 邀请你语音通话" {
		t.Fatalf("zh-CN body must stay as sent: %q", call.Body)
	}

	missed := dispatch(map[string]any{"title": "未接来电", "body": "山田 太郎", "kind": "call-missed"})
	if got := missed.Localized["en-US"]; got.Title != "Missed call" || got.Body != "山田 太郎" {
		t.Fatalf("call-missed en = %+v", got)
	}

	attach := dispatch(map[string]any{"title": "zck-zr", "body": "发来一个附件", "kind": "chat-message",
		"data": map[string]any{"message": "", "has_files": true}})
	if got := attach.Localized["zh-TW"]; got.Title != "zck-zr" || got.Body != "傳來一個附件" {
		t.Fatalf("chat attachment zh-TW = %+v", got)
	}

	typed := dispatch(map[string]any{"title": "zck-zr", "body": "发来一个附件", "kind": "chat-message",
		"data": map[string]any{"message": "发来一个附件"}})
	if typed.Localized != nil {
		t.Fatalf("user text must not be translated: %+v", typed.Localized)
	}

	if plain := dispatch(map[string]any{"title": "zck-zr", "body": "下午开会", "kind": "chat-message"}); plain.Localized != nil {
		t.Fatalf("chat text must not be translated: %+v", plain.Localized)
	}

	fallback := dispatch(map[string]any{"title": "JClaw", "kind": "alert"})
	if fallback.Body != "你有一条新通知" || fallback.Localized["ja-JP"].Body != "新しい通知があります" || fallback.Localized["ja-JP"].Title != "JClaw" {
		t.Fatalf("fallback = %+v / %+v", fallback.Body, fallback.Localized)
	}

	if drift := dispatch(map[string]any{"title": "A", "body": "A 想和你通话", "kind": "incoming-call"}); drift.Localized != nil {
		t.Fatalf("drifted copy must stay untouched: %+v", drift.Localized)
	}

	given := dispatch(map[string]any{"title": "未接来电", "body": "A", "kind": "call-missed",
		"localized": map[string]any{"ja_JP": map[string]any{"title": "着信", "body": "A"}, "zh-CN": map[string]any{"title": "x"}, "fr": map[string]any{"title": "y"}}})
	if len(given.Localized) != 1 || given.Localized["ja-JP"].Title != "着信" {
		t.Fatalf("caller-provided localized = %+v", given.Localized)
	}
}
