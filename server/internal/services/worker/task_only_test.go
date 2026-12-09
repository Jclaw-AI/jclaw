package worker

import "testing"

func TestFilterTasksToOwn(t *testing.T) {
	tasks := []map[string]any{
		{"id": "a", "assignees": []any{"han"}, "created_by": "boss"},
		{"id": "b", "assignee": "han"},
		{"id": "c", "created_by": "han", "assignees": []any{"other"}},
		{"id": "d", "assignees": []any{"other"}, "created_by": "boss"},
		{"id": "e", "assignees": []any{"Other", "HAN"}},
	}
	got := filterTasksToOwn(tasks, "han")
	ids := map[string]bool{}
	for _, task := range got {
		ids[task["id"].(string)] = true
	}
	if len(got) != 4 || !ids["a"] || !ids["b"] || !ids["c"] || !ids["e"] || ids["d"] {
		t.Fatalf("own filter wrong: %v", ids)
	}
}

func TestForceTaskPageFilterToSelf(t *testing.T) {
	f := forceTaskPageFilterToSelf(taskPageFilter{Assignee: "other", Creator: "x", Participants: []string{"a", "b"}}, "han")
	if f.Assignee != "han" || f.Creator != "" || f.Participants != nil {
		t.Fatalf("force wrong: %+v", f)
	}
}
