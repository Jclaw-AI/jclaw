package worker

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func legacyListPageForTest(ctx context.Context, db *sql.DB, filter taskPageFilter) (taskPageResult, error) {
	filter.Limit = normalizeTaskPageLimit(filter.Limit)
	participants := strings.Join(filter.Participants, ",")
	cursorTime := ""
	cursorID := ""
	if !filter.Cursor.UpdatedAt.IsZero() && filter.Cursor.ID != "" {
		cursorTime = filter.Cursor.UpdatedAt.UTC().Format(time.RFC3339Nano)
		cursorID = filter.Cursor.ID
	}
	createdFrom := ""
	createdTo := ""
	updatedFrom := ""
	updatedTo := ""
	completedFrom := ""
	completedTo := ""
	dueFrom := ""
	dueTo := ""
	relevantFrom := ""
	if !filter.CreatedFrom.IsZero() {
		createdFrom = filter.CreatedFrom.UTC().Format(time.RFC3339Nano)
	}
	if !filter.CreatedTo.IsZero() {
		createdTo = filter.CreatedTo.UTC().Format(time.RFC3339Nano)
	}
	if !filter.UpdatedFrom.IsZero() {
		updatedFrom = filter.UpdatedFrom.UTC().Format(time.RFC3339Nano)
	}
	if !filter.UpdatedTo.IsZero() {
		updatedTo = filter.UpdatedTo.UTC().Format(time.RFC3339Nano)
	}
	if !filter.CompletedFrom.IsZero() {
		completedFrom = filter.CompletedFrom.UTC().Format(time.RFC3339Nano)
	}
	if !filter.CompletedTo.IsZero() {
		completedTo = filter.CompletedTo.UTC().Format(time.RFC3339Nano)
	}
	if !filter.DueFrom.IsZero() {
		dueFrom = filter.DueFrom.UTC().Format(time.RFC3339Nano)
	}
	if !filter.DueTo.IsZero() {
		dueTo = filter.DueTo.UTC().Format(time.RFC3339Nano)
	}
	if !filter.RelevantFrom.IsZero() {
		relevantFrom = filter.RelevantFrom.UTC().Format(time.RFC3339Nano)
	}

	rows, err := db.QueryContext(ctx, `
SELECT COALESCE(t.legacy_id, t.id::text), t.title, t.description, t.status, t.priority,
       COALESCE(assignee.username, ''), COALESCE(creator.username, ''),
       COALESCE(t.due_at::text, ''), COALESCE(t.metadata, '{}'::jsonb)::text,
       t.created_at, t.updated_at, COALESCE(t.completed_at::text, '')
FROM tasks t
LEFT JOIN users assignee ON assignee.id = t.assignee_user_id
LEFT JOIN users creator ON creator.id = t.creator_user_id
WHERE
  ($1 = '' OR $1 = 'all' OR
    ($1 = 'active' AND LOWER(t.status) NOT IN ('done', 'completed', 'complete', 'closed', 'cancelled', 'canceled', 'failed', 'abandoned', 'abandon', 'skipped', 'withdrawn', 'withdraw', 'rejected', 'declined', 'draft', 'plan_pending', 'returned')) OR
    ($1 = 'closed' AND LOWER(t.status) IN ('done', 'completed', 'complete', 'closed', 'cancelled', 'canceled', 'failed', 'abandoned', 'abandon', 'skipped', 'withdrawn', 'withdraw', 'rejected', 'declined', 'draft', 'plan_pending', 'returned')) OR
    ($1 IN ('done', 'completed', 'complete') AND LOWER(t.status) IN ('done', 'completed', 'complete', 'closed')) OR
    ($1 = 'pending' AND LOWER(COALESCE(t.metadata #>> '{pending_request,status}', '')) = 'pending') OR
    LOWER(t.status) = $1)
  AND ($2 = '' OR LOWER(COALESCE(NULLIF(t.metadata->>'created_by', ''), creator.username, '')) = $2)
  AND ($3 = '' OR
    LOWER(COALESCE(assignee.username, '')) = $3 OR
    t.metadata->'assignees' ? $3 OR
    EXISTS (
      SELECT 1 FROM jsonb_array_elements_text(
        CASE WHEN jsonb_typeof(t.metadata->'assignees') = 'array' THEN t.metadata->'assignees' ELSE '[]'::jsonb END
      ) AS assigned(username)
      WHERE LOWER(assigned.username) = $3
    ))
  AND ($4 = '' OR
    LOWER(COALESCE(NULLIF(t.metadata->>'created_by', ''), creator.username, '')) = ANY(string_to_array($4, ',')) OR
    LOWER(COALESCE(assignee.username, '')) = ANY(string_to_array($4, ',')) OR
    t.metadata->'assignees' ?| string_to_array($4, ',') OR
    EXISTS (
      SELECT 1 FROM jsonb_array_elements_text(
        CASE WHEN jsonb_typeof(t.metadata->'assignees') = 'array' THEN t.metadata->'assignees' ELSE '[]'::jsonb END
      ) AS participant(username)
      WHERE LOWER(participant.username) = ANY(string_to_array($4, ','))
    ))
  AND (NOT $20 OR
    LOWER(COALESCE(NULLIF(t.metadata->>'created_by', ''), creator.username, '')) = ANY(string_to_array($21, ',')) OR
    LOWER(COALESCE(assignee.username, '')) = ANY(string_to_array($21, ',')) OR
    EXISTS (
      SELECT 1 FROM jsonb_array_elements_text(
        CASE WHEN jsonb_typeof(t.metadata->'assignees') = 'array' THEN t.metadata->'assignees' ELSE '[]'::jsonb END
      ) AS visible_assignee(username)
      WHERE LOWER(visible_assignee.username) = ANY(string_to_array($21, ','))
    ) OR
    ($22 AND
      COALESCE(NULLIF(t.metadata->>'created_by', ''), creator.username, '') = '' AND
      COALESCE(assignee.username, '') = '' AND
      NOT EXISTS (
        SELECT 1 FROM jsonb_array_elements_text(
          CASE WHEN jsonb_typeof(t.metadata->'assignees') = 'array' THEN t.metadata->'assignees' ELSE '[]'::jsonb END
        ) AS unowned_assignee(username)
        WHERE TRIM(unowned_assignee.username) <> ''
      )))
  AND ($5 OR (
    LOWER(COALESCE(t.metadata->>'is_parent', '')) NOT IN ('true', '1') AND
    LOWER(COALESCE(t.metadata->>'is_project', '')) NOT IN ('true', '1')
  ))
  AND (NOT $18 OR (
    LOWER(COALESCE(t.metadata->>'is_parent', '')) IN ('true', '1') OR
    LOWER(COALESCE(t.metadata->>'is_project', '')) IN ('true', '1') OR
    -- 现网大部分父任务没有标记,只能靠「被别人引用」认出来(见 OnlyParents 注释)。
    EXISTS (
      SELECT 1 FROM tasks child
      WHERE COALESCE(NULLIF(child.metadata->>'parent_id', ''), child.metadata->>'root_id')
              = COALESCE(t.legacy_id, t.id::text)
        AND COALESCE(child.metadata->>'deleted_at', '') = ''
        AND LOWER(COALESCE(child.metadata->>'hard_deleted', '')) NOT IN ('true', '1')
    )
  ))
  AND ($19 = '' OR COALESCE(NULLIF(t.metadata->>'parent_id', ''), t.metadata->>'root_id', '')
        = ANY(string_to_array($19, ',')))
  AND LOWER(COALESCE(t.metadata->>'hard_deleted', '')) NOT IN ('true', '1')
  AND LOWER(COALESCE(t.metadata->>'deleted_mode', '')) <> 'hard'
  AND COALESCE(t.metadata->>'deleted_at', '') = ''
  AND (COALESCE(t.metadata->>'plan_kind', '') = '' OR COALESCE(t.metadata->>'plan_status', '') = 'approved')
  AND ($6 = '' OR t.created_at >= $6::timestamptz)
  AND ($7 = '' OR t.updated_at >= $7::timestamptz)
  AND ($8 = '' OR t.updated_at < $8::timestamptz)
  AND ($9 = '' OR t.status IN ('open', 'accepted', 'in_progress') OR t.updated_at >= $9::timestamptz)
	AND ($13 = '' OR t.created_at < $13::timestamptz)
	AND ($14 = '' OR t.completed_at >= $14::timestamptz)
	AND ($15 = '' OR t.completed_at < $15::timestamptz)
	AND ($16 = '' OR t.due_at >= $16::timestamptz)
	AND ($17 = '' OR t.due_at < $17::timestamptz)
  AND ($10 = '' OR
    t.updated_at < $10::timestamptz OR
    (t.updated_at = $10::timestamptz AND COALESCE(t.legacy_id, t.id::text) < $11))
ORDER BY t.updated_at DESC, COALESCE(t.legacy_id, t.id::text) DESC
LIMIT $12`,
		filter.Status,
		filter.Creator,
		filter.Assignee,
		participants,
		filter.IncludeParents,
		createdFrom,
		updatedFrom,
		updatedTo,
		relevantFrom,
		cursorTime,
		cursorID,
		filter.Limit+1,
		createdTo,
		completedFrom,
		completedTo,
		dueFrom,
		dueTo,
		filter.OnlyParents,
		strings.Join(filter.ParentIDs, ","),
		filter.VisibleUsernames != nil,
		strings.Join(filter.VisibleUsernames, ","),
		filter.VisibleUnowned,
	)
	if err != nil {
		return taskPageResult{}, err
	}
	defer rows.Close()

	records := []TaskRecord{}
	for rows.Next() {
		record, scanErr := scanTask(rows)
		if scanErr != nil {
			return taskPageResult{}, scanErr
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return taskPageResult{}, err
	}
	return finishTaskPage(records, filter.Limit), nil
}

func TestTaskPagePushdownMatchesLegacyPostgres(t *testing.T) {
	db, ctx := openPushdownTempDB(t)
	seedPushdownTasks(t, ctx, db, 1800)
	store := NewSQLTaskStore(db)
	day := func(d string) time.Time { v, _ := time.Parse("2006-01-02", d); return v }
	filters := []taskPageFilter{
		{},
		{Status: "active"},
		{Status: "closed"},
		{Status: "done"},
		{Status: "pending"},
		{Status: "cancelled"},
		{Creator: "alice"},
		{Creator: "bob"},
		{Creator: "mixed"},
		{Assignee: "alice"},
		{Assignee: "mixed"},
		{Participants: []string{"bob", "carol"}},
		{VisibleUsernames: []string{"alice", "mixed"}},
		{VisibleUsernames: []string{"carol"}, VisibleUnowned: true},
		{VisibleUsernames: []string{}},
		{IncludeParents: true},
		{OnlyParents: true, IncludeParents: true},
		{ParentIDs: []string{"task-pd-00010", "task-pd-00500"}, IncludeParents: true},
		{CreatedFrom: day("2026-01-03"), CreatedTo: day("2026-01-06")},
		{UpdatedFrom: day("2026-01-05"), UpdatedTo: day("2026-01-08")},
		{CompletedFrom: day("2026-01-02"), CompletedTo: day("2026-02-01")},
		{DueFrom: day("2026-01-03"), DueTo: day("2026-02-01")},
		{RelevantFrom: day("2026-01-07")},
		{Status: "active", VisibleUsernames: []string{"bob", "mixed"}, Assignee: "bob"},
	}
	compared := 0
	for i, base := range filters {
		for _, limit := range []int{7, 50} {
			newFilter, oldFilter := base, base
			newFilter.Limit, oldFilter.Limit = limit, limit
			for page := 0; page < 400; page++ {
				got, err := store.ListPage(ctx, newFilter)
				if err != nil {
					t.Fatalf("filter %d page %d: new: %v", i, page, err)
				}
				want, err := legacyListPageForTest(ctx, db, oldFilter)
				if err != nil {
					t.Fatalf("filter %d page %d: legacy: %v", i, page, err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("filter %d (%s) limit %d page %d differs:\nnew    %v %v\nlegacy %v %v", i, describePageFilter(base), limit, page, recordIDs(got.Records), got.NextCursor, recordIDs(want.Records), want.NextCursor)
				}
				compared += len(got.Records)
				if !got.HasMore {
					break
				}
				cursor, ok := decodeTaskPageCursor(got.NextCursor)
				if !ok {
					t.Fatalf("filter %d: bad cursor %q", i, got.NextCursor)
				}
				newFilter.Cursor, oldFilter.Cursor = cursor, cursor
			}
		}
	}
	if compared < 5000 {
		t.Fatalf("fixture too sparse: compared %d rows", compared)
	}
}

func describePageFilter(f taskPageFilter) string {
	return strings.TrimSpace(fmt.Sprintf("status=%q creator=%q assignee=%q participants=%v visible=%v unowned=%v parents=%v/%v parent_ids=%v",
		f.Status, f.Creator, f.Assignee, f.Participants, f.VisibleUsernames, f.VisibleUnowned, f.IncludeParents, f.OnlyParents, f.ParentIDs))
}
