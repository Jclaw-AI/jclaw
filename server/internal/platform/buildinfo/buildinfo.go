package buildinfo

import (
	"runtime/debug"
	"strings"
	"sync"
)

var (
	revision string
	builtAt  string
)

var (
	once            sync.Once
	resolvedRev     string
	resolvedBuiltAt string
)

func resolve() {
	once.Do(func() {
		resolvedRev = strings.TrimSpace(revision)
		resolvedBuiltAt = strings.TrimSpace(builtAt)
		if resolvedRev != "" && resolvedBuiltAt != "" {
			return
		}
		info, ok := debug.ReadBuildInfo()
		if !ok {
			return
		}
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				if resolvedRev == "" {
					resolvedRev = strings.TrimSpace(setting.Value)
				}
			case "vcs.time":
				if resolvedBuiltAt == "" {
					resolvedBuiltAt = strings.TrimSpace(setting.Value)
				}
			}
		}
	})
}

func Revision() string {
	resolve()
	if resolvedRev == "" {
		return "unknown"
	}
	return resolvedRev
}

func BuiltAt() string {
	resolve()
	return resolvedBuiltAt
}

func Annotate(payload map[string]any) map[string]any {
	if payload == nil {
		payload = map[string]any{}
	}
	if _, exists := payload["revision"]; !exists {
		payload["revision"] = Revision()
	}
	if _, exists := payload["built_at"]; !exists {
		if at := BuiltAt(); at != "" {
			payload["built_at"] = at
		}
	}
	return payload
}
