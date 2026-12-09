package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestWeekdayDates(t *testing.T) {

	d := weekdayDates("2026-W30")
	if len(d) != 7 {
		t.Fatalf("weekdayDates 返回 %d 天,want 7", len(d))
	}
	if d[0]["date"] != "2026-07-20" || d[0]["weekday"] != "周一" {
		t.Fatalf("周一=%v want 2026-07-20", d[0])
	}
	if d[6]["date"] != "2026-07-26" || d[6]["weekday"] != "周日" {
		t.Fatalf("周日=%v want 2026-07-26", d[6])
	}
	if got := weekdayDates("garbage"); got != nil {
		t.Fatalf("非法 week 应返回 nil,got %v", got)
	}
}

func TestDecodePlanImportItems(t *testing.T) {
	raw := []byte(`{"items":[
		{"target_user":"Alice","plan_date":"2026-07-20","title":"写周报","estimate_hours":2,"plan_kind":"routine","value_level":"normal"},
		{"target_user":"bob","plan_date":"2026-07-21","title":"客户拜访","estimate_hours":3,"value_level":"high"}
	]}`)
	items, err := decodePlanImportItems(raw)
	if err != nil {
		t.Fatalf("decode err: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items want 2", len(items))
	}
	if items[0].TargetUser != "Alice" || items[0].Title != "写周报" || items[0].EstimateHours != 2 {
		t.Fatalf("item0 wrong: %+v", items[0])
	}
	if items[1].ValueLevel != "high" || items[1].PlanDate != "2026-07-21" {
		t.Fatalf("item1 wrong: %+v", items[1])
	}
}

func TestDecodePlanImportItemsKeepsMultilineDescription(t *testing.T) {
	raw := []byte(`{"items":[{"target_user":"lin","plan_date":"2026-07-20","title":"物件资料整理",` +
		`"description":"\n拍攝要求：1大版街道街景 2物件周邊配套設施\n4所拍資料按照日期和盤紙交給AI部陳先生\n如果當日未能完成，請備注説明原因。\n","estimate_hours":4}]}`)
	items, err := decodePlanImportItems(raw)
	if err != nil {
		t.Fatalf("decode err: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d items want 1", len(items))
	}
	got := planImportDescription(items[0].Description)
	if strings.Count(got, "\n") != 2 {
		t.Fatalf("换行被吃掉了,description=%q", got)
	}
	if !strings.HasPrefix(got, "拍攝要求：") || !strings.HasSuffix(got, "請備注説明原因。") {
		t.Fatalf("首尾空白未 Trim 或正文被改写,description=%q", got)
	}
	if !strings.Contains(got, "4所拍資料按照日期和盤紙交給AI部陳先生") {
		t.Fatalf("原文编号行丢失,description=%q", got)
	}
}

func TestPlanImportDescriptionNormalizes(t *testing.T) {
	if got := planImportDescription("  拍摄要求：\n1 街景\n2 周边  "); got != "拍摄要求：\n1 街景\n2 周边" {
		t.Fatalf("string 归一错: %q", got)
	}
	if got := planImportDescription([]any{"拍摄要求：", "1 街景", "", "2 周边"}); got != "拍摄要求：\n1 街景\n2 周边" {
		t.Fatalf("[]any 归一错: %q", got)
	}
	if got := planImportDescription(nil); got != "" {
		t.Fatalf("nil 应为空,got %q", got)
	}
	if got := planImportDescription(12); got != "" {
		t.Fatalf("非字符串应为空,got %q", got)
	}
}

func TestPlanInsertBatchPersistsDescription(t *testing.T) {
	svc := newPoolTestService(t)
	desc := "拍攝要求：1大版街道街景 2物件周邊配套設施\n如果當日未能完成，請備注説明原因。"
	body, err := json.Marshal(map[string]any{
		"week_of": "2026-W30",
		"reason":  "AI 周计划导入",
		"items": []map[string]any{
			{"target_user": "kimura", "plan_date": "2026-07-20", "title": "物件资料整理",
				"description": desc, "estimate_hours": 4, "plan_kind": "routine", "value_level": "normal"},
			{"target_user": "dora", "plan_date": "2026-07-21", "title": "营业会议", "estimate_hours": 1},
		},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	resp := poolDo(t, svc, http.MethodPost, "/api/plan/insert-batch", string(body), "tanaka", "manager")
	if e := stringFromAny(resp["error"]); e != "" {
		t.Fatalf("insert-batch error: %s (resp=%v)", e, resp)
	}
	if n := numFromAny(resp["created"]); n != 2 {
		t.Fatalf("created=%v want 2 (resp=%v)", resp["created"], resp)
	}
	tasks, err := svc.tasks.List(context.Background(), TaskFilter{})
	if err != nil {
		t.Fatalf("list tasks: %v", err)
	}
	var found *TaskRecord
	for i := range tasks {
		if tasks[i].Title == "物件资料整理" {
			found = &tasks[i]
		}
	}
	if found == nil {
		t.Fatalf("没找到导入的任务,tasks=%d", len(tasks))
	}
	if found.Description != desc {
		t.Fatalf("description 没落库或被改写:\ngot  %q\nwant %q", found.Description, desc)
	}
}
