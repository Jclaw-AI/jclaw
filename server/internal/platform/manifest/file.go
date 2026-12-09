package manifest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

func LoadFromFile(path string) (Manifest, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return Manifest{}, err
	}
	if err := m.Validate(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

func LoadRuntime(fallback Manifest, envKeys ...string) Manifest {
	for _, candidate := range runtimeManifestCandidates(fallback.ID, envKeys...) {
		m, err := LoadFromFile(candidate)
		if err == nil {
			return m
		}
	}
	return fallback
}

func runtimeManifestCandidates(id string, envKeys ...string) []string {
	seen := map[string]struct{}{}
	out := []string{}
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}

	for _, key := range envKeys {
		add(os.Getenv(key))
	}
	if dir := strings.TrimSpace(os.Getenv("JCLAW_MANIFEST_DIR")); dir != "" && id != "" {
		add(filepath.Join(dir, id+".json"))
	}
	if id != "" {
		add(filepath.Join("config", "manifests", id+".json"))
	}
	return out
}
