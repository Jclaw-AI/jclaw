package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFeedbackTranslateHelpers(t *testing.T) {
	if got := feedbackReporterLocale(feedbackReport{Context: map[string]any{"locale": "ja"}}); got != "ja-JP" {
		t.Fatalf("locale = %q", got)
	}
	if got := feedbackReporterLocale(feedbackReport{Context: map[string]any{}}); got != "" {
		t.Fatalf("missing locale = %q", got)
	}
	if !feedbackLikelySameLanguage("已修复，请刷新", "zh-CN") || feedbackLikelySameLanguage("修正しました", "zh-CN") || feedbackLikelySameLanguage("已修复", "ja-JP") {
		t.Fatal("same-language heuristic")
	}
	for in, want := range map[string]string{
		"「修正しました」":  "修正しました",
		"\"Fixed\"": "Fixed",
		"「オンにする」を押してください": "「オンにする」を押してください",
		"「A」と「B」":         "「A」と「B」",
	} {
		if got := stripWrappingQuotes(in); got != want {
			t.Fatalf("strip(%q) = %q, want %q", in, got, want)
		}
	}
	if got := feedbackReplyForReporter(feedbackReport{Reply: "原文", ReplyTranslated: "訳文"}); got != "訳文" {
		t.Fatalf("reporter reply = %q", got)
	}
	if got := feedbackReplyForReporter(feedbackReport{Reply: "原文"}); got != "原文" {
		t.Fatalf("fallback reply = %q", got)
	}
}

func TestTranslateFeedbackReply(t *testing.T) {
	orig := feedbackTranslator
	defer func() { feedbackTranslator = orig }()
	calls := 0
	feedbackTranslator = func(_ *Service, _ context.Context, text, locale string) string {
		calls++
		switch text {
		case "已修复":
			return "「修正しました」"
		case "もう日本語です":
			return "もう日本語です"
		}
		return ""
	}
	s := &Service{}
	ctx := context.Background()
	if tr, loc := s.translateFeedbackReply(ctx, "已修复", "ja-JP"); tr != "修正しました" || loc != "ja-JP" {
		t.Fatalf("translated %q %q", tr, loc)
	}
	if tr, loc := s.translateFeedbackReply(ctx, "もう日本語です", "ja-JP"); tr != "" || loc != "" {
		t.Fatalf("same text kept: %q %q", tr, loc)
	}
	if tr, _ := s.translateFeedbackReply(ctx, "LLM 挂了", "ja-JP"); tr != "" {
		t.Fatalf("failure stored: %q", tr)
	}
	before := calls
	if tr, _ := s.translateFeedbackReply(ctx, "已修复", "zh-CN"); tr != "" || calls != before {
		t.Fatalf("zh-CN reporter should skip LLM: %q calls=%d", tr, calls-before)
	}
	if tr, _ := s.translateFeedbackReply(ctx, "已修复", ""); tr != "" {
		t.Fatalf("unknown locale translated: %q", tr)
	}
}

func TestFeedbackReplyTranslationPostgres(t *testing.T) {
	db, ctx := openWorkerPostgres(t)
	defer db.Close()
	must := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	cleanup := func() {
		must(`DELETE FROM notifications WHERE recipient LIKE 'fbx_%'`)
		must(`DELETE FROM feedback_reports WHERE reporter LIKE 'fbx_%'`)
		must(`DELETE FROM settings WHERE key='feedback.settings'`)
		must(`DELETE FROM users WHERE username LIKE 'fbx_%'`)
	}
	cleanup()
	defer cleanup()
	for _, u := range []string{"fbx_ja", "fbx_zh", "fbx_owner"} {
		must(`INSERT INTO users (username, display_name, status) VALUES ($1,$1,'active')`, u)
	}
	must(`INSERT INTO settings (key, value) VALUES ('feedback.settings', '{"owners":["fbx_owner"]}'::jsonb)`)

	orig := feedbackTranslator
	defer func() { feedbackTranslator = orig }()
	feedbackTranslator = func(_ *Service, _ context.Context, text, locale string) string {
		return "[" + locale + "] " + text
	}
	svc := &Service{db: db, feed: NewSQLNotificationFeedStore(db)}
	call := func(method, path, user string, body any) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("X-JClaw-Username", user)
		req.Header.Set("X-JClaw-Roles", "member")
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		out := map[string]any{}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		if res.Code >= 300 {
			t.Fatalf("%s %s: %d %v", method, path, res.Code, out)
		}
		return out
	}
	create := func(user string, ctxMap map[string]any) string {
		out := call(http.MethodPost, "/api/feedback", user, map[string]any{"category": "suggestion", "description": "通知", "context": ctxMap})
		return out["item"].(map[string]any)["id"].(string)
	}
	jaID := create("fbx_ja", map[string]any{"locale": "ja-JP", "platform": "web"})
	item := call(http.MethodPatch, "/api/feedback/"+jaID, "fbx_owner", map[string]any{"status": "resolved", "reply": "已修复，请刷新"})["item"].(map[string]any)
	if item["reply"] != "已修复，请刷新" || item["reply_translated"] != "[ja-JP] 已修复，请刷新" || item["reply_locale"] != "ja-JP" {
		t.Fatalf("translated item: %v", item)
	}
	var payloadReply string
	if err := db.QueryRowContext(ctx, `SELECT payload->>'reply' FROM notifications WHERE recipient='fbx_ja' AND kind='feedback_updated' ORDER BY created_at DESC LIMIT 1`).Scan(&payloadReply); err != nil || payloadReply != "[ja-JP] 已修复，请刷新" {
		t.Fatalf("notification reply %q %v", payloadReply, err)
	}

	got := call(http.MethodGet, "/api/feedback/"+jaID, "fbx_ja", nil)["item"].(map[string]any)
	if got["reply"] != "[ja-JP] 已修复，请刷新" || got["reply_original"] != "已修复，请刷新" {
		t.Fatalf("reporter get: %v", got)
	}
	mine := call(http.MethodGet, "/api/feedback", "fbx_ja", nil)["items"].([]any)
	if len(mine) != 1 || mine[0].(map[string]any)["reply"] != "[ja-JP] 已修复，请刷新" {
		t.Fatalf("reporter list: %v", mine)
	}

	owner := call(http.MethodGet, "/api/feedback/"+jaID, "fbx_owner", nil)["item"].(map[string]any)
	if owner["reply"] != "已修复，请刷新" || owner["reply_original"] != nil {
		t.Fatalf("owner get: %v", owner)
	}

	item = call(http.MethodPatch, "/api/feedback/"+jaID, "fbx_owner", map[string]any{"status": "closed"})["item"].(map[string]any)
	if item["reply_translated"] != "[ja-JP] 已修复，请刷新" {
		t.Fatalf("status-only change lost translation: %v", item)
	}

	item = call(http.MethodPatch, "/api/feedback/"+jaID, "fbx_owner", map[string]any{"reply": ""})["item"].(map[string]any)
	if _, ok := item["reply_translated"]; ok {
		t.Fatalf("cleared reply kept translation: %v", item)
	}

	zhID := create("fbx_zh", map[string]any{"platform": "ios"})
	item = call(http.MethodPatch, "/api/feedback/"+zhID, "fbx_owner", map[string]any{"reply": "好的"})["item"].(map[string]any)
	if _, ok := item["reply_translated"]; ok || !strings.Contains(item["reply"].(string), "好的") {
		t.Fatalf("no-locale reporter translated: %v", item)
	}
}
