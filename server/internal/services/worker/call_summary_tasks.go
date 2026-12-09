package worker

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

const callSummarySelfTaskPermission = "worker.call_summary_task.create_self"

type callSummaryTaskItem struct {
	ID               string
	CallSessionID    string
	SummaryVersion   int
	Section          string
	Content          string
	Evidence         string
	MentionedOwner   string
	MentionedDate    string
	ActorParticipant bool
}

type callSummaryTaskStore interface {
	CreateTx(context.Context, *sql.Tx, TaskRecord) (TaskRecord, error)
	get(context.Context, sqlTaskQueryer, string) (TaskRecord, bool, error)
}

type sqlTaskTxCreator struct {
	store callSummaryTaskStore
	tx    *sql.Tx
}

func (c sqlTaskTxCreator) Create(ctx context.Context, task TaskRecord) (TaskRecord, error) {
	return c.store.CreateTx(ctx, c.tx, task)
}

func (s *Service) handleTaskFromCallSummary(w http.ResponseWriter, r *http.Request) {
	s.handleTaskFromCallSummaryDestination(w, r, "")
}

func (s *Service) handleMyTaskFromCallActionItem(w http.ResponseWriter, r *http.Request) {
	s.handleTaskFromCallSummaryDestination(w, r, "self")
}

func (s *Service) handleAssignedTaskFromCallActionItem(w http.ResponseWriter, r *http.Request) {
	s.handleTaskFromCallSummaryDestination(w, r, "assigned")
}

func (s *Service) handleTaskFromCallSummaryDestination(w http.ResponseWriter, r *http.Request, forcedDestination string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if !s.config.SummaryTasksEnabled {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	itemID, err := uuid.Parse(strings.TrimSpace(stringFrom(body, "summary_item_id")))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "summary_item_id must be a UUID"})
		return
	}
	idempotencyKey, err := callSummaryTaskIdempotencyKey(stringFrom(body, "idempotency_key"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	destination := callSummaryTaskDestination(body, forcedDestination)
	if destination != "assigned" && destination != "self" && destination != "pool" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "destination must be assigned, self, or pool"})
		return
	}
	if s.db == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "database unavailable"})
		return
	}
	taskStore, ok := s.tasks.(callSummaryTaskStore)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "SQL task store unavailable"})
		return
	}

	var authz taskCreateAuthorization
	if forcedDestination == "self" {
		allowed, _, permissionErr := platformauthz.HasPermission(r.Context(), s.db, identity.Username, identity.UID, identity.Roles, callSummarySelfTaskPermission)
		if permissionErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": permissionErr.Error()})
			return
		}
		if !allowed {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "没有从通话行动项创建本人任务的权限"})
			return
		}
		authz = taskCreateAuthorization{CanCreate: true, CanAssignSelf: true}
	} else {
		authz, err = s.taskCreateAuthorization(r.Context(), identity, r)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
	}
	if !authz.CanCreate {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "没有创建任务权限"})
		return
	}
	item, found, err := loadCallSummaryTaskItem(r.Context(), s.db, itemID.String(), identity.Username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "summary item not found"})
		return
	}
	if !callSummaryTaskActorAllowed(item.ActorParticipant, forcedDestination, identity) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "不是该通话参与者"})
		return
	}

	assignee, err := callSummaryTaskAssignee(destination, body, identity.Username)
	if err != nil {
		writeTaskCreateError(w, err)
		return
	}
	if assignee != "" {
		if allowed, err := s.taskCreateTargetsAllowed(r.Context(), authz, identity.Username, []string{assignee}); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		} else if !allowed {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "没有该派单范围权限"})
			return
		}
		active, err := activeTaskAssignee(r.Context(), s.db, assignee)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !active {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "负责人不可用"})
			return
		}
	}

	taskBody, err := callSummaryTaskBody(body, item, destination, assignee)
	if err != nil {
		writeTaskCreateError(w, err)
		return
	}
	if destination == "pool" {

		if meta, ok := taskBody["metadata"].(map[string]any); ok {
			meta["department"] = s.resolvePoolDepartment(body, identity.Username, s.workerAdminLikeIdentity(r.Context(), identity))
		}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	defer tx.Rollback()
	if err := lockCallSummaryTaskItem(r.Context(), tx, item.ID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "summary item is no longer active"})
		} else {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		}
		return
	}
	if existingTaskID, existingDestination, found, err := callSummaryTaskLinkByItem(r.Context(), tx, item.ID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	} else if found {
		existing, ok, err := taskStore.get(r.Context(), tx, existingTaskID)
		if err != nil || !ok {
			message := "linked task not found"
			if err != nil {
				message = err.Error()
			}
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": message})
			return
		}
		if err := tx.Commit(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "task": existing, "destination": existingDestination, "deduped": true})
		return
	}
	if linkedItemID, found, err := callSummaryTaskLinkByIdempotencyKey(r.Context(), tx, identity.Username, idempotencyKey); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	} else if found && linkedItemID != item.ID {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "idempotency_key already belongs to another summary item"})
		return
	}

	created, _, err := s.createAuthorizedTask(r.Context(), identity, r, taskBody, TaskCreateSource{
		Name: "call_summary_item", authorization: &authz, targetsAuthorized: true,
	}, sqlTaskTxCreator{store: taskStore, tx: tx})
	if err != nil {
		writeTaskCreateError(w, err)
		return
	}
	if err := insertCallSummaryTaskLink(r.Context(), tx, item.ID, created.ID, destination, identity.Username, idempotencyKey); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "summary item already has a task"})
		} else {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		}
		return
	}
	effectJobID, err := s.enqueueTaskAssignedEffectTx(r.Context(), tx, created)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if err := tx.Commit(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	recordCommittedTaskStoreWrite(s.tasks)
	effectState, effectErr := s.processTaskAssignedEffectJob(r.Context(), effectJobID)
	if effectErr != nil {
		log.Printf("worker task assigned effect deferred job=%s task=%s: %v", effectJobID, created.ID, effectErr)
	}
	s.recordTransition(r.Context(), created.ID, identity.Username, "create_from_call_summary", "", created.Status, "通话纪要条目转任务")
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok": true, "task": created, "destination": destination, "deduped": false,
		"notification_effect": effectState,
	})
}

func callSummaryTaskDestination(body map[string]any, forced string) string {
	if destination := strings.ToLower(strings.TrimSpace(forced)); destination != "" {
		return destination
	}
	return strings.ToLower(strings.TrimSpace(stringFrom(body, "destination")))
}

func callSummaryTaskIdempotencyKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if length := utf8.RuneCountInString(key); length < 1 || length > 200 {
		return "", errors.New("idempotency_key must contain 1 to 200 characters")
	}
	return key, nil
}

func loadCallSummaryTaskItem(ctx context.Context, db *sql.DB, itemID, actor string) (callSummaryTaskItem, bool, error) {
	var item callSummaryTaskItem
	err := db.QueryRowContext(ctx, `
SELECT csi.id::text,
       cs.id::text,
       csi.summary_version,
       csi.section,
       csi.content,
       csi.evidence_text,
       csi.mentioned_owner,
       COALESCE(csi.mentioned_date::text, ''),
       EXISTS (
         SELECT 1
         FROM users actor
         WHERE lower(actor.username) = lower($2)
           AND (
             actor.id = cs.caller_user_id
             OR EXISTS (
               SELECT 1 FROM call_participants cp
	               WHERE cp.call_session_id = cs.id
	                 AND cp.user_id = actor.id
	                 AND cp.joined_at IS NOT NULL
             )
           )
       )
FROM call_summary_items csi
JOIN call_sessions cs ON cs.id = csi.call_session_id
WHERE csi.id = $1::uuid
  AND csi.active = true
  AND csi.section IN ('todo', 'next_action')`, itemID, normalizeUsername(actor)).Scan(
		&item.ID, &item.CallSessionID, &item.SummaryVersion, &item.Section, &item.Content,
		&item.Evidence, &item.MentionedOwner, &item.MentionedDate, &item.ActorParticipant,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return callSummaryTaskItem{}, false, nil
	}
	return item, err == nil, err
}

func callSummaryTaskAdmin(identity requestauth.Identity) bool {
	return workerHasAnyRole(identity.Roles, "admin", "system_admin", "super_admin")
}

func callSummaryTaskActorAllowed(participant bool, forcedDestination string, identity requestauth.Identity) bool {
	if participant {
		return true
	}

	return strings.TrimSpace(forcedDestination) == "" && callSummaryTaskAdmin(identity)
}

func callSummaryTaskAssignee(destination string, body map[string]any, actor string) (string, error) {
	switch destination {
	case "assigned":
		assignee := normalizeUsername(firstString(anyFirstString(body["assignees"]), stringFrom(body, "assignee"), stringFrom(body, "assignee_username")))
		if assignee == "" {
			return "", &taskCreateRequestError{Status: http.StatusBadRequest, Message: "assigned destination requires assignee"}
		}
		return assignee, nil
	case "self":
		return normalizeUsername(actor), nil
	case "pool":
		return "", nil
	default:
		return "", &taskCreateRequestError{Status: http.StatusBadRequest, Message: "invalid destination"}
	}
}

func activeTaskAssignee(ctx context.Context, db *sql.DB, username string) (bool, error) {
	var active bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS (
  SELECT 1 FROM users WHERE lower(username) = lower($1) AND status = 'active'
)`, normalizeUsername(username)).Scan(&active)
	return active, err
}

func callSummaryTaskBody(body map[string]any, item callSummaryTaskItem, destination, assignee string) (map[string]any, error) {
	dueAt := strings.TrimSpace(stringFrom(body, "due_at"))
	if dueAt != "" {
		if _, err := time.Parse(time.RFC3339Nano, dueAt); err != nil {
			return nil, &taskCreateRequestError{Status: http.StatusBadRequest, Message: "due_at must be RFC3339"}
		}
	}
	metadata := map[string]any{
		"source_type":            "call_summary_item",
		"source_call_session_id": item.CallSessionID,
		"source_summary_item_id": item.ID,
		"source_summary_version": item.SummaryVersion,
		"source_section":         item.Section,
		"destination":            destination,
	}
	if item.MentionedOwner != "" {
		metadata["mentioned_owner"] = item.MentionedOwner
	}
	if item.MentionedDate != "" {
		metadata["mentioned_date"] = item.MentionedDate
	}
	if destination == "pool" {
		metadata["pool_status"] = "available"
	}
	taskBody := map[string]any{
		"title":           firstString(stringFrom(body, "title"), item.Content),
		"details":         firstString(stringFrom(body, "details"), stringFrom(body, "description"), item.Evidence),
		"priority":        firstString(stringFrom(body, "priority"), "normal"),
		"due_at":          dueAt,
		"plan_date":       stringFrom(body, "plan_date"),
		"estimate_hours":  body["estimate_hours"],
		"estimated_hours": body["estimated_hours"],
		"parent_id":       stringFrom(body, "parent_id"),
		"metadata":        metadata,
	}
	if assignee != "" {
		taskBody["assignees"] = []string{assignee}
	}
	return taskBody, nil
}

func lockCallSummaryTaskItem(ctx context.Context, tx *sql.Tx, itemID string) error {
	var locked string
	return tx.QueryRowContext(ctx, `
SELECT id::text FROM call_summary_items
WHERE id = $1::uuid AND active = true
  AND section IN ('todo', 'next_action')
FOR UPDATE`, itemID).Scan(&locked)
}

func callSummaryTaskLinkByItem(ctx context.Context, tx *sql.Tx, itemID string) (taskID, destination string, found bool, err error) {
	err = tx.QueryRowContext(ctx, `
SELECT task_legacy_id, destination
FROM call_summary_task_links
WHERE summary_item_id = $1::uuid`, itemID).Scan(&taskID, &destination)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	return taskID, destination, err == nil, err
}

func callSummaryTaskLinkByIdempotencyKey(ctx context.Context, tx *sql.Tx, actor, key string) (itemID string, found bool, err error) {
	err = tx.QueryRowContext(ctx, `
SELECT summary_item_id::text
FROM call_summary_task_links
WHERE idempotency_key = $1
  AND created_by_user_id = (
    SELECT id FROM users WHERE lower(username) = lower($2) LIMIT 1
  )`, key, normalizeUsername(actor)).Scan(&itemID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return itemID, err == nil, err
}

func insertCallSummaryTaskLink(ctx context.Context, tx *sql.Tx, itemID, taskID, destination, actor, idempotencyKey string) error {
	_, err := tx.ExecContext(ctx, `
INSERT INTO call_summary_task_links (
  summary_item_id, task_legacy_id, destination, created_by_user_id, idempotency_key
) VALUES (
  $1::uuid,
  $2,
  $3,
  (SELECT id FROM users WHERE lower(username) = lower($4) LIMIT 1),
  $5
)`, itemID, taskID, destination, normalizeUsername(actor), idempotencyKey)
	return err
}
