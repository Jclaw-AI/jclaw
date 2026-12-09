package resource

import (
	"net/http"
	"strings"
)

type resourcePrincipal struct {
	Username    string
	Roles       []string
	Groups      []string
	Departments []string
	Projects    []string
	Active      bool

	OwnerDepartment func(owner string) string

	OwnerInCompany func(owner string) bool

	TeamReadAll bool

	OwnerInOwnCompany func(owner string) bool
}

func (p resourcePrincipal) ownerInOwnCompany(owner string) bool {
	if p.OwnerInOwnCompany == nil {
		return p.ownerInCompany(owner)
	}
	return p.OwnerInOwnCompany(owner)
}

func (p resourcePrincipal) ownerInCompany(owner string) bool {
	return p.OwnerInCompany == nil || p.OwnerInCompany(owner)
}

func (s *Service) resourcePrincipalFromRequest(r *http.Request) (resourcePrincipal, bool) {
	identity, ok := s.sessionIdentity(r)
	if !ok || strings.TrimSpace(identity.Username) == "" {
		return resourcePrincipal{}, false
	}
	principal := resourcePrincipal{
		Username:    normalizeUsername(identity.Username),
		Roles:       splitACLValues(identity.Roles),
		Groups:      appendNormalizedACLValues(identity.Groups),
		Departments: appendNormalizedACLValues([]string{identity.Department}),
		Projects:    appendNormalizedACLValues(identity.Projects),
		Active:      true,

		OwnerDepartment: s.departmentOfUser(r.Context()),
		TeamReadAll:     s.teamReadAllFor(r.Context(), identity),
	}
	resolver := s.companyResolver()
	viewerName := principal.Username
	ctx := r.Context()
	principal.OwnerInOwnCompany = func(owner string) bool {
		same, err := resolver.SameCompany(ctx, viewerName, owner)
		return err == nil && same
	}
	visible, err := s.companyResolver().VisibleCompanyUsernames(r.Context(), resourceViewer(identity))
	if err != nil {

		principal.OwnerInCompany = func(string) bool { return false }
	} else if visible != nil {
		principal.OwnerInCompany = func(owner string) bool {
			_, ok := visible[normalizeUsername(owner)]
			return ok
		}
	}
	return principal, principal.Username != ""
}

func canReadResource(record ResourceRecord, principal resourcePrincipal) bool {
	return canAccessResource(record, principal, "read")
}

func canRevealResource(record ResourceRecord, principal resourcePrincipal) bool {
	return canAccessResource(record, principal, "reveal")
}

func canEditResource(record ResourceRecord, principal resourcePrincipal) bool {
	return canAccessResource(record, principal, "edit")
}

func readableResources(records []ResourceRecord, principal resourcePrincipal) []ResourceRecord {
	out := make([]ResourceRecord, 0, len(records))
	for _, record := range records {
		if canReadResource(record, principal) {
			out = append(out, record)
		}
	}
	return out
}

func canAccessResource(record ResourceRecord, principal resourcePrincipal, action string) bool {
	if principal.Username == "" || !principal.Active {
		return false
	}
	record = normalizeResource(record)
	if normalizeUsername(record.Owner) == principal.Username && principal.Username != "" {
		return true
	}
	sameCompany := principal.ownerInCompany(record.Owner)
	if action == "read" {

		if record.Visibility == visibilityGroup {
			return true
		}

		if (record.Visibility == "public" || record.Visibility == "company" || aclBool(record.ACL, "public")) && sameCompany {
			return true
		}

		if record.Visibility == "team" && resourceTeamMatches(record, principal) {
			return true
		}

		if record.Visibility == "team" && principal.TeamReadAll && principal.ownerInOwnCompany(record.Owner) {
			return true
		}
		return explicitResourceReadACLMatches(record, principal, sameCompany)
	}
	if action == "reveal" {
		return explicitResourceReadACLMatches(record, principal, sameCompany)
	}
	if (aclBool(record.ACL, "public_edit") || aclBool(record.ACL, "public_write")) && sameCompany {
		return true
	}
	if aclListMatches(record.ACL["editors"], []string{principal.Username}) ||
		aclListMatches(record.ACL["writers"], []string{principal.Username}) {
		return true
	}
	for _, key := range []string{"edit", "editor", "editors", "write", "writer", "writers"} {
		if aclScopeMatches(record.ACL, key, principal, sameCompany) {
			return true
		}
	}
	return false
}

func explicitResourceReadACLMatches(record ResourceRecord, principal resourcePrincipal, sameCompany bool) bool {
	if aclPrincipalMatches(record.ACL, principal, sameCompany) {
		return true
	}

	if aclListMatches(record.Payload["shared_with"], []string{principal.Username}) {
		return true
	}
	for _, key := range []string{"read", "reader", "readers", "view", "viewer", "viewers"} {
		if aclScopeMatches(record.ACL, key, principal, sameCompany) {
			return true
		}
	}
	return false
}

func aclScopeMatches(acl map[string]any, key string, principal resourcePrincipal, sameCompany bool) bool {
	if acl == nil {
		return false
	}
	value, ok := acl[key]
	if !ok || value == nil {
		return false
	}
	if aclListMatches(value, []string{principal.Username}) {
		return true
	}
	if scope, ok := value.(map[string]any); ok {
		return aclPrincipalMatches(scope, principal, sameCompany)
	}
	return false
}

func aclPrincipalMatches(acl map[string]any, principal resourcePrincipal, sameCompany bool) bool {
	if acl == nil {
		return false
	}
	if aclListMatches(acl["users"], []string{principal.Username}) ||
		aclListMatches(acl["departments"], principal.Departments) {
		return true
	}
	if !sameCompany {
		return false
	}
	return aclListMatches(acl["roles"], principal.Roles) ||
		aclListMatches(acl["groups"], principal.Groups) ||
		aclListMatches(acl["projects"], principal.Projects)
}

func aclBool(acl map[string]any, key string) bool {
	if acl == nil {
		return false
	}
	return boolish(acl[key])
}

func aclListMatches(value any, candidates []string) bool {
	values := aclStringList(value)
	if len(values) == 0 || len(candidates) == 0 {
		return false
	}
	hasCandidate := false
	for _, candidate := range candidates {
		if normalizeACLToken(candidate) != "" {
			hasCandidate = true
			break
		}
	}
	set := map[string]struct{}{}
	for _, value := range values {
		value = normalizeACLToken(value)

		if value == "*" && hasCandidate {
			return true
		}
		if value != "" {
			set[value] = struct{}{}
		}
	}
	for _, candidate := range candidates {
		candidate = normalizeACLToken(candidate)
		if candidate == "" {
			continue
		}
		if _, ok := set[candidate]; ok {
			return true
		}
	}
	return false
}

func aclStringList(value any) []string {
	switch typed := value.(type) {
	case nil:
		return nil
	case string:
		return splitACLValues(typed)
	case []string:
		return appendNormalizedACLValues(nil, typed...)
	case []any:
		out := []string{}
		for _, item := range typed {
			out = append(out, aclStringList(item)...)
		}
		return appendNormalizedACLValues(nil, out...)
	default:
		return splitACLValues(stringFromAny(typed))
	}
}

func splitACLValues(value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n'
	})
	return appendNormalizedACLValues(nil, fields...)
}

func appendNormalizedACLValues(base []string, values ...string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(base)+len(values))
	for _, value := range base {
		value = normalizeACLToken(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	for _, value := range values {
		value = normalizeACLToken(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func normalizeACLToken(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func isInactiveACLValue(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "0", "false", "no", "inactive", "disabled", "deleted":
		return true
	default:
		return false
	}
}
