package worker

import (
	"net/http"
	"strings"
	"testing"
)

func localTestDates() []map[string]string {
	names := []string{"周一", "周二", "周三", "周四", "周五", "周六", "周日"}
	days := []string{"2026-07-27", "2026-07-28", "2026-07-29", "2026-07-30", "2026-07-31", "2026-08-01", "2026-08-02"}
	out := make([]map[string]string, 0, 7)
	for i := range days {
		out = append(out, map[string]string{"date": days[i], "weekday": names[i]})
	}
	return out
}

func localTestRoster() []map[string]string {
	return []map[string]string{
		{"username": "min", "display_name": "ゆう", "department": "AI"},
		{"username": "linyue", "display_name": "林悦", "department": "营业"},
	}
}

func parseLocal(text string) []planImportItem {
	return parsePlanTextLocallyAt(text, localTestDates(), localTestRoster(), "2026-07-27")
}

func TestParsePlanTextLocallyUserSample(t *testing.T) {
	text := "ゆう\n" +
		"2026-07-27\n" +
		"1. 物件拍摄 · 4H\n" +
		"  拍攝要求：1大版街道街景2物件周邊配套設施，包括地鐵站，便利店公園等共用和商務服務設施.3房屋内部照片和視頻。4所拍資料按照日期和盤紙交給AI部陳先生。5如需要使用gopro設備請與AI部門或設計部門申請使用。\n" +
		"  如果當日未能完成，請備注説明原因。"
	items := parseLocal(text)
	if len(items) != 1 {
		t.Fatalf("want 1 item, got %d: %+v", len(items), items)
	}
	it := items[0]
	if it.TargetUser != "min" {
		t.Fatalf("target=%q want min", it.TargetUser)
	}
	if it.PlanDate != "2026-07-27" {
		t.Fatalf("plan_date=%q want 2026-07-27", it.PlanDate)
	}
	if it.Title != "物件拍摄" {
		t.Fatalf("title=%q want 物件拍摄(序号/工时/分隔符都要剥掉)", it.Title)
	}
	if it.EstimateHours != 4 {
		t.Fatalf("hours=%v want 4", it.EstimateHours)
	}
	if it.PlanKind != "routine" || it.ValueLevel != "normal" {
		t.Fatalf("kind/level=%q/%q want routine/normal", it.PlanKind, it.ValueLevel)
	}
	if strings.Count(it.Description, "\n") != 1 {
		t.Fatalf("说明必须两行用 \\n 连接,got %q", it.Description)
	}
	for _, must := range []string{
		"拍攝要求：1大版街道街景",
		"包括地鐵站，便利店公園等共用和商務服務設施",
		"4所拍資料按照日期和盤紙交給AI部陳先生",
		"5如需要使用gopro設備請與AI部門或設計部門申請使用",
		"如果當日未能完成，請備注説明原因。",
	} {
		if !strings.Contains(it.Description, must) {
			t.Fatalf("说明丢了 %q\ndescription=%q", must, it.Description)
		}
	}
}

func TestParsePlanTextLocallyDescPrefixWithoutIndent(t *testing.T) {
	text := "ゆう\n2026-07-28\n1. 物件拍摄 4H\n要求：按日期整理并交给AI部陳先生\n※ 未完成需备注原因\n"
	items := parseLocal(text)
	if len(items) != 1 {
		t.Fatalf("want 1 item, got %d: %+v", len(items), items)
	}
	if !strings.Contains(items[0].Description, "要求：按日期整理") ||
		!strings.Contains(items[0].Description, "※ 未完成需备注原因") {
		t.Fatalf("说明行没归到上一条任务,description=%q", items[0].Description)
	}
}

func TestParsePlanTextLocallyWeekdayMapping(t *testing.T) {
	items := parseLocal("ゆう\n周三\n物件拍摄 2H\n月曜日\n周报撰写 1H\n")
	if len(items) != 2 {
		t.Fatalf("want 2 items, got %d: %+v", len(items), items)
	}
	if items[0].PlanDate != "2026-07-29" {
		t.Fatalf("周三 → %q want 2026-07-29", items[0].PlanDate)
	}
	if items[1].PlanDate != "2026-07-27" {
		t.Fatalf("月曜日 → %q want 2026-07-27", items[1].PlanDate)
	}

	if items[1].Title != "周报撰写" {
		t.Fatalf("title=%q want 周报撰写", items[1].Title)
	}
}

func TestParsePlanTextLocallyInlineName(t *testing.T) {
	items := parseLocal("2026-07-30\n林悦 物件资料整理 4H\n【ゆう】客户回访 2h\n")
	if len(items) != 2 {
		t.Fatalf("want 2 items, got %d: %+v", len(items), items)
	}
	if items[0].TargetUser != "linyue" || items[0].Title != "物件资料整理" || items[0].EstimateHours != 4 {
		t.Fatalf("item0=%+v", items[0])
	}
	if items[1].TargetUser != "min" || items[1].Title != "客户回访" || items[1].EstimateHours != 2 {
		t.Fatalf("item1=%+v", items[1])
	}
	if items[0].PlanDate != "2026-07-30" {
		t.Fatalf("plan_date=%q want 2026-07-30", items[0].PlanDate)
	}
}

func TestParsePlanTextLocallyBareTaskList(t *testing.T) {
	items := parseLocal("物件资料整理\n客户回访\n周报撰写\n")
	if len(items) != 3 {
		t.Fatalf("want 3 items, got %d: %+v", len(items), items)
	}
	for i, it := range items {
		if it.TargetUser != "" || it.PlanDate != "" {
			t.Fatalf("item%d 不该凭空猜成员/日期: %+v", i, it)
		}
		if it.Title == "" || it.EstimateHours != planTimelineDefaultHours {
			t.Fatalf("item%d 标题/默认工时不对: %+v", i, it)
		}
	}
}

func TestParsePlanTextLocallyMarkerAndHoursVariants(t *testing.T) {
	items := parseLocal("ゆう\n2026-07-31\n1、物件A 2h\n①物件B（2h）\n- 物件C 1.5小时\n(2)物件D 3 時間\n・物件E\n")
	if len(items) != 5 {
		t.Fatalf("want 5 items, got %d: %+v", len(items), items)
	}
	wantTitle := []string{"物件A", "物件B", "物件C", "物件D", "物件E"}
	wantHours := []float64{2, 2, 1.5, 3, planTimelineDefaultHours}
	for i := range items {
		if items[i].Title != wantTitle[i] {
			t.Fatalf("item%d title=%q want %q", i, items[i].Title, wantTitle[i])
		}
		if items[i].EstimateHours != wantHours[i] {
			t.Fatalf("item%d hours=%v want %v", i, items[i].EstimateHours, wantHours[i])
		}
		if items[i].TargetUser != "min" || items[i].PlanDate != "2026-07-31" {
			t.Fatalf("item%d 上下文没继承: %+v", i, items[i])
		}
	}
}

func TestPlanLocalStripListPrefixKeepsDecimal(t *testing.T) {
	if got, marked := planLocalStripListPrefix("1.5小时 整理资料"); got != "1.5小时 整理资料" || marked {
		t.Fatalf("got %q marked=%v,小数被当序号剥了", got, marked)
	}
	if got, marked := planLocalStripListPrefix("1. 整理资料"); got != "整理资料" || !marked {
		t.Fatalf("got %q marked=%v", got, marked)
	}
}

func TestParsePlanTextLocallyEmpty(t *testing.T) {
	if got := parseLocal("   \n\n"); got != nil {
		t.Fatalf("空文本应为 nil,got %+v", got)
	}
	if got := parseLocal("要求：请注意安全\n※ 备注\n"); got != nil {
		t.Fatalf("只有说明行、没有任务 → 不该造无标题任务,got %+v", got)
	}
}

func TestPlanParseImportFallsBackToLocal(t *testing.T) {
	svc := newPoolTestService(t)
	body := `{"week_of":"2026-W31","text":"kimura\n2026-07-27\n1. 物件拍摄 · 4H\n  拍攝要求：按日期和盤紙交給AI部陳先生\ndora\n周三\n营业会议 1H\n"}`
	resp := poolDo(t, svc, http.MethodPost, "/api/plan/parse-import", body, "tanaka", "manager")
	if e := stringFromAny(resp["error"]); e != "" {
		t.Fatalf("parse-import error: %s (resp=%v)", e, resp)
	}
	if got := stringFromAny(resp["parsed_by"]); got != "local" {
		t.Fatalf("parsed_by=%q want local (resp=%v)", got, resp)
	}
	if n := numFromAny(resp["count"]); n != 2 {
		t.Fatalf("count=%v want 2 (resp=%v)", resp["count"], resp)
	}
	items, _ := resp["items"].([]any)
	first, _ := items[0].(map[string]any)
	if stringFromAny(first["target_user"]) != "kimura" || stringFromAny(first["plan_date"]) != "2026-07-27" {
		t.Fatalf("item0=%v", first)
	}
	if !strings.Contains(stringFromAny(first["description"]), "交給AI部陳先生") {
		t.Fatalf("说明没带上: %v", first)
	}
	second, _ := items[1].(map[string]any)
	if stringFromAny(second["target_user"]) != "dora" || stringFromAny(second["plan_date"]) != "2026-07-29" {
		t.Fatalf("item1=%v", second)
	}
	if !strings.Contains(stringFromAny(resp["warning"]), "本地规则") {
		t.Fatalf("warning 要说明走的是哪条路径,got %q", resp["warning"])
	}
}

func TestParsePlanTextLocallyCap(t *testing.T) {
	var b strings.Builder
	b.WriteString("ゆう\n2026-07-27\n")
	for i := 0; i < planImportMaxItems+50; i++ {
		b.WriteString("- 任务条目\n")
	}
	if got := len(parseLocal(b.String())); got != planImportMaxItems {
		t.Fatalf("got %d want %d", got, planImportMaxItems)
	}
}
