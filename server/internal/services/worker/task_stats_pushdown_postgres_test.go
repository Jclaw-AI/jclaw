package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func legacyAggregateStatsForTest(ctx context.Context, db *sql.DB, filter taskStatsFilter) (taskStatsResult, error) {
	page := filter.Page
	params := []string{
		page.Status,
		page.Creator,
		page.Assignee,
		strings.Join(page.Participants, ","),
		taskStatsTime(page.CreatedFrom),
		taskStatsTime(page.UpdatedFrom),
		taskStatsTime(page.RelevantFrom),
		taskStatsTime(filter.From),
		taskStatsTime(filter.To),
		strings.TrimSpace(filter.PlanDate),
		normalizeUsername(filter.Username),
		taskStatsTime(page.CreatedTo),
		taskStatsTime(page.UpdatedTo),
		taskStatsTime(page.CompletedFrom),
		taskStatsTime(page.CompletedTo),
		taskStatsTime(page.DueFrom),
		taskStatsTime(page.DueTo),
	}
	row := db.QueryRowContext(ctx, `
WITH source AS MATERIALIZED (
  SELECT
    t.status,
    t.created_at,
    t.updated_at,
    t.completed_at,
    t.due_at,
    LOWER(COALESCE(NULLIF(t.metadata->>'created_by', ''), creator.username, '')) AS creator,
    ARRAY(
      SELECT DISTINCT LOWER(value)
      FROM jsonb_array_elements_text(
        CASE
          WHEN jsonb_typeof(t.metadata->'assignees') = 'array' AND jsonb_array_length(t.metadata->'assignees') > 0 THEN t.metadata->'assignees'
          WHEN COALESCE(assignee.username, '') <> '' THEN jsonb_build_array(assignee.username)
          ELSE '[]'::jsonb
        END
      ) AS assigned(value)
      WHERE BTRIM(value) <> ''
    ) AS assignees,
    -- 延期次数:metadata 里是自由 jsonb,历史数据可能写成非数字,直接 ::int 会整条查询报错。
    CASE WHEN COALESCE(t.metadata->>'postpone_count', '') ~ '^[0-9]+$'
      THEN (t.metadata->>'postpone_count')::int ELSE 0 END AS postpone_count,
    -- 项目归属:parent_id 优先,回落 root_id(与前端 projectIdForTask 同口径)。
    COALESCE(NULLIF(t.metadata->>'parent_id', ''), NULLIF(t.metadata->>'root_id', ''), '') AS project_id,
    LOWER(COALESCE(t.metadata->>'progress_state', '')) = 'blocked' AS blocked,
    LOWER(COALESCE(t.metadata #>> '{pending_request,status}', '')) AS pending_status,
    COALESCE(t.metadata->>'plan_date', '') AS plan_date,
    COALESCE(t.metadata->>'started_at', '') <> '' OR COALESCE(t.metadata->>'accepted_at', '') <> '' OR t.status IN ('accepted', 'in_progress') AS started,
    COALESCE(t.metadata->>'supervision_started_at', '') <> '' AS supervised,
    LOWER(t.status) NOT IN ('done', 'completed', 'complete', 'closed', 'cancelled', 'canceled', 'failed', 'abandoned', 'abandon', 'skipped', 'withdrawn', 'withdraw', 'rejected', 'declined', 'draft', 'plan_pending', 'returned') AS active,
    LOWER(t.status) IN ('done', 'completed', 'complete', 'closed') AS completed
  FROM tasks t
  LEFT JOIN users assignee ON assignee.id = t.assignee_user_id
  LEFT JOIN users creator ON creator.id = t.creator_user_id
  WHERE
    COALESCE(t.metadata->>'deleted_at', '') = ''
    AND LOWER(COALESCE(t.metadata->>'hard_deleted', '')) NOT IN ('true', '1')
    AND LOWER(COALESCE(t.metadata->>'deleted_mode', '')) <> 'hard'
    AND (COALESCE(t.metadata->>'plan_kind', '') = '' OR COALESCE(t.metadata->>'plan_status', '') = 'approved')
    AND ($12 OR (
      LOWER(COALESCE(t.metadata->>'is_parent', '')) NOT IN ('true', '1') AND
      LOWER(COALESCE(t.metadata->>'is_project', '')) NOT IN ('true', '1')
    ))
    AND (NOT $22 OR (
      LOWER(COALESCE(t.metadata->>'is_parent', '')) IN ('true', '1') OR
      LOWER(COALESCE(t.metadata->>'is_project', '')) IN ('true', '1') OR
      EXISTS (
        SELECT 1 FROM tasks child
        WHERE COALESCE(NULLIF(child.metadata->>'parent_id', ''), child.metadata->>'root_id')
                = COALESCE(t.legacy_id, t.id::text)
          AND COALESCE(child.metadata->>'deleted_at', '') = ''
          AND LOWER(COALESCE(child.metadata->>'hard_deleted', '')) NOT IN ('true', '1')
      )
    ))
), base AS MATERIALIZED (
  SELECT * FROM source
  WHERE
	($21 = '' OR creator = ANY(string_to_array($21, ',')) OR assignees && string_to_array($21, ','))
	AND
    ($1 = '' OR $1 = 'all' OR
      ($1 = 'active' AND active) OR
      ($1 = 'closed' AND NOT active) OR
      ($1 IN ('done', 'completed', 'complete') AND completed) OR
      ($1 = 'pending' AND pending_status = 'pending') OR
      LOWER(status) = $1)
    AND ($2 = '' OR creator = $2)
    AND ($3 = '' OR $3 = ANY(assignees))
    AND ($4 = '' OR creator = ANY(string_to_array($4, ',')) OR assignees && string_to_array($4, ','))
	AND ($5 = '' OR created_at >= $5::timestamptz)
	AND ($6 = '' OR updated_at >= $6::timestamptz)
	AND ($7 = '' OR active OR updated_at >= $7::timestamptz)
	AND ($15 = '' OR created_at < $15::timestamptz)
	AND ($16 = '' OR updated_at < $16::timestamptz)
	AND ($17 = '' OR completed_at >= $17::timestamptz)
	AND ($18 = '' OR completed_at < $18::timestamptz)
	AND ($19 = '' OR due_at >= $19::timestamptz)
	AND ($20 = '' OR due_at < $20::timestamptz)
), relevant AS MATERIALIZED (
  SELECT *, active AND due_at IS NOT NULL AND due_at < $13::timestamptz AS overdue
  FROM base
  WHERE
    ($10 = '' OR plan_date = $10)
    AND (($8 = '' AND $9 = '') OR
      (($8 = '' OR created_at >= $8::timestamptz) AND ($9 = '' OR created_at < $9::timestamptz)) OR
      (completed AND ($8 = '' OR COALESCE(completed_at, updated_at) >= $8::timestamptz) AND ($9 = '' OR COALESCE(completed_at, updated_at) < $9::timestamptz)) OR
      ($14 AND active))
), people AS (
  SELECT
    username,
    COUNT(*)::int AS total,
    COUNT(*) FILTER (WHERE completed)::int AS done,
    COUNT(*) FILTER (WHERE active)::int AS open,
    COUNT(*) FILTER (WHERE overdue)::int AS overdue,
    COUNT(*) FILTER (WHERE active AND started)::int AS in_progress,
    COUNT(*) FILTER (WHERE active AND NOT started)::int AS pending_accept,
    COALESCE(SUM(postpone_count), 0)::int AS postpone,
    COUNT(*) FILTER (WHERE active AND blocked)::int AS blocked
  FROM relevant, unnest(assignees) AS username
  WHERE $21 = '' OR username = ANY(string_to_array($21, ','))
  GROUP BY username
), projects AS (
  SELECT
    project_id,
    COUNT(*)::int AS total,
    COUNT(*) FILTER (WHERE completed)::int AS done
  FROM relevant
  WHERE $23 AND project_id <> ''
  GROUP BY project_id
), totals AS (
  SELECT
    COUNT(*)::int AS total,
    COUNT(*) FILTER (WHERE completed)::int AS done,
    COUNT(*) FILTER (WHERE active)::int AS open,
    COUNT(*) FILTER (WHERE overdue)::int AS overdue,
    COUNT(*) FILTER (WHERE active AND started)::int AS in_progress,
    COUNT(*) FILTER (WHERE active AND NOT started)::int AS pending_accept,
    COUNT(*) FILTER (WHERE active AND blocked)::int AS blocked,
    COUNT(*) FILTER (WHERE COALESCE(cardinality(assignees), 0) = 0)::int AS unassigned,
    COUNT(*) FILTER (WHERE COALESCE(cardinality(assignees), 0) = 0 AND active)::int AS unassigned_open,
    COUNT(*) FILTER (WHERE COALESCE(cardinality(assignees), 0) = 0 AND completed)::int AS unassigned_done,
    COUNT(*) FILTER (WHERE active AND supervised)::int AS supervised
  FROM relevant
)
SELECT
  totals.total, totals.done, totals.open, totals.overdue, totals.in_progress, totals.pending_accept, totals.blocked, totals.unassigned, totals.unassigned_open, totals.unassigned_done, totals.supervised,
  COALESCE((SELECT jsonb_agg(to_jsonb(people) ORDER BY people.total DESC, people.username) FROM people), '[]'::jsonb)::text,
  (SELECT COUNT(*)::int FROM base WHERE active AND $11 = ANY(assignees)),
  COALESCE((SELECT jsonb_agg(to_jsonb(projects) ORDER BY projects.total DESC, projects.project_id) FROM projects), '[]'::jsonb)::text
FROM totals`,
		params[0], params[1], params[2], params[3], params[4], params[5], params[6],
		params[7], params[8], params[9], params[10], page.IncludeParents, filter.Now.UTC().Format(time.RFC3339Nano), filter.IncludeOpen,
		params[11], params[12], params[13], params[14], params[15], params[16],
		strings.Join(normalizeWorkerUsernames(filter.VisibleUsernames), ","),
		page.OnlyParents,
		filter.GroupByProject,
	)
	var result taskStatsResult
	var peopleJSON string
	var projectsJSON string
	if err := row.Scan(
		&result.Total,
		&result.Done,
		&result.Open,
		&result.Overdue,
		&result.InProgress,
		&result.PendingAccept,
		&result.Blocked,
		&result.Unassigned,
		&result.UnassignedOpen,
		&result.UnassignedDone,
		&result.Supervised,
		&peopleJSON,
		&result.AttentionTaskCount,
		&projectsJSON,
	); err != nil {
		return taskStatsResult{}, err
	}
	if err := json.Unmarshal([]byte(peopleJSON), &result.People); err != nil {
		return taskStatsResult{}, err
	}
	if err := json.Unmarshal([]byte(projectsJSON), &result.Projects); err != nil {
		return taskStatsResult{}, err
	}
	return result, nil
}

func TestTaskStatsPushdownMatchesLegacyPostgres(t *testing.T) {
	db, ctx := openPushdownTempDB(t)
	seedPushdownTasks(t, ctx, db, 2400)
	store := NewSQLTaskStore(db)
	now := time.Date(2026, 10, 21, 3, 0, 0, 0, time.UTC)
	week := func(d string) time.Time { v, _ := time.Parse("2006-01-02", d); return v }
	filters := []taskStatsFilter{}
	for _, page := range []taskPageFilter{
		{},
		{Status: "active"},
		{Status: "done"},
		{Status: "pending"},
		{Assignee: "alice"},
		{Creator: "alice", Status: "closed"},
		{Participants: []string{"bob", "mixed"}},
		{CreatedFrom: week("2026-01-05"), CreatedTo: week("2026-01-12")},
		{UpdatedFrom: week("2026-01-10")},
		{CompletedFrom: week("2026-01-20"), CompletedTo: week("2026-03-01")},
		{DueFrom: week("2026-01-15"), DueTo: week("2026-02-15")},
		{RelevantFrom: week("2026-01-14")},
		{IncludeParents: true},
		{OnlyParents: true, IncludeParents: true},
	} {
		for _, window := range []struct {
			from, to time.Time
			open     bool
			planDate string
		}{
			{},
			{from: week("2026-01-05"), to: week("2026-01-12"), open: true},
			{from: week("2026-01-05"), to: week("2026-01-12")},
			{from: week("2026-01-19")},
			{to: week("2026-01-08"), open: true},
			{planDate: "2026-10-05"},
		} {
			for _, visible := range [][]string{nil, {"alice", "carol"}} {
				filters = append(filters, taskStatsFilter{
					Page: page, From: window.from, To: window.to, IncludeOpen: window.open, PlanDate: window.planDate,
					Username: "bob", VisibleUsernames: visible, Now: now, GroupByProject: true,
				})
			}
		}
	}
	nonEmpty := 0
	for i, filter := range filters {
		want, err := legacyAggregateStatsForTest(ctx, db, filter)
		if err != nil {
			t.Fatalf("legacy %d: %v", i, err)
		}
		got, err := store.AggregateStats(ctx, filter)
		if err != nil {
			t.Fatalf("pushdown %d: %v", i, err)
		}
		if !reflect.DeepEqual(got, want) {
			gb, _ := json.Marshal(got)
			wb, _ := json.Marshal(want)
			t.Fatalf("filter %d %s\npushdown %s\nlegacy   %s", i, describeStatsFilter(filter), gb, wb)
		}
		if want.Total > 0 {
			nonEmpty++
		}
	}
	if nonEmpty < len(filters)/3 {
		t.Fatalf("fixture too sparse: only %d/%d filters hit rows", nonEmpty, len(filters))
	}
}

func describeStatsFilter(f taskStatsFilter) string {
	parts := []string{fmt.Sprintf("status=%q assignee=%q creator=%q participants=%v", f.Page.Status, f.Page.Assignee, f.Page.Creator, f.Page.Participants)}
	parts = append(parts, fmt.Sprintf("from=%s to=%s open=%v plan_date=%q only_parents=%v visible=%v", f.From.Format(time.DateOnly), f.To.Format(time.DateOnly), f.IncludeOpen, f.PlanDate, f.Page.OnlyParents, f.VisibleUsernames))
	return strings.Join(parts, " ")
}

func TestTaskStatsGenericPlanDoesNotJoinUsersPostgres(t *testing.T) {
	db, ctx := openPushdownTempDB(t)
	seedPushdownTasks(t, ctx, db, 600)
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, statement := range []string{
		`ANALYZE tasks`,
		`ANALYZE users`,
		`SET plan_cache_mode = force_generic_plan`,
		`PREPARE stats_generic(text,text,text,text,text,text,text,text,text,text,text,boolean,text,boolean,text,text,text,text,text,text,text,boolean,boolean,text,text) AS ` + taskStatsAggregateSQL,
	} {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			t.Fatalf("%v\n%s", err, statement)
		}
	}
	defer conn.ExecContext(ctx, `DEALLOCATE stats_generic`)
	defer conn.ExecContext(ctx, `RESET plan_cache_mode`)
	rows, err := conn.QueryContext(ctx, `EXPLAIN EXECUTE stats_generic('', '', '', '', '', '', '', '', '', '', 'bob', false, '2026-10-21T03:00:00Z', true, '', '', '', '', '', '', 'alice,bob,carol', false, true, 'employee', 'qa1,qa2')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	lines := []string{}
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	plan := strings.Join(lines, "\n")
	if got := strings.Count(plan, " on users"); got != 1 || !strings.Contains(plan, "CTE user_names") {
		t.Fatalf("users must be scanned exactly once (inside CTE user_names), got %d scans:\n%s", got, plan)
	}
	if strings.Contains(plan, "Join") {
		t.Fatalf("stats generic plan must not contain joins:\n%s", plan)
	}
}
