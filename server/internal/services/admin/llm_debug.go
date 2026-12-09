package admin

import (
	"net/http"
	"os"
	"runtime"
	"time"
)

func (s *Service) handleAPIHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	writeJSON(w, http.StatusOK, s.adminHealthSnapshot(r.Context()))
}

func (s *Service) handleAdminLLMDebug(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	settings, err := s.store.GetSettings(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	llm := maskLLMConfig(cloneMap(mapFrom(settings["llm"])))
	envFallback := map[string]string{}
	for _, key := range []string{"LLM_UPSTREAM_BASE", "LLM_DEFAULT_MODEL", "JCLAW_LLM_TIMEOUT_MS", "LLM_UPSTREAM_KEY"} {
		if value, ok := os.LookupEnv(key); ok {
			envFallback[key] = sanitizeEnvValue(key, value)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"settings_file":       s.config.SettingsFile,
		"settings_file_mtime": fileMTime(s.config.SettingsFile),
		"llm_settings":        llm,
		"env_fallback":        envFallback,
		"effective_calls":     map[string]any{"default": effectiveLLMDebug(llm, envFallback, ""), "chat": effectiveLLMDebug(llm, envFallback, "chat"), "decompose": effectiveLLMDebug(llm, envFallback, "decompose"), "transcribe": effectiveLLMDebug(llm, envFallback, "transcribe")},
		"go_version":          runtime.Version(),
	})
}

func effectiveLLMDebug(llm map[string]any, envFallback map[string]string, purpose string) map[string]any {
	main := mapFrom(llm["main"])
	pick := main
	source := "settings.main"
	if purpose != "" {
		override := mapFrom(llm[purpose])
		if boolValue(override["enabled"]) {
			pick = override
			source = "override:" + purpose
		}
	}
	if len(pick) == 0 {
		source = "env-fallback"
	}
	return map[string]any{"base": firstNonEmpty(stringFromAny(pick["base"]), envFallback["LLM_UPSTREAM_BASE"]), "model": firstNonEmpty(stringFromAny(pick["model"]), envFallback["LLM_DEFAULT_MODEL"]), "source": source}
}

func fileMTime(file string) any {
	info, err := os.Stat(file)
	if err != nil {
		return nil
	}
	return info.ModTime().UTC().Format(time.RFC3339)
}
