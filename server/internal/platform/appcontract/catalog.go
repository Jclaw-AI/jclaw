package appcontract

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/google/jsonschema-go/jsonschema"
)

const DefaultOpenAPIPath = "/openapi.json"

var (
	identifierPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	pathParamPattern  = regexp.MustCompile(`\{([^}/]+)\}`)
)

type NoBody struct{}

type Options struct {
	Title       string
	Description string
	Version     string
	OpenAPIPath string
}

type Skill struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	Domain       string   `json:"domain,omitempty"`
	Instructions string   `json:"instructions,omitempty"`
	Aliases      []string `json:"aliases,omitempty"`
	Examples     []string `json:"examples,omitempty"`
	AntiExamples []string `json:"anti_examples,omitempty"`
	Version      int      `json:"version,omitempty"`
}

type PreviewTarget struct {
	Tool         string `json:"tool"`
	IDParameter  string `json:"id_parameter"`
	IDsParameter string `json:"ids_parameter,omitempty"`
	ObjectField  string `json:"object_field"`
	IDField      string `json:"id_field"`
	TitleField   string `json:"title_field"`
	VersionField string `json:"version_field,omitempty"`
	Label        string `json:"label"`
}

type Capability struct {
	ReferenceKind      string          `json:"reference_kind,omitempty"`
	Kind               string          `json:"kind,omitempty"`
	Domain             string          `json:"domain,omitempty"`
	RiskLevel          string          `json:"risk_level,omitempty"`
	ConfirmationPolicy string          `json:"confirmation_policy,omitempty"`
	SemanticSummary    string          `json:"semantic_summary,omitempty"`
	Aliases            []string        `json:"aliases,omitempty"`
	Examples           []string        `json:"examples,omitempty"`
	AntiExamples       []string        `json:"anti_examples,omitempty"`
	ParameterHints     json.RawMessage `json:"parameter_hints,omitempty"`
	SkillID            string          `json:"skill_id,omitempty"`
	SkillPriority      int             `json:"skill_priority,omitempty"`
	Supersedes         []string        `json:"supersedes,omitempty"`
}

type ImpactLookup struct {
	Tool      string            `json:"tool"`
	Arguments map[string]string `json:"arguments"`
	Text      string            `json:"text"`
}

type Action struct {
	PreviewTarget       *PreviewTarget `json:"preview_target,omitempty"`
	ImpactLookups       []ImpactLookup `json:"impact_lookups,omitempty"`
	RiskLevel           string         `json:"risk_level,omitempty"`
	ConfirmationPolicy  string         `json:"confirmation_policy,omitempty"`
	ApprovalPermission  string         `json:"approval_permission,omitempty"`
	IdempotencyMode     string         `json:"idempotency_mode,omitempty"`
	RetryLimit          int            `json:"retry_limit,omitempty"`
	ExpiresAfterSeconds int            `json:"expires_after_seconds,omitempty"`
	CompensatingTool    string         `json:"compensating_tool,omitempty"`
	Invalidates         []string       `json:"invalidates,omitempty"`
}

type Operation struct {
	ID                        string
	Method                    string
	Path                      string
	Summary                   string
	Description               string
	RequiredPermission        string
	ReadOnly                  bool
	Destructive               bool
	Idempotent                bool
	VoiceEnabled              bool
	ChatEnabled               bool
	TimeoutMS                 int
	CacheTTLSeconds           int
	InputLocation             string
	PathParameterDescriptions map[string]string
	ResponseDescription       string

	Impact string

	ImpactWhen []ImpactCondition
	Capability Capability
	Action     *Action
}

type ImpactCondition struct {
	Param  string `json:"param"`
	Truthy bool   `json:"truthy,omitempty"`
	Text   string `json:"text"`
}

type registeredOperation struct {
	operation      Operation
	requestType    reflect.Type
	responseType   reflect.Type
	requestSchema  map[string]any
	responseSchema map[string]any
}

type Catalog struct {
	mu         sync.RWMutex
	app        manifest.Manifest
	options    Options
	skills     map[string]Skill
	operations map[string]registeredOperation
	spec       []byte
	etag       string
}

func (c *Catalog) Operations() []Operation {
	c.mu.RLock()
	defer c.mu.RUnlock()
	keys := make([]string, 0, len(c.operations))
	for key := range c.operations {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	operations := make([]Operation, 0, len(keys))
	for _, key := range keys {
		operation := c.operations[key].operation
		operation.Capability.Aliases = append([]string(nil), operation.Capability.Aliases...)
		operation.Capability.Examples = append([]string(nil), operation.Capability.Examples...)
		operation.Capability.AntiExamples = append([]string(nil), operation.Capability.AntiExamples...)
		operation.Capability.Supersedes = append([]string(nil), operation.Capability.Supersedes...)
		operation.Capability.ParameterHints = append(json.RawMessage(nil), operation.Capability.ParameterHints...)
		if operation.PathParameterDescriptions != nil {
			copyDescriptions := make(map[string]string, len(operation.PathParameterDescriptions))
			for name, description := range operation.PathParameterDescriptions {
				copyDescriptions[name] = description
			}
			operation.PathParameterDescriptions = copyDescriptions
		}
		if operation.Action != nil {
			copyAction := *operation.Action
			if operation.Action.PreviewTarget != nil {
				copyTarget := *operation.Action.PreviewTarget
				copyAction.PreviewTarget = &copyTarget
			}
			copyAction.Invalidates = append([]string(nil), operation.Action.Invalidates...)
			operation.Action = &copyAction
		}
		operations = append(operations, operation)
	}
	return operations
}

func New(app manifest.Manifest, options Options) (*Catalog, error) {
	if err := app.Validate(); err != nil {
		return nil, err
	}
	path := strings.TrimSpace(options.OpenAPIPath)
	if path == "" {
		path = DefaultOpenAPIPath
	}
	if !strings.HasPrefix(path, "/") {
		return nil, errors.New("app contract OpenAPI path must begin with /")
	}
	options.OpenAPIPath = path
	options.Title = firstNonEmpty(options.Title, app.Name+" Agent Actions")
	options.Description = firstNonEmpty(options.Description, app.Description)
	options.Version = firstNonEmpty(options.Version, app.Version, "1.0.0")
	app.API.OpenAPI = path
	app.API.AgentActions = path
	return &Catalog{
		app: app, options: options, skills: map[string]Skill{}, operations: map[string]registeredOperation{},
	}, nil
}

func MustNew(app manifest.Manifest, options Options) *Catalog {
	catalog, err := New(app, options)
	if err != nil {
		panic(err)
	}
	return catalog
}

func (c *Catalog) Manifest() manifest.Manifest {
	_, _ = c.OpenAPI()
	c.mu.RLock()
	defer c.mu.RUnlock()
	app := c.app
	app.API.AgentActions = c.options.OpenAPIPath
	app.API.AgentActionsVersion = c.options.Version
	app.API.AgentActionsRevision = strings.Trim(c.etag, `"`)
	return app
}

func (c *Catalog) DecorateManifest(app manifest.Manifest) manifest.Manifest {
	contract := c.Manifest()
	if strings.TrimSpace(app.ID) == "" {
		app = contract
	}
	if app.ID != contract.ID {
		panic(fmt.Sprintf("app contract %s cannot decorate manifest %s", contract.ID, app.ID))
	}
	app.API.AgentActions = contract.API.AgentActions
	app.API.AgentActionsVersion = contract.API.AgentActionsVersion
	app.API.AgentActionsRevision = contract.API.AgentActionsRevision
	return app
}

func (c *Catalog) AddSkill(skill Skill) error {
	skill.ID = strings.ToLower(strings.TrimSpace(skill.ID))
	skill.Name = strings.TrimSpace(skill.Name)
	if skill.ID == "" || !identifierPattern.MatchString(skill.ID) {
		return fmt.Errorf("invalid skill id %q", skill.ID)
	}
	if skill.Name == "" {
		return fmt.Errorf("skill %s name is required", skill.ID)
	}
	if skill.Version <= 0 {
		skill.Version = 1
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.skills[skill.ID]; exists {
		return fmt.Errorf("skill %s is already registered", skill.ID)
	}
	c.skills[skill.ID] = skill
	c.invalidateLocked()
	return nil
}

func (c *Catalog) MustAddSkill(skill Skill) {
	if err := c.AddSkill(skill); err != nil {
		panic(err)
	}
}

func Register[Request, Response any](c *Catalog, operation Operation) error {
	return c.register(operation, reflect.TypeFor[Request](), reflect.TypeFor[Response]())
}

func MustRegister[Request, Response any](c *Catalog, operation Operation) {
	if err := Register[Request, Response](c, operation); err != nil {
		panic(err)
	}
}

func RegisterSchema(c *Catalog, operation Operation, requestSchema, responseSchema map[string]any) error {
	operation.ID = strings.TrimSpace(operation.ID)
	operation.Method = strings.ToUpper(strings.TrimSpace(operation.Method))
	operation.Path = strings.TrimSpace(operation.Path)
	operation.Summary = strings.TrimSpace(operation.Summary)
	operation.Description = strings.TrimSpace(operation.Description)
	operation.RequiredPermission = strings.TrimSpace(operation.RequiredPermission)
	operation.Capability.SkillID = strings.ToLower(strings.TrimSpace(operation.Capability.SkillID))
	if err := validateOperation(operation); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if operation.Capability.SkillID != "" {
		if _, found := c.skills[operation.Capability.SkillID]; !found {
			return fmt.Errorf("operation %s references unknown skill %s", operation.ID, operation.Capability.SkillID)
		}
	}
	key := operation.Method + " " + operation.Path
	if _, exists := c.operations[key]; exists {
		return fmt.Errorf("operation %s is already registered", key)
	}
	c.operations[key] = registeredOperation{
		operation: operation, requestSchema: requestSchema, responseSchema: responseSchema,
	}
	c.invalidateLocked()
	return nil
}

func MustRegisterSchema(c *Catalog, operation Operation, requestSchema, responseSchema map[string]any) {
	if err := RegisterSchema(c, operation, requestSchema, responseSchema); err != nil {
		panic(err)
	}
}

func (c *Catalog) register(operation Operation, requestType, responseType reflect.Type) error {
	operation.ID = strings.TrimSpace(operation.ID)
	operation.Method = strings.ToUpper(strings.TrimSpace(operation.Method))
	operation.Path = strings.TrimSpace(operation.Path)
	operation.Summary = strings.TrimSpace(operation.Summary)
	operation.Description = strings.TrimSpace(operation.Description)
	operation.RequiredPermission = strings.TrimSpace(operation.RequiredPermission)
	operation.Capability.SkillID = strings.ToLower(strings.TrimSpace(operation.Capability.SkillID))
	if err := validateOperation(operation); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if operation.Capability.SkillID != "" {
		if _, found := c.skills[operation.Capability.SkillID]; !found {
			return fmt.Errorf("operation %s references unknown skill %s", operation.ID, operation.Capability.SkillID)
		}
	}
	key := operation.Method + " " + operation.Path
	if _, exists := c.operations[key]; exists {
		return fmt.Errorf("operation %s is already registered", key)
	}
	c.operations[key] = registeredOperation{operation: operation, requestType: requestType, responseType: responseType}
	c.invalidateLocked()
	return nil
}

func validateOperation(operation Operation) error {
	if kind := operation.Capability.ReferenceKind; kind != "" && (!operation.ReadOnly || !identifierPattern.MatchString(kind)) {
		return fmt.Errorf("operation %s has an invalid read reference declaration", operation.ID)
	}
	if operation.Action != nil && operation.Action.PreviewTarget != nil {
		target := operation.Action.PreviewTarget
		for _, field := range []string{target.Tool, target.IDParameter, target.ObjectField, target.IDField, target.TitleField} {
			if !identifierPattern.MatchString(field) {
				return fmt.Errorf("operation %s has an invalid preview target declaration", operation.ID)
			}
		}
		if strings.TrimSpace(target.Label) == "" || (target.IDsParameter != "" && !identifierPattern.MatchString(target.IDsParameter)) || (target.VersionField != "" && !identifierPattern.MatchString(target.VersionField)) {
			return fmt.Errorf("operation %s has an invalid preview target declaration", operation.ID)
		}
	}
	if operation.ID == "" || !identifierPattern.MatchString(operation.ID) {
		return fmt.Errorf("invalid operation id %q", operation.ID)
	}
	switch operation.Method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions:
	default:
		return fmt.Errorf("operation %s has unsupported method %q", operation.ID, operation.Method)
	}
	if !strings.HasPrefix(operation.Path, "/") {
		return fmt.Errorf("operation %s path must begin with /", operation.ID)
	}
	if operation.Summary == "" || operation.Description == "" {
		return fmt.Errorf("operation %s summary and description are required", operation.ID)
	}
	if operation.RequiredPermission == "" {
		return fmt.Errorf("operation %s required permission is missing", operation.ID)
	}
	if operation.Capability.Domain == "" || operation.Capability.SemanticSummary == "" {
		return fmt.Errorf("operation %s capability domain and semantic summary are required", operation.ID)
	}
	if operation.ReadOnly {
		if operation.Action != nil {
			return fmt.Errorf("read-only operation %s cannot declare an action policy", operation.ID)
		}
		return nil
	}
	if operation.Action == nil {
		return fmt.Errorf("write operation %s action policy is required", operation.ID)
	}
	if !operation.Idempotent {
		return fmt.Errorf("write operation %s must declare an idempotency guarantee", operation.ID)
	}
	confirmation := firstNonEmpty(operation.Action.ConfirmationPolicy, operation.Capability.ConfirmationPolicy)
	if confirmation == "" || confirmation == "never" {
		return fmt.Errorf("write operation %s must require confirmation", operation.ID)
	}
	return nil
}

func (c *Catalog) OpenAPI() ([]byte, error) {
	c.mu.RLock()
	if len(c.spec) > 0 {
		result := append([]byte(nil), c.spec...)
		c.mu.RUnlock()
		return result, nil
	}
	c.mu.RUnlock()

	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.spec) == 0 {
		spec, err := c.buildOpenAPILocked()
		if err != nil {
			return nil, err
		}
		c.spec = spec
		digest := sha256.Sum256(spec)
		c.etag = `"` + hex.EncodeToString(digest[:]) + `"`
	}
	return append([]byte(nil), c.spec...), nil
}

func (c *Catalog) ServeOpenAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	spec, err := c.OpenAPI()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	c.mu.RLock()
	etag := c.etag
	c.mu.RUnlock()
	if etag != "" && r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.oai.openapi+json;version=3.1")
	w.Header().Set("Cache-Control", "public, max-age=30, must-revalidate")
	w.Header().Set("ETag", etag)
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(spec)
}

func (c *Catalog) Mount(mux *http.ServeMux) {
	mux.HandleFunc(c.options.OpenAPIPath, c.ServeOpenAPI)
}

func (c *Catalog) buildOpenAPILocked() ([]byte, error) {
	paths := map[string]map[string]any{}
	keys := make([]string, 0, len(c.operations))
	for key := range c.operations {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		registered := c.operations[key]
		operation, err := c.openAPIOperation(registered)
		if err != nil {
			return nil, fmt.Errorf("build operation %s: %w", registered.operation.ID, err)
		}
		pathItem := paths[registered.operation.Path]
		if pathItem == nil {
			pathItem = map[string]any{}
			paths[registered.operation.Path] = pathItem
		}
		pathItem[strings.ToLower(registered.operation.Method)] = operation
	}
	skills := make([]Skill, 0, len(c.skills))
	for _, skill := range c.skills {
		skills = append(skills, skill)
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].ID < skills[j].ID })
	document := map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title": c.options.Title, "description": c.options.Description, "version": c.options.Version,
		},
		"paths": paths,
		"x-jclaw-contract": map[string]any{
			"kind": "agent_actions", "application_id": c.app.ID, "application_version": c.app.Version,
			"contract_version": c.options.Version,
		},
	}
	if len(skills) > 0 {
		document["x-jclaw-skills"] = skills
	}
	return json.Marshal(document)
}

func (c *Catalog) openAPIOperation(registered registeredOperation) (map[string]any, error) {
	op := registered.operation
	document := map[string]any{
		"operationId":                 op.ID,
		"summary":                     op.Summary,
		"description":                 op.Description,
		"x-jclaw-required-permission": op.RequiredPermission,
		"x-jclaw-read-only":           op.ReadOnly,
		"x-jclaw-destructive":         op.Destructive,
		"x-jclaw-idempotent":          op.Idempotent,
		"x-jclaw-voice-enabled":       op.VoiceEnabled,
		"x-jclaw-chat-enabled":        op.ChatEnabled,
		"x-jclaw-capability":          op.Capability,
	}
	if op.Action != nil {
		document["x-jclaw-action"] = op.Action
	}
	if impact := strings.TrimSpace(op.Impact); impact != "" {
		document["x-jclaw-impact"] = impact
	}
	if len(op.ImpactWhen) > 0 {
		document["x-jclaw-impact-when"] = op.ImpactWhen
	}
	if op.TimeoutMS > 0 {
		document["x-jclaw-timeout-ms"] = op.TimeoutMS
	}
	if op.CacheTTLSeconds >= 0 {
		document["x-jclaw-cache-ttl-seconds"] = op.CacheTTLSeconds
	}
	parameters := make([]any, 0)
	for _, match := range pathParamPattern.FindAllStringSubmatch(op.Path, -1) {
		name := match[1]
		description := op.PathParameterDescriptions[name]
		if description == "" {
			description = name
		}
		parameters = append(parameters, map[string]any{
			"name": name, "in": "path", "required": true, "description": description,
			"schema": map[string]any{"type": "string"},
		})
	}
	requestSchema := registered.requestSchema
	if requestSchema == nil {
		var err error
		requestSchema, err = schemaFor(registered.requestType)
		if err != nil {
			return nil, err
		}
	}
	if requestSchema != nil {
		location := strings.ToLower(strings.TrimSpace(op.InputLocation))
		if location == "" {
			switch op.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodDelete:
				location = "query"
			default:
				location = "body"
			}
		}
		if location == "query" {
			parameters = append(parameters, queryParameters(requestSchema)...)
		} else {
			document["requestBody"] = map[string]any{
				"required": true,
				"content":  map[string]any{"application/json": map[string]any{"schema": requestSchema}},
			}
		}
	}
	if len(parameters) > 0 {
		document["parameters"] = parameters
	}
	responseDescription := firstNonEmpty(op.ResponseDescription, "Operation result")
	response := map[string]any{"description": responseDescription}
	responseSchema := registered.responseSchema
	if responseSchema == nil {
		var err error
		responseSchema, err = schemaFor(registered.responseType)
		if err != nil {
			return nil, err
		}
	}
	if responseSchema != nil {
		response["content"] = map[string]any{"application/json": map[string]any{"schema": responseSchema}}
	}
	document["responses"] = map[string]any{"200": response}
	return document, nil
}

func schemaFor(value reflect.Type) (map[string]any, error) {
	if isNoBody(value) {
		return nil, nil
	}
	schema, err := jsonschema.ForType(value, &jsonschema.ForOptions{IgnoreInvalidTypes: true})
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(schema)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, err
	}
	delete(result, "$schema")
	normalizeOpenAPINullableTypes(result)
	decorateSchema(result, value)
	return result, nil
}

func normalizeOpenAPINullableTypes(value any) {
	switch typed := value.(type) {
	case map[string]any:
		if rawTypes, ok := typed["type"].([]any); ok && len(rawTypes) == 2 {
			nonNull := ""
			hasNull := false
			for _, rawType := range rawTypes {
				name, _ := rawType.(string)
				if name == "null" {
					hasNull = true
				} else if name != "" {
					nonNull = name
				}
			}
			if hasNull && nonNull != "" {
				typed["type"] = nonNull
				typed["nullable"] = true
			}
		}
		for _, child := range typed {
			normalizeOpenAPINullableTypes(child)
		}
	case []any:
		for _, child := range typed {
			normalizeOpenAPINullableTypes(child)
		}
	}
}

func decorateSchema(schema map[string]any, value reflect.Type) {
	for value.Kind() == reflect.Pointer {
		value = value.Elem()
	}
	if value.Kind() != reflect.Struct {
		return
	}
	properties, _ := schema["properties"].(map[string]any)
	for _, field := range reflect.VisibleFields(value) {
		if field.Anonymous || field.PkgPath != "" {
			continue
		}
		name := strings.Split(field.Tag.Get("json"), ",")[0]
		if name == "-" {
			continue
		}
		if name == "" {
			name = field.Name
		}
		property, _ := properties[name].(map[string]any)
		if property == nil {
			continue
		}
		for _, option := range strings.Split(field.Tag.Get("jclaw"), ",") {
			key, raw, found := strings.Cut(strings.TrimSpace(option), "=")
			if !found || raw == "" {
				continue
			}
			switch key {
			case "format":
				property["format"] = raw
			case "enum":
				property["enum"] = strings.Split(raw, "|")
			case "minimum", "maximum":
				if number, err := strconv.ParseFloat(raw, 64); err == nil {
					property[key] = number
				}
			case "minLength", "maxLength", "minItems", "maxItems":
				if number, err := strconv.Atoi(raw); err == nil {
					property[key] = number
				}
			}
		}
		fieldType := field.Type
		for fieldType.Kind() == reflect.Pointer {
			fieldType = fieldType.Elem()
		}
		if fieldType.Kind() == reflect.Struct {
			decorateSchema(property, fieldType)
		} else if (fieldType.Kind() == reflect.Slice || fieldType.Kind() == reflect.Array) && fieldType.Elem().Kind() == reflect.Struct {
			if items, ok := property["items"].(map[string]any); ok {
				decorateSchema(items, fieldType.Elem())
			}
		}
	}
}

func queryParameters(schema map[string]any) []any {
	properties, _ := schema["properties"].(map[string]any)
	requiredValues, _ := schema["required"].([]any)
	required := map[string]bool{}
	for _, value := range requiredValues {
		required[fmt.Sprint(value)] = true
	}
	names := make([]string, 0, len(properties))
	for name := range properties {
		names = append(names, name)
	}
	sort.Strings(names)
	parameters := make([]any, 0, len(names))
	for _, name := range names {
		property, _ := properties[name].(map[string]any)
		parameter := map[string]any{"name": name, "in": "query", "required": required[name], "schema": property}
		if description, _ := property["description"].(string); description != "" {
			parameter["description"] = description
		}
		parameters = append(parameters, parameter)
	}
	return parameters
}

func isNoBody(value reflect.Type) bool {
	return value == reflect.TypeFor[NoBody]()
}

func (c *Catalog) invalidateLocked() {
	c.spec = nil
	c.etag = ""
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}
