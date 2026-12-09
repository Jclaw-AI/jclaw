package worker

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
)

type editVisibleTaskInput struct {
	ClearDueAt      bool     `json:"clear_due_at,omitempty" jsonschema:"明确清除截止时间；仅用户要求取消或清空截止时设为true，不能与due_at同时提供"`
	Title           *string  `json:"title,omitempty" jsonschema:"新的任务标题；省略则不改" jclaw:"minLength=1,maxLength=200"`
	Description     *string  `json:"description,omitempty" jsonschema:"新的任务说明；空字符串清除说明" jclaw:"maxLength=8000"`
	DueAt           *string  `json:"due_at,omitempty" jsonschema:"明确带时区的截止时间；省略则不改" jclaw:"format=date-time"`
	EstimatedHours  *float64 `json:"estimated_hours,omitempty" jsonschema:"预计工时；省略则不改" jclaw:"minimum=0,maximum=24"`
	ExpectedVersion string   `json:"expected_version" jsonschema:"任务详情返回的 version；必须先查询，不得猜测" jclaw:"format=date-time"`
	IdempotencyKey  string   `json:"idempotency_key" jsonschema:"同一次已确认操作保持不变的幂等键" jclaw:"minLength=1,maxLength=200"`
}

type addVisibleTaskCommentInput struct {
	Body           string `json:"body" jsonschema:"任务评论正文" jclaw:"minLength=1,maxLength=2000"`
	IdempotencyKey string `json:"idempotency_key" jsonschema:"同一次已确认评论保持不变的幂等键" jclaw:"minLength=1,maxLength=200"`
}

type deleteVisibleTaskInput struct {
	ExpectedVersion string `json:"expected_version" jsonschema:"任务详情返回的 version；必须先查询，不得猜测" jclaw:"format=date-time"`
	IdempotencyKey  string `json:"idempotency_key" jsonschema:"同一次已确认删除保持不变的幂等键" jclaw:"minLength=1,maxLength=200"`
}

type taskAgentCommand struct {
	TaskID, Action, Key, Hash string
	Edit                      editVisibleTaskInput
	Comment                   addVisibleTaskCommentInput
	Delete                    deleteVisibleTaskInput
}

type taskAgentError struct {
	Status  int
	Message string
}

func (e *taskAgentError) Error() string              { return e.Message }
func taskAgentFail(status int, message string) error { return &taskAgentError{status, message} }

func decodeTaskAgentCommand(w http.ResponseWriter, r *http.Request, id, action string) (taskAgentCommand, error) {
	cmd := taskAgentCommand{TaskID: id, Action: action}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
	dec.DisallowUnknownFields()
	var value any
	switch action {
	case "edit":
		value = &cmd.Edit
	case "comment":
		value = &cmd.Comment
	case "delete":
		value = &cmd.Delete
	default:
		return cmd, taskAgentFail(404, "operation not found")
	}
	if err := dec.Decode(value); err != nil {
		return cmd, taskAgentFail(400, "invalid task action parameters")
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return cmd, taskAgentFail(400, "invalid task action body")
	}
	if action == "edit" {
		cmd.Key = cmd.Edit.IdempotencyKey
		v := cmd.Edit
		if _, err := time.Parse(time.RFC3339Nano, v.ExpectedVersion); err != nil {
			return cmd, taskAgentFail(400, "query the current task version before editing")
		}
		if v.Title == nil && v.Description == nil && v.DueAt == nil && !v.ClearDueAt && v.EstimatedHours == nil {
			return cmd, taskAgentFail(400, "no task changes provided")
		}
		if v.Title != nil && (strings.TrimSpace(*v.Title) == "" || utf8.RuneCountInString(*v.Title) > 200) {
			return cmd, taskAgentFail(400, "invalid task title")
		}
		if v.Description != nil && utf8.RuneCountInString(*v.Description) > 8000 {
			return cmd, taskAgentFail(400, "task description too long")
		}
		if v.ClearDueAt && v.DueAt != nil {
			return cmd, taskAgentFail(400, "cannot both set and clear the deadline")
		}
		if v.DueAt != nil {
			if _, err := time.Parse(time.RFC3339Nano, *v.DueAt); err != nil {
				return cmd, taskAgentFail(400, "deadline requires an explicit time zone")
			}
		}
		if v.EstimatedHours != nil && (*v.EstimatedHours < 0 || *v.EstimatedHours > 24) {
			return cmd, taskAgentFail(400, "estimated hours must be between 0 and 24")
		}
	} else if action == "delete" {
		cmd.Key = cmd.Delete.IdempotencyKey
		if _, err := time.Parse(time.RFC3339Nano, cmd.Delete.ExpectedVersion); err != nil {
			return cmd, taskAgentFail(400, "query the current task version before deleting")
		}
	} else {
		cmd.Key = cmd.Comment.IdempotencyKey
		if strings.TrimSpace(cmd.Comment.Body) == "" || utf8.RuneCountInString(cmd.Comment.Body) > 2000 {
			return cmd, taskAgentFail(400, "comment must contain 1 to 2000 characters")
		}
	}
	key, err := normalizePlanInsertIdempotencyKey(cmd.Key)
	if err != nil {
		return cmd, taskAgentFail(400, err.Error())
	}
	cmd.Key = key
	raw, _ := json.Marshal(struct {
		TaskID, Action string
		Input          any
	}{id, action, value})
	sum := sha256.Sum256(raw)
	cmd.Hash = hex.EncodeToString(sum[:])
	return cmd, nil
}

func (s *Service) handleAgentTaskAction(w http.ResponseWriter, r *http.Request, id, action string) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "method not allowed"})
		return
	}
	r, ok := s.webSessionRequest(w, r)
	if !ok {
		return
	}
	cmd, err := decodeTaskAgentCommand(w, r, id, action)
	if err == nil {
		var response map[string]any
		response, err = s.executeTaskAgentCommand(r, cmd)
		if err == nil {
			writeJSON(w, 200, response)
			return
		}
	}
	var domain *taskAgentError
	if errors.As(err, &domain) {
		writeJSON(w, domain.Status, map[string]any{"error": domain.Message})
		return
	}
	writeJSON(w, 503, map[string]any{"error": "task operation unavailable; retry the same confirmed operation"})
}

func (s *Service) executeTaskAgentCommand(r *http.Request, cmd taskAgentCommand) (map[string]any, error) {
	identity, ok := s.sessionIdentity(r)
	if !ok {
		return nil, taskAgentFail(401, "not authenticated")
	}
	actor := normalizeUsername(identity.Username)
	store, ok := unwrapSQLTaskStore(s.tasks)
	if !ok || s.db == nil {
		return nil, taskAgentFail(503, "transactional task storage unavailable")
	}
	visibility, err := s.taskStatsVisibilityFor(r.Context(), identity)
	if err != nil {
		return nil, taskAgentFail(403, "task visibility unavailable")
	}
	summary, found, err := platformauthz.SummaryForPrincipal(r.Context(), s.db, identity.Username, identity.UID)
	if err != nil || !found {
		return nil, taskAgentFail(403, "task permissions unavailable")
	}

	taskOnlySelf, taskOnlyRestricted := s.taskOnlyUser(r)
	var directory map[string]orgscope.Employee
	if cmd.Action == "delete" {
		directory, _ = orgscope.Directory(r.Context(), s.db)
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(r.Context(), `SELECT pg_advisory_xact_lock(hashtextextended($1,0) # hashtextextended($2,1))`, actor, cmd.Key); err != nil {
		return nil, err
	}
	task, found, err := store.GetForUpdateTx(r.Context(), tx, cmd.TaskID)
	if err != nil {
		return nil, err
	}
	legacy := taskRecordAsLegacy(task)
	visible := found && visibility.visibleTask(legacy) && !hardDeletedTask(legacy)
	if taskOnlyRestricted {
		visible = visible && taskBelongsToUser(legacy, taskOnlySelf)
	}
	if !visible {
		return nil, taskAgentFail(404, "task not found")
	}
	if cmd.Action == "edit" || cmd.Action == "delete" {
		owner := normalizeUsername(task.Assignee)
		if cmd.Action == "delete" {
			owner = normalizeUsername(firstNonEmpty(firstString(anyStrings(legacy["assignees"])...), task.Assignee))
		}
		canManage := (visibility.scope == taskStatsScopeOrganization && workerHasAnyPermission(summary.Permissions, workerCapabilityCompanyWide)) ||
			(visibility.scope == taskStatsScopeDepartment && visibility.allows(owner) && workerHasAnyPermission(summary.Permissions, workerCapabilityAdminLike))
		if cmd.Action == "delete" && owner != "" && actor == directory[owner].ReportsTo {
			canManage = true
		}
		if actor != normalizeUsername(task.Creator) && actor != owner && !canManage {
			return nil, taskAgentFail(403, "task operation is not permitted")
		}
		if taskIsPlan(legacy) {
			return nil, taskAgentFail(409, "use the plan editor for plan items")
		}
	}
	deleted := stringFromAny(legacy["deleted_at"]) != ""
	if deleted && cmd.Action != "delete" {
		return nil, taskAgentFail(404, "task not found")
	}
	var storedHash, responseJSON string
	err = tx.QueryRowContext(r.Context(), `SELECT request_hash,response::text FROM worker_task_action_receipts WHERE actor_username=$1 AND idempotency_key=$2`, actor, cmd.Key).Scan(&storedHash, &responseJSON)
	if err == nil {
		if storedHash != cmd.Hash {
			return nil, taskAgentFail(409, "idempotency key belongs to another task action")
		}
		var response map[string]any
		if err = json.Unmarshal([]byte(responseJSON), &response); err != nil {
			return nil, err
		}
		response["deduped"] = true
		return response, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if deleted {
		return nil, taskAgentFail(404, "task not found")
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	response := map[string]any{"ok": true, "task_id": task.ID, "deduped": false}
	effectHash := sha256.Sum256([]byte(actor + "\x00" + cmd.Hash))
	actionID := hex.EncodeToString(effectHash[:])
	effectID := "task-agent:" + actionID
	if cmd.Action == "edit" {
		expected, _ := time.Parse(time.RFC3339Nano, cmd.Edit.ExpectedVersion)
		if !task.UpdatedAt.Equal(expected) {
			return nil, taskAgentFail(409, "task changed; query the current version and confirm again")
		}
		task.Metadata = cloneMap(task.Metadata)
		if cmd.Edit.Title != nil {
			task.Title = strings.TrimSpace(*cmd.Edit.Title)
		}
		if cmd.Edit.Description != nil {
			task.Description = strings.TrimSpace(*cmd.Edit.Description)
		}
		if cmd.Edit.ClearDueAt {
			task.DueAt = ""
		}
		if cmd.Edit.DueAt != nil {
			task.DueAt = *cmd.Edit.DueAt
		}
		if cmd.Edit.EstimatedHours != nil {
			task.Metadata["estimated_hours"] = *cmd.Edit.EstimatedHours
		}
		task.UpdatedAt = now
		if err = store.updateRecordTx(r.Context(), tx, task); err != nil {
			return nil, err
		}
		response["task"] = agentTaskListProjection(task)
		response["version"] = now.Format(time.RFC3339Nano)
	} else if cmd.Action == "delete" {
		expected, _ := time.Parse(time.RFC3339Nano, cmd.Delete.ExpectedVersion)
		if !task.UpdatedAt.Equal(expected) {
			return nil, taskAgentFail(409, "task changed; query the current version and confirm again")
		}
		task.Metadata = cloneMap(task.Metadata)
		timestamp := now.In(workerLocation()).Format(time.RFC3339Nano)
		task.Metadata["transitions"] = appendTransitionList(task.Metadata["transitions"], timestamp, actor, "delete", task.Status, "cancelled", "soft deleted via employee agent")
		task.Metadata["deleted_at"], task.Metadata["deleted_by"] = timestamp, actor
		task.Metadata["deleted_mode"], task.Metadata["hard_deleted"] = "soft", false
		task.Status, task.UpdatedAt = "cancelled", now
		if err = store.updateRecordTx(r.Context(), tx, task); err != nil {
			return nil, err
		}
		response["deleted_mode"], response["version"] = "soft", timestamp
	} else {
		commentID := "task-comment-" + actionID
		comment := map[string]any{"id": commentID, "task_id": task.ID, "body": strings.TrimSpace(cmd.Comment.Body), "author_username": actor, "author_display": actor, "source": "agent", "created_at": now.Format(time.RFC3339Nano), "updated_at": now.Format(time.RFC3339Nano), "mm_sync_status": "pending"}
		if err = appendSQLTaskCommentTx(r.Context(), tx, comment); err != nil {
			return nil, err
		}
		response["comment"] = comment
	}
	payload := map[string]any{"task": task, "actor": actor, "action": cmd.Action, "action_hash": actionID, "response": response, "due_changed": cmd.Edit.DueAt != nil || cmd.Edit.ClearDueAt}
	_, err = tx.ExecContext(r.Context(), `INSERT INTO task_effect_jobs (id,task_id,event_type,payload) VALUES ($1,$2,$3,$4::jsonb)`, effectID, task.ID, "TASK_AGENT_ACTION:"+actionID, mustJSON(payload))
	if err != nil {
		return nil, err
	}
	response["effects"] = "pending"
	_, err = tx.ExecContext(r.Context(), `INSERT INTO worker_task_action_receipts(actor_username,idempotency_key,action,task_id,request_hash,response) VALUES ($1,$2,$3,$4,$5,$6::jsonb)`, actor, cmd.Key, cmd.Action, task.ID, cmd.Hash, mustJSON(response))
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	recordCommittedTaskStoreWrite(s.tasks)

	return response, nil
}
