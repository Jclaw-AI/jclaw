package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func TestAgentActionsOpenAPISpec(t *testing.T) {
	agentActionsOpenAPISpec, err := workerAgentCatalog.OpenAPI()
	if err != nil {
		t.Fatalf("build spec: %v", err)
	}
	loader := openapi3.NewLoader()
	document, err := loader.LoadFromData(agentActionsOpenAPISpec)
	if err != nil {
		t.Fatalf("load spec: %v", err)
	}
	if err := document.Validate(context.Background()); err != nil {
		t.Fatalf("validate spec: %v", err)
	}
	assignablePeople := document.Paths.Value("/api/agent-actions/tasks/assignable-people").Get
	if assignablePeople == nil || assignablePeople.OperationID != "find_assignable_person" {
		t.Fatalf("find_assignable_person operation=%+v", assignablePeople)
	}
	if permission := assignablePeople.Extensions["x-jclaw-required-permission"]; permission != "worker.task.create" {
		t.Fatalf("find_assignable_person permission=%v, want worker.task.create", permission)
	}
	weekPlan := document.Paths.Value("/api/plan/week").Get
	foundScope := false
	for _, parameter := range weekPlan.Parameters {
		if parameter.Value.Name != "scope" {
			continue
		}
		foundScope = true
		values := parameter.Value.Schema.Value.Enum
		if parameter.Value.Required || !slices.Contains(values, any("self")) || !slices.Contains(values, any("all")) {
			t.Fatalf("week scope must allow explicit self without requiring an organizational scope: %+v", parameter.Value)
		}
	}
	if !foundScope {
		t.Fatal("week plan scope missing")
	}
	seen := map[string]bool{}
	writeOperations := 0
	for _, item := range document.Paths.Map() {
		for method, operation := range item.Operations() {
			if operation.OperationID == "" || seen[operation.OperationID] {
				t.Fatalf("invalid or duplicate operation id %q", operation.OperationID)
			}
			seen[operation.OperationID] = true
			if method != http.MethodGet {
				writeOperations++
				if operation.Extensions["x-jclaw-action"] == nil || operation.Extensions["x-jclaw-capability"] == nil {
					t.Fatalf("operation %s is missing JClaw action metadata", operation.OperationID)
				}
			}
		}
	}
	if writeOperations < 10 {
		t.Fatalf("write operation count=%d, want at least 10", writeOperations)
	}
}

func TestAgentActionsOpenAPIHandler(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/agent-actions/openapi.json", nil)
	(&Service{}).handleAgentActionsOpenAPI(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var document map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &document); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if document["openapi"] != "3.1.0" {
		t.Fatalf("openapi=%v", document["openapi"])
	}
}
