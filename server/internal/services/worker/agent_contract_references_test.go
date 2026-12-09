package worker

import "testing"

func TestWorkerContractDeclaresTaskReferencesAndPreviewTargets(t *testing.T) {
	expected := map[string]bool{"edit_visible_task": false, "delete_visible_task": false, "comment_visible_task": false, "accept_my_task": false, "start_my_task": false, "complete_my_task": false, "update_my_task_progress": false, "reschedule_task": false, "delay_task": false, "block_task": false, "resume_task": false}
	for _, operation := range AgentContractOperations() {
		if _, ok := expected[operation.ID]; ok {
			if operation.Action == nil || operation.Action.PreviewTarget == nil {
				t.Fatalf("%s missing target declaration", operation.ID)
			}
			target := operation.Action.PreviewTarget
			if target.Tool != "get_visible_task_detail" || target.IDParameter != "task_id" || target.Label != "任务" {
				t.Fatalf("bad target: %+v", target)
			}
			expected[operation.ID] = true
		} else if operation.Action != nil && operation.Action.PreviewTarget != nil {
			t.Fatalf("unrelated operation %s acquired task preview", operation.ID)
		}
		switch operation.ID {
		case "list_visible_tasks":
			if operation.Capability.ReferenceKind != "task_list_v1" {
				t.Fatal("list missing reference declaration")
			}
		case "get_visible_task_detail":
			if operation.Capability.ReferenceKind != "task_detail_v1" {
				t.Fatal("detail missing reference declaration")
			}
		}
	}
	for name, found := range expected {
		if !found {
			t.Fatalf("missing action %s", name)
		}
	}
}
