package worker

import (
	"context"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func TestWorkerAgentContractPublishesP0WriteTools(t *testing.T) {
	document := loadWorkerAgentContract(t)
	cases := []struct {
		path, operationID, permission, skill, impact, compensating string
		required                                                   []string
	}{
		{"/api/agent-actions/tasks", "create_my_task", "worker.task.create", "work-planning", "推送通知给负责人", "delete_visible_task", []string{"title"}},
	}
	for _, item := range cases {
		operation := document.Paths.Value(item.path).Post
		if operation == nil || operation.OperationID != item.operationID {
			t.Fatalf("POST %s operation=%+v want=%s", item.path, operation, item.operationID)
		}
		if operation.Extensions["x-jclaw-required-permission"] != item.permission ||
			operation.Extensions["x-jclaw-read-only"] != false || operation.Extensions["x-jclaw-idempotent"] != true ||
			operation.Extensions["x-jclaw-chat-enabled"] != true || operation.Extensions["x-jclaw-voice-enabled"] != false {
			t.Fatalf("%s governance=%+v", item.operationID, operation.Extensions)
		}
		if impact, _ := operation.Extensions["x-jclaw-impact"].(string); !strings.Contains(impact, item.impact) {
			t.Fatalf("%s impact=%q want contains %q", item.operationID, impact, item.impact)
		}
		capability, _ := operation.Extensions["x-jclaw-capability"].(map[string]any)
		if capability["skill_id"] != item.skill || capability["confirmation_policy"] != "always" || capability["kind"] != "command" {
			t.Fatalf("%s capability=%+v", item.operationID, capability)
		}
		action, _ := operation.Extensions["x-jclaw-action"].(map[string]any)
		if action["confirmation_policy"] != "always" || action["idempotency_mode"] != "required" {
			t.Fatalf("%s action=%+v", item.operationID, action)
		}
		if compensating, _ := action["compensating_tool"].(string); compensating != item.compensating {
			t.Fatalf("%s compensating_tool=%q want %q", item.operationID, compensating, item.compensating)
		}
		schema := operation.RequestBody.Value.Content.Get("application/json").Schema.Value
		assertFlatFormSchema(t, item.operationID, schema, item.required)
	}
}

func TestWorkerAgentContractPublishesAnnouncementReads(t *testing.T) {
	document := loadWorkerAgentContract(t)
	list := document.Paths.Value("/api/announcements").Get
	if list == nil || list.OperationID != "list_announcements" {
		t.Fatalf("list operation=%+v", list)
	}
	if !strings.Contains(list.Description, "company_updates") || !strings.Contains(list.Description, "get_group_announcement") {
		t.Fatalf("list_announcements must disambiguate from product updates and group notices: %s", list.Description)
	}
	detail := document.Paths.Value("/api/announcements/{announcement_id}").Get
	if detail == nil || detail.OperationID != "get_announcement" || len(detail.Parameters) != 1 ||
		detail.Parameters[0].Value.Name != "announcement_id" || detail.Parameters[0].Value.In != "path" {
		t.Fatalf("detail operation=%+v", detail)
	}
	for _, operation := range []*openapi3.Operation{list, detail} {
		capability, _ := operation.Extensions["x-jclaw-capability"].(map[string]any)
		if operation.Extensions["x-jclaw-read-only"] != true || operation.Extensions["x-jclaw-required-permission"] != "worker.tasks" ||
			operation.Extensions["x-jclaw-voice-enabled"] != false || capability["skill_id"] != "company-announcements" {
			t.Fatalf("%s governance=%+v capability=%+v", operation.OperationID, operation.Extensions, capability)
		}
	}
}

func loadWorkerAgentContract(t *testing.T) *openapi3.T {
	t.Helper()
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
	return document
}

func assertFlatFormSchema(t *testing.T, operationID string, schema *openapi3.Schema, required []string) {
	t.Helper()
	for name, property := range schema.Properties {
		value := property.Value
		if value.Type == nil || !(value.Type.Is("string") || value.Type.Is("boolean") || value.Type.Is("number") || value.Type.Is("integer")) {
			t.Fatalf("%s.%s is not a flat scalar field: %+v", operationID, name, value.Type)
		}
		label, _, _ := strings.Cut(value.Description, "。")
		if label = strings.TrimSpace(label); label == "" || len([]rune(label)) > 16 {
			t.Fatalf("%s.%s label=%q, want 1..16 runes before 。", operationID, name, label)
		}
	}
	if strings.Join(schema.Required, ",") != strings.Join(required, ",") {
		t.Fatalf("%s required=%v want=%v", operationID, schema.Required, required)
	}
}
