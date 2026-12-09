package worker

import "testing"

func TestPlanSuggestFields(t *testing.T) {

	for _, v := range []any{nil, []any{}, "garbage", []any{"unknown", "xxx"}} {
		if got := planSuggestFields(v); len(got) != len(planSuggestAllFields) {
			t.Fatalf("planSuggestFields(%v) = %v, want all", v, got)
		}
	}

	got := planSuggestFields([]any{"hours", "hours", "quadrant", "bogus"})
	if len(got) != 2 || got[0] != "hours" || got[1] != "quadrant" {
		t.Fatalf("planSuggestFields subset = %v, want [hours quadrant]", got)
	}
}

func TestNormalizeDeliverableType(t *testing.T) {
	cases := map[string]string{
		"link": "link", "LINK": "link", "link(链接)": "link",
		"note": "note", "file": "file", "data": "data",
		"": "", "随便": "",
	}
	for in, want := range cases {
		if got := normalizeDeliverableType(in); got != want {
			t.Errorf("normalizeDeliverableType(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPlanHoursNumber(t *testing.T) {
	if h, ok := planHoursNumber(float64(3)); !ok || h != 3 {
		t.Errorf("float64(3) = %v,%v", h, ok)
	}
	if h, ok := planHoursNumber("约3.5小时"); !ok || h != 3.5 {
		t.Errorf("string 3.5 = %v,%v", h, ok)
	}
	for _, bad := range []any{float64(0), float64(-1), float64(2000), "无数字", nil, true} {
		if _, ok := planHoursNumber(bad); ok {
			t.Errorf("planHoursNumber(%v) should be invalid", bad)
		}
	}
}

func TestExtractJSONObject(t *testing.T) {
	if m := extractJSONObject("```json\n{\"a\":1,\"b\":\"x\"}\n```"); m == nil || m["b"] != "x" {
		t.Fatalf("fenced JSON not parsed: %v", m)
	}
	if m := extractJSONObject("前言 {\"quadrant\":\"growth\"} 后语"); m == nil || m["quadrant"] != "growth" {
		t.Fatalf("surrounded JSON not parsed: %v", m)
	}
	if m := extractJSONObject("先解释 {不是 JSON} 再给 {\"hours\":\"1.5\",\"description\":\"包含 { 花括号 } 的说明\"}"); m == nil || m["hours"] != "1.5" {
		t.Fatalf("second valid JSON not parsed: %v", m)
	}
	for _, bad := range []string{"", "no json here", "}{"} {
		if m := extractJSONObject(bad); m != nil {
			t.Errorf("extractJSONObject(%q) = %v, want nil", bad, m)
		}
	}
}

func TestPlanSuggestFallback(t *testing.T) {
	got := planSuggestFallback("打电话确认热修", "", "routine", []string{"deliverable", "hours", "quadrant", "description"})
	if got["deliverable"] != "电话沟通记录" {
		t.Fatalf("deliverable = %v, want phone record", got["deliverable"])
	}
	if got["hours"] != 0.5 {
		t.Fatalf("hours = %v, want 0.5", got["hours"])
	}
	if got["quadrant"] != "core" {
		t.Fatalf("quadrant = %v, want core", got["quadrant"])
	}
	if got["description"] == "" {
		t.Fatalf("description should be filled")
	}
	if got := planSuggestFieldFallback("hours", "打电话", "", "routine"); got != "0.5" {
		t.Fatalf("field fallback hours = %q, want 0.5", got)
	}
}
