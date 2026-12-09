package worker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"
)

const (
	defaultTaskPageLimit = 50
	maxTaskPageLimit     = 100
)

type taskPageCursor struct {
	UpdatedAt time.Time `json:"updated_at"`
	ID        string    `json:"id"`
}

type taskPageFilter struct {
	Limit        int
	Cursor       taskPageCursor
	Status       string
	Creator      string
	Assignee     string
	Participants []string

	VisibleUsernames []string

	VisibleUnowned bool
	CreatedFrom    time.Time
	CreatedTo      time.Time
	UpdatedFrom    time.Time
	UpdatedTo      time.Time
	CompletedFrom  time.Time
	CompletedTo    time.Time
	DueFrom        time.Time
	DueTo          time.Time
	RelevantFrom   time.Time
	IncludeParents bool

	OnlyParents bool

	ParentIDs []string

	Audience taskAudienceFilter
}

type taskPageResult struct {
	Records    []TaskRecord
	HasMore    bool
	NextCursor string
}

type taskStatsFilter struct {
	Page             taskPageFilter
	From             time.Time
	To               time.Time
	IncludeOpen      bool
	PlanDate         string
	Username         string
	VisibleUsernames []string
	Now              time.Time

	GroupByProject bool
}

type taskStatsResult struct {
	Total         int
	Done          int
	Open          int
	Overdue       int
	InProgress    int
	PendingAccept int
	Blocked       int

	Unassigned         int
	UnassignedOpen     int
	UnassignedDone     int
	Supervised         int
	People             []taskPersonStats
	Projects           []taskProjectStats
	AttentionTaskCount int
}

type taskProjectStats struct {
	ProjectID string `json:"project_id"`
	Total     int    `json:"total"`
	Done      int    `json:"done"`
}

type taskPageStore interface {
	ListPage(context.Context, taskPageFilter) (taskPageResult, error)
}

type taskStatsStore interface {
	AggregateStats(context.Context, taskStatsFilter) (taskStatsResult, error)
}

func normalizeTaskPageLimit(limit int) int {
	if limit <= 0 {
		return defaultTaskPageLimit
	}
	if limit > maxTaskPageLimit {
		return maxTaskPageLimit
	}
	return limit
}

func encodeTaskPageCursor(cursor taskPageCursor) string {
	if cursor.ID == "" || cursor.UpdatedAt.IsZero() {
		return ""
	}
	body, err := json.Marshal(cursor)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(body)
}

func decodeTaskPageCursor(value string) (taskPageCursor, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return taskPageCursor{}, false
	}
	body, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return taskPageCursor{}, false
	}
	var cursor taskPageCursor
	if err := json.Unmarshal(body, &cursor); err != nil || cursor.ID == "" || cursor.UpdatedAt.IsZero() {
		return taskPageCursor{}, false
	}
	return cursor, true
}

func taskPageTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	if len(value) == len("2006-01-02") {
		if parsed, err := time.Parse("2006-01-02", value); err == nil {
			return parsed
		}
	}
	parsed, _ := time.Parse(time.RFC3339, value)
	return parsed
}

func normalizedTaskParticipants(value string) []string {
	seen := map[string]struct{}{}
	out := []string{}
	for _, item := range strings.Split(value, ",") {
		item = normalizeUsername(item)
		if item == "" {
			continue
		}
		if _, exists := seen[item]; exists {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
		if len(out) == 200 {
			break
		}
	}
	return out
}

func taskPageFilterFromRequest(r *http.Request) taskPageFilter {
	query := r.URL.Query()
	cursor, _ := decodeTaskPageCursor(query.Get("cursor"))
	onlyParents := boolFromQuery(r, "only_parents")

	includeParents := boolFromQuery(r, "include_parents") || onlyParents
	return taskPageFilter{
		Limit:          normalizeTaskPageLimit(intFromQuery(r, "limit", defaultTaskPageLimit)),
		Cursor:         cursor,
		Status:         strings.ToLower(strings.TrimSpace(query.Get("status"))),
		Creator:        normalizeUsername(query.Get("creator")),
		Assignee:       normalizeUsername(query.Get("assignee")),
		Participants:   normalizedTaskParticipants(query.Get("participants")),
		CreatedFrom:    taskPageTime(query.Get("created_from")),
		CreatedTo:      taskPageTime(query.Get("created_to")),
		UpdatedFrom:    taskPageTime(query.Get("updated_from")),
		UpdatedTo:      taskPageTime(query.Get("updated_to")),
		CompletedFrom:  taskPageTime(query.Get("completed_from")),
		CompletedTo:    taskPageTime(query.Get("completed_to")),
		DueFrom:        taskPageTime(query.Get("due_from")),
		DueTo:          taskPageTime(query.Get("due_to")),
		RelevantFrom:   taskPageTime(query.Get("relevant_from")),
		IncludeParents: includeParents,
		OnlyParents:    onlyParents,
		ParentIDs:      normalizedTaskParentIDs(query.Get("parent_ids")),
	}
}

const maxTaskParentIDs = 2 * maxTaskPageLimit

func normalizedTaskParentIDs(value string) []string {
	seen := map[string]struct{}{}
	out := []string{}
	for _, item := range strings.Split(value, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, exists := seen[item]; exists {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
		if len(out) == maxTaskParentIDs {
			break
		}
	}
	return out
}

func referencedTaskParentIDs(records []TaskRecord) map[string]struct{} {
	referenced := map[string]struct{}{}
	for _, record := range records {
		view := taskRecordAsLegacy(record)
		if hardDeletedTask(view) || strings.TrimSpace(stringFromAny(view["deleted_at"])) != "" {
			continue
		}
		if parent := taskParentID(view); parent != "" {
			referenced[parent] = struct{}{}
		}
	}
	return referenced
}

func taskRecordIsParent(record TaskRecord, referenced map[string]struct{}) bool {
	view := taskRecordAsLegacy(record)
	if boolFromAny(view["is_parent"]) || boolFromAny(view["is_project"]) {
		return true
	}
	_, ok := referenced[strings.TrimSpace(record.ID)]
	return ok
}

func taskParentID(view map[string]any) string {
	return strings.TrimSpace(firstString(stringFromAny(view["parent_id"]), stringFromAny(view["root_id"])))
}

func applyTaskPageScope(filter taskPageFilter, scope string, username string) taskPageFilter {
	username = normalizeUsername(username)
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "received":
		filter.Assignee = username
		filter.Creator = ""
		filter.Participants = nil
	case "sent":
		filter.Creator = username
		filter.Participants = nil
	case "involved":
		filter.Participants = []string{username}
	}
	return filter
}

func taskPageCreatorIn(arr string) string {
	return "((NULLIF(t.metadata->>'created_by', '') IS NOT NULL AND LOWER(t.metadata->>'created_by') = ANY(" + arr + "))" +
		" OR (NULLIF(t.metadata->>'created_by', '') IS NULL AND ((t.creator_user_id IS NULL AND '' = ANY(" + arr + "))" +
		" OR t.creator_user_id IN (SELECT u.id FROM users u WHERE LOWER(u.username) = ANY(" + arr + ")))))"
}

func taskPageAssigneeIn(arr string) string {
	return "((t.assignee_user_id IS NULL AND '' = ANY(" + arr + "))" +
		" OR t.assignee_user_id IN (SELECT u.id FROM users u WHERE LOWER(u.username) = ANY(" + arr + ")))"
}

func (s *SQLTaskStore) ListPage(ctx context.Context, filter taskPageFilter) (taskPageResult, error) {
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

	rows, err := s.db.QueryContext(ctx, `
SELECT COALESCE(t.legacy_id, t.id::text), t.title, t.description, t.status, t.priority,
       COALESCE(assignee.username, ''), COALESCE(creator.username, ''),
       COALESCE(t.due_at::text, ''), COALESCE(t.metadata, '{}'::jsonb)::text,
       t.created_at, t.updated_at, COALESCE(t.completed_at::text, '')
FROM (
SELECT t.*
FROM (
  -- ★2026-11-27 两段式:ord 只取窄列(ctid + 排序键)按页序排好,metadata 等宽列在下面 LATERAL 里逐行取。
  --   旧写法在这一层就对**全表**每行解 TOAST(#> '{}')再整表排序,一页 51 行却要解 5300 份 metadata;
  --   现在嵌套循环按页序逐行拉,LIMIT 凑满即停,常见筛选只解几十份。
  --   ctid 在同一条语句的同一快照里稳定(快照可见的元组版本不会被回收),TID 扫描 1 块/行。
  -- 只依赖原始列的条件(时间窗、游标)放在这一层,先于解 TOAST 筛掉。
  SELECT t0.ctid AS page_ctid, t0.updated_at AS page_updated_at, COALESCE(t0.legacy_id, t0.id::text) AS page_key
  FROM tasks t0
  WHERE TRUE
    AND ($6 = '' OR t0.created_at >= $6::timestamptz)
    AND ($7 = '' OR t0.updated_at >= $7::timestamptz)
    AND ($8 = '' OR t0.updated_at < $8::timestamptz)
    AND ($9 = '' OR t0.status IN ('open', 'accepted', 'in_progress') OR t0.updated_at >= $9::timestamptz)
    AND ($13 = '' OR t0.created_at < $13::timestamptz)
    AND ($14 = '' OR t0.completed_at >= $14::timestamptz)
    AND ($15 = '' OR t0.completed_at < $15::timestamptz)
    AND ($16 = '' OR t0.due_at >= $16::timestamptz)
    AND ($17 = '' OR t0.due_at < $17::timestamptz)
    AND ($10 = '' OR
      t0.updated_at < $10::timestamptz OR
      (t0.updated_at = $10::timestamptz AND COALESCE(t0.legacy_id, t0.id::text) < $11))
  ORDER BY t0.updated_at DESC, COALESCE(t0.legacy_id, t0.id::text) DESC
  OFFSET 0
) ord
CROSS JOIN LATERAL (
  -- ★metadata 在这里解一次 TOAST(#> '{}' 取整份文档的内存副本,值不变),下面十几处 metadata->>... 不再各自重复解压;
  --   OFFSET 0 阻止子查询被上拉(上拉后表达式会被原样代回每个引用处)。
  SELECT t1.id, t1.legacy_id, t1.title, t1.description, t1.status, t1.priority,
         t1.creator_user_id, t1.assignee_user_id, t1.due_at, t1.completed_at,
         t1.metadata #> '{}' AS metadata, t1.created_at, t1.updated_at
  FROM tasks t1
  WHERE t1.ctid = ord.page_ctid
  OFFSET 0
) t
WHERE
  ($1 = '' OR $1 = 'all' OR
    ($1 = 'active' AND LOWER(t.status) NOT IN ('done', 'completed', 'complete', 'closed', 'cancelled', 'canceled', 'failed', 'abandoned', 'abandon', 'skipped', 'withdrawn', 'withdraw', 'rejected', 'declined', 'draft', 'plan_pending', 'returned')) OR
    ($1 = 'closed' AND LOWER(t.status) IN ('done', 'completed', 'complete', 'closed', 'cancelled', 'canceled', 'failed', 'abandoned', 'abandon', 'skipped', 'withdrawn', 'withdraw', 'rejected', 'declined', 'draft', 'plan_pending', 'returned')) OR
    ($1 IN ('done', 'completed', 'complete') AND LOWER(t.status) IN ('done', 'completed', 'complete', 'closed')) OR
    ($1 = 'pending' AND LOWER(COALESCE(t.metadata #>> '{pending_request,status}', '')) = 'pending') OR
    LOWER(t.status) = $1)
  AND ($2 = '' OR `+taskPageCreatorIn("ARRAY[$2]")+`)
  AND ($3 = '' OR
    `+taskPageAssigneeIn("ARRAY[$3]")+` OR
    t.metadata->'assignees' ? $3 OR
    EXISTS (
      SELECT 1 FROM jsonb_array_elements_text(
        CASE WHEN jsonb_typeof(t.metadata->'assignees') = 'array' THEN t.metadata->'assignees' ELSE '[]'::jsonb END
      ) AS assigned(username)
      WHERE LOWER(assigned.username) = $3
    ))
  AND ($4 = '' OR
    `+taskPageCreatorIn("(SELECT string_to_array($4, ','))::text[]")+` OR
    `+taskPageAssigneeIn("(SELECT string_to_array($4, ','))::text[]")+` OR
    t.metadata->'assignees' ?| (SELECT string_to_array($4, ','))::text[] OR
    EXISTS (
      SELECT 1 FROM jsonb_array_elements_text(
        CASE WHEN jsonb_typeof(t.metadata->'assignees') = 'array' THEN t.metadata->'assignees' ELSE '[]'::jsonb END
      ) AS participant(username)
      WHERE LOWER(participant.username) = ANY((SELECT string_to_array($4, ','))::text[])
    ))
  AND (NOT $20 OR
    `+taskPageCreatorIn("(SELECT string_to_array($21, ','))::text[]")+` OR
    `+taskPageAssigneeIn("(SELECT string_to_array($21, ','))::text[]")+` OR
    EXISTS (
      SELECT 1 FROM jsonb_array_elements_text(
        CASE WHEN jsonb_typeof(t.metadata->'assignees') = 'array' THEN t.metadata->'assignees' ELSE '[]'::jsonb END
      ) AS visible_assignee(username)
      WHERE LOWER(visible_assignee.username) = ANY((SELECT string_to_array($21, ','))::text[])
    ) OR
    ($22 AND
      NULLIF(t.metadata->>'created_by', '') IS NULL AND
      (t.creator_user_id IS NULL OR t.creator_user_id IN (SELECT u.id FROM users u WHERE u.username = '')) AND
      (t.assignee_user_id IS NULL OR t.assignee_user_id IN (SELECT u.id FROM users u WHERE u.username = '')) AND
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
    COALESCE(t.legacy_id, t.id::text) IN (
      SELECT COALESCE(NULLIF(child.metadata->>'parent_id', ''), child.metadata->>'root_id')
      FROM tasks child
      WHERE COALESCE(NULLIF(child.metadata->>'parent_id', ''), child.metadata->>'root_id') IS NOT NULL
        AND COALESCE(child.metadata->>'deleted_at', '') = ''
        AND LOWER(COALESCE(child.metadata->>'hard_deleted', '')) NOT IN ('true', '1')
    )
  ))
  AND ($19 = '' OR COALESCE(NULLIF(t.metadata->>'parent_id', ''), t.metadata->>'root_id', '')
        = ANY((SELECT string_to_array($19, ','))::text[]))
  AND LOWER(COALESCE(t.metadata->>'hard_deleted', '')) NOT IN ('true', '1')
  AND LOWER(COALESCE(t.metadata->>'deleted_mode', '')) <> 'hard'
  AND COALESCE(t.metadata->>'deleted_at', '') = ''
  AND (COALESCE(t.metadata->>'plan_kind', '') = '' OR COALESCE(t.metadata->>'plan_status', '') = 'approved')
  AND `+taskAudienceSQL("$23", "$24", taskAudienceUserInSubquery)+`
-- 排序键取 ord 的输出列:规划器据此认出嵌套循环的输出已按页序排好,不再整体排序,LIMIT 凑满即停。
-- 与 t.updated_at / COALESCE(t.legacy_id, t.id::text) 是同一行的同一值。
ORDER BY ord.page_updated_at DESC, ord.page_key DESC
LIMIT $12
) t
LEFT JOIN users assignee ON assignee.id = t.assignee_user_id
LEFT JOIN users creator ON creator.id = t.creator_user_id
ORDER BY t.updated_at DESC, COALESCE(t.legacy_id, t.id::text) DESC`,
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
		filter.Audience.Mode,
		strings.Join(filter.Audience.Users, ","),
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

func (s *FileTaskStore) ListPage(ctx context.Context, filter taskPageFilter) (taskPageResult, error) {
	records, err := s.List(ctx, TaskFilter{})
	if err != nil {
		return taskPageResult{}, err
	}

	var referencedParents map[string]struct{}
	if filter.OnlyParents {
		referencedParents = referencedTaskParentIDs(records)
	}
	filtered := make([]TaskRecord, 0, len(records))
	for _, record := range records {
		if filter.OnlyParents && !taskRecordIsParent(record, referencedParents) {
			continue
		}
		if taskRecordMatchesPageFilter(record, filter) {
			filtered = append(filtered, record)
		}
	}
	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].UpdatedAt.Equal(filtered[j].UpdatedAt) {
			return filtered[i].ID > filtered[j].ID
		}
		return filtered[i].UpdatedAt.After(filtered[j].UpdatedAt)
	})
	return finishTaskPage(filtered, normalizeTaskPageLimit(filter.Limit)), nil
}

func finishTaskPage(records []TaskRecord, limit int) taskPageResult {
	limit = normalizeTaskPageLimit(limit)
	hasMore := len(records) > limit
	if hasMore {
		records = records[:limit]
	}
	nextCursor := ""
	if hasMore && len(records) > 0 {
		last := records[len(records)-1]
		nextCursor = encodeTaskPageCursor(taskPageCursor{UpdatedAt: last.UpdatedAt, ID: last.ID})
	}
	return taskPageResult{Records: records, HasMore: hasMore, NextCursor: nextCursor}
}

func taskRecordMatchesPageFilter(record TaskRecord, filter taskPageFilter) bool {
	view := taskRecordAsLegacy(record)
	if filter.VisibleUsernames != nil && !taskVisibleToAny(view, filter.VisibleUsernames) &&
		!(filter.VisibleUnowned && taskRecordCompanyVisible(taskRecordPeople(record), map[string]struct{}{}, true)) {
		return false
	}
	if !filter.Audience.allowsRecord(record) {
		return false
	}
	if hardDeletedTask(view) || strings.TrimSpace(stringFromAny(view["deleted_at"])) != "" || isUnapprovedPlanItem(view) {
		return false
	}
	if !filter.IncludeParents && (boolFromAny(view["is_parent"]) || boolFromAny(view["is_project"])) {
		return false
	}
	if len(filter.ParentIDs) > 0 {
		parent := taskParentID(view)
		matched := false
		for _, candidate := range filter.ParentIDs {
			if parent == candidate {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	status := strings.ToLower(strings.TrimSpace(record.Status))
	switch filter.Status {
	case "", "all":
	case "active":
		if !workerTaskStatusActive(status) {
			return false
		}
	case "closed":
		if workerTaskStatusActive(status) {
			return false
		}
	case "done", "completed", "complete":
		if !workerTaskStatusDone(status) {
			return false
		}
	case "pending":
		pending, _ := view["pending_request"].(map[string]any)
		if !strings.EqualFold(stringFromAny(pending["status"]), "pending") {
			return false
		}
	default:
		if status != filter.Status {
			return false
		}
	}
	creator := normalizeUsername(stringFromAny(view["created_by"]))
	assignees := normalizeWorkerUsernames(anyStrings(view["assignees"]))
	if filter.Creator != "" && creator != filter.Creator {
		return false
	}
	if filter.Assignee != "" && !containsWorkerUsername(assignees, filter.Assignee) {
		return false
	}
	if len(filter.Participants) > 0 {
		match := containsWorkerUsername(filter.Participants, creator)
		for _, assignee := range assignees {
			match = match || containsWorkerUsername(filter.Participants, assignee)
		}
		if !match {
			return false
		}
	}
	if !filter.CreatedFrom.IsZero() && record.CreatedAt.Before(filter.CreatedFrom) {
		return false
	}
	if !filter.CreatedTo.IsZero() && !record.CreatedAt.Before(filter.CreatedTo) {
		return false
	}
	if !filter.UpdatedFrom.IsZero() && record.UpdatedAt.Before(filter.UpdatedFrom) {
		return false
	}
	if !filter.UpdatedTo.IsZero() && !record.UpdatedAt.Before(filter.UpdatedTo) {
		return false
	}
	completedAt := taskPageTime(record.CompletedAt)
	if (!filter.CompletedFrom.IsZero() || !filter.CompletedTo.IsZero()) && !taskTimeInRange(completedAt, filter.CompletedFrom, filter.CompletedTo) {
		return false
	}
	dueAt := taskPageTime(record.DueAt)
	if (!filter.DueFrom.IsZero() || !filter.DueTo.IsZero()) && !taskTimeInRange(dueAt, filter.DueFrom, filter.DueTo) {
		return false
	}
	if !filter.RelevantFrom.IsZero() && status != "open" && record.UpdatedAt.Before(filter.RelevantFrom) {
		return false
	}
	if !filter.Cursor.UpdatedAt.IsZero() {
		if record.UpdatedAt.After(filter.Cursor.UpdatedAt) {
			return false
		}
		if record.UpdatedAt.Equal(filter.Cursor.UpdatedAt) && record.ID >= filter.Cursor.ID {
			return false
		}
	}
	return true
}

func (s *Service) handleTasksPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	nextRequest, ok := s.webSessionRequest(w, r)
	if !ok {
		return
	}
	if rawCursor := strings.TrimSpace(nextRequest.URL.Query().Get("cursor")); rawCursor != "" {
		if _, valid := decodeTaskPageCursor(rawCursor); !valid {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid task cursor"})
			return
		}
	}
	identity, _ := s.sessionIdentity(nextRequest)

	etagEnabled := boolEnv("JCLAW_WORKER_LIST_ETAG", true)
	fastKey, version, validUntil := "", "", time.Time{}
	if etagEnabled {
		fastKey = taskPageFastKey(identity, nextRequest)
		version, validUntil = s.taskPageVersion(nextRequest.Context(), time.Now())
		if s.taskPageFast().TryNotModified(w, nextRequest, fastKey, version) {
			return
		}
	}
	nextRequest = nextRequest.WithContext(etagjson.WithDegradeTracking(nextRequest.Context()))
	filter := applyTaskPageScope(taskPageFilterFromRequest(nextRequest), nextRequest.URL.Query().Get("scope"), identity.Username)

	if selfUser, restricted := s.taskOnlyUser(nextRequest); restricted {
		filter = forceTaskPageFilterToSelf(filter, selfUser)
	}

	if strings.TrimSpace(identity.Username) != "" {
		company, viewerHQ, err := s.taskCompanyScope(nextRequest.Context(), identity)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"})
			return
		}
		filter.VisibleUnowned = company != nil && viewerHQ && filter.VisibleUsernames == nil
		filter.VisibleUsernames = intersectTaskVisibleUsernames(filter.VisibleUsernames, company)

		audience, err := s.taskAudienceFor(nextRequest.Context(), identity.Username)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify task audience"})
			return
		}
		filter.Audience = audience
	}
	store, ok := s.tasks.(taskPageStore)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "task pagination unavailable"})
		return
	}
	page, err := store.ListPage(nextRequest.Context(), filter)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	isAdmin := s.workerAdminLike(nextRequest)
	actionScope := s.newTaskAuthzScope(nextRequest, identity.Username)
	tasks := make([]map[string]any, 0, len(page.Records))
	for _, record := range page.Records {
		task := taskRecordAsLegacy(record)
		task = applyTaskRatingVisibility(task, identity.Username, isAdmin)

		task["viewer_actions"] = actionScope.viewerActionsMap(taskActorsFromLegacy(task), record.Status)
		tasks = append(tasks, task)
	}
	payload := map[string]any{
		"ok":          true,
		"tasks":       tasks,
		"count":       len(tasks),
		"has_more":    page.HasMore,
		"next_cursor": page.NextCursor,
	}
	if etagEnabled {
		if etagjson.Degraded(nextRequest.Context()) {
			version = ""
		}
		s.taskPageFast().WriteRemembered(w, nextRequest, http.StatusOK, payload, fastKey, version, validUntil)
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

type taskPersonStats struct {
	Username      string `json:"username"`
	Total         int    `json:"total"`
	Done          int    `json:"done"`
	Open          int    `json:"open"`
	Overdue       int    `json:"overdue"`
	InProgress    int    `json:"in_progress"`
	PendingAccept int    `json:"pending_accept"`

	Postpone int `json:"postpone"`

	Blocked int `json:"blocked"`
}

func (s *Service) handleTaskStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	nextRequest, ok := s.webSessionRequest(w, r)
	if !ok {
		return
	}
	identity, _ := s.sessionIdentity(nextRequest)
	visibility, err := s.taskStatsVisibilityFor(nextRequest.Context(), identity)
	if err != nil {
		status := http.StatusForbidden
		if errors.Is(err, errTaskStatsScopeUnavailable) {
			status = http.StatusServiceUnavailable
		}
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	rawFilter := taskPageFilterFromRequest(nextRequest)
	if err := visibility.authorizeFilter(rawFilter); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": err.Error()})
		return
	}
	filter := applyTaskPageScope(rawFilter, nextRequest.URL.Query().Get("scope"), identity.Username)

	if selfUser, restricted := s.taskOnlyUser(nextRequest); restricted {
		filter = forceTaskPageFilterToSelf(filter, selfUser)
	}
	filter.Audience = visibility.audience
	store, ok := s.tasks.(taskStatsStore)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "task statistics unavailable"})
		return
	}
	result, err := store.AggregateStats(nextRequest.Context(), taskStatsFilter{
		Page:             filter,
		From:             taskPageTime(nextRequest.URL.Query().Get("from")),
		To:               taskPageTime(nextRequest.URL.Query().Get("to")),
		IncludeOpen:      boolFromQuery(nextRequest, "include_open"),
		PlanDate:         strings.TrimSpace(nextRequest.URL.Query().Get("plan_date")),
		Username:         identity.Username,
		VisibleUsernames: visibility.usernames,
		Now:              time.Now(),
		GroupByProject:   taskStatsGroupsByProject(nextRequest.URL.Query().Get("group_by")),
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	attention := attentionCounts{TaskCount: result.AttentionTaskCount}
	attention.Total = attention.TaskCount
	attention.Badge = attention.Total
	if attention.Badge > 99 {
		attention.Badge = 99
	}
	writeJSON(w, http.StatusOK, taskStatsPayload(
		result,
		attention,
		taskStatsGroupsByProject(nextRequest.URL.Query().Get("group_by")),
		visibility.maySeeUnassigned(),
	))
}

func taskStatsPayload(result taskStatsResult, attention attentionCounts, groupByProject bool, maySeeUnassigned bool) map[string]any {
	payload := map[string]any{
		"ok":               true,
		"total":            result.Total,
		"open":             result.Open,
		"done":             result.Done,
		"overdue":          result.Overdue,
		"in_progress":      result.InProgress,
		"pending_accept":   result.PendingAccept,
		"blocked":          result.Blocked,
		"supervised":       result.Supervised,
		"people":           result.People,
		"attention_counts": attention.asMap(),
		"attention_badge":  attention.Badge,
	}

	if maySeeUnassigned {
		payload["unassigned"] = result.Unassigned

		payload["unassigned_open"] = result.UnassignedOpen
		payload["unassigned_done"] = result.UnassignedDone
	}

	if groupByProject {
		projects := result.Projects
		if projects == nil {
			projects = []taskProjectStats{}
		}
		payload["projects"] = projects
	}
	return payload
}

func taskStatsGroupsByProject(value string) bool {
	for _, part := range strings.Split(value, ",") {
		if strings.EqualFold(strings.TrimSpace(part), "project") {
			return true
		}
	}
	return false
}

const (
	taskStatsActiveSQL    = `LOWER(t.status) NOT IN ('done', 'completed', 'complete', 'closed', 'cancelled', 'canceled', 'failed', 'abandoned', 'abandon', 'skipped', 'withdrawn', 'withdraw', 'rejected', 'declined', 'draft', 'plan_pending', 'returned')`
	taskStatsCompletedSQL = `LOWER(t.status) IN ('done', 'completed', 'complete', 'closed')`
)

var taskStatsAggregateSQL = `
-- ★2026-10-22:source 不再 LEFT JOIN users。用户名先聚合成一行 jsonb(id → username),逐行按 id 取值。
-- 原因:pgx 默认缓存语句(具名 prepared),同一连接执行 5 次后 PostgreSQL 改用 generic plan,
-- 下面一串「$n = '' OR 列 >= $n」在 generic plan 里每条按默认选择率估,叠乘后把 tasks 估成 1 行,
-- 于是选了「每行嵌套循环扫一遍 users」(生产平均 611–960 ms、每次约 3 万块)。表达式统计信息对
-- generic plan 里的参数条件无效,所以改成**不给规划器留连接顺序可选**:没有连接就没有坏计划。
-- LEFT JOIN users ON users.id = t.xxx_user_id 与 by_id->>(t.xxx_user_id::text) 逐行等价(id 是主键,username NOT NULL)。
WITH user_names AS MATERIALIZED (
  SELECT COALESCE(jsonb_object_agg(u.id::text, u.username), '{}'::jsonb) AS by_id FROM users u
), source AS MATERIALIZED (
  SELECT
    t.status,
    t.created_at,
    t.updated_at,
    t.completed_at,
    t.due_at,
    LOWER(COALESCE(NULLIF(t.metadata->>'created_by', ''), (SELECT by_id FROM user_names)->>(t.creator_user_id::text), '')) AS creator,
    ARRAY(
      SELECT DISTINCT LOWER(value)
      FROM jsonb_array_elements_text(
        CASE
          WHEN jsonb_typeof(t.metadata->'assignees') = 'array' AND jsonb_array_length(t.metadata->'assignees') > 0 THEN t.metadata->'assignees'
          WHEN COALESCE((SELECT by_id FROM user_names)->>(t.assignee_user_id::text), '') <> ''
            THEN jsonb_build_array((SELECT by_id FROM user_names)->>(t.assignee_user_id::text))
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
    ` + taskStatsActiveSQL + ` AS active,
    ` + taskStatsCompletedSQL + ` AS completed
  FROM (
    -- metadata 在这里解一次 TOAST(#> '{}' 取整份文档的内存副本,值不变),下面二十来处 metadata->>... 不再各自解压;
    -- OFFSET 0 阻止子查询被上拉(与 ListPage 同一手法)。只依赖原始列的时间窗条件放在这一层,先于解 TOAST 筛掉。
    SELECT t0.id, t0.legacy_id, t0.status, t0.created_at, t0.updated_at, t0.completed_at, t0.due_at,
           t0.creator_user_id, t0.assignee_user_id, t0.metadata #> '{}' AS metadata
    FROM tasks t0
    WHERE TRUE
      AND ($5 = '' OR t0.created_at >= $5::timestamptz)
      AND ($15 = '' OR t0.created_at < $15::timestamptz)
      AND ($6 = '' OR t0.updated_at >= $6::timestamptz)
      AND ($16 = '' OR t0.updated_at < $16::timestamptz)
      AND ($17 = '' OR t0.completed_at >= $17::timestamptz)
      AND ($18 = '' OR t0.completed_at < $18::timestamptz)
      AND ($19 = '' OR t0.due_at >= $19::timestamptz)
      AND ($20 = '' OR t0.due_at < $20::timestamptz)
    OFFSET 0
  ) t
  WHERE
    COALESCE(t.metadata->>'deleted_at', '') = ''
    AND LOWER(COALESCE(t.metadata->>'hard_deleted', '')) NOT IN ('true', '1')
    AND LOWER(COALESCE(t.metadata->>'deleted_mode', '')) <> 'hard'
    AND (COALESCE(t.metadata->>'plan_kind', '') = '' OR COALESCE(t.metadata->>'plan_status', '') = 'approved')
    -- 查看者类别隔离(测试账号 / 真实员工,task_test_audience.go)。
    AND ` + taskAudienceSQL("$24", "$25", taskAudienceUserInNameMap) + `
    AND ($12 OR (
      LOWER(COALESCE(t.metadata->>'is_parent', '')) NOT IN ('true', '1') AND
      LOWER(COALESCE(t.metadata->>'is_project', '')) NOT IN ('true', '1')
    ))
    AND (NOT $22 OR (
      LOWER(COALESCE(t.metadata->>'is_parent', '')) IN ('true', '1') OR
      LOWER(COALESCE(t.metadata->>'is_project', '')) IN ('true', '1') OR
      -- 被引用为父任务:不相关子查询 → 一次哈希(原来是逐行相关 EXISTS,O(N²))。
      COALESCE(t.legacy_id, t.id::text) IN (
        SELECT COALESCE(NULLIF(child.metadata->>'parent_id', ''), child.metadata->>'root_id')
        FROM tasks child
        WHERE COALESCE(NULLIF(child.metadata->>'parent_id', ''), child.metadata->>'root_id') IS NOT NULL
          AND COALESCE(child.metadata->>'deleted_at', '') = ''
          AND LOWER(COALESCE(child.metadata->>'hard_deleted', '')) NOT IN ('true', '1')
      )
    ))
    -- ★2026-10-21 下推:base / relevant 两层里只依赖原始列的条件,原来要等整表物化
    -- (逐行 jsonb 展开)之后才生效。base 的时间窗条件逐字等价下推到上面的子查询;relevant 的时间窗 / 排期日
    -- 只约束非进行中的行(进行中的行还要给 base 的 attention 计数用),下推成「进行中 OR 命中」的超集,
    -- relevant 层照旧做精确判定。
    AND ($7 = '' OR ` + taskStatsActiveSQL + ` OR t.updated_at >= $7::timestamptz)
    AND (` + taskStatsActiveSQL + ` OR (
      ($10 = '' OR COALESCE(t.metadata->>'plan_date', '') = $10)
      AND (($8 = '' AND $9 = '') OR
        (($8 = '' OR t.created_at >= $8::timestamptz) AND ($9 = '' OR t.created_at < $9::timestamptz)) OR
        (` + taskStatsCompletedSQL + ` AND ($8 = '' OR COALESCE(t.completed_at, t.updated_at) >= $8::timestamptz) AND ($9 = '' OR COALESCE(t.completed_at, t.updated_at) < $9::timestamptz)))
    ))
), base AS MATERIALIZED (
  SELECT * FROM source
  WHERE
	($21 = '' OR creator = ANY((SELECT string_to_array($21, ','))::text[]) OR assignees && (SELECT string_to_array($21, ','))::text[])
	AND
    ($1 = '' OR $1 = 'all' OR
      ($1 = 'active' AND active) OR
      ($1 = 'closed' AND NOT active) OR
      ($1 IN ('done', 'completed', 'complete') AND completed) OR
      ($1 = 'pending' AND pending_status = 'pending') OR
      LOWER(status) = $1)
    AND ($2 = '' OR creator = $2)
    AND ($3 = '' OR $3 = ANY(assignees))
    AND ($4 = '' OR creator = ANY((SELECT string_to_array($4, ','))::text[]) OR assignees && (SELECT string_to_array($4, ','))::text[])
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
  WHERE $21 = '' OR username = ANY((SELECT string_to_array($21, ','))::text[])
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
FROM totals`

func (s *SQLTaskStore) AggregateStats(ctx context.Context, filter taskStatsFilter) (taskStatsResult, error) {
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
	row := s.db.QueryRowContext(ctx, taskStatsAggregateSQL,
		params[0], params[1], params[2], params[3], params[4], params[5], params[6],
		params[7], params[8], params[9], params[10], page.IncludeParents, filter.Now.UTC().Format(time.RFC3339Nano), filter.IncludeOpen,
		params[11], params[12], params[13], params[14], params[15], params[16],
		strings.Join(normalizeWorkerUsernames(filter.VisibleUsernames), ","),
		page.OnlyParents,
		filter.GroupByProject,
		page.Audience.Mode,
		strings.Join(page.Audience.Users, ","),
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

func taskStatsTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339Nano)
}

func (s *FileTaskStore) AggregateStats(ctx context.Context, filter taskStatsFilter) (taskStatsResult, error) {
	records, err := s.List(ctx, TaskFilter{})
	if err != nil {
		return taskStatsResult{}, err
	}
	tasks := make([]map[string]any, 0, len(records))
	for _, record := range records {
		tasks = append(tasks, taskRecordAsLegacy(record))
	}
	return aggregateTaskMaps(tasks, filter), nil
}

func aggregateTaskMaps(tasks []map[string]any, filter taskStatsFilter) taskStatsResult {
	result := taskStatsResult{}
	people := map[string]*taskPersonStats{}
	projects := map[string]*taskProjectStats{}

	var referencedParents map[string]struct{}
	if filter.Page.OnlyParents {
		referencedParents = map[string]struct{}{}
		for _, task := range tasks {
			if hardDeletedTask(task) || strings.TrimSpace(stringFromAny(task["deleted_at"])) != "" {
				continue
			}
			if parent := taskParentID(task); parent != "" {
				referencedParents[parent] = struct{}{}
			}
		}
	}
	now := filter.Now
	if now.IsZero() {
		now = time.Now()
	}
	for _, task := range tasks {
		if filter.Page.OnlyParents {
			_, referenced := referencedParents[strings.TrimSpace(stringFromAny(task["id"]))]
			if !referenced && !boolFromAny(task["is_parent"]) && !boolFromAny(task["is_project"]) {
				continue
			}
		}
		if !taskMapMatchesStatsFilter(task, filter.Page) {
			continue
		}
		if len(filter.VisibleUsernames) > 0 && !taskVisibleToAny(task, filter.VisibleUsernames) {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(stringFromAny(task["status"])))
		active := workerTaskStatusActive(status)
		completed := workerTaskStatusDone(status)
		assignees := normalizeWorkerUsernames(anyStrings(task["assignees"]))
		if active && containsWorkerUsername(assignees, filter.Username) {
			result.AttentionTaskCount++
		}
		if filter.PlanDate != "" && strings.TrimSpace(stringFromAny(task["plan_date"])) != filter.PlanDate {
			continue
		}
		createdAt := taskPageTime(stringFromAny(task["created_at"]))
		updatedAt := taskPageTime(firstString(stringFromAny(task["completed_at"]), stringFromAny(task["last_update_at"]), stringFromAny(task["created_at"])))
		createdInRange := taskTimeInRange(createdAt, filter.From, filter.To)
		doneInRange := completed && taskTimeInRange(updatedAt, filter.From, filter.To)
		if (!filter.From.IsZero() || !filter.To.IsZero()) && !createdInRange && !doneInRange && !(filter.IncludeOpen && active) {
			continue
		}
		dueAt := taskPageTime(stringFromAny(task["due_at"]))
		overdue := active && !dueAt.IsZero() && dueAt.Before(now)
		started := strings.TrimSpace(stringFromAny(task["started_at"])) != "" || strings.TrimSpace(stringFromAny(task["accepted_at"])) != "" || status == "accepted" || status == "in_progress"
		result.Total++
		if completed {
			result.Done++
		}
		if active {
			result.Open++
			if started {
				result.InProgress++
			} else {
				result.PendingAccept++
			}
		}
		if overdue {
			result.Overdue++
		}
		if active && strings.TrimSpace(stringFromAny(task["supervision_started_at"])) != "" {
			result.Supervised++
		}
		blocked := active && strings.EqualFold(strings.TrimSpace(stringFromAny(task["progress_state"])), "blocked")
		if blocked {
			result.Blocked++
		}
		if len(assignees) == 0 {
			result.Unassigned++
			if active {
				result.UnassignedOpen++
			}
			if completed {
				result.UnassignedDone++
			}
		}
		postpone := intFromAny(task["postpone_count"], 0)
		if filter.GroupByProject {
			if projectID := firstString(stringFromAny(task["parent_id"]), stringFromAny(task["root_id"])); strings.TrimSpace(projectID) != "" {
				project := projects[projectID]
				if project == nil {
					project = &taskProjectStats{ProjectID: projectID}
					projects[projectID] = project
				}
				project.Total++
				if completed {
					project.Done++
				}
			}
		}
		for _, username := range assignees {
			if len(filter.VisibleUsernames) > 0 && !containsWorkerUsername(filter.VisibleUsernames, username) {
				continue
			}
			person := people[username]
			if person == nil {
				person = &taskPersonStats{Username: username}
				people[username] = person
			}
			person.Total++
			if completed {
				person.Done++
			}
			if active {
				person.Open++
				if started {
					person.InProgress++
				} else {
					person.PendingAccept++
				}
			}
			if overdue {
				person.Overdue++
			}
			person.Postpone += postpone
			if blocked {
				person.Blocked++
			}
		}
	}
	for _, person := range people {
		result.People = append(result.People, *person)
	}
	for _, project := range projects {
		result.Projects = append(result.Projects, *project)
	}
	sort.Slice(result.Projects, func(i, j int) bool {
		if result.Projects[i].Total == result.Projects[j].Total {
			return result.Projects[i].ProjectID < result.Projects[j].ProjectID
		}
		return result.Projects[i].Total > result.Projects[j].Total
	})
	sort.Slice(result.People, func(i, j int) bool {
		if result.People[i].Total == result.People[j].Total {
			return result.People[i].Username < result.People[j].Username
		}
		return result.People[i].Total > result.People[j].Total
	})
	return result
}

func taskTimeInRange(value time.Time, from time.Time, to time.Time) bool {
	if value.IsZero() {
		return false
	}
	if !from.IsZero() && value.Before(from) {
		return false
	}
	if !to.IsZero() && !value.Before(to) {
		return false
	}
	return true
}

func taskMapMatchesStatsFilter(task map[string]any, filter taskPageFilter) bool {
	if !filter.Audience.allowsLegacy(task) {
		return false
	}
	if hardDeletedTask(task) || strings.TrimSpace(stringFromAny(task["deleted_at"])) != "" || isUnapprovedPlanItem(task) {
		return false
	}
	if !filter.IncludeParents && (boolFromAny(task["is_parent"]) || boolFromAny(task["is_project"])) {
		return false
	}
	status := strings.ToLower(strings.TrimSpace(stringFromAny(task["status"])))
	switch filter.Status {
	case "", "all":
	case "active":
		if !workerTaskStatusActive(status) {
			return false
		}
	case "closed":
		if workerTaskStatusActive(status) {
			return false
		}
	case "done", "completed", "complete":
		if !workerTaskStatusDone(status) {
			return false
		}
	case "pending":
		pending, _ := task["pending_request"].(map[string]any)
		if !strings.EqualFold(stringFromAny(pending["status"]), "pending") {
			return false
		}
	default:
		if status != filter.Status {
			return false
		}
	}
	creator := normalizeUsername(stringFromAny(task["created_by"]))
	assignees := normalizeWorkerUsernames(anyStrings(task["assignees"]))
	if filter.Creator != "" && creator != filter.Creator {
		return false
	}
	if filter.Assignee != "" && !containsWorkerUsername(assignees, filter.Assignee) {
		return false
	}
	if len(filter.Participants) > 0 {
		match := containsWorkerUsername(filter.Participants, creator)
		for _, assignee := range assignees {
			match = match || containsWorkerUsername(filter.Participants, assignee)
		}
		if !match {
			return false
		}
	}
	createdAt := taskPageTime(stringFromAny(task["created_at"]))
	updatedAt := taskPageTime(firstString(stringFromAny(task["last_update_at"]), stringFromAny(task["created_at"])))
	if !filter.CreatedFrom.IsZero() && createdAt.Before(filter.CreatedFrom) {
		return false
	}
	if !filter.CreatedTo.IsZero() && !createdAt.Before(filter.CreatedTo) {
		return false
	}
	if !filter.UpdatedFrom.IsZero() && updatedAt.Before(filter.UpdatedFrom) {
		return false
	}
	if !filter.UpdatedTo.IsZero() && !updatedAt.Before(filter.UpdatedTo) {
		return false
	}
	completedAt := taskPageTime(stringFromAny(task["completed_at"]))
	if (!filter.CompletedFrom.IsZero() || !filter.CompletedTo.IsZero()) && !taskTimeInRange(completedAt, filter.CompletedFrom, filter.CompletedTo) {
		return false
	}
	dueAt := taskPageTime(stringFromAny(task["due_at"]))
	if (!filter.DueFrom.IsZero() || !filter.DueTo.IsZero()) && !taskTimeInRange(dueAt, filter.DueFrom, filter.DueTo) {
		return false
	}
	if !filter.RelevantFrom.IsZero() && status != "open" && updatedAt.Before(filter.RelevantFrom) {
		return false
	}
	return true
}
