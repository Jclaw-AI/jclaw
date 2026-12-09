package manifest

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
)

const (
	TypeCoreApp     = "core-app"
	TypeUIApp       = "ui-app"
	TypeAPIService  = "api-service"
	TypeWorker      = "worker-service"
	TypeIntegration = "integration-service"

	AppEvalCasesSchemaVersion = "jclaw.agent.app-eval-cases.v1"
)

type Manifest struct {
	ID           string                `json:"id"`
	Name         string                `json:"name"`
	Type         string                `json:"type"`
	Version      string                `json:"version"`
	Description  string                `json:"description,omitempty"`
	Icon         string                `json:"icon,omitempty"`
	Health       string                `json:"health"`
	Entry        string                `json:"entry"`
	Menus        []MenuItem            `json:"menus,omitempty"`
	Permissions  []Permission          `json:"permissions,omitempty"`
	API          APIContract           `json:"api,omitempty"`
	Events       EventContract         `json:"events,omitempty"`
	ToolProvider *ToolProviderContract `json:"tool_provider,omitempty"`
	Metadata     map[string]any        `json:"metadata,omitempty"`
}

type MenuItem struct {
	Key          string     `json:"key"`
	Label        string     `json:"label"`
	Path         string     `json:"path"`
	Icon         string     `json:"icon,omitempty"`
	Permission   string     `json:"permission,omitempty"`
	Order        int        `json:"order,omitempty"`
	UIPath       string     `json:"ui_path,omitempty"`
	UIPaths      []string   `json:"ui_paths,omitempty"`
	UISection    string     `json:"ui_section,omitempty"`
	UIGroup      string     `json:"ui_group,omitempty"`
	UIGroupLabel string     `json:"ui_group_label,omitempty"`
	UIGroupIcon  string     `json:"ui_group_icon,omitempty"`
	UIGroupMode  string     `json:"ui_group_mode,omitempty"`
	UIGroupOrder int        `json:"ui_group_order,omitempty"`
	UISurfaces   []string   `json:"ui_surfaces,omitempty"`
	Children     []MenuItem `json:"children,omitempty"`
}

type Permission struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type APIContract struct {
	OpenAPI                   string `json:"openapi,omitempty"`
	AgentActions              string `json:"agent_actions,omitempty"`
	AgentActionsVersion       string `json:"agent_actions_version,omitempty"`
	AgentActionsRevision      string `json:"agent_actions_revision,omitempty"`
	EvidenceContracts         string `json:"evidence_contracts,omitempty"`
	EvidenceContractsVersion  string `json:"evidence_contracts_version,omitempty"`
	EvidenceContractsRevision string `json:"evidence_contracts_revision,omitempty"`
	EvalCases                 string `json:"eval_cases,omitempty"`
	EvalCasesVersion          string `json:"eval_cases_version,omitempty"`
	EvalCasesRevision         string `json:"eval_cases_revision,omitempty"`
}

type EventContract struct {
	Publishes  []string `json:"publishes,omitempty"`
	Subscribes []string `json:"subscribes,omitempty"`
}

type ToolProviderContract struct {
	Protocol               string `json:"protocol"`
	Transport              string `json:"transport"`
	Endpoint               string `json:"endpoint"`
	AuthMode               string `json:"auth_mode,omitempty"`
	VoiceEnabled           *bool  `json:"voice_enabled,omitempty"`
	ChatEnabled            *bool  `json:"chat_enabled,omitempty"`
	RequiredPermission     string `json:"required_permission,omitempty"`
	DefaultTimeoutMS       int    `json:"default_timeout_ms,omitempty"`
	DefaultCacheTTLSeconds int    `json:"default_cache_ttl_seconds,omitempty"`
}

func (m Manifest) Validate() error {
	if strings.TrimSpace(m.ID) == "" {
		return errors.New("manifest.id is required")
	}
	if strings.TrimSpace(m.Name) == "" {
		return errors.New("manifest.name is required")
	}
	if strings.TrimSpace(m.Type) == "" {
		return errors.New("manifest.type is required")
	}
	if !validID(m.ID) {
		return fmt.Errorf("manifest.id %q must use lowercase letters, numbers, dash or underscore", m.ID)
	}
	for _, item := range m.Menus {
		if err := item.Validate(); err != nil {
			return err
		}
	}
	if m.ToolProvider != nil {
		if strings.TrimSpace(m.ToolProvider.Protocol) != "mcp" {
			return errors.New("manifest.tool_provider.protocol must be mcp")
		}
		if strings.TrimSpace(m.ToolProvider.Transport) != "streamable_http" {
			return errors.New("manifest.tool_provider.transport must be streamable_http")
		}
		if strings.TrimSpace(m.ToolProvider.Endpoint) == "" {
			return errors.New("manifest.tool_provider.endpoint is required")
		}
	}
	evidencePath := strings.TrimSpace(m.API.EvidenceContracts)
	evidenceVersion := strings.TrimSpace(m.API.EvidenceContractsVersion)
	evidenceRevision := strings.TrimSpace(m.API.EvidenceContractsRevision)
	evidenceFields := 0
	for _, value := range []string{evidencePath, evidenceVersion, evidenceRevision} {
		if value != "" {
			evidenceFields++
		}
	}
	if evidenceFields != 0 && evidenceFields != 3 {
		return errors.New("manifest.api evidence contract fields must be all empty or all present")
	}
	if evidenceFields == 3 {
		if !strings.HasPrefix(evidencePath, "/") {
			return errors.New("manifest.api.evidence_contracts must begin with /")
		}
		if strings.HasPrefix(evidencePath, "//") || strings.ContainsAny(evidencePath, "?#\\\x00\r\n") {
			return errors.New("manifest.api.evidence_contracts must be a site-local absolute path")
		}
	}
	evalPath := strings.TrimSpace(m.API.EvalCases)
	evalVersion := strings.TrimSpace(m.API.EvalCasesVersion)
	evalRevision := strings.TrimSpace(m.API.EvalCasesRevision)
	evalFields := 0
	for _, value := range []string{evalPath, evalVersion, evalRevision} {
		if value != "" {
			evalFields++
		}
	}
	if evalFields != 0 && evalFields != 3 {
		return errors.New("manifest.api eval case fields must be all empty or all present")
	}
	if evalFields == 3 {
		if !strings.HasPrefix(evalPath, "/") {
			return errors.New("manifest.api.eval_cases must begin with /")
		}
		if strings.HasPrefix(evalPath, "//") || strings.ContainsAny(evalPath, "?#\\\x00\r\n") {
			return errors.New("manifest.api.eval_cases must be a site-local absolute path")
		}
		if evalVersion != AppEvalCasesSchemaVersion {
			return fmt.Errorf("manifest.api.eval_cases_version must be %s", AppEvalCasesSchemaVersion)
		}
		if len(evalRevision) > 128 || strings.ContainsAny(evalRevision, "\x00\r\n") {
			return errors.New("manifest.api.eval_cases_revision is invalid")
		}
	}
	return nil
}

func (m Manifest) HealthPath() string {
	if strings.TrimSpace(m.Health) == "" {
		return "/healthz"
	}
	return normalizePath(m.Health)
}

func (m Manifest) EntryPath() string {
	if strings.TrimSpace(m.Entry) == "" {
		return "/"
	}
	return normalizePath(m.Entry)
}

func (m MenuItem) Validate() error {
	if strings.TrimSpace(m.Key) == "" {
		return errors.New("menu.key is required")
	}
	if strings.TrimSpace(m.Label) == "" {
		return fmt.Errorf("menu %q label is required", m.Key)
	}
	if strings.TrimSpace(m.Path) == "" {
		return fmt.Errorf("menu %q path is required", m.Key)
	}
	for _, child := range m.Children {
		if err := child.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func NormalizeBaseURL(raw string) (*url.URL, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil, errors.New("base_url is required")
	}
	parsed, err := url.Parse(text)
	if err != nil {
		return nil, err
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("unsupported scheme %q", parsed.Scheme)
	}
	if parsed.Host == "" {
		return nil, errors.New("base_url host is required")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed, nil
}

func JoinURL(base *url.URL, subPath string) string {
	cp := *base
	cp.Path = singleJoiningSlash(cp.Path, normalizePath(subPath))
	return cp.String()
}

func normalizePath(value string) string {
	text := strings.TrimSpace(value)
	if text == "" {
		return "/"
	}
	if !strings.HasPrefix(text, "/") {
		text = "/" + text
	}
	return path.Clean(text)
}

func validID(value string) bool {
	for _, r := range value {
		if r >= 'a' && r <= 'z' {
			continue
		}
		if r >= '0' && r <= '9' {
			continue
		}
		if r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func singleJoiningSlash(a, b string) string {
	aslash := strings.HasSuffix(a, "/")
	bslash := strings.HasPrefix(b, "/")
	switch {
	case aslash && bslash:
		return a + b[1:]
	case !aslash && !bslash:
		return a + "/" + b
	default:
		return a + b
	}
}
