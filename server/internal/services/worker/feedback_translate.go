package worker

import (
	"context"
	"strings"
	"unicode"
)

var feedbackTranslator = func(s *Service, ctx context.Context, text, locale string) string {
	up, ok := s.planSuggestUpstream()
	if !ok {
		return ""
	}
	return s.callPlanLLM(ctx, up, feedbackTranslatePrompt(text, locale), 1500)
}

func feedbackTranslatePrompt(text, locale string) string {
	return "你是翻译引擎。把下面这段「问题反馈的处理回复」翻译成" + feedbackLocaleName(locale) +
		"，语气礼貌自然，保留人名、产品名、按钮名称和「」里的原文界面文字。" +
		"如果原文已经是" + feedbackLocaleName(locale) + "，原样输出原文。只输出译文本身，不要解释、不要加引号。\n\n" + text
}

func feedbackLocaleName(locale string) string {
	switch locale {
	case "ja-JP":
		return "日语"
	case "en-US":
		return "英语"
	case "zh-TW":
		return "繁体中文"
	}
	return "简体中文"
}

func feedbackReporterLocale(item feedbackReport) string {
	return normalizeNotifLocale(stringFromAny(item.Context["locale"]))
}

func feedbackLikelySameLanguage(text, locale string) bool {
	if locale != "zh-CN" {
		return false
	}
	han := 0
	for _, r := range text {
		if unicode.In(r, unicode.Hiragana, unicode.Katakana) {
			return false
		}
		if unicode.Is(unicode.Han, r) {
			han++
		}
	}
	return han > 0
}

func (s *Service) translateFeedbackReply(ctx context.Context, reply, locale string) (string, string) {
	reply = strings.TrimSpace(reply)
	if reply == "" || locale == "" || feedbackLikelySameLanguage(reply, locale) {
		return "", ""
	}
	out := strings.TrimSpace(feedbackTranslator(s, ctx, reply, locale))
	out = stripWrappingQuotes(out)
	if out == "" || feedbackSameText(out, reply) {
		return "", ""
	}
	if r := []rune(out); len(r) > feedbackMaxTranslated {
		out = string(r[:feedbackMaxTranslated])
	}
	return out, locale
}

const feedbackMaxTranslated = 4000

func stripWrappingQuotes(s string) string {
	s = strings.TrimSpace(s)
	for _, pair := range [][2]string{{"\"", "\""}, {"“", "”"}, {"「", "」"}} {
		inner := strings.TrimSuffix(strings.TrimPrefix(s, pair[0]), pair[1])
		if len(inner)+len(pair[0])+len(pair[1]) == len(s) && !strings.ContainsAny(inner, pair[0]+pair[1]) {
			return strings.TrimSpace(inner)
		}
	}
	return s
}

func feedbackSameText(a, b string) bool {
	return strings.Join(strings.Fields(a), " ") == strings.Join(strings.Fields(b), " ")
}

func feedbackReplyForReporter(item feedbackReport) string {
	if strings.TrimSpace(item.ReplyTranslated) != "" {
		return item.ReplyTranslated
	}
	return item.Reply
}

func feedbackForReporterView(item feedbackReport) feedbackReport {
	if strings.TrimSpace(item.ReplyTranslated) == "" {
		return item
	}
	item.ReplyOriginal = item.Reply
	item.Reply = item.ReplyTranslated
	return item
}
