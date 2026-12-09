package resource

import (
	"context"
	"strings"
	"sync"
	"time"
)

const resourceDepartmentCacheTTL = 60 * time.Second

type departmentDirectory struct {
	mu        sync.Mutex
	byUser    map[string]string
	expiresAt time.Time
}

var resourceDepartmentState departmentDirectory

func (s *Service) departmentOfUser(ctx context.Context) func(string) string {
	directory := s.loadDepartmentDirectory(ctx)
	return func(username string) string {
		return directory[normalizeUsername(username)]
	}
}

func (s *Service) loadDepartmentDirectory(ctx context.Context) map[string]string {
	if s.db == nil {
		return map[string]string{}
	}
	resourceDepartmentState.mu.Lock()
	defer resourceDepartmentState.mu.Unlock()
	if resourceDepartmentState.byUser != nil && time.Now().Before(resourceDepartmentState.expiresAt) {
		return resourceDepartmentState.byUser
	}
	out := map[string]string{}
	rows, err := s.db.QueryContext(ctx, `
		SELECT lower(u.username), COALESCE(d.name, ep.department, '')
		FROM users u
		JOIN employee_profiles ep ON ep.user_id = u.id
		LEFT JOIN departments d ON d.id = ep.department_id`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var username, department string
		if rows.Scan(&username, &department) != nil {
			continue
		}
		username = normalizeUsername(username)
		department = normalizeACLToken(department)
		if username != "" && department != "" {
			out[username] = department
		}
	}
	if rows.Err() != nil {
		return map[string]string{}
	}
	resourceDepartmentState.byUser = out
	resourceDepartmentState.expiresAt = time.Now().Add(resourceDepartmentCacheTTL)
	return out
}

func resourceTeamMatches(record ResourceRecord, principal resourcePrincipal) bool {
	if principal.OwnerDepartment == nil {
		return false
	}
	ownerDepartment := normalizeACLToken(principal.OwnerDepartment(record.Owner))
	if ownerDepartment == "" {
		return false
	}
	for _, department := range principal.Departments {
		if department != "" && strings.EqualFold(department, ownerDepartment) {
			return true
		}
	}
	return false
}
