package worker

import (
	"context"
	"database/sql"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	taskAudienceModeTest     = "test"
	taskAudienceModeEmployee = "employee"

	taskAudienceDirectoryTTL = 30 * time.Second
)

type taskAudienceFilter struct {
	Mode string

	Users []string
}

func (f taskAudienceFilter) active() bool { return f.Mode != "" }

func (f taskAudienceFilter) allows(people []string) bool {
	if !f.active() {
		return true
	}
	set := make(map[string]struct{}, len(f.Users))
	for _, u := range f.Users {
		set[u] = struct{}{}
	}
	nonEmpty, allIn := false, true
	for _, p := range people {
		p = normalizeUsername(p)
		if p == "" {
			continue
		}
		nonEmpty = true
		if _, ok := set[p]; !ok {
			allIn = false
		}
	}
	inside := nonEmpty && allIn
	if f.Mode == taskAudienceModeTest {
		return inside
	}
	return !inside
}

func (f taskAudienceFilter) allowsRecord(task TaskRecord) bool {
	if !f.active() {
		return true
	}
	return f.allows(taskRecordAudiencePeople(task))
}

func (f taskAudienceFilter) allowsLegacy(task map[string]any) bool {
	if !f.active() {
		return true
	}
	return f.allows(legacyTaskAudiencePeople(task))
}

func (f taskAudienceFilter) filterUsernames(usernames []string) []string {
	if !f.active() {
		return usernames
	}
	set := make(map[string]struct{}, len(f.Users))
	for _, u := range f.Users {
		set[u] = struct{}{}
	}
	out := make([]string, 0, len(usernames))
	for _, username := range usernames {
		_, in := set[normalizeUsername(username)]
		if in == (f.Mode == taskAudienceModeTest) {
			out = append(out, username)
		}
	}
	return out
}

func taskRecordAudiencePeople(task TaskRecord) []string {
	people := []string{task.Creator, task.Assignee}
	if task.Metadata != nil {
		people = append(people, stringFromAny(task.Metadata["created_by"]))
		people = append(people, anyStrings(task.Metadata["assignees"])...)
	}
	return people
}

func legacyTaskAudiencePeople(task map[string]any) []string {
	people := []string{}
	for _, key := range []string{"created_by", "creator", "creator_username", "assignee", "assignee_username", "owner"} {
		people = append(people, stringFromAny(task[key]))
	}
	return append(people, anyStrings(task["assignees"])...)
}

func taskAudienceSQL(modeParam, usersParam string, userIn func(col, arr string) string) string {
	arr := "(SELECT string_to_array(" + usersParam + ", ','))::text[]"
	assignees := "jsonb_array_elements_text(CASE WHEN jsonb_typeof(t.metadata->'assignees') = 'array' THEN t.metadata->'assignees' ELSE '[]'::jsonb END)"
	nonEmpty := "(NULLIF(btrim(t.metadata->>'created_by'), '') IS NOT NULL" +
		" OR t.creator_user_id IS NOT NULL OR t.assignee_user_id IS NOT NULL" +
		" OR EXISTS (SELECT 1 FROM " + assignees + " AS aud_any(username) WHERE btrim(aud_any.username) <> ''))"
	allIn := "(NULLIF(btrim(t.metadata->>'created_by'), '') IS NULL OR lower(btrim(t.metadata->>'created_by')) = ANY(" + arr + "))" +
		" AND (t.creator_user_id IS NULL OR " + userIn("t.creator_user_id", arr) + ")" +
		" AND (t.assignee_user_id IS NULL OR " + userIn("t.assignee_user_id", arr) + ")" +
		" AND NOT EXISTS (SELECT 1 FROM " + assignees + " AS aud_out(username)" +
		" WHERE btrim(aud_out.username) <> '' AND NOT (lower(btrim(aud_out.username)) = ANY(" + arr + ")))"
	return "(" + modeParam + " = '' OR ((" + modeParam + " = '" + taskAudienceModeTest + "') = (" + nonEmpty + " AND " + allIn + ")))"
}

func taskAudienceUserInSubquery(col, arr string) string {
	return col + " IN (SELECT u.id FROM users u WHERE lower(u.username) = ANY(" + arr + "))"
}

func taskAudienceUserInNameMap(col, arr string) string {
	return "lower(COALESCE((SELECT by_id FROM user_names)->>(" + col + "::text), '')) = ANY(" + arr + ")"
}

type taskAudienceDirectory struct {
	mu       sync.Mutex
	loadedAt time.Time
	cohortOf map[string]string
}

func (d *taskAudienceDirectory) load(ctx context.Context, db *sql.DB) (map[string]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cohortOf != nil && time.Since(d.loadedAt) < taskAudienceDirectoryTTL {
		return d.cohortOf, nil
	}
	rows, err := db.QueryContext(ctx, `
SELECT lower(trim(username)), lower(trim(COALESCE(metadata->>'test_cohort', '')))
FROM users
WHERE principal_type = 'test'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var username, cohort string
		if err := rows.Scan(&username, &cohort); err != nil {
			return nil, err
		}
		if username != "" {
			out[username] = cohort
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	d.cohortOf, d.loadedAt = out, time.Now()
	return out, nil
}

func (s *Service) taskAudienceFor(ctx context.Context, username string) (taskAudienceFilter, error) {
	viewer := normalizeUsername(username)
	if s.db == nil || viewer == "" {
		return taskAudienceFilter{}, nil
	}
	cohortOf, err := s.taskAudience.load(ctx, s.db)
	if err != nil {
		return taskAudienceFilter{}, err
	}
	return taskAudienceFromDirectory(viewer, cohortOf), nil
}

func taskAudienceFromDirectory(viewer string, cohortOf map[string]string) taskAudienceFilter {
	viewer = normalizeUsername(viewer)
	users := []string{}
	viewerCohort, viewerIsTest := cohortOf[viewer]
	if !viewerIsTest {
		for username := range cohortOf {
			users = append(users, username)
		}
		sort.Strings(users)
		return taskAudienceFilter{Mode: taskAudienceModeEmployee, Users: users}
	}
	viewerCohort = strings.TrimSpace(viewerCohort)
	for username, cohort := range cohortOf {
		if username == viewer || (viewerCohort != "" && strings.TrimSpace(cohort) == viewerCohort) {
			users = append(users, username)
		}
	}
	if len(users) == 0 {
		users = append(users, viewer)
	}
	sort.Strings(users)
	return taskAudienceFilter{Mode: taskAudienceModeTest, Users: users}
}
