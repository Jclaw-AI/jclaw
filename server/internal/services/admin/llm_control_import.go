package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
)

type capSpec struct {
	key       string
	modelType string

	staged bool
}

var importCaps = []capSpec{
	{"main", "text", false},
	{"chat", "text", false},
	{"decompose", "text", false},
	{"transcribe", "text", false},
	{"vision", "vision", false},
	{"embedding", "embedding", false},
	{"asr", "asr", true},
	{"realtime", "realtime", true},
	{"voice_tts", "tts", true},
}

type importSection struct {
	capability   string
	modelType    string
	base         string
	apiKey       string
	model        string
	voice        string
	routeEnabled bool
	staged       bool

	backupBase  string
	backupKey   string
	backupModel string
}

func (s *SQLAdminStore) ImportSettingsIntoControlPlane(ctx context.Context, actor string) (map[string]any, error) {
	if s.db == nil {
		return nil, fmt.Errorf("llm control plane requires database-backed admin store")
	}
	if s.files == nil {
		return nil, fmt.Errorf("no settings.json file configured to import from")
	}
	raw, err := s.files.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	llm := mapFrom(raw["llm"])
	if len(llm) == 0 {
		return nil, fmt.Errorf("settings.json has no llm section")
	}

	var sections []importSection
	skipped := []string{}
	for _, spec := range importCaps {
		sec := mapFrom(llm[spec.key])
		if len(sec) == 0 {
			continue
		}
		base := strings.TrimSpace(stringValue(sec["base"]))
		model := strings.TrimSpace(stringValue(sec["model"]))
		voice := strings.TrimSpace(stringValue(sec["voice"]))
		enabled := boolValue(sec["enabled"])
		if spec.key == "main" {
			enabled = true
		}
		if base == "" || model == "" {

			if base != "" || model != "" || spec.staged {
				skipped = append(skipped, spec.key+"(缺 base/model,未搬)")
			}
			continue
		}

		if !spec.staged && !enabled {
			skipped = append(skipped, spec.key+"(继承主LLM,不建独立路由)")
			continue
		}
		is := importSection{
			capability:   spec.key,
			modelType:    spec.modelType,
			base:         base,
			apiKey:       strings.TrimSpace(stringValue(sec["key"])),
			model:        model,
			voice:        voice,
			routeEnabled: !spec.staged,
			staged:       spec.staged,
		}
		if backup := mapFrom(sec["backup"]); boolValue(backup["enabled"]) {
			bb := strings.TrimSpace(stringValue(backup["base"]))
			bm := strings.TrimSpace(stringValue(backup["model"]))
			if bb != "" && bm != "" {
				is.backupBase = bb
				is.backupKey = strings.TrimSpace(stringValue(backup["key"]))
				is.backupModel = bm
			}
		}
		sections = append(sections, is)
	}

	if len(sections) == 0 {
		return map[string]any{"ok": true, "imported": 0, "skipped": skipped}, nil
	}

	type provAgg struct {
		key, name, base, apiKey string
	}
	provByKey := map[string]*provAgg{}
	provKeyByBase := map[string]string{}
	ensureProvider := func(base, apiKey string) string {
		if pk, ok := provKeyByBase[base]; ok {
			if provByKey[pk].apiKey == "" && apiKey != "" {
				provByKey[pk].apiKey = apiKey
			}
			return pk
		}
		pk := providerKeyFromBase(base)
		if existing, ok := provByKey[pk]; ok && existing.base != base {
			for i := 2; ; i++ {
				alt := fmt.Sprintf("%s-%d", pk, i)
				if _, taken := provByKey[alt]; !taken {
					pk = alt
					break
				}
			}
		}
		provByKey[pk] = &provAgg{key: pk, name: providerNameFromBase(base), base: base, apiKey: apiKey}
		provKeyByBase[base] = pk
		return pk
	}

	type modelAgg struct {
		providerKey, key, modelType, voice string
		caps                               map[string]bool
	}
	modelByID := map[string]*modelAgg{}
	ensureModel := func(providerKey, model, capability, modelType, voice string) {
		id := providerKey + "\x00" + model
		m, ok := modelByID[id]
		if !ok {
			m = &modelAgg{providerKey: providerKey, key: model, caps: map[string]bool{}}
			modelByID[id] = m
		}
		if capability != "" {
			m.caps[capability] = true
		}
		if m.modelType == "" || m.modelType == "text" {
			m.modelType = modelType
		}
		if voice != "" {
			m.voice = voice
		}
	}

	type routeAgg struct {
		capability, providerKey, model string
		fallbackProvKey, fallbackModel string
		enabled, staged                bool
	}
	var routes []routeAgg
	for _, sec := range sections {
		pk := ensureProvider(sec.base, sec.apiKey)
		ensureModel(pk, sec.model, sec.capability, sec.modelType, sec.voice)
		r := routeAgg{capability: sec.capability, providerKey: pk, model: sec.model, enabled: sec.routeEnabled, staged: sec.staged}
		if sec.backupBase != "" {
			bpk := ensureProvider(sec.backupBase, sec.backupKey)
			ensureModel(bpk, sec.backupModel, sec.capability, sec.modelType, "")
			r.fallbackProvKey = bpk
			r.fallbackModel = sec.backupModel
		}
		routes = append(routes, r)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	currentRevision, err := readLLMControlPlaneRevision(ctx, tx, true)
	if err != nil {
		return nil, err
	}

	provIDByKey := map[string]string{}
	for _, p := range provByKey {
		var id string
		if err := tx.QueryRowContext(ctx, `
INSERT INTO llm_providers (key, name, protocol, base_url, status, enabled, owner_username, metadata, updated_at)
VALUES ($1, $2, 'openai_compatible', $3, 'active', true, $4, '{}'::jsonb, now())
ON CONFLICT (key) DO UPDATE SET
  name = EXCLUDED.name,
  base_url = EXCLUDED.base_url,
  status = 'active',
  enabled = true,
  updated_at = now()
RETURNING id::text`, p.key, p.name, p.base, actor).Scan(&id); err != nil {
			return nil, err
		}
		provIDByKey[p.key] = id
		if p.apiKey != "" && !isMaskedSecret(p.apiKey) {
			if _, err := tx.ExecContext(ctx, `
INSERT INTO llm_provider_secrets (provider_id, api_key, updated_at)
VALUES ($1::uuid, $2, now())
ON CONFLICT (provider_id) DO UPDATE SET api_key = EXCLUDED.api_key, updated_at = now()`,
				id, p.apiKey); err != nil {
				return nil, err
			}
		}
	}

	for _, m := range modelByID {
		caps := make([]string, 0, len(m.caps))
		for c := range m.caps {
			caps = append(caps, c)
		}
		sort.Strings(caps)
		capsJSON, _ := json.Marshal(caps)
		meta := map[string]any{}
		if m.modelType != "" {
			meta["model_type"] = m.modelType
		}
		if m.voice != "" {
			meta["voice"] = m.voice
		}
		metaJSON, _ := json.Marshal(meta)
		if _, err := tx.ExecContext(ctx, `
INSERT INTO llm_models (provider_id, key, name, enabled, capabilities, context_window, metadata, updated_at)
VALUES ($1::uuid, $2, $3, true, $4::jsonb, 0, $5::jsonb, now())
ON CONFLICT (provider_id, key) DO UPDATE SET
  enabled = true,
  capabilities = EXCLUDED.capabilities,
  metadata = llm_models.metadata || EXCLUDED.metadata,
  updated_at = now()`,
			provIDByKey[m.providerKey], m.key, m.key, string(capsJSON), string(metaJSON)); err != nil {
			return nil, err
		}
	}

	for _, r := range routes {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO llm_capabilities (key, name, updated_at)
VALUES ($1, $1, now())
ON CONFLICT (key) DO NOTHING`, r.capability); err != nil {
			return nil, err
		}
	}

	importedRoutes := []string{}
	stagedRoutes := []string{}
	for _, r := range routes {
		var fallbackID any
		if r.fallbackProvKey != "" {
			fallbackID = provIDByKey[r.fallbackProvKey]
		}
		status := "active"
		if !r.enabled {
			status = "draft"
		}
		if r.staged {

			if _, err := tx.ExecContext(ctx, `
INSERT INTO llm_routes (capability_key, provider_id, primary_model, fallback_provider_id, fallback_model, enabled, status, updated_by, updated_at)
VALUES ($1, $2::uuid, $3, $4::uuid, $5, false, 'draft', $6, now())
ON CONFLICT (capability_key) DO UPDATE SET
  provider_id = EXCLUDED.provider_id,
  primary_model = EXCLUDED.primary_model,
  fallback_provider_id = EXCLUDED.fallback_provider_id,
  fallback_model = EXCLUDED.fallback_model,
  updated_by = EXCLUDED.updated_by,
  updated_at = now()
WHERE llm_routes.provider_id IS NULL
   OR (llm_routes.capability_key = 'voice_tts' AND lower(coalesce(llm_routes.primary_model, '')) NOT LIKE '%cosyvoice%')`,
				r.capability, provIDByKey[r.providerKey], r.model, fallbackID, r.fallbackModel, actor); err != nil {
				return nil, err
			}
			stagedRoutes = append(stagedRoutes, fmt.Sprintf("%s→%s/%s", r.capability, r.providerKey, r.model))
			continue
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO llm_routes (capability_key, provider_id, primary_model, fallback_provider_id, fallback_model, enabled, status, updated_by, updated_at)
VALUES ($1, $2::uuid, $3, $4::uuid, $5, $6, $7, $8, now())
ON CONFLICT (capability_key) DO UPDATE SET
  provider_id = EXCLUDED.provider_id,
  primary_model = EXCLUDED.primary_model,
  fallback_provider_id = EXCLUDED.fallback_provider_id,
  fallback_model = EXCLUDED.fallback_model,
  enabled = EXCLUDED.enabled,
  status = EXCLUDED.status,
  updated_by = EXCLUDED.updated_by,
  updated_at = now()`,
			r.capability, provIDByKey[r.providerKey], r.model, fallbackID, r.fallbackModel, r.enabled, status, actor); err != nil {
			return nil, err
		}
		importedRoutes = append(importedRoutes, fmt.Sprintf("%s→%s/%s", r.capability, r.providerKey, r.model))
	}

	revision, err := newLLMControlPlaneRevisionAfter(currentRevision)
	if err != nil {
		return nil, err
	}
	if err := writeLLMControlPlaneRevision(ctx, tx, revision); err != nil {
		return nil, err
	}
	if err := s.recordAuditTx(ctx, tx, AuditEventRecord{
		Actor:        actor,
		Action:       "llm_control_plane.imported_from_settings",
		ResourceType: "llm_control_plane",
		ResourceID:   "import",
		Metadata: map[string]any{
			"routes": importedRoutes, "staged": stagedRoutes, "skipped": skipped, "revision": revision,
		},
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	committed = true
	return map[string]any{
		"ok":        true,
		"imported":  len(importedRoutes),
		"providers": len(provByKey),
		"models":    len(modelByID),
		"routes":    importedRoutes,
		"staged":    stagedRoutes,
		"skipped":   skipped,
		"revision":  revision,
	}, nil
}

func providerKeyFromBase(base string) string {
	host := hostOf(base)
	slug := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		if r >= 'A' && r <= 'Z' {
			return r + 32
		}
		return '-'
	}, host)
	slug = strings.Trim(slug, "-")
	if slug == "" {
		return "provider"
	}
	return slug
}

func providerNameFromBase(base string) string {
	host := hostOf(base)
	if host == "" {
		return "LLM 供应商"
	}
	return host
}

func hostOf(base string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		return ""
	}
	if !strings.Contains(base, "://") {
		base = "https://" + base
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Hostname()
}
