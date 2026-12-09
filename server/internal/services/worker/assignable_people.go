package worker

import (
	"context"
	"database/sql"
	"errors"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/personmatch"
	"net/http"
	"sort"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

type findAssignableTaskPeopleInput struct {
	Query string `json:"q,omitempty" jsonschema:"姓名或账号" jclaw:"maxLength=80"`
	Limit int    `json:"limit,omitempty" jsonschema:"最多返回人数，默认 10" jclaw:"minimum=1,maximum=20"`
}

type assignableTaskPerson struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

type findAssignableTaskPeopleResponse struct {
	People []assignableTaskPerson `json:"people"`
}

func (s *Service) taskTargetsWithinPrincipalBoundary(ctx context.Context, actor string, targets []string) (bool, error) {
	var actorType, cohort string
	var actorActive bool
	err := s.db.QueryRowContext(ctx, `
SELECT u.principal_type, COALESCE(u.metadata->>'test_cohort', ''),
       u.status = 'active' AND COALESCE(ep.active, true)
FROM users u
LEFT JOIN employee_profiles ep ON ep.user_id = u.id
WHERE lower(u.username) = lower($1)
		LIMIT 1`, normalizeUsername(actor)).Scan(&actorType, &cohort, &actorActive)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if !actorActive || (actorType != "employee" && actorType != "test") {
		return false, nil
	}
	for _, target := range targets {
		var targetType, targetCohort string
		var active bool
		err := s.db.QueryRowContext(ctx, `
SELECT u.principal_type, COALESCE(u.metadata->>'test_cohort', ''),
       u.status = 'active' AND COALESCE(ep.active, true)
FROM users u
LEFT JOIN employee_profiles ep ON ep.user_id = u.id
WHERE lower(u.username) = lower($1)
		LIMIT 1`, normalizeUsername(target)).Scan(&targetType, &targetCohort, &active)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return false, nil
			}
			return false, err
		}
		if !active || targetType != actorType {
			return false, nil
		}
		if actorType == "test" {
			if strings.TrimSpace(cohort) == "" {
				if !strings.EqualFold(normalizeUsername(actor), normalizeUsername(target)) {
					return false, nil
				}
			} else if !strings.EqualFold(strings.TrimSpace(cohort), strings.TrimSpace(targetCohort)) {
				return false, nil
			}
		}
	}
	return true, nil
}

func (s *Service) handleAssignableTaskPeople(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.signedWebIdentity(w, r)
	if !ok {
		return
	}
	authz, err := s.taskCreateAuthorization(r.Context(), identity, r)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify task assignment permissions"})
		return
	}
	if !authz.CanCreate || (!authz.CanAssignSelf && !authz.CanAssignTeam && !authz.CanAssignAll) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "task assignment permission required"})
		return
	}
	limit := intFromQuery(r, "limit", 10)
	if limit > 20 {
		limit = 20
	}
	people, err := s.listTaskAssignablePeople(r.Context(), identity, authz, r.URL.Query().Get("q"), limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not resolve assignable people"})
		return
	}
	writeJSON(w, http.StatusOK, findAssignableTaskPeopleResponse{People: people})
}

func (s *Service) listTaskAssignablePeople(ctx context.Context, identity requestauth.Identity, authz taskCreateAuthorization, query string, limit int) ([]assignableTaskPerson, error) {
	people, err := s.listTaskAssignablePeopleBeforeCompany(ctx, identity, authz, query, limit)
	if err != nil {
		return nil, err
	}
	company, err := s.companyVisible(ctx, workerViewer(identity))
	if err != nil {
		return nil, err
	}
	if company == nil {
		return people, nil
	}
	out := make([]assignableTaskPerson, 0, len(people))
	for _, person := range people {
		if _, ok := company[normalizeUsername(person.Username)]; ok {
			out = append(out, person)
		}
	}
	return out, nil
}

func (s *Service) listTaskAssignablePeopleBeforeCompany(ctx context.Context, identity requestauth.Identity, authz taskCreateAuthorization, query string, limit int) ([]assignableTaskPerson, error) {
	if !authz.CanCreate || (!authz.CanAssignSelf && !authz.CanAssignTeam && !authz.CanAssignAll) {
		return []assignableTaskPerson{}, nil
	}
	rawQuery := strings.TrimSpace(query)
	query = strings.ToLower(rawQuery)
	if limit <= 0 || limit > 20 {
		limit = 10
	}

	if s.db == nil {
		return []assignableTaskPerson{}, nil
	}
	var principalType, cohort string
	err := s.db.QueryRowContext(ctx, `
SELECT principal_type, COALESCE(metadata->>'test_cohort', '')
FROM users
WHERE lower(username) = lower($1)
LIMIT 1`, normalizeUsername(identity.Username)).Scan(&principalType, &cohort)
	if err != nil {
		return nil, err
	}

	candidates := map[string]assignableTaskPerson{}
	if principalType == "test" {
		allowed := map[string]struct{}{}
		actor := normalizeUsername(identity.Username)
		if authz.CanAssignAll {

			allowed["*"] = struct{}{}
		} else {
			if authz.CanAssignSelf {
				allowed[actor] = struct{}{}
			}
			if authz.CanAssignTeam {
				descendants, err := orgscope.DescendantUsernames(ctx, s.db, actor)
				if err != nil {
					return nil, err
				}
				for _, username := range descendants {
					allowed[normalizeUsername(username)] = struct{}{}
				}
			}
		}
		rows, err := s.db.QueryContext(ctx, `
SELECT lower(u.username), COALESCE(NULLIF(u.display_name, ''), u.username)
FROM users u
JOIN employee_profiles ep ON ep.user_id = u.id
WHERE u.principal_type = 'test'
  AND u.status = 'active'
  AND COALESCE(ep.active, true)
  AND (
    lower(trim($1)) <> '' AND lower(COALESCE(u.metadata->>'test_cohort', '')) = lower(trim($1))
    OR lower(u.username) = lower($2)
  )
ORDER BY lower(u.username)`, strings.TrimSpace(cohort), normalizeUsername(identity.Username))
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var person assignableTaskPerson
			if err := rows.Scan(&person.Username, &person.DisplayName); err != nil {
				return nil, err
			}
			username := normalizeUsername(person.Username)
			if _, ok := allowed["*"]; ok {
				candidates[username] = person
			} else if _, ok := allowed[username]; ok {
				candidates[username] = person
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	} else if principalType == "employee" {
		directory, err := orgscope.Directory(ctx, s.db)
		if err != nil {
			return nil, err
		}
		allowed := map[string]struct{}{}
		actor := normalizeUsername(identity.Username)
		if authz.CanAssignAll {
			for username := range directory {
				allowed[username] = struct{}{}
			}
		} else {
			if authz.CanAssignSelf {
				allowed[actor] = struct{}{}
			}
			if authz.CanAssignTeam {
				descendants, err := orgscope.DescendantUsernames(ctx, s.db, actor)
				if err != nil {
					return nil, err
				}
				for _, username := range descendants {
					allowed[normalizeUsername(username)] = struct{}{}
				}
			}
		}
		for username := range allowed {
			if employee, ok := directory[username]; ok && employee.Active {
				candidates[username] = assignableTaskPerson{Username: username, DisplayName: employee.DisplayName}
			}
		}
	}

	people := make([]assignableTaskPerson, 0, len(candidates))
	scores := map[string]int{}
	best := 0
	for _, person := range candidates {

		score := 0
		if query != "" {
			score = personmatch.Score(rawQuery, person.Username, person.DisplayName)
			if score == 0 && strings.Contains(strings.ToLower(person.Username+" "+person.DisplayName), query) {
				score = 10
			}
			if score == 0 {
				continue
			}
		}
		scores[person.Username] = score
		best = max(best, score)
		people = append(people, person)
	}
	if best >= 90 {

		kept := people[:0]
		for _, person := range people {
			if scores[person.Username] >= 90 {
				kept = append(kept, person)
			}
		}
		people = kept
	}
	sort.Slice(people, func(i, j int) bool {
		if scores[people[i].Username] != scores[people[j].Username] {
			return scores[people[i].Username] > scores[people[j].Username]
		}
		if people[i].DisplayName == people[j].DisplayName {
			return people[i].Username < people[j].Username
		}
		return people[i].DisplayName < people[j].DisplayName
	})
	if len(people) > limit {
		people = people[:limit]
	}
	return people, nil
}
