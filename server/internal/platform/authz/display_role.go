package authz

import (
	"encoding/json"
	"strings"
)

type DisplayRole struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

var displayRoleRank = map[string]int{
	"super_admin": 0,
	"boss":        1,
	"ceo":         2,
	"manager":     3,
	"member":      5,
	"bot":         6,
}

func PrimaryRoleKey(roles []string) string {
	best := ""
	bestRank := 0
	systemAdmin := false
	for _, role := range roles {
		role = normalizeKey(role)
		if role == "system_admin" {
			systemAdmin = true
			continue
		}
		if role == "" || role == "system_user" {
			continue
		}
		rank, ok := displayRoleRank[role]
		if !ok {
			rank = 4
		}
		if best == "" || rank < bestRank {
			best, bestRank = role, rank
		}
	}
	if best == "" && systemAdmin {
		return "super_admin"
	}
	if best == "" {
		return "member"
	}
	return best
}

func RoleLabel(key string, names map[string]string) string {
	key = normalizeKey(key)
	if name := strings.TrimSpace(names[key]); name != "" {
		return name
	}
	for _, role := range roleDefinitions {
		if role.Key == key {
			return role.Name
		}
	}
	return key
}

func DisplayRoleFor(roles []string, names map[string]string) DisplayRole {
	key := PrimaryRoleKey(roles)
	return DisplayRole{Key: key, Label: RoleLabel(key, names)}
}

func RoleNamesFromJSON(raw string) map[string]string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return nil
	}
	parsed := map[string]string{}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil
	}
	out := make(map[string]string, len(parsed))
	for key, name := range parsed {
		out[normalizeKey(key)] = name
	}
	return out
}

const RoleNamesSQL = `COALESCE(json_object_agg(role.key, role.name) FILTER (WHERE role.key IS NOT NULL), '{}'::json)::text`
