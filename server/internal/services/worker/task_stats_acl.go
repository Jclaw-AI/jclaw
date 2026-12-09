package worker

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

var (
	errTaskStatsForbidden        = errors.New("task statistics target is outside the visible organization scope")
	errTaskStatsScopeUnavailable = errors.New("task statistics organization scope is unavailable")
)

type taskStatsScope string

const (
	taskStatsScopeSelf         taskStatsScope = "self"
	taskStatsScopeDepartment   taskStatsScope = "department"
	taskStatsScopeOrganization taskStatsScope = "organization"
)

type taskStatsVisibility struct {
	usernames []string
	allowed   map[string]struct{}
	scope     taskStatsScope

	audience taskAudienceFilter
}

func (v taskStatsVisibility) visibleTask(task map[string]any) bool {
	return taskVisibleToAny(task, v.usernames) && v.audience.allowsLegacy(task)
}

func (v taskStatsVisibility) maySeeUnassigned() bool {
	return v.scope == taskStatsScopeOrganization || v.scope == taskStatsScopeDepartment
}

func newTaskStatsVisibility(usernames []string, scope taskStatsScope) taskStatsVisibility {
	visibility := taskStatsVisibility{allowed: map[string]struct{}{}, scope: scope}
	for _, username := range usernames {
		username = normalizeUsername(username)
		if username == "" {
			continue
		}
		if _, exists := visibility.allowed[username]; exists {
			continue
		}
		visibility.allowed[username] = struct{}{}
		visibility.usernames = append(visibility.usernames, username)
	}
	return visibility
}

func (v taskStatsVisibility) allows(username string) bool {
	_, ok := v.allowed[normalizeUsername(username)]
	return ok
}

func (v taskStatsVisibility) authorizeFilter(filter taskPageFilter) error {
	targets := append([]string{filter.Creator, filter.Assignee}, filter.Participants...)
	for _, target := range targets {
		if normalizeUsername(target) != "" && !v.allows(target) {
			return errTaskStatsForbidden
		}
	}
	return nil
}

func (s *Service) taskStatsVisibilityFor(ctx context.Context, identity requestauth.Identity) (taskStatsVisibility, error) {
	actor := normalizeUsername(identity.Username)
	if actor == "" || s.db == nil {
		return taskStatsVisibility{}, errTaskStatsScopeUnavailable
	}
	summary, found, err := platformauthz.SummaryForPrincipal(ctx, s.db, identity.Username, identity.UID)
	if err != nil {
		return taskStatsVisibility{}, errTaskStatsScopeUnavailable
	}
	if !found || !summary.Authenticated || !workerHasAnyPermission(summary.Permissions, "worker.task.read") {
		return taskStatsVisibility{}, errTaskStatsForbidden
	}

	roles := strings.Join(summary.Roles, " ")
	var usernames []string
	scope := taskStatsScopeSelf
	switch {
	case workerHasAnyRole(roles, "system_admin", "super_admin", "admin", "boss", "ceo"):
		usernames, err = taskStatsOrganizationUsernames(ctx, s.db)
		scope = taskStatsScopeOrganization
	case workerHasAnyRole(roles, "manager"):
		usernames, err = orgscope.DepartmentUsernames(ctx, s.db, actor, true)
		scope = taskStatsScopeDepartment
	default:
		usernames = []string{actor}
	}
	if err == nil {

		company, companyErr := s.companyVisible(ctx, workerViewer(identity))
		if companyErr != nil {
			return taskStatsVisibility{}, errTaskStatsScopeUnavailable
		}
		usernames = filterCompanyUsernames(usernames, company)
	}
	if err != nil {
		return taskStatsVisibility{}, errTaskStatsScopeUnavailable
	}

	audience, audienceErr := s.taskAudienceFor(ctx, actor)
	if audienceErr != nil {
		return taskStatsVisibility{}, errTaskStatsScopeUnavailable
	}
	usernames = audience.filterUsernames(usernames)
	visibility := newTaskStatsVisibility(usernames, scope)
	visibility.audience = audience
	if len(visibility.usernames) == 0 || !visibility.allows(actor) {
		return taskStatsVisibility{}, errTaskStatsScopeUnavailable
	}
	return visibility, nil
}

func taskStatsOrganizationUsernames(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, `
SELECT u.username
FROM users u
JOIN employee_profiles ep ON ep.user_id = u.id
WHERE u.status NOT IN ('disabled', 'deleted')
  AND COALESCE(ep.active, true)
ORDER BY lower(u.username)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	usernames := []string{}
	for rows.Next() {
		var username string
		if err := rows.Scan(&username); err != nil {
			return nil, err
		}
		username = normalizeUsername(username)
		if username == "" || strings.HasPrefix(username, "_") {
			continue
		}
		usernames = append(usernames, username)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(usernames)
	return normalizeWorkerUsernames(usernames), nil
}

func taskVisibleToAny(task map[string]any, usernames []string) bool {
	creator := normalizeUsername(firstNonEmpty(
		stringFromAny(task["created_by"]),
		stringFromAny(task["creator_username"]),
		stringFromAny(task["creator"]),
	))
	assignees := normalizeWorkerUsernames(append(anyStrings(task["assignees"]), stringFromAny(task["assignee"])))
	for _, username := range usernames {
		if normalizeUsername(username) == creator || containsWorkerUsername(assignees, username) {
			return true
		}
	}
	return false
}
