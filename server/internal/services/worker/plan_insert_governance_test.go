package worker

import "testing"

func TestPlanInsertRequestHashIgnoresDerivedAuditMetadata(t *testing.T) {
	base := TaskRecord{Title: "确认合同", Assignee: "lisi", Metadata: map[string]any{
		"week_of": "2026-W36", "plan_status": "approved", "transitions": []any{map[string]any{"ts": "first"}}, "creator_authority": "normal",
	}}
	replay := base
	replay.Metadata = map[string]any{
		"week_of": "2026-W36", "plan_status": "approved", "transitions": []any{map[string]any{"ts": "later"}}, "creator_authority": "boss",
	}
	first, err := planInsertRequestHash(base)
	if err != nil {
		t.Fatal(err)
	}
	second, err := planInsertRequestHash(replay)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("derived metadata changed request hash: %s != %s", first, second)
	}
	replay.Title = "另一个计划"
	changed, err := planInsertRequestHash(replay)
	if err != nil {
		t.Fatal(err)
	}
	if changed == first {
		t.Fatal("business input change did not change request hash")
	}
}

func TestGovernedPlanInsertValidationRejectsUnsafeHiddenFields(t *testing.T) {
	base := map[string]any{
		"idempotency_key": "plan-key", "target_user": "lisi", "title": "确认合同",
		"reason": "安排工作", "estimate_hours": 2.0, "plan_kind": "routine",
		"value_level": "normal", "deliverable_type": "note",
	}
	if err := validateGovernedPlanInsertInput(base); err != nil {
		t.Fatalf("valid input rejected: %v", err)
	}
	for field, value := range map[string]any{
		"recurrence": "daily", "due_at": "2026-09-02T09:00:00+09:00", "attachments": []any{map[string]any{"id": "file-1"}},
	} {
		candidate := make(map[string]any, len(base)+1)
		for key, current := range base {
			candidate[key] = current
		}
		candidate[field] = value
		if err := validateGovernedPlanInsertInput(candidate); err == nil {
			t.Fatalf("unsupported field %s was accepted", field)
		}
	}
}
