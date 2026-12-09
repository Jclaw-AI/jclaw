package worker

import (
	"context"
	"errors"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type TaskQuery struct {
	Statuses []string

	ExcludeStatuses []string

	PlanOnly bool

	Owners []string

	PlanWeek string

	PlanDateFrom string
	PlanDateTo   string

	MetadataEquals map[string]string

	PoolCandidates bool
	CreatedFrom    time.Time

	UpdatedFrom time.Time

	Limit int
}

type TaskQueryResult struct {
	Records   []TaskRecord
	Truncated bool
	Limit     int
}

const taskQueryDefaultCap = 20000

type taskQueryStore interface {
	Query(ctx context.Context, q TaskQuery) (TaskQueryResult, error)
}

func (q TaskQuery) limit() int {
	if q.Limit <= 0 {
		return taskQueryDefaultCap
	}
	return q.Limit
}

func planWeekBounds(weekOf string) (monday, nextMonday string, ok bool) {
	start, ok := mondayOfISOWeek(weekOf)
	if !ok {
		return "", "", false
	}
	return start.Format("2006-01-02"), start.AddDate(0, 0, 7).Format("2006-01-02"), true
}

func taskQuerySQL(q TaskQuery) (where string, args []any) {
	conds := []string{}
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	if len(q.Statuses) > 0 {
		conds = append(conds, "t.status = ANY("+arg(normalizedStrings(q.Statuses))+"::text[])")
	}
	if len(q.ExcludeStatuses) > 0 {
		conds = append(conds, "NOT (t.status = ANY("+arg(normalizedStrings(q.ExcludeStatuses))+"::text[]))")
	}
	if q.PlanOnly || q.PlanWeek != "" || q.PlanDateFrom != "" || q.PlanDateTo != "" {

		conds = append(conds, "COALESCE(t.metadata->>'plan_kind', '') <> ''")
	}
	if week := strings.TrimSpace(q.PlanWeek); week != "" {
		if monday, next, ok := planWeekBounds(week); ok {
			w, m, n := arg(week), arg(monday), arg(next)
			conds = append(conds, "((btrim(t.metadata->>'plan_date') >= "+m+" AND btrim(t.metadata->>'plan_date') < "+n+")"+
				" OR btrim(t.metadata->>'week_of') = "+w+
				" OR (btrim(t.metadata->>'week_of') >= "+m+" AND btrim(t.metadata->>'week_of') < "+n+"))")
		} else {

			conds = append(conds, "btrim(t.metadata->>'week_of') = "+arg(week))
		}
	}
	if from := strings.TrimSpace(q.PlanDateFrom); from != "" {
		conds = append(conds, "btrim(t.metadata->>'plan_date') >= "+arg(from))
	}
	if to := strings.TrimSpace(q.PlanDateTo); to != "" {

		if d, err := time.Parse("2006-01-02", to); err == nil {
			conds = append(conds, "btrim(t.metadata->>'plan_date') < "+arg(d.AddDate(0, 0, 1).Format("2006-01-02")))
		} else {
			conds = append(conds, "btrim(t.metadata->>'plan_date') <= "+arg(to))
		}
	}
	if owners := normalizedStrings(q.Owners); len(owners) > 0 {
		o := arg(owners)
		conds = append(conds, "(lower(assignee.username) = ANY("+o+"::text[]) OR EXISTS ("+
			"SELECT 1 FROM jsonb_array_elements_text(CASE WHEN jsonb_typeof(t.metadata->'assignees') = 'array' THEN t.metadata->'assignees' ELSE '[]'::jsonb END) AS a(v)"+
			" WHERE lower(btrim(a.v)) = ANY("+o+"::text[])))")
	}
	keys := make([]string, 0, len(q.MetadataEquals))
	for key := range q.MetadataEquals {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {

		conds = append(conds, "btrim(t.metadata->>"+arg(key)+") = "+arg(strings.TrimSpace(q.MetadataEquals[key])))
	}
	if !q.CreatedFrom.IsZero() {
		conds = append(conds, "t.created_at >= "+arg(q.CreatedFrom.UTC())+"::timestamptz")
	}
	if !q.UpdatedFrom.IsZero() {
		conds = append(conds, "t.updated_at >= "+arg(q.UpdatedFrom.UTC())+"::timestamptz")
	}
	if q.PoolCandidates {
		conds = append(conds, "(COALESCE(t.metadata->>'pool_origin', '') <> ''"+
			" OR strpos(t.description, '来源：') > 0"+
			" OR COALESCE(t.metadata->>'plan_status', '') ~ '^\\s*(draft|returned)\\s*$')")
	}
	if len(conds) == 0 {
		return "", args
	}
	return "WHERE " + strings.Join(conds, "\n  AND "), args
}

func normalizedStrings(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, v := range values {
		v = normalizeUsername(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func (s *SQLTaskStore) Query(ctx context.Context, q TaskQuery) (TaskQueryResult, error) {
	limit := q.limit()
	where, args := taskQuerySQL(q)
	args = append(args, limit+1)
	rows, err := s.db.QueryContext(ctx, `
SELECT t.legacy_id, t.title, t.description, t.status, t.priority, COALESCE(assignee.username, ''), COALESCE(creator.username, ''), COALESCE(t.due_at::text, ''), COALESCE(t.metadata, '{}'::jsonb)::text, t.created_at, t.updated_at, COALESCE(t.completed_at::text, '')
FROM tasks t
LEFT JOIN users assignee ON assignee.id = t.assignee_user_id
LEFT JOIN users creator ON creator.id = t.creator_user_id
`+where+`
ORDER BY t.created_at DESC, t.id DESC
LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return TaskQueryResult{}, err
	}
	defer rows.Close()
	out := []TaskRecord{}
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return TaskQueryResult{}, err
		}
		out = append(out, task)
	}
	if err := rows.Err(); err != nil {
		return TaskQueryResult{}, err
	}
	return finishTaskQuery(out, limit), nil
}

func finishTaskQuery(records []TaskRecord, limit int) TaskQueryResult {
	result := TaskQueryResult{Records: records, Limit: limit}
	if len(records) > limit {
		result.Records = records[:limit]
		result.Truncated = true
	}
	return result
}

func (s *FileTaskStore) Query(ctx context.Context, q TaskQuery) (TaskQueryResult, error) {
	all, err := s.List(ctx, TaskFilter{})
	if err != nil {
		return TaskQueryResult{}, err
	}
	return filterTaskRecordsByQuery(all, q), nil
}

func filterTaskRecordsByQuery(all []TaskRecord, q TaskQuery) TaskQueryResult {
	limit := q.limit()
	statuses := stringSet(normalizedStrings(q.Statuses))
	excluded := stringSet(normalizedStrings(q.ExcludeStatuses))
	owners := stringSet(normalizedStrings(q.Owners))
	week := strings.TrimSpace(q.PlanWeek)
	monday, next, weekOK := planWeekBounds(week)

	planDateTo, planDateToExclusive := strings.TrimSpace(q.PlanDateTo), false
	if d, err := time.Parse("2006-01-02", planDateTo); err == nil {
		planDateTo, planDateToExclusive = d.AddDate(0, 0, 1).Format("2006-01-02"), true
	}
	out := []TaskRecord{}
	for _, rec := range all {
		status := strings.ToLower(strings.TrimSpace(rec.Status))
		if len(statuses) > 0 && !statuses[status] {
			continue
		}
		if excluded[status] {
			continue
		}
		planDate := strings.TrimSpace(stringFromAny(rec.Metadata["plan_date"]))
		weekOf := strings.TrimSpace(stringFromAny(rec.Metadata["week_of"]))
		if q.PlanOnly || week != "" || q.PlanDateFrom != "" || q.PlanDateTo != "" {
			if !metadataTextNonEmpty(rec.Metadata["plan_kind"]) {
				continue
			}
		}
		if week != "" {
			hit := weekOf == week
			if weekOK {
				hit = hit || (planDate >= monday && planDate < next) || (weekOf >= monday && weekOf < next)
			}
			if !hit {
				continue
			}
		}
		if from := strings.TrimSpace(q.PlanDateFrom); from != "" && planDate < from {
			continue
		}
		if planDateTo != "" && (planDate > planDateTo || (planDateToExclusive && planDate == planDateTo)) {
			continue
		}
		if len(owners) > 0 && !taskRecordInvolvesAny(rec, owners) {
			continue
		}
		mismatch := false
		for key, value := range q.MetadataEquals {
			if raw, ok := rec.Metadata[key]; !ok || stringFromAny(raw) != strings.TrimSpace(value) {
				mismatch = true
				break
			}
		}
		if mismatch {
			continue
		}
		if !q.CreatedFrom.IsZero() && rec.CreatedAt.Before(q.CreatedFrom) {
			continue
		}
		if !q.UpdatedFrom.IsZero() && rec.UpdatedAt.Before(q.UpdatedFrom) {
			continue
		}
		if q.PoolCandidates && !poolRelevantItem(rec) {
			continue
		}
		out = append(out, rec)
	}
	return finishTaskQuery(out, limit)
}

func metadataTextNonEmpty(v any) bool {
	switch typed := v.(type) {
	case nil:
		return false
	case string:
		return typed != ""
	default:
		return true
	}
}

func stringSet(values []string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, v := range values {
		out[v] = true
	}
	return out
}

func taskRecordInvolvesAny(rec TaskRecord, owners map[string]bool) bool {
	if owners[normalizeUsername(rec.Assignee)] {
		return true
	}
	for _, a := range anyStrings(rec.Metadata["assignees"]) {
		if owners[normalizeUsername(a)] {
			return true
		}
	}
	return false
}

func (g *generationTaskStore) Query(ctx context.Context, q TaskQuery) (TaskQueryResult, error) {
	return queryTasks(ctx, g.TaskStore, q)
}

func queryTasks(ctx context.Context, store TaskStore, q TaskQuery) (TaskQueryResult, error) {
	if store == nil {
		return TaskQueryResult{}, errors.New("task store unavailable")
	}
	if qs, ok := store.(taskQueryStore); ok {
		return qs.Query(ctx, q)
	}
	all, err := store.List(ctx, TaskFilter{Limit: taskQueryDefaultCap})
	if err != nil {
		return TaskQueryResult{}, err
	}
	return filterTaskRecordsByQuery(all, q), nil
}

func (s *Service) queryTasksReported(ctx context.Context, site string, q TaskQuery) (TaskQueryResult, error) {
	result, err := queryTasks(ctx, s.tasks, q)
	if err == nil && result.Truncated {
		reportTaskQueryTruncated(site, result.Limit)
	}
	return result, err
}

var taskQueryTruncationLog = struct {
	sync.Mutex
	last map[string]time.Time
}{last: map[string]time.Time{}}

func reportTaskQueryTruncated(site string, limit int) {
	taskQueryTruncationLog.Lock()
	defer taskQueryTruncationLog.Unlock()
	if last, ok := taskQueryTruncationLog.last[site]; ok && time.Since(last) < time.Minute {
		return
	}
	taskQueryTruncationLog.last[site] = time.Now()
	log.Printf("worker task query truncated: site=%s limit=%d — result exceeds the safety cap; callers see an incomplete set", site, limit)
}
