package worker

import (
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func TestPlanInsightReadsPublishCompleteGovernanceContract(t *testing.T) {
	spec, err := workerAgentCatalog.OpenAPI()
	if err != nil {
		t.Fatal(err)
	}
	document, err := openapi3.NewLoader().LoadFromData(spec)
	if err != nil {
		t.Fatal(err)
	}

	for _, item := range []struct {
		path, operationID string
		query             []string
	}{
		{"/api/plan/retro", "get_visible_plan_retro", []string{"week_of", "user"}},
		{"/api/plan/overrun", "get_visible_plan_overrun", []string{"week_of"}},
	} {
		operation := document.Paths.Value(item.path).Get
		if operation == nil || operation.OperationID != item.operationID {
			t.Fatalf("GET %s operation=%+v", item.path, operation)
		}
		if operation.Extensions["x-jclaw-required-permission"] != "worker.tasks" ||
			operation.Extensions["x-jclaw-read-only"] != true ||
			operation.Extensions["x-jclaw-idempotent"] != true ||
			operation.Extensions["x-jclaw-chat-enabled"] != true ||
			operation.Extensions["x-jclaw-voice-enabled"] != false {
			t.Fatalf("%s governance=%+v", item.operationID, operation.Extensions)
		}
		capability, ok := operation.Extensions["x-jclaw-capability"].(map[string]any)
		if !ok || capability["kind"] != "query" || capability["risk_level"] != "low" ||
			capability["confirmation_policy"] != "never" || capability["skill_id"] != "work-planning" {
			t.Fatalf("%s capability=%+v", item.operationID, capability)
		}
		if operation.Extensions["x-jclaw-action"] != nil || operation.RequestBody != nil ||
			operation.Responses == nil || operation.Responses.Value("200") == nil {
			t.Fatalf("%s read contract is incomplete or exposes an action: %+v", item.operationID, operation)
		}
		assertQueryParameters(t, operation, item.query...)
	}
}
