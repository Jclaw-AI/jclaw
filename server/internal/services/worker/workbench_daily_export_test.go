package worker

import (
	"testing"
	"time"
)

func TestWorkbenchWorkDateConvertsToTokyo(t *testing.T) {
	shanghai, _ := time.LoadLocation("Asia/Shanghai")
	cases := []struct {
		name     string
		metadata map[string]any
		location *time.Location
		want     string
		ok       bool
	}{
		{"上海员工、只有 plan_date:上海零点 = 东京 01:00,同一天", map[string]any{"plan_date": "2026-10-09"}, shanghai, "2026-10-09", true},
		{"东京员工、只有 plan_date", map[string]any{"plan_date": "2026-10-09"}, workbenchDailyTokyo, "2026-10-09", true},
		{"上海 23:30 开始的时段 = 东京次日 00:30", map[string]any{"plan_date": "2026-10-09", "slot_start": "2026-10-09T23:30:00+08:00"}, shanghai, "2026-10-10", true},
		{"时段带 Z 也按东京换算", map[string]any{"plan_date": "2026-10-09", "slot_start": "2026-10-09T16:00:00Z"}, shanghai, "2026-10-10", true},
		{"没有 plan_date(本周待排)不进日任务", map[string]any{"week_of": "2026-10-05"}, shanghai, "", false},
		{"plan_date 格式错", map[string]any{"plan_date": "2026/10/09"}, shanghai, "", false},
	}
	for _, c := range cases {
		got, ok := workbenchWorkDate(c.metadata, c.location)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: got %q %v, want %q %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestWorkbenchDailyStatus(t *testing.T) {
	cases := []struct {
		status   string
		metadata map[string]any
		want     string
	}{
		{"open", map[string]any{}, "planned"},
		{"accepted", map[string]any{}, "planned"},
		{"open", map[string]any{"started_at": "2026-10-09T10:00:00+09:00"}, "in_progress"},
		{"in_progress", map[string]any{}, "in_progress"},
		{"done", map[string]any{}, "completed"},
		{"cancelled", map[string]any{}, "cancelled"},
		{"declined", map[string]any{}, "cancelled"},
	}
	for _, c := range cases {
		if got := workbenchDailyStatus(c.status, c.metadata); got != c.want {
			t.Errorf("status=%s metadata=%v: got %s want %s", c.status, c.metadata, got, c.want)
		}
	}
}

func TestWorkbenchDailyRefsValidation(t *testing.T) {
	issues, evidence := workbenchDailyRefs(map[string]any{
		"issue_refs": []any{
			map[string]any{"repository": "api-server", "number": float64(1771)},
			map[string]any{"repository": "https://api.github.com/x", "number": float64(1)},
			map[string]any{"repository": "api-server", "number": float64(0)},
		},
		"evidence": []any{
			map[string]any{"kind": "pr", "repository": "api-server", "number": float64(1772)},
			map[string]any{"kind": "commit", "repository": "api-server", "sha": "0123456789abcdef0123456789abcdef01234567"},
			map[string]any{"kind": "commit", "repository": "api-server", "sha": "0123456"},
			map[string]any{"kind": "document", "title": "设计文档", "url": "https://example.com/doc"},
			map[string]any{"kind": "document", "title": "明文", "url": "http://example.com/doc"},
			map[string]any{"kind": "test", "repository": "api-server", "number": float64(37000000000)},
			map[string]any{"kind": "unknown", "repository": "api-server", "number": float64(1)},
		},
	})
	if len(issues) != 1 || issues[0]["number"] != int64(1771) {
		t.Errorf("issue_refs 只留合规的 1 条: %v", issues)
	}
	if len(evidence) != 4 {
		t.Errorf("evidence 只留合规的 4 条(pr/commit/document/test): %v", evidence)
	}
	if issues, evidence := workbenchDailyRefs(nil); issues == nil || evidence == nil || len(issues)+len(evidence) != 0 {
		t.Errorf("没有引用时给空数组(不是 null): %v %v", issues, evidence)
	}
}
