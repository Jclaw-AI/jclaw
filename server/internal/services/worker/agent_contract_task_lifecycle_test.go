package worker

import "testing"

func TestTaskLifecycleActionsRemainGovernanceReady(t *testing.T) {
	wanted := map[string]bool{
		"delete_visible_task":     false,
		"accept_my_task":          false,
		"start_my_task":           false,
		"update_my_task_progress": false,
	}
	for _, operation := range AgentContractOperations() {
		if _, ok := wanted[operation.ID]; !ok {
			continue
		}
		wanted[operation.ID] = true
		if operation.Action == nil || operation.Action.ConfirmationPolicy != "always" || operation.Action.IdempotencyMode != "required" {
			t.Errorf("%s lost governed action policy: %#v", operation.ID, operation.Action)
		}
		if operation.ReadOnly || !operation.ChatEnabled || !operation.VoiceEnabled {
			t.Errorf("%s exposure changed: read_only=%v chat=%v voice=%v", operation.ID, operation.ReadOnly, operation.ChatEnabled, operation.VoiceEnabled)
		}
		if operation.RequiredPermission != "worker.tasks" {
			t.Errorf("%s permission=%q, want worker.tasks", operation.ID, operation.RequiredPermission)
		}
	}
	for id, found := range wanted {
		if !found {
			t.Errorf("missing Worker App Contract operation %s", id)
		}
	}
}
