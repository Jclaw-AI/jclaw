package chat

import (
	"regexp"
	"strings"
)

func legacyTaskCardFromMattermostPost(post mattermostPost) map[string]any {
	attachment := firstMattermostAttachment(post.Props)
	if len(attachment) == 0 {
		return nil
	}
	title := strings.TrimSpace(chatAnyString(attachment["title"]))
	body := strings.TrimSpace(chatAnyString(attachment["text"]))
	footer := strings.TrimSpace(chatAnyString(attachment["footer"]))
	source := strings.Join([]string{post.Message, title, body, footer}, "\n")
	if !looksLikeLegacyTaskCard(source) {
		return nil
	}
	phase := inferLegacyTaskCardPhase(source)
	state := "pending"
	if isLegacyTaskCardResolved(post.Message) {
		state = "resolved"
	}
	owner := inferLegacyTaskCardOwner(source)
	return map[string]any{
		"task_id":      nil,
		"task_url":     nil,
		"phase":        phase,
		"state":        state,
		"can_act":      false,
		"owner":        owner,
		"title":        title,
		"body":         stripLegacyTaskCardLegend(body),
		"footer":       stripLegacyTaskCardLegend(footer),
		"actions":      []string{},
		"needs_reason": false,
	}
}

func firstMattermostAttachment(props map[string]any) map[string]any {
	raw, ok := props["attachments"]
	if !ok {
		return nil
	}
	var first any
	switch attachments := raw.(type) {
	case []any:
		if len(attachments) == 0 {
			return nil
		}
		first = attachments[0]
	case []map[string]any:
		if len(attachments) == 0 {
			return nil
		}
		return attachments[0]
	default:
		return nil
	}
	attachment, _ := first.(map[string]any)
	return attachment
}

func looksLikeLegacyTaskCard(source string) bool {
	source = strings.TrimSpace(source)
	if source == "" {
		return false
	}
	patterns := []string{
		"时间片进度确认",
		"时间片追问",
		"时间片开始",
		"时间已到",
		"请立刻汇报",
		"较长时间无回复",
		"请确认是否接受",
		"临近截止",
		"已超期",
		"任务提醒",
	}
	for _, pattern := range patterns {
		if strings.Contains(source, pattern) {
			return true
		}
	}
	return false
}

func inferLegacyTaskCardPhase(source string) string {
	source = strings.TrimSpace(source)
	switch {
	case strings.Contains(source, "时间片开始") || strings.Contains(source, "已开始"):
		return "slot-start"
	case strings.Contains(source, "时间已到") || strings.Contains(source, "请立刻汇报最终状态"):
		return "slot-end"
	case strings.Contains(source, "较长时间无回复") || strings.Contains(source, "第 ") && strings.Contains(source, "次追问"):
		return "slot-nag"
	case strings.Contains(source, "原定") && (strings.Contains(source, "延迟") || strings.Contains(source, "仍未收到")):
		return "slot-postend"
	case strings.Contains(source, "已超期") || strings.Contains(source, "逾期"):
		return "overdue"
	case strings.Contains(source, "临近截止"):
		return "due-soon"
	case strings.Contains(source, "提醒"):
		return "reminder"
	default:
		return "stale"
	}
}

func inferLegacyTaskCardOwner(source string) string {
	match := regexp.MustCompile(`@([A-Za-z0-9._-]+)`).FindStringSubmatch(source)
	if len(match) < 2 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(match[1]))
}

func stripLegacyTaskCardLegend(text string) string {
	text = strings.TrimSpace(text)
	const divider = "━━━━━━━━━━━━━━━"
	if idx := strings.Index(text, divider); idx >= 0 {
		text = strings.TrimSpace(text[:idx])
	}
	return text
}

func isLegacyTaskCardResolved(message string) bool {
	message = strings.TrimSpace(message)
	return strings.HasPrefix(message, ":white_check_mark:") ||
		strings.HasPrefix(message, ":arrows_counterclockwise:") ||
		strings.HasPrefix(message, ":fast_forward:") ||
		strings.HasPrefix(message, ":construction:") ||
		strings.HasPrefix(message, ":warning:") ||
		strings.HasPrefix(message, ":alarm_clock:")
}
