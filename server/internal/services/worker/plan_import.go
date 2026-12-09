package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

const planImportMaxItems = 300

type planImportItem struct {
	TargetUser    string  `json:"target_user"`
	Title         string  `json:"title"`
	Description   string  `json:"description,omitempty"`
	PlanDate      string  `json:"plan_date"`
	EstimateHours float64 `json:"estimate_hours,omitempty"`
	PlanKind      string  `json:"plan_kind,omitempty"`
	ValueLevel    string  `json:"value_level,omitempty"`
}

func (s *Service) planImportManagerScope(actor, roles string) (map[string]struct{}, bool) {
	if !s.isSelfPlanManager(context.Background(), actor, roles) {
		return nil, false
	}
	scope, _, err := s.teamVisibleUsernames(actor)
	if err != nil || scope == nil {
		scope = map[string]struct{}{}
	}
	scope[normalizeUsername(actor)] = struct{}{}
	return scope, true
}

func weekdayDates(weekOf string) []map[string]string {
	monday, ok := mondayOfISOWeek(weekOf)
	if !ok {
		return nil
	}
	names := []string{"周一", "周二", "周三", "周四", "周五", "周六", "周日"}
	out := make([]map[string]string, 0, 7)
	for i := 0; i < 7; i++ {
		out = append(out, map[string]string{
			"date":    monday.AddDate(0, 0, i).Format("2006-01-02"),
			"weekday": names[i],
		})
	}
	return out
}

func (s *Service) handlePlanParseImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	actor := normalizeUsername(identity.Username)
	scope, isManager := s.planImportManagerScope(actor, identity.Roles)
	if !isManager {
		writeJSON(w, http.StatusOK, map[string]any{"error": "仅部长/社长可批量导入计划"})
		return
	}
	body := readOptionalJSONMap(r)
	weekOf := normalizeWeekOfKey(stringFrom(body, "week_of"))
	text := strings.TrimSpace(stringFrom(body, "text"))
	if weekOf == "" || text == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "week_of / text 必填"})
		return
	}
	dates := weekdayDates(weekOf)
	if len(dates) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "week_of 无法解析"})
		return
	}
	roster := s.planImportRoster(scope)
	if len(roster) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "你的管辖范围内没有可排计划的成员"})
		return
	}
	items, warn, parsedBy := s.planImportParse(r.Context(), text, weekOf, dates, roster)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"week_of":   weekOf,
		"items":     items,
		"roster":    roster,
		"warning":   warn,
		"count":     len(items),
		"parsed_by": parsedBy,
	})
}

func (s *Service) planImportRoster(scope map[string]struct{}) []map[string]string {
	employees, err := s.loadWorkerEmployees()
	if err != nil || len(employees) == 0 {
		return nil
	}
	out := make([]map[string]string, 0, len(scope))
	for uname := range scope {
		rec := employees[normalizeUsername(uname)]
		if rec == nil || explicitFalseAny(rec["active"]) || strings.EqualFold(stringFromAny(rec["role"]), "bot") {
			continue
		}
		out = append(out, map[string]string{
			"username":     normalizeUsername(uname),
			"display_name": firstString(stringFromAny(rec["display_name"]), normalizeUsername(uname)),
			"department":   stringFromAny(rec["department"]),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["username"] < out[j]["username"] })
	return out
}

func (s *Service) planImportParse(ctx context.Context, text, weekOf string, dates []map[string]string, roster []map[string]string) ([]planImportItem, string, string) {
	local := parsePlanTextLocally(text, dates, roster)
	if up, ok := s.planSuggestUpstream(); ok {
		if items, warn := s.planImportParseLLM(ctx, up, text, dates, roster); len(items) > 0 {
			return items, warn, "llm"
		}
	}
	if len(local) == 0 {
		return nil, "没能识别出任何任务行,请确认文本里有「人名」和「任务」" +
			"(例如:先写一行人名,下一行写日期,再每行一个任务,可带 4H 这样的工时)。", "local"
	}
	warn := "已用本地规则解析(未配置 AI 或 AI 未返回),请在预览里核对成员/日期/工时。"
	missing := 0
	for _, it := range local {
		if it.TargetUser == "" || it.PlanDate == "" {
			missing++
		}
	}
	if missing > 0 {
		warn += fmt.Sprintf("其中 %d 条没识别出成员或日期,请在预览里补齐。", missing)
	}
	return local, warn, "local"
}

func (s *Service) planImportParseLLM(ctx context.Context, up *planLLMUpstream, text string, dates []map[string]string, roster []map[string]string) ([]planImportItem, string) {
	rosterLines := make([]string, 0, len(roster))
	validUser := map[string]bool{}
	for _, m := range roster {
		rosterLines = append(rosterLines, fmt.Sprintf("- %s（%s，%s）", m["username"], m["display_name"], m["department"]))
		validUser[m["username"]] = true
	}
	dateLines := make([]string, 0, len(dates))
	validDate := map[string]bool{}
	for _, d := range dates {
		dateLines = append(dateLines, fmt.Sprintf("- %s = %s", d["weekday"], d["date"]))
		validDate[d["date"]] = true
	}
	var b strings.Builder
	b.WriteString("你是计划录入助手。把下面这段「一周工作安排」文本，解析成结构化的计划条目。\n\n")
	b.WriteString("【成员名册】只能用这里的 username（中文名/昵称要映射到对应 username；映射不出的成员跳过）：\n")
	b.WriteString(strings.Join(rosterLines, "\n"))
	b.WriteString("\n\n【本周日期】plan_date 只能取这些（把 周一/周二…/明天 等映射成具体日期）：\n")
	b.WriteString(strings.Join(dateLines, "\n"))
	b.WriteString("\n\n【输出格式】严格输出 JSON，形如：\n")
	b.WriteString(`{"items":[{"target_user":"<username>","plan_date":"YYYY-MM-DD","title":"任务标题","description":"任务的详细要求/注意事项(可多行,保留原文编号与换行,JSON 里用 \n 换行)","estimate_hours":2,"plan_kind":"routine","value_level":"normal"}]}`)
	b.WriteString("\n规则：title 简洁；estimate_hours 是数字(小时)，估不出给 1；plan_kind 取 routine(日常)或 initiative(专项)；value_level 取 high 或 normal；")
	b.WriteString("target_user 必须是名册里的 username；plan_date 必须是本周日期之一；只输出 JSON，不要解释。\n")

	b.WriteString("【description(说明)——必须认真填,不要偷懒】\n")
	b.WriteString("1) 任务标题下面的要求、注意事项、交付方式/交给谁、设备申请、备注、条件说明等所有细节，一律原样收进该条的 description；\n")
	b.WriteString("2) 保留原文的换行与编号(1 2 3 / ①②③ / - 等)，在 JSON 字符串里用 \\n 表示换行；不要总结、不要压缩、不要改写、不要丢句子；\n")
	b.WriteString("3) 只有「人名 / 日期 / 工时」这类结构信息不进 description(它们已经有各自字段)；除此之外的正文都要进；\n")
	b.WriteString("4) 归属判定：一段要求若缩进在某条任务下面、或紧跟其后、或写着「要求：」「注意：」「备注：」「说明：」，就归给紧邻其上的那条任务；\n")
	b.WriteString("5) 若一段要求明显是当天(或该成员)所有任务的共同要求，就归给当天第一条任务的 description，不要重复写进每条；\n")
	b.WriteString("6) 确实没有任何说明文字的任务，description 留空字符串。\n\n")
	b.WriteString("【待解析文本】\n")
	b.WriteString(text)

	parsed := extractJSONObject(s.callPlanLLM(ctx, up, b.String(), 4000))
	rawItems, _ := parsed["items"].([]any)
	if len(rawItems) == 0 {
		return nil, ""
	}
	out := make([]planImportItem, 0, len(rawItems))
	dropped := 0
	for _, ri := range rawItems {
		m, _ := ri.(map[string]any)
		if m == nil {
			continue
		}
		it := planImportItem{
			TargetUser:    normalizeUsername(stringFromAny(m["target_user"])),
			Title:         strings.TrimSpace(stringFromAny(m["title"])),
			Description:   planImportDescription(m["description"]),
			PlanDate:      strings.TrimSpace(stringFromAny(m["plan_date"])),
			EstimateHours: numFromAny(m["estimate_hours"]),
			PlanKind:      normalizePlanKind(stringFromAny(m["plan_kind"])),
			ValueLevel:    strings.ToLower(strings.TrimSpace(stringFromAny(m["value_level"]))),
		}
		if it.Title == "" || !validUser[it.TargetUser] || !validDate[it.PlanDate] {
			dropped++
			continue
		}
		if it.EstimateHours <= 0 {
			it.EstimateHours = planTimelineDefaultHours
		}
		if it.ValueLevel != "high" {
			it.ValueLevel = "normal"
		}
		out = append(out, it)
		if len(out) >= planImportMaxItems {
			break
		}
	}
	warn := ""
	if dropped > 0 {
		warn = fmt.Sprintf("有 %d 条没能对上成员或日期，已跳过；可在预览里手动补。", dropped)
	}
	return out, warn
}

func (s *Service) handlePlanInsertBatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	actor := normalizeUsername(identity.Username)
	scope, isManager := s.planImportManagerScope(actor, identity.Roles)
	if !isManager {
		writeJSON(w, http.StatusOK, map[string]any{"error": "仅部长/社长可批量排计划"})
		return
	}
	body := readOptionalJSONMap(r)
	weekOf := normalizeWeekOfKey(stringFrom(body, "week_of"))
	reason := strings.TrimSpace(stringFrom(body, "reason"))
	rawItems, _ := body["items"].([]any)
	if weekOf == "" || len(rawItems) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "week_of / items 必填"})
		return
	}
	if len(rawItems) > planImportMaxItems {
		writeJSON(w, http.StatusOK, map[string]any{"error": fmt.Sprintf("一次最多导入 %d 条", planImportMaxItems)})
		return
	}
	validDate := map[string]bool{}
	for _, d := range weekdayDates(weekOf) {
		validDate[d["date"]] = true
	}
	created := 0
	skipped := []map[string]any{}
	perTargetTitles := map[string][]string{}
	perTargetDates := map[string]map[string]struct{}{}
	for i, ri := range rawItems {
		m, _ := ri.(map[string]any)
		if m == nil {
			skipped = append(skipped, map[string]any{"index": i, "reason": "格式错误"})
			continue
		}
		target := normalizeUsername(stringFromAny(m["target_user"]))
		title := strings.TrimSpace(stringFromAny(m["title"]))
		planDate := strings.TrimSpace(stringFromAny(m["plan_date"]))
		if target == "" || title == "" {
			skipped = append(skipped, map[string]any{"index": i, "reason": "target_user / title 为空"})
			continue
		}
		if _, inScope := scope[target]; !inScope {
			skipped = append(skipped, map[string]any{"index": i, "target": target, "reason": "不在你的管辖范围"})
			continue
		}
		if planDate != "" && !validDate[planDate] {
			skipped = append(skipped, map[string]any{"index": i, "target": target, "reason": "plan_date 不在本周"})
			continue
		}
		planKind := normalizePlanKind(stringFromAny(m["plan_kind"]))
		valueLevel := firstString(strings.ToLower(strings.TrimSpace(stringFromAny(m["value_level"]))), "normal")
		if valueLevel != "high" {
			valueLevel = "normal"
		}
		hours := numFromAny(m["estimate_hours"])
		if hours <= 0 {
			hours = planTimelineDefaultHours
		}
		importMeta := map[string]any{
			"source":           "assigned",
			"assignees":        []any{target},
			"plan_kind":        planKind,
			"value_level":      valueLevel,
			"quadrant":         planQuadrant(planKind, valueLevel),
			"estimate_hours":   hours,
			"week_of":          weekOf,
			"plan_date":        planDate,
			"plan_status":      "approved",
			"deliverable_type": firstString(strings.TrimSpace(stringFromAny(m["deliverable_type"])), "note"),
			"inserted_by":      actor,
			"insert_reason":    reason,
			"import_batch":     true,
		}
		planAutoStartMeta(importMeta, nil, target, time.Now())
		rec, err := s.createTaskWithVoiceReminders(r.Context(), TaskRecord{
			Title:       title,
			Description: planImportDescription(m["description"]),
			Status:      "open",
			Priority:    "normal",
			Creator:     actor,
			Assignee:    target,
			Metadata:    importMeta,
		}, identity.Roles)
		if err != nil {
			skipped = append(skipped, map[string]any{"index": i, "target": target, "reason": err.Error()})
			continue
		}
		_ = s.syncPlanRecurringTemplate(r.Context(), rec)
		s.recordTransition(r.Context(), rec.ID, actor, "insert", "", "approved", reason)
		perTargetTitles[target] = append(perTargetTitles[target], title)
		if planDate != "" {
			if perTargetDates[target] == nil {
				perTargetDates[target] = map[string]struct{}{}
			}
			perTargetDates[target][planDate] = struct{}{}
		}
		created++
	}

	now := time.Now().UTC()
	targets := make([]string, 0, len(perTargetTitles))
	for target := range perTargetTitles {
		targets = append(targets, target)
	}
	sort.Strings(targets)
	for _, target := range targets {
		titles := perTargetTitles[target]
		if len(perTargetDates[target]) == 0 {
			s.recomputePlanTimeline(r.Context(), target, now, nil)
		} else {
			dates := make([]string, 0, len(perTargetDates[target]))
			for d := range perTargetDates[target] {
				dates = append(dates, d)
			}
			sort.Strings(dates)
			for _, d := range dates {
				if t, err := time.ParseInLocation("2006-01-02", d, workerLocation()); err == nil {
					s.recomputePlanTimeline(r.Context(), target, t, nil)
				}
			}
		}
		s.recordFeed(r.Context(), FeedNotification{
			Recipients: []string{target},
			Kind:       feedPlanInserted,
			Title:      feedTitleKey(feedPlanInserted),
			RefType:    "digest",
			RefID:      "plan_import:" + target + ":" + weekOf,
			Actor:      actor,

			Payload: map[string]any{"actor": actor, "week_of": weekOf, "count": len(titles), "titles": strings.Join(titles, "、"),
				"task_title": planImportTitleSummary(titles), "url": "/workbench-next/?tab=tasks"},
			DedupeKey: "plan_import:" + actor + ":" + target + ":" + weekOf + ":" + now.Format("150405"),
			Push: &PushPayload{
				Title: "主管给你安排了本周计划",
				Body:  fmt.Sprintf("新增 %d 项(%s)", len(titles), weekOf),
				Kind:  "task-assigned", URL: "/workbench-next/?tab=tasks",
				Tag: "plan-import-" + target + "-" + weekOf, Sound: "default", HighPriority: true,
				Data: map[string]any{"kind": "plan_inserted", "week_of": weekOf, "actor": actor},
			},
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"week_of": weekOf,
		"created": created,
		"skipped": skipped,
		"targets": len(targets),
	})
}

func planImportDescription(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.Trim(typed, " \t\r\n")
	case []any:
		lines := make([]string, 0, len(typed))
		for _, one := range typed {
			if s := strings.Trim(stringFromAny(one), " \t\r"); s != "" {
				lines = append(lines, s)
			}
		}
		return strings.Join(lines, "\n")
	default:
		return ""
	}
}

func decodePlanImportItems(raw []byte) ([]planImportItem, error) {
	var wrapper struct {
		Items []planImportItem `json:"items"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return nil, err
	}
	return wrapper.Items, nil
}

func planImportTitleSummary(titles []string) string {
	clean := []string{}
	for _, t := range titles {
		if t = strings.TrimSpace(t); t != "" {
			clean = append(clean, t)
		}
	}
	switch {
	case len(clean) == 0:
		return ""
	case len(clean) <= 3:
		return strings.Join(clean, "、")
	}
	return strings.Join(clean[:3], "、") + "…"
}
