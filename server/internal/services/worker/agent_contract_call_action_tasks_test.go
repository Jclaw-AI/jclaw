package worker

import (
	"context"
	"slices"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func TestWorkerAgentContractPublishesGovernedCallActionTaskCommands(t *testing.T) {
	spec, err := workerAgentCatalog.OpenAPI()
	if err != nil {
		t.Fatal(err)
	}
	document, err := openapi3.NewLoader().LoadFromData(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := document.Validate(context.Background()); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		path        string
		operationID string
		permission  string
		required    []string
	}{
		{"/api/tasks/from-call-action-item/self", "create_my_task_from_call_action_item", callSummarySelfTaskPermission, []string{"summary_item_id", "idempotency_key"}},
		{"/api/tasks/from-call-action-item/assign", "assign_task_from_call_action_item", "worker.task.create", []string{"summary_item_id", "assignee", "idempotency_key"}},
	}
	for _, item := range cases {
		operation := document.Paths.Value(item.path).Post
		if operation == nil || operation.OperationID != item.operationID {
			t.Fatalf("POST %s operation=%+v", item.path, operation)
		}
		if operation.Extensions["x-jclaw-required-permission"] != item.permission ||
			operation.Extensions["x-jclaw-read-only"] != false ||
			operation.Extensions["x-jclaw-chat-enabled"] != true ||
			operation.Extensions["x-jclaw-voice-enabled"] != true {
			t.Fatalf("%s governance=%+v", item.operationID, operation.Extensions)
		}
		capability, ok := operation.Extensions["x-jclaw-capability"].(map[string]any)
		if !ok || capability["kind"] != "command" || capability["domain"] != "work" ||
			capability["risk_level"] != "high" || capability["confirmation_policy"] != "always" {
			t.Fatalf("%s capability=%+v", item.operationID, capability)
		}
		action, ok := operation.Extensions["x-jclaw-action"].(map[string]any)
		if !ok || action["risk_level"] != "high" || action["confirmation_policy"] != "always" ||
			action["idempotency_mode"] != "required" {
			t.Fatalf("%s action=%+v", item.operationID, action)
		}
		schema := operation.RequestBody.Value.Content["application/json"].Schema.Value
		for _, required := range item.required {
			if !slices.Contains(schema.Required, required) {
				t.Fatalf("%s required=%v missing %s", item.operationID, schema.Required, required)
			}
		}
		idempotency := schema.Properties["idempotency_key"].Value
		if idempotency.MinLength != 1 || idempotency.MaxLength == nil || *idempotency.MaxLength != 200 {
			t.Fatalf("%s idempotency schema=%+v", item.operationID, idempotency)
		}
	}
}
