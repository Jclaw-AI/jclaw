package worker

import (
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
)

func TestDigestRoleClassification(t *testing.T) {
	all := map[string]orgscope.Employee{
		"aki":    {Username: "aki", Active: true, ReportsTo: ""},
		"tanaka": {Username: "tanaka", Active: true, ReportsTo: "aki"},
		"kimura": {Username: "kimura", Active: true, ReportsTo: "tanaka"},
		"zhaozy": {Username: "zhaozy", Active: true, ReportsTo: "tanaka"},
	}
	if r := digestRole(all["aki"], all); r != "boss" {
		t.Fatalf("aki role = %q want boss", r)
	}
	if r := digestRole(all["tanaka"], all); r != "manager" {
		t.Fatalf("tanaka role = %q want manager", r)
	}
	if r := digestRole(all["kimura"], all); r != "staff" {
		t.Fatalf("kimura role = %q want staff", r)
	}

	ceo := orgscope.Employee{Username: "x", Active: true, ReportsTo: "y", Role: "ceo member"}
	if r := digestRole(ceo, all); r != "boss" {
		t.Fatalf("ceo-token role = %q want boss", r)
	}
}

func TestDigestScopeManagerCoversSubtree(t *testing.T) {
	all := map[string]orgscope.Employee{
		"aki":    {Username: "aki", Active: true},
		"tanaka": {Username: "tanaka", Active: true, ReportsTo: "aki"},
		"kimura": {Username: "kimura", Active: true, ReportsTo: "tanaka"},
	}
	scope := digestScope(all["tanaka"], all, "manager")
	for _, u := range []string{"tanaka", "kimura"} {
		if _, ok := scope[u]; !ok {
			t.Fatalf("manager scope missing %s: %v", u, scope)
		}
	}
	if _, ok := scope["aki"]; ok {
		t.Fatalf("manager scope should not include boss aki")
	}
}

func TestBuildDigestBucketsAndManagerPayload(t *testing.T) {
	loc := workerLocation()
	now := time.Date(2026, 6, 23, 8, 0, 0, 0, loc)
	dayStart := time.Date(2026, 6, 23, 0, 0, 0, 0, loc)
	dayEnd := dayStart.Add(24 * time.Hour)
	planMeta := func(planDate string) map[string]any {
		return map[string]any{"plan_kind": "execute", "plan_status": "approved", "plan_date": planDate}
	}
	records := []TaskRecord{
		{ID: "t1", Title: "plan today", Status: "open", Assignee: "kimura", Metadata: planMeta("2026-06-23")},
		{ID: "t2", Title: "plan overdue", Status: "open", Assignee: "kimura", Metadata: planMeta("2026-06-22")},
		{ID: "t3", Title: "plan done today", Status: "done", Assignee: "kimura", CompletedAt: now.Add(-1 * time.Hour).Format(time.RFC3339), Metadata: planMeta("2026-06-23")},
		{ID: "legacy-due", Title: "legacy due today ignored", Status: "open", Assignee: "kimura", DueAt: now.Add(3 * time.Hour).Format(time.RFC3339)},
		{ID: "legacy-done", Title: "legacy done ignored", Status: "done", Assignee: "kimura", CompletedAt: now.Add(-30 * time.Minute).Format(time.RFC3339)},
	}
	buckets := buildDigestBuckets(records, now, dayStart, dayEnd, "2026-06-23")
	b := buckets["kimura"]
	if b == nil || len(b.dueToday) != 1 || len(b.overdue) != 1 || len(b.completed) != 1 {
		t.Fatalf("buckets wrong: %#v", b)
	}

	all := map[string]orgscope.Employee{
		"tanaka": {Username: "tanaka", DisplayName: "tanaka", Department: "营业部", Active: true, ReportsTo: "aki"},
		"kimura": {Username: "kimura", DisplayName: "kimura", Department: "营业部", Active: true, ReportsTo: "tanaka"},
	}
	svc := &Service{}
	scope := digestScope(all["tanaka"], all, "manager")
	payload, push, has := svc.buildDigestPayload("summary", "manager", all["tanaka"], scope, buckets, all, "2026-06-23")
	if !has {
		t.Fatalf("expected content")
	}
	if intFromAny(payload["completed_count"], -1) != 1 || intFromAny(payload["overdue_count"], -1) != 1 {
		t.Fatalf("summary counts wrong: %#v", payload)
	}
	if push == nil || push.Kind != "daily_digest" {
		t.Fatalf("push wrong: %#v", push)
	}
	if _, ok := payload["by_department"].([]map[string]any); !ok {
		t.Fatalf("by_department missing for manager")
	}
}

func TestBuildDigestBucketsPlanDate(t *testing.T) {
	loc := workerLocation()
	now := time.Date(2026, 6, 23, 8, 0, 0, 0, loc)
	dayStart := time.Date(2026, 6, 23, 0, 0, 0, 0, loc)
	dayEnd := dayStart.Add(24 * time.Hour)
	plan := func(id, planDate, planStatus string) TaskRecord {
		return TaskRecord{ID: id, Title: id, Status: "open", Assignee: "kimura",
			Metadata: map[string]any{"plan_kind": "execute", "estimate_hours": 2.0, "plan_date": planDate, "plan_status": planStatus}}
	}
	records := []TaskRecord{
		plan("today", "2026-06-23", "approved"),
		plan("past", "2026-06-20", "approved"),
		plan("future", "2026-06-25", "approved"),
		plan("draft", "2026-06-23", "plan_pending"),
		plan("noday", "", "approved"),
		{ID: "hours-only", Title: "hours-only", Status: "open", Assignee: "kimura",
			Metadata: map[string]any{"estimate_hours": 2.0, "plan_date": "2026-06-23", "plan_status": "approved"}},
	}
	b := buildDigestBuckets(records, now, dayStart, dayEnd, "2026-06-23")["kimura"]
	if b == nil || len(b.dueToday) != 1 || len(b.overdue) != 1 || b.inProgress != 1 {
		t.Fatalf("plan-date buckets wrong: %#v", b)
	}
}
