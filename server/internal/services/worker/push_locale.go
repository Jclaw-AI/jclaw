package worker

import (
	"context"
	"strings"
)

type PushText struct {
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
}

var notifPushExtraLocales = []string{"zh-TW", "ja-JP", "en-US"}

func pushLocaleForDevice(raw string) string {
	if loc := normalizeNotifLocale(raw); loc != "" {
		return loc
	}
	return notifDefaultLocale
}

func localizePushPayload(payload PushPayload, locale string) PushPayload {
	if len(payload.Localized) == 0 {
		return payload
	}
	text, ok := payload.Localized[locale]
	if !ok || strings.TrimSpace(text.Title) == "" {
		return payload
	}
	payload.Title = text.Title
	payload.Body = text.Body
	return payload
}

func renderPushTexts(render func(locale string) (PushText, bool)) map[string]PushText {
	out := map[string]PushText{}
	for _, loc := range notifPushExtraLocales {
		if text, ok := render(loc); ok && strings.TrimSpace(text.Title) != "" {
			out[loc] = text
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func renderFeedPushText(dc *feedDecorationContext, locale string, item NotificationFeedItem) (PushText, bool) {
	if !strings.HasPrefix(item.Title, "notif.") {
		return PushText{}, false
	}
	params := dc.notifTextParams(locale, item)
	if hours := params["estimate_hours"]; hours != "" && hours != "0" {
		params["hours_label"], _ = notifText(locale, "notif.push.hours_label", map[string]string{"hours": hours})
	}
	var text PushText
	if title, ok := notifText(locale, "notif.push."+item.Kind+".title", params); ok && title != "" {
		body, _ := notifText(locale, "notif.push."+item.Kind+".body", params)
		text = PushText{Title: title, Body: body}
	} else {
		title, body, titleKey, _ := dc.renderNotifText(locale, item)
		if _, ok := notifText(locale, titleKey, nil); !ok {
			return PushText{}, false
		}
		text = PushText{Title: title, Body: body}
	}

	if n := params["converged_notification_count"]; n != "" && n != "0" {
		if suffix, ok := notifText(locale, "notif.push.converged_suffix", map[string]string{"count": n}); ok {
			text.Body = strings.TrimSpace(text.Body + " " + suffix)
		}
	}
	return text, true
}

func feedPushItem(n FeedNotification) NotificationFeedItem {
	return NotificationFeedItem{Kind: n.Kind, Title: n.Title, Body: n.Body, RefType: n.RefType, RefID: n.RefID, Actor: n.Actor, Payload: n.Payload}
}

func (s *Service) localizeFeedPush(ctx context.Context, n FeedNotification, push PushPayload) PushPayload {
	if len(push.Localized) > 0 || !strings.HasPrefix(n.Title, "notif.") {
		return push
	}
	dc := &feedDecorationContext{names: s.userDisplayNames(ctx, true)}
	item := feedPushItem(n)
	push.Localized = renderPushTexts(func(locale string) (PushText, bool) {
		return renderFeedPushText(dc, locale, item)
	})
	return push
}

func keyedPushTexts(titleKey, bodyKey string, params map[string]string, rawBody string) map[string]PushText {
	return renderPushTexts(func(locale string) (PushText, bool) {
		title, ok := notifText(locale, titleKey, params)
		if !ok {
			return PushText{}, false
		}
		body := rawBody
		if bodyKey != "" {
			body, _ = notifText(locale, bodyKey, params)
		}
		return PushText{Title: title, Body: body}, true
	})
}

func convergedPushTexts(eventCount int) map[string]PushText {
	return keyedPushTexts("notif.push.converged.title", "notif.push.converged.body", map[string]string{"count": itoa(eventCount)}, "")
}

func localizeDispatchPush(body map[string]any, payload PushPayload) PushPayload {
	if given := dispatchLocalizedFromBody(body["localized"]); len(given) > 0 {
		payload.Localized = given
		return payload
	}
	data := mapFromBody(body["data"])
	zh := func(key string, params map[string]string) string {
		text, _ := notifText(notifDefaultLocale, key, params)
		return text
	}
	switch normalizeUsername(payload.Kind) {
	case "incoming-call":
		name := firstString(stringFrom(data, "caller_display"), stringFrom(data, "caller"), payload.Title)
		params := map[string]string{"name": name}
		if payload.Body == zh("notif.push.call.incoming.body", params) {
			payload.Localized = keyedPushTextsWithTitle(payload.Title, "notif.push.call.incoming.body", params)
		}
	case "call-missed":
		if payload.Title == zh("notif.push.call.missed.title", nil) {
			payload.Localized = keyedPushTexts("notif.push.call.missed.title", "", nil, payload.Body)
		}
	case "chat-message":
		if payload.Body == zh("notif.push.chat.attachment.body", nil) && strings.TrimSpace(stringFrom(data, "message")) == "" {
			payload.Localized = keyedPushTextsWithTitle(payload.Title, "notif.push.chat.attachment.body", nil)
		}
	}

	if len(payload.Localized) == 0 && strings.TrimSpace(stringFrom(body, "body")) == "" && strings.TrimSpace(stringFrom(data, "body")) == "" {
		payload.Localized = keyedPushTextsWithTitle(payload.Title, "notif.push.fallback.body", nil)
	}
	return payload
}

func keyedPushTextsWithTitle(title, bodyKey string, params map[string]string) map[string]PushText {
	return renderPushTexts(func(locale string) (PushText, bool) {
		body, ok := notifText(locale, bodyKey, params)
		return PushText{Title: title, Body: body}, ok
	})
}

func dispatchLocalizedFromBody(raw any) map[string]PushText {
	in := mapFromBody(raw)
	out := map[string]PushText{}
	for tag, value := range in {
		loc := normalizeNotifLocale(tag)
		if loc == "" || loc == notifDefaultLocale {
			continue
		}
		text := mapFromBody(value)
		if title := strings.TrimSpace(stringFrom(text, "title")); title != "" {
			out[loc] = PushText{Title: title, Body: stringFrom(text, "body")}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
