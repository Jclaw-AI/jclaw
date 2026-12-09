package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/registry"
)

type AppSource struct {
	BaseURL  string             `json:"base_url"`
	Manifest *manifest.Manifest `json:"manifest,omitempty"`
}

type RegisterResult struct {
	BaseURL string
	Record  registry.AppRecord
	Err     error
}

type Registrar interface {
	Register(ctx context.Context, rawBaseURL string) (registry.AppRecord, error)
}

type StaticRegistrar interface {
	Registrar
	RegisterStatic(ctx context.Context, rawBaseURL string, m manifest.Manifest) (registry.AppRecord, error)
}

func LoadAppSources(path string) ([]AppSource, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var sources []AppSource
	if err := json.Unmarshal(body, &sources); err != nil {
		return nil, err
	}
	for i, source := range sources {
		source.BaseURL = strings.TrimSpace(source.BaseURL)
		if source.BaseURL == "" {
			return nil, fmt.Errorf("apps config item %d base_url is required", i)
		}
		if _, err := manifest.NormalizeBaseURL(source.BaseURL); err != nil {
			return nil, fmt.Errorf("apps config item %d base_url: %w", i, err)
		}
		if source.Manifest != nil {
			if err := source.Manifest.Validate(); err != nil {
				return nil, fmt.Errorf("apps config item %d manifest: %w", i, err)
			}
		}
		sources[i] = source
	}
	return sources, nil
}

func RegisterApps(ctx context.Context, registrar Registrar, sources []AppSource) []RegisterResult {
	results := make([]RegisterResult, 0, len(sources))
	seen := map[string]struct{}{}
	for _, source := range sources {
		key := strings.TrimSpace(source.BaseURL)
		result := RegisterResult{BaseURL: key}
		if _, ok := seen[key]; ok {
			result.Err = errors.New("duplicate base_url")
			results = append(results, result)
			continue
		}
		seen[key] = struct{}{}

		var record registry.AppRecord
		var err error
		if source.Manifest != nil {
			staticRegistrar, ok := registrar.(StaticRegistrar)
			if !ok {
				err = errors.New("registrar does not support static manifest")
			} else {
				record, err = staticRegistrar.RegisterStatic(ctx, key, *source.Manifest)
			}
		} else {
			record, err = registrar.Register(ctx, key)
		}
		result.Record = record
		result.Err = err
		results = append(results, result)
	}
	return results
}
