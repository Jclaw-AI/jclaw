package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"
)

const (
	taskCommentBatchMaxTasks     = 200
	taskCommentBatchDefaultLimit = 1000
	taskCommentBatchMaxLimit     = 5000
)

type taskCommentBatchRow struct {
	comment   map[string]any
	id        string
	taskID    string
	updated   time.Time
	gate      TaskRecord
	gateFound bool
}

type taskCommentBatchQuery struct {
	taskRefs  []string
	cursor    *taskSyncCursor
	windowEnd time.Time
	limit     int
}

const taskGateSelect = `COALESCE(creator.username, ''), COALESCE(assignee.username, ''),
  jsonb_build_object('created_by', t.metadata->'created_by', 'assignees', t.metadata->'assignees')::text`

func scanTaskGate(id, creator, assignee, meta string) TaskRecord {
	rec := TaskRecord{ID: id, Creator: creator, Assignee: assignee}
	_ = json.Unmarshal([]byte(meta), &rec.Metadata)
	return normalizeTask(rec)
}

func (s *SQLTaskCommentStore) lookupTaskGates(ctx context.Context, refs []string) (map[string]TaskRecord, error) {
	out := map[string]TaskRecord{}
	if len(refs) == 0 {
		return out, nil
	}
	csv := strings.Join(refs, ",")
	rows, err := s.db.QueryContext(ctx, `
SELECT COALESCE(t.legacy_id, t.id::text), t.id::text, `+taskGateSelect+`
FROM tasks t
LEFT JOIN users assignee ON assignee.id = t.assignee_user_id
LEFT JOIN users creator ON creator.id = t.creator_user_id
WHERE (t.legacy_id = ANY(string_to_array($1::text, ',')) OR `+sqlref.UUIDInCSV("t.id", "$1")+`)`, csv)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	wanted := map[string]bool{}
	for _, ref := range refs {
		wanted[ref] = true
	}
	for rows.Next() {
		var id, uuid, creator, assignee, meta string
		if err := rows.Scan(&id, &uuid, &creator, &assignee, &meta); err != nil {
			return nil, err
		}
		rec := scanTaskGate(id, creator, assignee, meta)
		if wanted[id] {
			out[id] = rec
		}
		if wanted[uuid] {
			out[uuid] = rec
		}
	}
	return out, rows.Err()
}

func (s *SQLTaskCommentStore) listBatch(ctx context.Context, q taskCommentBatchQuery) ([]taskCommentBatchRow, error) {
	conds := []string{}
	args := []any{}
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	cid := `COALESCE(tc.legacy_id, tc.id::text)`
	if len(q.taskRefs) > 0 {
		p := arg(strings.Join(q.taskRefs, ","))
		conds = append(conds, "(t.legacy_id = ANY(string_to_array("+p+"::text, ',')) OR "+sqlref.UUIDInCSV("t.id", p)+")")
	}
	order := "ORDER BY tc.created_at ASC, tc.id ASC"
	if q.cursor != nil {
		t, id := arg(q.cursor.T.UTC()), arg(q.cursor.ID)

		conds = append(conds, "(tc.updated_at > "+t+"::timestamptz OR (tc.updated_at = "+t+"::timestamptz AND "+cid+` COLLATE "C" > `+id+"::text))")
		conds = append(conds, "tc.updated_at < "+arg(q.windowEnd.UTC())+"::timestamptz")
		order = `ORDER BY tc.updated_at ASC, ` + cid + ` COLLATE "C" ASC`
	}
	limitSQL := ""
	if q.limit > 0 {
		limitSQL = "\nLIMIT " + arg(q.limit+1)
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, "\n  AND ")
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT
  `+cid+`,
  COALESCE(t.legacy_id, t.id::text),
  COALESCE(u.username, ''),
  tc.body,
  tc.source_post_id,
  COALESCE(tc.metadata, '{}'::jsonb)::text,
  tc.created_at::text,
  tc.updated_at::text,
  tc.updated_at,
  `+taskGateSelect+`
FROM task_comments tc
JOIN tasks t ON t.id = tc.task_id
LEFT JOIN users u ON u.id = tc.author_user_id
LEFT JOIN users assignee ON assignee.id = t.assignee_user_id
LEFT JOIN users creator ON creator.id = t.creator_user_id
`+where+`
`+order+limitSQL, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []taskCommentBatchRow{}
	for rows.Next() {
		var id, taskID, author, body, sourcePostID, metadataRaw, createdAt, updatedAt string
		var updated time.Time
		var creator, assignee, gateMeta string
		if err := rows.Scan(&id, &taskID, &author, &body, &sourcePostID, &metadataRaw, &createdAt, &updatedAt, &updated, &creator, &assignee, &gateMeta); err != nil {
			return nil, err
		}
		comment, err := scanSQLTaskComment(taskCommentRowValues{id, taskID, author, body, sourcePostID, metadataRaw, createdAt, updatedAt})
		if err != nil {
			return nil, err
		}
		out = append(out, taskCommentBatchRow{comment: comment, id: id, taskID: taskID, updated: updated,
			gate: scanTaskGate(taskID, creator, assignee, gateMeta), gateFound: true})
	}
	return out, rows.Err()
}

type taskCommentRowValues [8]string

func (v taskCommentRowValues) Scan(dest ...any) error {
	for i := range dest {
		*(dest[i].(*string)) = v[i]
	}
	return nil
}

func (s *Service) listTaskCommentsBatchFallback(ctx context.Context, q taskCommentBatchQuery) ([]taskCommentBatchRow, error) {
	all, err := s.readTaskCommentsSnapshot("")
	if err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	for _, ref := range q.taskRefs {
		wanted[ref] = true
	}
	gates := map[string]TaskRecord{}
	gateFound := map[string]bool{}
	out := []taskCommentBatchRow{}
	for _, comment := range all {
		taskID := stringFromAny(comment["task_id"])
		if len(wanted) > 0 && !wanted[taskID] {
			continue
		}
		updated, _ := parseWorkerTime(stringFromAny(comment["updated_at"]))
		row := taskCommentBatchRow{comment: comment, id: stringFromAny(comment["id"]), taskID: taskID, updated: updated}
		if q.cursor != nil && (!updated.Before(q.windowEnd) || !q.cursor.after(updated, row.id)) {
			continue
		}
		if _, seen := gateFound[taskID]; !seen && s.tasks != nil {
			rec, found, err := s.tasks.Get(ctx, taskID)
			if err != nil {
				return nil, err
			}
			gates[taskID], gateFound[taskID] = rec, found
		}
		row.gate, row.gateFound = gates[taskID], gateFound[taskID]
		out = append(out, row)
	}
	if q.cursor != nil {
		sort.SliceStable(out, func(i, j int) bool {
			if !out[i].updated.Equal(out[j].updated) {
				return out[i].updated.Before(out[j].updated)
			}
			return out[i].id < out[j].id
		})
		if q.limit > 0 && len(out) > q.limit+1 {
			out = out[:q.limit+1]
		}
	}
	return out, nil
}

type taskCommentGate struct {
	adminLike bool
	username  string
	company   map[string]struct{}
	viewerHQ  bool
	audience  taskAudienceFilter
	snapshot  map[string]map[string]any
}

func (g *taskCommentGate) check(taskID string, rec TaskRecord, recFound bool) string {
	if (g.company != nil || g.audience.active()) && recFound {
		if !g.audience.allowsRecord(rec) {
			return "task not found"
		}
		if g.company != nil && !taskRecordCompanyVisible(taskRecordPeople(rec), g.company, g.viewerHQ) {
			return "这是其他公司的任务"
		}
	}
	task, ok := g.snapshot[taskID]
	if !ok {
		return "task not found"
	}
	if !canAccessTaskCommentAs(g.adminLike, g.username, task) {
		return "task comments require task visibility"
	}
	return ""
}

func (s *Service) handleTaskCommentsBatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var ok bool
	r, ok = s.webSessionRequest(w, r)
	if !ok {
		return
	}
	identity, _ := s.sessionIdentity(r)
	query := r.URL.Query()
	refs := []string{}
	seen := map[string]bool{}
	for _, part := range strings.Split(query.Get("task_ids"), ",") {
		if part = strings.TrimSpace(part); part != "" && !seen[part] {
			seen[part] = true
			refs = append(refs, part)
		}
	}
	if len(refs) > taskCommentBatchMaxTasks {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "too many task_ids (max " + strconv.Itoa(taskCommentBatchMaxTasks) + "); use updated_since instead"})
		return
	}
	cursor, incremental, err := parseTaskSyncParams(query)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if len(refs) == 0 && !incremental {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "task_ids or updated_since required"})
		return
	}
	company, viewerHQ, err := s.taskCompanyScope(r.Context(), identity)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"})
		return
	}
	audience, err := s.taskAudienceFor(r.Context(), identity.Username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify task audience"})
		return
	}
	snapshot, err := s.legacyTaskSnapshot()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	gate := &taskCommentGate{adminLike: s.workerAdminLike(r), username: identity.Username, company: company, viewerHQ: viewerHQ, audience: audience,
		snapshot: make(map[string]map[string]any, len(snapshot))}
	for _, task := range snapshot {
		if id := stringFromAny(task["id"]); id != "" {
			if _, dup := gate.snapshot[id]; !dup {
				gate.snapshot[id] = task
			}
		}
	}
	sqlStore, _ := s.taskComments.(*SQLTaskCommentStore)

	skipped := []map[string]any{}
	allowed := []string{}
	if len(refs) > 0 {
		var gates map[string]TaskRecord
		if sqlStore != nil {
			if gates, err = sqlStore.lookupTaskGates(r.Context(), refs); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
		}
		for _, ref := range refs {
			var rec TaskRecord
			var found bool
			if sqlStore != nil {
				rec, found = gates[ref]
			} else if s.tasks != nil {
				if rec, found, err = s.tasks.Get(r.Context(), ref); err != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
					return
				}
			}
			taskID := ref
			if found && rec.ID != "" {
				taskID = rec.ID
			}
			if reason := gate.check(taskID, rec, found); reason != "" {
				skipped = append(skipped, map[string]any{"task_id": ref, "error": reason})
				continue
			}
			allowed = append(allowed, taskID)
		}
		if len(allowed) == 0 && !incremental {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "comments": []any{}, "count": 0, "skipped": skipped})
			return
		}
	}

	now := taskSyncNow()
	q := taskCommentBatchQuery{taskRefs: allowed}
	if incremental {
		limit := intFromQuery(r, "limit", taskCommentBatchDefaultLimit)
		if limit > taskCommentBatchMaxLimit {
			limit = taskCommentBatchMaxLimit
		}
		q.cursor, q.windowEnd, q.limit = &cursor, now.Add(-taskSyncSettle), limit
	}
	var rows []taskCommentBatchRow
	switch {
	case len(refs) > 0 && len(allowed) == 0:
		rows = nil
	case incremental && !cursor.T.Before(q.windowEnd):
		rows = nil
	case sqlStore != nil:
		rows, err = sqlStore.listBatch(r.Context(), q)
	default:
		rows, err = s.listTaskCommentsBatchFallback(r.Context(), q)
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	hasMore := q.limit > 0 && len(rows) > q.limit
	if hasMore {
		rows = rows[:q.limit]
	}
	comments := make([]map[string]any, 0, len(rows))
	verdicts := map[string]string{}
	for _, row := range rows {
		verdict, done := verdicts[row.taskID]
		if !done {
			verdict = gate.check(row.taskID, row.gate, row.gateFound)
			verdicts[row.taskID] = verdict
		}
		if verdict == "" {
			comments = append(comments, row.comment)
		}
	}
	resp := map[string]any{"ok": true, "comments": comments, "count": len(comments)}
	if len(refs) > 0 {
		resp["skipped"] = skipped
	}
	if incremental {
		next := taskSyncCursor{T: q.windowEnd}
		if !cursor.T.Before(q.windowEnd) {
			next = cursor
		}
		if hasMore {
			last := rows[len(rows)-1]
			next = taskSyncCursor{T: last.updated, ID: last.id}
		}
		resp["incremental"] = true
		resp["has_more"] = hasMore
		resp["next_cursor"] = encodeTaskSyncCursor(next)
		resp["server_time"] = now.Format(time.RFC3339Nano)
		resp["window_end"] = q.windowEnd.Format(time.RFC3339Nano)
	}
	writeJSON(w, http.StatusOK, resp)
}
