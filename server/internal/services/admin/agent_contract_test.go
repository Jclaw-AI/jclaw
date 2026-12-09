package admin

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func TestAdminAgentContractPublishesGovernedReads(t *testing.T) {
	body, err := adminAgentCatalog.OpenAPI()
	if err != nil {
		t.Fatal(err)
	}
	spec, err := openapi3.NewLoader().LoadFromData(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := spec.Validate(context.Background()); err != nil {
		t.Fatal(err)
	}

	wants := map[string]struct{ operation, permission string }{
		"/api/holidays/calendar": {"list_holidays", "admin.holidays.read"},
	}
	for path, want := range wants {
		item := spec.Paths.Find(path)
		if item == nil || item.Get == nil || item.Get.OperationID != want.operation {
			t.Fatalf("path=%s operation=%+v", path, item)
		}
		if got := strings.TrimSpace(item.Get.Extensions["x-jclaw-required-permission"].(string)); got != want.permission {
			t.Fatalf("path=%s permission=%q, want %q", path, got, want.permission)
		}
		if value, ok := item.Get.Extensions["x-jclaw-read-only"].(bool); !ok || !value {
			t.Fatalf("path=%s is not declared read-only", path)
		}
	}
	holidayOperation := spec.Paths.Find("/api/holidays/calendar").Get
	holidaySchema := holidayOperation.Responses.Value("200").Value.Content["application/json"].Schema.Value
	if holidaySchema == nil {
		t.Fatal("holiday response schema is unresolved")
	}
	calendarSchema := holidaySchema
	if property := holidaySchema.Properties["holidays"]; property != nil && property.Value != nil && property.Value.Items != nil {
		calendarSchema = property.Value.Items.Value
	}
	if calendarSchema == nil {
		t.Fatal("holiday item schema is unresolved")
	}
	assertSchemaFields(t, calendarSchema, []string{"country", "date", "name", "status"})
	statsProperty := holidaySchema.Properties["stats"]
	if statsProperty == nil || statsProperty.Value == nil {
		t.Fatal("holiday stats schema is unresolved")
	}
	assertSchemaFields(t, statsProperty.Value, []string{"approved", "total", "upcoming_approved"})
	for _, forbidden := range []string{"logs", "credential", "monitoring", "perf_scores", "perf_evidence"} {
		if strings.Contains(strings.ToLower(string(body)), forbidden) {
			t.Fatalf("Agent contract exposed forbidden surface %q", forbidden)
		}
	}
}

func assertSchemaFields(t *testing.T, schema *openapi3.Schema, expected []string) {
	t.Helper()
	actual := make([]string, 0, len(schema.Properties))
	for key := range schema.Properties {
		actual = append(actual, key)
	}
	slices.Sort(actual)
	if !slices.Equal(actual, expected) {
		t.Fatalf("schema fields=%v want=%v", actual, expected)
	}
}

func TestAdminManifestAdvertisesAgentContract(t *testing.T) {
	service, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	manifest := service.Manifest()
	if manifest.API.AgentActions != "/openapi.json" || manifest.API.AgentActionsVersion != "1.0.0" || manifest.API.AgentActionsRevision == "" {
		t.Fatalf("manifest Agent contract metadata=%+v", manifest.API)
	}
	foundHolidayPermission := false
	for _, permission := range manifest.Permissions {
		if permission.Key == "admin.holidays.read" {
			foundHolidayPermission = true
		}
	}
	if !foundHolidayPermission {
		t.Fatal("manifest does not advertise admin.holidays.read")
	}
}
