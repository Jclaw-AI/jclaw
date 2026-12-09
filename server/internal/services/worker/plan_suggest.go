package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/llmcontrol"
)

func (s *Service) handlePlanSuggest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if _, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret); !ok {
		return
	}
	body := readOptionalJSONMap(r)
	field := strings.ToLower(strings.TrimSpace(stringFrom(body, "field")))
	title := strings.TrimSpace(stringFrom(body, "title"))
	desc := strings.TrimSpace(stringFrom(body, "description"))
	planKind := stringFrom(body, "plan_kind")

	if field != "" {
		if title == "" || (field != "deliverable" && field != "hours" && field != "quadrant") {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "suggestion": ""})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "suggestion": s.planSuggest(r.Context(), field, title, desc, planKind)})
		return
	}

	if title == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "suggestion": map[string]any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "suggestion": s.planSuggestBatch(r.Context(), title, desc, planKind, planSuggestFields(body["fields"]))})
}

var planSuggestAllFields = []string{"deliverable", "hours", "quadrant", "description"}

func planSuggestFields(value any) []string {
	list, ok := value.([]any)
	if !ok || len(list) == 0 {
		return planSuggestAllFields
	}
	known := map[string]bool{"deliverable": true, "hours": true, "quadrant": true, "description": true}
	out := []string{}
	seen := map[string]bool{}
	for _, it := range list {
		f := strings.ToLower(strings.TrimSpace(stringFromAny(it)))
		if known[f] && !seen[f] {
			out = append(out, f)
			seen[f] = true
		}
	}
	if len(out) == 0 {
		return planSuggestAllFields
	}
	return out
}

func (s *Service) planSuggestBatch(ctx context.Context, title, desc, planKind string, fields []string) map[string]any {
	fallback := planSuggestFallback(title, desc, planKind, fields)
	up, ok := s.planSuggestUpstream()
	if !ok {
		return fallback
	}
	want := map[string]bool{}
	for _, f := range fields {
		want[f] = true
	}
	var b strings.Builder
	b.WriteString("你是任务规划助手。根据计划的标题和说明,补全下列字段,严格只输出一个 JSON 对象(不要解释、不要 markdown 代码块、不要多余文字):\n")
	if want["deliverable"] {
		b.WriteString("- \"deliverable\": 交付物文案,一句话(20字内),产出凭证(如『XX报告』『XX功能上线』『XX数据表』)\n")
		b.WriteString("- \"deliverable_type\": 交付物类型,只能是 note(文字记录)|link(链接)|file(文件)|data(数据表) 之一\n")
	}
	if want["hours"] {
		b.WriteString("- \"hours\": 预计工时,数字(小时,可带 .5),不要单位\n")
	}
	if want["quadrant"] {
		b.WriteString("- \"quadrant\": 象限,只能是 core(核心事务·重要常规)|growth(增长投入·重要新事)|chore(日常杂务)|explore(探索尝试) 之一\n")
	}
	if want["description"] {
		b.WriteString("- \"description\": 规整后的说明,简洁清晰\n")
	}
	b.WriteString("标题:" + title + "\n说明:" + desc)
	if strings.TrimSpace(planKind) != "" {
		b.WriteString("\n类型:" + planKind)
	}

	parsed := extractJSONObject(s.callPlanLLM(ctx, up, b.String(), 600))
	out := map[string]any{}
	if parsed == nil {
		return fallback
	}
	if want["deliverable"] {
		if v := firstNonEmptyLine(stringFromAny(parsed["deliverable"]), 60); v != "" {
			out["deliverable"] = v
		}
		if dt := normalizeDeliverableType(stringFromAny(parsed["deliverable_type"])); dt != "" {
			out["deliverable_type"] = dt
		}
	}
	if want["hours"] {
		if h, ok := planHoursNumber(parsed["hours"]); ok {
			out["hours"] = h
		}
	}
	if want["quadrant"] {
		if q := normalizeQuadrantSuggestion(stringFromAny(parsed["quadrant"])); q != "" {
			out["quadrant"] = q
		}
	}
	if want["description"] {
		if v := strings.TrimSpace(stringFromAny(parsed["description"])); v != "" {
			out["description"] = v
		}
	}
	mergeMissingPlanSuggestion(out, fallback)
	return out
}

func (s *Service) planSuggest(ctx context.Context, field, title, desc, planKind string) string {
	fallback := planSuggestFieldFallback(field, title, desc, planKind)
	up, ok := s.planSuggestUpstream()
	if !ok {
		return fallback
	}
	var prompt string
	switch field {
	case "deliverable":
		prompt = "你是任务规划助手。根据计划的标题和说明,用一句话(20字内)给出最合适的「交付物」(产出凭证,如『XX报告』『XX功能上线』『XX数据表』)。只输出这句话,不要解释、不要引号。\n标题:" + title + "\n说明:" + desc
	case "hours":
		prompt = "根据计划的标题和说明,估算合理的「预计工时」(小时)。只输出一个数字(可带 .5),不要单位、不要文字。\n标题:" + title + "\n说明:" + desc
	case "quadrant":
		prompt = "判断这个计划属于哪个象限,只输出 core / growth / chore / explore 之一(core=核心事务·重要常规,growth=增长投入·重要新事,chore=日常杂务,explore=探索尝试)。不要解释。\n标题:" + title + "\n说明:" + desc + "\n类型:" + planKind
	default:
		return ""
	}
	reply := strings.TrimSpace(s.callPlanLLM(ctx, up, prompt, 200))
	if reply == "" {
		return fallback
	}
	switch field {
	case "hours":
		if v := firstNumberString(reply); v != "" {
			return v
		}
		return fallback
	case "quadrant":
		if v := normalizeQuadrantSuggestion(reply); v != "" {
			return v
		}
		return fallback
	default:
		if v := firstNonEmptyLine(reply, 60); v != "" {
			return v
		}
		return fallback
	}
}

type planLLMUpstream struct{ base, key, model string }

func (s *Service) planSuggestUpstream() (*planLLMUpstream, bool) {
	if binding, err := llmcontrol.Resolve(context.Background(), s.db, "decompose", "chat", "main"); err == nil && binding != nil {
		upstream := &planLLMUpstream{
			base:  strings.TrimSpace(binding.Primary.BaseURL),
			key:   strings.TrimSpace(binding.Primary.APIKey),
			model: strings.TrimSpace(binding.Primary.ModelKey),
		}
		if upstream.base != "" && upstream.model != "" {
			return upstream, true
		}
	}
	path := strings.TrimSpace(s.config.SettingsFile)
	if path == "" {
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	type sec struct {
		Base    string `json:"base"`
		Key     string `json:"key"`
		Model   string `json:"model"`
		Enabled *bool  `json:"enabled"`
	}
	var settings struct {
		LLM struct {
			Chat sec `json:"chat"`
			Main sec `json:"main"`
		} `json:"llm"`
	}
	if json.Unmarshal(raw, &settings) != nil {
		return nil, false
	}
	pick := settings.LLM.Main
	if c := settings.LLM.Chat; c.Enabled != nil && *c.Enabled && strings.TrimSpace(c.Base) != "" {
		pick = c
	}
	if pick.Enabled != nil && !*pick.Enabled {
		return nil, false
	}
	if strings.TrimSpace(pick.Base) == "" || strings.TrimSpace(pick.Model) == "" {
		return nil, false
	}
	return &planLLMUpstream{base: strings.TrimSpace(pick.Base), key: strings.TrimSpace(pick.Key), model: strings.TrimSpace(pick.Model)}, true
}

func planChatCompletionsURL(base string) string {
	target := strings.TrimRight(strings.TrimSpace(base), "/")
	if target == "" {
		return ""
	}
	if strings.HasSuffix(target, "/chat/completions") {
		return target
	}
	if strings.HasSuffix(target, "/v1") {
		return target + "/chat/completions"
	}
	return target + "/v1/chat/completions"
}

func (s *Service) callPlanLLM(ctx context.Context, up *planLLMUpstream, prompt string, maxTokens int) string {
	target := planChatCompletionsURL(up.base)
	if maxTokens <= 0 {
		maxTokens = 200
	}
	encoded, err := json.Marshal(map[string]any{
		"model":       up.model,
		"messages":    []map[string]any{{"role": "user", "content": prompt}},
		"max_tokens":  maxTokens,
		"temperature": 0.3,
	})
	if err != nil {
		return ""
	}

	llmTimeout := 20 * time.Second
	if est := time.Duration(maxTokens/40) * time.Second; est > llmTimeout {
		llmTimeout = est
	}
	if llmTimeout > 150*time.Second {
		llmTimeout = 150 * time.Second
	}
	ctx2, cancel := context.WithTimeout(ctx, llmTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx2, http.MethodPost, target, bytes.NewReader(encoded))
	if err != nil {
		log.Printf("plan llm: build request failed: %v", err)
		return ""
	}
	req.Header.Set("Content-Type", "application/json")
	if up.key != "" {
		req.Header.Set("Authorization", "Bearer "+up.key)
	}
	started := time.Now()
	res, err := (&http.Client{Timeout: llmTimeout + 2*time.Second}).Do(req)
	if err != nil {

		log.Printf("plan llm: request failed after %s (model=%s maxTokens=%d timeout=%s): %v", time.Since(started).Truncate(time.Millisecond), up.model, maxTokens, llmTimeout, err)
		return ""
	}
	defer res.Body.Close()
	rawBody, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		log.Printf("plan llm: upstream %d after %s (model=%s): %s", res.StatusCode, time.Since(started).Truncate(time.Millisecond), up.model, truncateForLog(string(rawBody), 300))
		return ""
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(rawBody, &out); err != nil {
		log.Printf("plan llm: decode failed after %s: %v body=%s", time.Since(started).Truncate(time.Millisecond), err, truncateForLog(string(rawBody), 300))
		return ""
	}
	if len(out.Choices) == 0 {
		log.Printf("plan llm: empty choices after %s body=%s", time.Since(started).Truncate(time.Millisecond), truncateForLog(string(rawBody), 300))
		return ""
	}
	content := out.Choices[0].Message.Content
	log.Printf("plan llm: ok in %s (model=%s maxTokens=%d completion=%d chars=%d)", time.Since(started).Truncate(time.Millisecond), up.model, maxTokens, out.Usage.CompletionTokens, len(content))
	return content
}

func truncateForLog(s string, n int) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

var planNumberRe = regexp.MustCompile(`[0-9]+(\.[0-9]+)?`)

func firstNumberString(s string) string {
	return planNumberRe.FindString(s)
}

func normalizeQuadrantSuggestion(s string) string {
	l := strings.ToLower(s)
	for _, q := range []string{"core", "growth", "chore", "explore"} {
		if strings.Contains(l, q) {
			return q
		}
	}
	return ""
}

func normalizeDeliverableType(s string) string {
	l := strings.ToLower(strings.TrimSpace(s))
	for _, t := range []string{"note", "link", "file", "data"} {
		if strings.Contains(l, t) {
			return t
		}
	}
	return ""
}

func planHoursNumber(v any) (float64, bool) {
	var f float64
	switch t := v.(type) {
	case float64:
		f = t
	case int:
		f = float64(t)
	case string:
		n := firstNumberString(t)
		if n == "" {
			return 0, false
		}
		parsed, err := strconv.ParseFloat(n, 64)
		if err != nil {
			return 0, false
		}
		f = parsed
	default:
		return 0, false
	}
	if f <= 0 || f > 1000 {
		return 0, false
	}
	return f, true
}

func planSuggestFallback(title, desc, planKind string, fields []string) map[string]any {
	want := map[string]bool{}
	for _, f := range fields {
		want[f] = true
	}
	out := map[string]any{}
	text := strings.TrimSpace(title)
	if strings.TrimSpace(desc) != "" {
		text += " " + strings.TrimSpace(desc)
	}
	lower := strings.ToLower(text)
	if want["deliverable"] {
		out["deliverable"] = fallbackDeliverable(title)
		out["deliverable_type"] = fallbackDeliverableType(lower)
	}
	if want["hours"] {
		out["hours"] = fallbackHours(lower)
	}
	if want["quadrant"] {
		out["quadrant"] = fallbackQuadrant(lower, planKind)
	}
	if want["description"] {
		out["description"] = fallbackDescription(title)
	}
	return out
}

func mergeMissingPlanSuggestion(out, fallback map[string]any) {
	for k, v := range fallback {
		if _, ok := out[k]; !ok {
			out[k] = v
		}
	}
}

func fallbackDeliverable(title string) string {
	clean := firstNonEmptyLine(title, 36)
	lower := strings.ToLower(clean)
	switch {
	case containsAny(lower, "电话", "通话", "call", "連絡", "電話"):
		return "电话沟通记录"
	case containsAny(lower, "会议", "会議", "meeting", "打合", "面谈", "面談"):
		return "会议纪要"
	case containsAny(lower, "数据", "表", "统计", "报表", "data", "集計"):
		return "数据整理表"
	case containsAny(lower, "测试", "test", "検証", "验证", "验收"):
		return "测试结果记录"
	case containsAny(lower, "修复", "bug", "问题", "障害", "不具合", "hotfix"):
		return "问题修复记录"
	case containsAny(lower, "方案", "计划", "設計", "设计", "proposal", "spec"):
		return "方案文档"
	case containsAny(lower, "报告", "汇报", "報告", "report"):
		return "工作报告"
	}
	if clean == "" {
		return "完成记录"
	}
	return firstNonEmptyLine(clean+"完成记录", 60)
}

func fallbackDeliverableType(lower string) string {
	switch {
	case containsAny(lower, "数据", "表", "统计", "报表", "data", "sheet", "集計"):
		return "data"
	case containsAny(lower, "链接", "url", "link"):
		return "link"
	case containsAny(lower, "文档", "文件", "附件", "pdf", "doc", "资料", "資料", "报告", "報告"):
		return "file"
	default:
		return "note"
	}
}

func fallbackHours(lower string) float64 {
	switch {
	case containsAny(lower, "电话", "通话", "确认", "联系", "跟进", "回复", "call"):
		return 0.5
	case containsAny(lower, "会议", "会議", "meeting", "面谈", "面談", "打合"):
		return 1
	case containsAny(lower, "整理", "测试", "验证", "文档", "报告", "汇报", "数据", "统计", "検証", "資料"):
		return 2
	case containsAny(lower, "开发", "实现", "修复", "排查", "设计", "調査", "调研", "design", "fix"):
		return 3
	case containsAny(lower, "上线", "发布", "迁移", "重构", "release", "migration", "refactor"):
		return 4
	default:
		return 1
	}
}

func fallbackQuadrant(lower, planKind string) string {
	switch {
	case containsAny(lower, "学习", "调研", "研究", "探索", "尝试", "实验", "検証", "investigate", "research"):
		return "explore"
	case containsAny(lower, "上线", "发布", "客户", "交付", "修复", "热修", "故障", "阻塞", "紧急", "重要", "release", "hotfix"):
		return "core"
	case containsAny(lower, "优化", "增长", "改进", "新增", "设计", "开发", "改善", "growth"):
		return "growth"
	case containsAny(lower, "电话", "通话", "确认", "整理", "例行", "日常", "回复", "call"):
		return "chore"
	}
	if strings.TrimSpace(planKind) == "initiative" {
		return "growth"
	}
	return "chore"
}

func fallbackDescription(title string) string {
	clean := firstNonEmptyLine(title, 60)
	if clean == "" {
		return "完成事项并记录结果。"
	}
	return "完成" + clean + "，记录关键结论和后续动作。"
}

func containsAny(s string, needles ...string) bool {
	for _, needle := range needles {
		if needle != "" && strings.Contains(s, strings.ToLower(needle)) {
			return true
		}
	}
	return false
}

func planSuggestFieldFallback(field, title, desc, planKind string) string {
	value := planSuggestFallback(title, desc, planKind, []string{field})[field]
	if text := stringFromAny(value); text != "" {
		return text
	}
	switch typed := value.(type) {
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case int:
		return strconv.Itoa(typed)
	default:
		return ""
	}
}

func extractJSONObject(reply string) map[string]any {
	for start := strings.IndexByte(reply, '{'); start >= 0; {
		depth := 0
		inString := false
		escape := false
		advanced := false
		for end := start; end < len(reply); end++ {
			c := reply[end]
			if inString {
				if escape {
					escape = false
					continue
				}
				if c == '\\' {
					escape = true
					continue
				}
				if c == '"' {
					inString = false
				}
				continue
			}
			switch c {
			case '"':
				inString = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					var m map[string]any
					if json.Unmarshal([]byte(reply[start:end+1]), &m) == nil {
						return m
					}
					next := strings.IndexByte(reply[start+1:], '{')
					if next < 0 {
						return nil
					}
					start += next + 1
					advanced = true
					break
				}
			}
		}
		if advanced {
			continue
		}
		next := strings.IndexByte(reply[start+1:], '{')
		if next < 0 {
			return nil
		}
		start += next + 1
	}
	return nil
}

func firstNonEmptyLine(s string, n int) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "「」\"'`"))
		if line == "" {
			continue
		}
		r := []rune(line)
		if len(r) > n {
			return string(r[:n])
		}
		return line
	}
	return ""
}
