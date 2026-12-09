package appcontract

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/getkin/kin-openapi/openapi3"
)

type createNoteRequest struct {
	Title string `json:"title" jsonschema:"note title" jclaw:"minLength=2,maxLength=80"`
	Kind  string `json:"kind,omitempty" jsonschema:"note kind" jclaw:"enum=task|memo"`
}

type createNoteResponse struct {
	ID          string  `json:"id"`
	CompletedAt *string `json:"completed_at" jclaw:"format=date-time"`
}

func testCatalog(t *testing.T) *Catalog {
	t.Helper()
	catalog := MustNew(manifest.Manifest{
		ID: "notes", Name: "Notes", Type: manifest.TypeAPIService, Version: "1.0.0", Health: "/healthz", Entry: "/",
	}, Options{})
	catalog.MustAddSkill(Skill{ID: "notes", Name: "Notes", Domain: "knowledge"})
	MustRegister[createNoteRequest, createNoteResponse](catalog, Operation{
		ID: "create_note", Method: http.MethodPost, Path: "/api/notes", Summary: "Create note", Description: "Create a personal note.",
		RequiredPermission: "notes.write", Idempotent: true, VoiceEnabled: true, ChatEnabled: true,
		Capability: Capability{Kind: "command", Domain: "knowledge", RiskLevel: "medium", ConfirmationPolicy: "always", SemanticSummary: "Create a personal note.", SkillID: "notes", Supersedes: []string{"legacy-notes"}},
		Action:     &Action{RiskLevel: "medium", ConfirmationPolicy: "always", IdempotencyMode: "required"},
	})
	return catalog
}

func TestCatalogGeneratesValidTypedOpenAPI(t *testing.T) {
	catalog := testCatalog(t)
	body, err := catalog.OpenAPI()
	if err != nil {
		t.Fatal(err)
	}
	document, err := openapi3.NewLoader().LoadFromData(body)
	if err != nil {
		t.Fatal(err)
	}
	operation := document.Paths.Value("/api/notes").Post
	if operation == nil || operation.OperationID != "create_note" {
		t.Fatalf("operation=%+v", operation)
	}
	requestSchema := operation.RequestBody.Value.Content.Get("application/json").Schema.Value
	if requestSchema.Properties["title"].Value.MinLength != 2 || len(requestSchema.Properties["kind"].Value.Enum) != 2 {
		t.Fatalf("typed schema=%+v", requestSchema)
	}
	completedAt := operation.Responses.Value("200").Value.Content.Get("application/json").Schema.Value.Properties["completed_at"].Value
	if completedAt == nil || !completedAt.Nullable || completedAt.Type == nil || !completedAt.Type.Is("string") || completedAt.Format != "date-time" {
		t.Fatalf("nullable typed response schema=%+v", completedAt)
	}
	if operation.Extensions["x-jclaw-required-permission"] != "notes.write" {
		t.Fatalf("extensions=%+v", operation.Extensions)
	}
	capability, _ := operation.Extensions["x-jclaw-capability"].(map[string]any)
	if values, _ := capability["supersedes"].([]any); len(values) != 1 || values[0] != "legacy-notes" {
		t.Fatalf("supersedes extension=%+v", capability["supersedes"])
	}
	manifestValue := catalog.Manifest()
	if manifestValue.API.OpenAPI != DefaultOpenAPIPath || manifestValue.API.AgentActions != DefaultOpenAPIPath ||
		manifestValue.API.AgentActionsVersion != "1.0.0" || manifestValue.API.AgentActionsRevision == "" {
		t.Fatalf("manifest api=%+v", manifestValue.API)
	}
	runtimeManifest := manifestValue
	runtimeManifest.Menus = []manifest.MenuItem{{Key: "runtime", Label: "Runtime", Path: "/runtime"}}
	runtimeManifest.API = manifest.APIContract{OpenAPI: "/runtime-openapi.json"}
	decorated := catalog.DecorateManifest(runtimeManifest)
	if decorated.Menus[0].Key != "runtime" || decorated.API.OpenAPI != "/runtime-openapi.json" ||
		decorated.API.AgentActions != DefaultOpenAPIPath ||
		decorated.API.AgentActionsVersion != manifestValue.API.AgentActionsVersion ||
		decorated.API.AgentActionsRevision != manifestValue.API.AgentActionsRevision {
		t.Fatalf("decorated manifest=%+v", decorated)
	}
}

func TestCatalogHandlerSupportsETag(t *testing.T) {
	catalog := testCatalog(t)
	first := httptest.NewRecorder()
	catalog.ServeOpenAPI(first, httptest.NewRequest(http.MethodGet, DefaultOpenAPIPath, nil))
	if first.Code != http.StatusOK || first.Header().Get("ETag") == "" {
		t.Fatalf("first status=%d headers=%v", first.Code, first.Header())
	}
	var payload map[string]any
	if err := json.Unmarshal(first.Body.Bytes(), &payload); err != nil || payload["openapi"] != "3.1.0" {
		t.Fatalf("payload=%v err=%v", payload, err)
	}
	secondRequest := httptest.NewRequest(http.MethodGet, DefaultOpenAPIPath, nil)
	secondRequest.Header.Set("If-None-Match", first.Header().Get("ETag"))
	second := httptest.NewRecorder()
	catalog.ServeOpenAPI(second, secondRequest)
	if second.Code != http.StatusNotModified {
		t.Fatalf("second status=%d", second.Code)
	}
}

func TestCatalogOperationsReturnsDetachedSnapshot(t *testing.T) {
	catalog := testCatalog(t)
	first := catalog.Operations()
	if len(first) != 1 || first[0].ID != "create_note" {
		t.Fatalf("operations=%+v", first)
	}
	first[0].Action.ConfirmationPolicy = "never"
	first[0].Capability.Examples = append(first[0].Capability.Examples, "mutated")
	first[0].Capability.Supersedes[0] = "mutated"
	second := catalog.Operations()
	if second[0].Action.ConfirmationPolicy != "always" || len(second[0].Capability.Examples) != 0 || second[0].Capability.Supersedes[0] != "legacy-notes" {
		t.Fatalf("catalog was mutated through snapshot: %+v", second[0])
	}
}

func TestCatalogRejectsUnsafeWriteOperation(t *testing.T) {
	catalog := MustNew(manifest.Manifest{
		ID: "notes", Name: "Notes", Type: manifest.TypeAPIService, Version: "1", Health: "/healthz", Entry: "/",
	}, Options{})
	err := Register[createNoteRequest, createNoteResponse](catalog, Operation{
		ID: "create_note", Method: http.MethodPost, Path: "/api/notes", Summary: "Create", Description: "Create note.",
		RequiredPermission: "notes.write", Capability: Capability{Domain: "knowledge", SemanticSummary: "Create note."},
		Action: &Action{ConfirmationPolicy: "never"},
	})
	if err == nil {
		t.Fatal("unsafe write operation was accepted")
	}
}

func TestReferenceAndPreviewContractValidation(t *testing.T) {
	operation := testCatalog(t).Operations()[0]
	operation.Capability.ReferenceKind = "task_list_v1"
	if validateOperation(operation) == nil {
		t.Fatal("write operation claimed a query reference")
	}
	operation.Capability.ReferenceKind = ""
	operation.Action.PreviewTarget = &PreviewTarget{Tool: "read_note", IDParameter: "note_id", ObjectField: "note", IDField: "id", TitleField: "title", Label: "标题"}
	if err := validateOperation(operation); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*PreviewTarget){func(p *PreviewTarget) { p.Tool = "https://unrelated" }, func(p *PreviewTarget) { p.IDParameter = "" }, func(p *PreviewTarget) { p.TitleField = "" }, func(p *PreviewTarget) { p.Label = "" }} {
		target := *operation.Action.PreviewTarget
		mutate(&target)
		copyOperation := operation
		copyAction := *operation.Action
		copyAction.PreviewTarget = &target
		copyOperation.Action = &copyAction
		if validateOperation(copyOperation) == nil {
			t.Fatalf("accepted malformed target %+v", target)
		}
	}
}

func TestCatalogPublishesOperationImpact(t *testing.T) {
	catalog := testCatalog(t)
	MustRegister[createNoteRequest, createNoteResponse](catalog, Operation{
		ID: "share_note", Method: http.MethodPost, Path: "/api/notes/share", Summary: "Share note", Description: "Share a note.",
		RequiredPermission: "notes.write", Idempotent: true, ChatEnabled: true, Impact: "  会通知被分享的人  ",
		Capability: Capability{Kind: "command", Domain: "knowledge", RiskLevel: "medium", ConfirmationPolicy: "always", SemanticSummary: "Share a note.", SkillID: "notes"},
		Action:     &Action{RiskLevel: "medium", ConfirmationPolicy: "always", IdempotencyMode: "required"},
	})
	body, err := catalog.OpenAPI()
	if err != nil {
		t.Fatal(err)
	}
	document, err := openapi3.NewLoader().LoadFromData(body)
	if err != nil {
		t.Fatal(err)
	}
	if impact := document.Paths.Value("/api/notes/share").Post.Extensions["x-jclaw-impact"]; impact != "会通知被分享的人" {
		t.Fatalf("x-jclaw-impact=%v", impact)
	}
	if _, present := document.Paths.Value("/api/notes").Post.Extensions["x-jclaw-impact"]; present {
		t.Fatal("operation without Impact must not publish x-jclaw-impact")
	}
}
