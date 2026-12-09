package worker

import (
	"context"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func TestWorkerAgentContractPublishesGovernedPlanWorkflows(t *testing.T) {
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
		path, operationID, permission, risk string
		voice                               bool
		required                            []string
	}{
		{"/api/plan/approve-week", "approve_visible_week_plan", "worker.approval.write", "high", true, []string{"target_user", "week_of"}},
		{"/api/plan/day-order", "reorder_visible_day_plan", "worker.tasks", "medium", false, []string{"date", "ids"}},
		{"/api/plan/insert", "insert_visible_plan_item", "worker.tasks", "high", false, []string{"target_user", "title", "week_of", "reason", "idempotency_key"}},
		{"/api/plan/pool/claim", "claim_visible_plan_pool_item", "worker.tasks", "medium", true, []string{"id", "idempotency_key", "audit_reason"}},
		{"/api/plan/pool/dispatch", "dispatch_visible_plan_pool_item", "worker.task.create", "high", false, []string{"id", "target_user", "idempotency_key", "audit_reason"}},
		{"/api/plan/settle-continue", "settle_visible_plan_and_continue", "worker.tasks", "high", false, []string{"id", "continue_date", "continue_hours", "actual_hours", "expected_version", "idempotency_key"}},
	}
	for _, item := range cases {
		operation := document.Paths.Value(item.path).Post
		if operation == nil || operation.OperationID != item.operationID {
			t.Fatalf("POST %s operation=%+v want=%s", item.path, operation, item.operationID)
		}
		if operation.Extensions["x-jclaw-required-permission"] != item.permission ||
			operation.Extensions["x-jclaw-read-only"] != false ||
			operation.Extensions["x-jclaw-chat-enabled"] != true ||
			operation.Extensions["x-jclaw-voice-enabled"] != item.voice ||
			operation.Extensions["x-jclaw-idempotent"] != true {
			t.Fatalf("%s governance metadata=%+v", item.operationID, operation.Extensions)
		}
		capability, ok := operation.Extensions["x-jclaw-capability"].(map[string]any)
		if !ok || capability["kind"] != "command" || capability["domain"] != "work" ||
			capability["risk_level"] != item.risk || capability["confirmation_policy"] != "always" {
			t.Fatalf("%s capability=%+v", item.operationID, capability)
		}
		action, ok := operation.Extensions["x-jclaw-action"].(map[string]any)
		if !ok || action["confirmation_policy"] != "always" || action["idempotency_mode"] != "required" ||
			action["expires_after_seconds"] != float64(600) {
			t.Fatalf("%s action=%+v", item.operationID, action)
		}
		if operation.RequestBody == nil {
			t.Fatalf("%s request body is missing", item.operationID)
		}
		schema := operation.RequestBody.Value.Content["application/json"].Schema.Value
		for _, name := range item.required {
			if schema.Properties[name] == nil || !containsString(schema.Required, name) {
				t.Fatalf("%s required field %s missing: %+v", item.operationID, name, schema)
			}
		}
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
