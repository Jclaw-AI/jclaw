package authz

import (
	"sort"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
)

func ManifestPermissions(manifests []manifest.Manifest) []Permission {
	byKey := map[string]Permission{}
	add := func(permission Permission) {
		permission.Key = normalizeKey(permission.Key)
		if permission.Key == "" {
			return
		}
		if permission.Service == "" {
			permission.Service = serviceFromKey(permission.Key)
		}
		if permission.Name == "" {
			permission.Name = permission.Key
		}
		current, ok := byKey[permission.Key]
		if !ok {
			byKey[permission.Key] = permission
			return
		}
		byKey[permission.Key] = mergePermission(current, permission)
	}
	for _, item := range manifests {
		fallbackService := normalizeManifestService(item.ID)
		for _, permission := range item.Permissions {
			add(Permission{
				Key:         permission.Key,
				Service:     fallbackService,
				Name:        firstNonEmptyPermission(permission.Label, permission.Key),
				Description: strings.TrimSpace(permission.Description),
			})
		}
		collectMenuPermissions(item.Menus, fallbackService, add)
	}
	return sortPermissionsMap(byKey)
}

func MergePermissions(groups ...[]Permission) []Permission {
	byKey := map[string]Permission{}
	for _, group := range groups {
		for _, permission := range group {
			permission.Key = normalizeKey(permission.Key)
			if permission.Key == "" {
				continue
			}
			if permission.Service == "" {
				permission.Service = serviceFromKey(permission.Key)
			}
			if permission.Name == "" {
				permission.Name = permission.Key
			}
			current, ok := byKey[permission.Key]
			if !ok {
				byKey[permission.Key] = permission
				continue
			}
			byKey[permission.Key] = mergePermission(current, permission)
		}
	}
	return sortPermissionsMap(byKey)
}

func collectMenuPermissions(items []manifest.MenuItem, fallbackService string, add func(Permission)) {
	for _, item := range items {
		if key := normalizeKey(item.Permission); key != "" {
			add(Permission{
				Key:         key,
				Service:     fallbackService,
				Name:        firstNonEmptyPermission(strings.TrimSpace(item.Label), key),
				Description: "Declared by manifest menu",
			})
		}
		collectMenuPermissions(item.Children, fallbackService, add)
	}
}

func mergePermission(current Permission, incoming Permission) Permission {
	current.Key = normalizeKey(firstNonEmptyPermission(current.Key, incoming.Key))
	current.Service = firstNonEmptyPermission(current.Service, incoming.Service)
	current.Name = firstNonEmptyPermission(current.Name, incoming.Name, current.Key)
	current.Description = firstNonEmptyPermission(current.Description, incoming.Description)
	return current
}

func sortPermissionsMap(byKey map[string]Permission) []Permission {
	out := make([]Permission, 0, len(byKey))
	for _, permission := range byKey {
		if permission.Service == "" {
			permission.Service = serviceFromKey(permission.Key)
		}
		if permission.Name == "" {
			permission.Name = permission.Key
		}
		out = append(out, permission)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Service == out[j].Service {
			return out[i].Key < out[j].Key
		}
		return out[i].Service < out[j].Service
	})
	return out
}

func normalizeManifestService(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	id = strings.TrimPrefix(id, "jclaw-")
	id = strings.ReplaceAll(id, "_", "-")
	id = strings.ReplaceAll(id, "-", ".")
	for i, r := range id {
		if r == '.' {
			return id[:i]
		}
	}
	if id == "" {
		return "custom"
	}
	return id
}

func firstNonEmptyPermission(values ...string) string {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			return value
		}
	}
	return ""
}
