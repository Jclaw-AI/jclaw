package worker

import (
	"context"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
)

func (s *Service) teamVisibleUsernames(actor string) (map[string]struct{}, bool, error) {
	visible, handled, err := s.teamVisibleUsernamesBeforeCompany(actor)
	if err != nil || visible == nil {
		return visible, handled, err
	}
	company, err := s.companyVisible(context.Background(), orgboundaryViewerFor(actor))
	if err != nil {
		return nil, handled, err
	}
	return intersectCompanySet(visible, company), handled, nil
}

func (s *Service) teamVisibleUsernamesBeforeCompany(actor string) (map[string]struct{}, bool, error) {
	actor = normalizeUsername(actor)
	if actor == "" {
		return map[string]struct{}{}, true, nil
	}
	if visible, handled, err := s.teamVisibleUsernamesFromDB(actor); handled {
		return visible, true, err
	}
	members, err := s.loadWorkerEmployees()
	if err != nil {
		return nil, false, err
	}
	if len(members) == 0 {
		return nil, false, nil
	}
	if _, ok := members[actor]; !ok {
		return map[string]struct{}{}, true, nil
	}

	if isCompanyWideRole(stringFromAny(members[actor]["role"])) {
		all := map[string]struct{}{}
		for username, record := range members {
			username = normalizeUsername(username)
			if username == "" || username == actor || explicitFalseAny(record["active"]) {
				continue
			}
			all[username] = struct{}{}
		}
		return all, true, nil
	}
	out := map[string]struct{}{}
	stack := []string{actor}
	seen := map[string]struct{}{}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if _, ok := seen[current]; ok {
			continue
		}
		seen[current] = struct{}{}
		candidates := anyStrings(members[current]["direct_reports"])
		for username, record := range members {
			if normalizeUsername(stringFromAny(record["reports_to"])) == current {
				candidates = append(candidates, username)
			}
		}
		for _, raw := range candidates {
			username := normalizeUsername(raw)
			if username == "" || username == actor {
				continue
			}
			if explicitFalseAny(members[username]["active"]) {
				continue
			}
			if _, ok := out[username]; ok {
				continue
			}
			out[username] = struct{}{}
			stack = append(stack, username)
		}
	}

	if isManagerRole(stringFromAny(members[actor]["role"])) {
		actorDept := strings.TrimSpace(stringFromAny(members[actor]["department"]))
		if actorDept != "" {
			for username, record := range members {
				username = normalizeUsername(username)
				if username == "" || username == actor || explicitFalseAny(record["active"]) {
					continue
				}
				if strings.EqualFold(strings.TrimSpace(stringFromAny(record["department"])), actorDept) {
					out[username] = struct{}{}
				}
			}
		}
	}
	return out, true, nil
}

func (s *Service) teamVisibleUsernamesFromDB(actor string) (map[string]struct{}, bool, error) {
	if s.db == nil {
		return nil, false, nil
	}
	directory, err := orgscope.Directory(context.Background(), s.db)
	if err != nil || len(directory) == 0 {
		return nil, false, err
	}
	if member, ok := directory[actor]; !ok || !member.Active {
		return map[string]struct{}{}, true, nil
	}
	if isCompanyWideRole(directory[actor].Role) {
		all := map[string]struct{}{}
		for username, member := range directory {
			username = normalizeUsername(username)
			if username == "" || username == actor || !member.Active {
				continue
			}
			all[username] = struct{}{}
		}
		return all, true, nil
	}
	descendants, err := orgscope.DescendantUsernames(context.Background(), s.db, actor)
	if err != nil {
		return nil, true, err
	}
	out := make(map[string]struct{}, len(descendants))
	for _, username := range descendants {
		username = normalizeUsername(username)
		if username == "" || username == actor {
			continue
		}
		out[username] = struct{}{}
	}

	if member, ok := directory[actor]; ok && isManagerRole(member.Role) {
		peers, perr := orgscope.DepartmentUsernames(context.Background(), s.db, actor, false)
		if perr != nil {
			return nil, true, perr
		}
		for _, username := range peers {
			username = normalizeUsername(username)
			if username == "" || username == actor {
				continue
			}
			out[username] = struct{}{}
		}
	}
	return out, true, nil
}

func isCompanyWideRole(role string) bool {
	role = strings.ToLower(strings.TrimSpace(role))
	for _, kw := range []string{"ceo", "founder", "社长", "boss", "system_admin", "super_admin", "admin"} {
		if strings.Contains(role, kw) {
			return true
		}
	}
	return false
}

func isManagerRole(role string) bool {
	role = strings.ToLower(strings.TrimSpace(role))
	for _, kw := range []string{"manager", "lead", "supervisor", "部长", "主管", "ceo", "founder", "社长", "admin", "boss"} {
		if strings.Contains(role, kw) {
			return true
		}
	}
	return false
}
