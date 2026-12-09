package worker

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

const notifDefaultLocale = "zh-CN"

func notifLocaleFromRequest(r *http.Request) string {
	if r == nil {
		return notifDefaultLocale
	}
	candidates := []string{r.URL.Query().Get("lang"), r.Header.Get("X-JClaw-Locale")}
	for _, part := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		tag, _, _ := strings.Cut(part, ";")
		candidates = append(candidates, tag)
	}
	for _, c := range candidates {
		if loc := normalizeNotifLocale(c); loc != "" {
			return loc
		}
	}
	return notifDefaultLocale
}

func normalizeNotifLocale(tag string) string {

	tag = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(tag)), "_", "-")
	if tag == "" {
		return ""
	}
	switch {
	case strings.HasPrefix(tag, "zh-tw"), strings.HasPrefix(tag, "zh-hant"), strings.HasPrefix(tag, "zh-hk"), strings.HasPrefix(tag, "zh-mo"):
		return "zh-TW"
	case strings.HasPrefix(tag, "zh"):
		return "zh-CN"
	case strings.HasPrefix(tag, "ja"):
		return "ja-JP"
	case strings.HasPrefix(tag, "en"):
		return "en-US"
	}
	return ""
}

func notifText(locale, key string, params map[string]string) (string, bool) {
	dict, ok := notifTexts[locale]
	if !ok {
		dict = notifTexts[notifDefaultLocale]
	}
	tpl, ok := dict[key]
	if !ok {

		if tpl, ok = notifTexts[notifDefaultLocale][key]; !ok {
			return "", false
		}
	}
	return strings.TrimSpace(interpolateNotifText(tpl, params)), true
}

func interpolateNotifText(tpl string, params map[string]string) string {
	var b strings.Builder
	for {
		start := strings.IndexByte(tpl, '{')
		if start < 0 {
			b.WriteString(tpl)
			break
		}
		end := strings.IndexByte(tpl[start:], '}')
		if end < 0 {
			b.WriteString(tpl)
			break
		}
		b.WriteString(tpl[:start])
		name := tpl[start+1 : start+end]
		if v, ok := params[name]; ok {
			b.WriteString(v)
		}
		tpl = tpl[start+end+1:]
	}

	out := b.String()
	for _, suffix := range []string{"：", ": ", "（）", "()", "()", " — ", "：（）"} {
		out = strings.TrimSuffix(out, suffix)
	}
	return out
}

func (dc *feedDecorationContext) notifTextParams(locale string, item NotificationFeedItem) map[string]string {
	params := map[string]string{}
	for k, v := range item.Payload {
		switch val := v.(type) {
		case nil:
		case string:
			params[k] = val
		case bool:
			params[k] = strconv.FormatBool(val)
		case float64:
			if val == float64(int64(val)) {
				params[k] = strconv.FormatInt(int64(val), 10)
			} else {
				params[k] = strconv.FormatFloat(val, 'f', -1, 64)
			}
		case int:
			params[k] = strconv.Itoa(val)
		case []any:
			lines := []string{}
			for _, x := range val {
				if s := strings.TrimSpace(stringFromAny(x)); s != "" {
					lines = append(lines, s)
				}
			}
			params[k] = strings.Join(lines, "\n")
		case []string:
			params[k] = strings.Join(val, "\n")
		default:
			params[k] = fmt.Sprint(val)
		}
	}
	if item.Actor != "" && params["actor"] == "" {
		params["actor"] = item.Actor
	}
	for _, key := range []string{"actor", "username", "target_assignee", "assignee", "by", "submitted_by"} {
		if raw := params[key]; raw != "" {
			params[key] = dc.displayName(raw)
		}
	}
	if params["assignee_name"] == "" && params["assignee"] != "" {
		params["assignee_name"] = params["assignee"]
	}
	if params["actor"] == "" {
		params["actor"], _ = notifText(locale, "notif.someone", nil)
	}
	if params["task_title"] == "" {
		params["task_title"] = firstNonEmpty(params["title"], mustNotifText(locale, "notif.untitledTask"))
	}
	if params["task_title"] != "" && params["title"] == "" {
		params["title"] = params["task_title"]
	}

	if item.RefType == "feedback" {
		if txt, ok := notifText(locale, "notif.feedback.status."+params["status"], nil); ok && params["status"] != "" {
			params["status_label"] = txt
		}
		if txt, ok := notifText(locale, "notif.feedback.category."+params["category"], nil); ok && params["category"] != "" {
			params["category_label"] = txt
		}
	}
	if params["name"] == "" {
		params["name"] = firstNonEmpty(params["alert"], params["rule"], params["title"], params["summary"])
	}
	if params["summary"] == "" {
		params["summary"] = firstNonEmpty(params["message"], params["detail"], params["reason"])
	}
	return params
}

func mustNotifText(locale, key string) string {
	txt, _ := notifText(locale, key, nil)
	return txt
}

func (dc *feedDecorationContext) renderNotifText(locale string, item NotificationFeedItem) (title, body, titleKey, bodyKey string) {
	params := dc.notifTextParams(locale, item)
	titleKey = feedTitleKey(item.Kind)
	if strings.HasPrefix(item.Title, "notif.") {
		titleKey = item.Title
	}
	bodyKey = strings.TrimSpace(item.Body)
	if bodyKey == "" || !strings.HasPrefix(bodyKey, "notif.") {
		bodyKey = strings.TrimSuffix(titleKey, ".title") + ".body"
	}
	title = item.Title
	if strings.HasPrefix(item.Title, "notif.") || item.Title == "" {
		if txt, ok := notifText(locale, titleKey, params); ok && txt != "" {
			title = txt
		} else {
			title = humanizeNotifKind(item.Kind)
		}
	}
	body = item.Body
	if strings.HasPrefix(item.Body, "notif.") || item.Body == "" {
		if txt, ok := notifText(locale, bodyKey, params); ok {
			body = txt
		} else {
			body = ""
		}
	}

	if strings.TrimSpace(body) == strings.TrimSpace(title) {
		body = ""
	}
	return title, body, titleKey, bodyKey
}

func humanizeNotifKind(kind string) string {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return "notification"
	}
	return strings.ReplaceAll(kind, "_", " ")
}
