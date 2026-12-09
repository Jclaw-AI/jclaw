package llmconfig

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/llmcontrol"
)

type Section struct {
	Provider string `json:"provider"`
	Base     string `json:"base"`
	Key      string `json:"key"`
	Model    string `json:"model"`
	Voice    string `json:"voice"`
	Enabled  *bool  `json:"enabled"`
}

func (s Section) enabledOrDefault() bool { return s.Enabled == nil || *s.Enabled }

func (s Section) Usable() bool {
	return strings.TrimSpace(s.Base) != "" && s.enabledOrDefault()
}

type Source string

const (
	SourceControlPlane Source = "control-plane"
	SourceSettingsFile Source = "settings-file"
	SourceEnv          Source = "env"
	SourceNone         Source = "none"
)

type Request struct {
	DB           *sql.DB
	SettingsFile string

	Capability string
	Aliases    []string

	SectionName string

	InheritSection string

	Env *Section
}

type Resolution struct {
	OK      bool
	Source  Source
	Route   *llmcontrol.RouteBinding
	Section Section
}

func Resolve(ctx context.Context, req Request) Resolution {
	capability := strings.TrimSpace(req.Capability)
	if req.DB != nil {
		keys := append([]string{capability}, req.Aliases...)
		if binding, err := llmcontrol.Resolve(ctx, req.DB, keys...); err == nil && binding != nil &&
			strings.TrimSpace(binding.Primary.BaseURL) != "" {
			return Resolution{OK: true, Source: SourceControlPlane, Route: binding, Section: sectionFromRoute(binding)}
		}
	}
	sectionName := strings.TrimSpace(req.SectionName)
	if sectionName == "" {
		sectionName = capability
	}
	if section, ok := SettingsSection(req.SettingsFile, sectionName, req.InheritSection); ok {
		LogFallback(capability, SourceSettingsFile)
		return Resolution{OK: true, Source: SourceSettingsFile, Section: section}
	}
	if req.Env != nil && strings.TrimSpace(req.Env.Base) != "" {
		LogFallback(capability, SourceEnv)
		return Resolution{OK: true, Source: SourceEnv, Section: *req.Env}
	}
	LogFallback(capability, SourceNone)
	return Resolution{OK: false, Source: SourceNone}
}

func SettingsSection(settingsFile string, name string, inherit string) (Section, bool) {
	sections, ok := readSettingsLLM(settingsFile)
	if !ok {
		return Section{}, false
	}
	if inherit != "" {
		primary := sections[name]
		if primary.Enabled != nil && *primary.Enabled && strings.TrimSpace(primary.Base) != "" {
			return primary, true
		}
		fallback := sections[inherit]
		if fallback.Usable() && strings.TrimSpace(fallback.Model) != "" {
			return fallback, true
		}
		return Section{}, false
	}
	section := sections[name]
	if !section.Usable() {
		return Section{}, false
	}
	return section, true
}

func readSettingsLLM(settingsFile string) (map[string]Section, bool) {
	path := strings.TrimSpace(settingsFile)
	if path == "" {
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var parsed struct {
		LLM map[string]Section `json:"llm"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.LLM == nil {
		return nil, false
	}
	return parsed.LLM, true
}

func sectionFromRoute(binding *llmcontrol.RouteBinding) Section {
	return Section{
		Base:  strings.TrimSpace(binding.Primary.BaseURL),
		Key:   strings.TrimSpace(binding.Primary.APIKey),
		Model: strings.TrimSpace(binding.Primary.ModelKey),
	}
}

func LogFallback(capability string, source Source) {
	key := capability + "|" + string(source)
	now := time.Now()
	fallbackLogMu.Lock()
	last, seen := fallbackLogAt[key]
	if seen && now.Sub(last) < 5*time.Minute {
		fallbackLogMu.Unlock()
		return
	}
	fallbackLogAt[key] = now
	fallbackLogMu.Unlock()
	log.Printf("[llmconfig] fallback capability=%s source=%s (control-plane 未命中)", capability, source)
}

var (
	fallbackLogMu sync.Mutex
	fallbackLogAt = map[string]time.Time{}
)

func SettingsSectionRaw(settingsFile string, name string) (Section, bool) {
	sections, ok := readSettingsLLM(settingsFile)
	if !ok {
		return Section{}, false
	}
	section, exists := sections[name]
	if !exists {
		return Section{}, false
	}
	if section.Enabled != nil && !*section.Enabled {
		return Section{}, false
	}
	return section, true
}
