package worker

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

type planInsertConflictError struct {
	message string
}

func (e *planInsertConflictError) Error() string { return e.message }

func normalizePlanInsertIdempotencyKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if size := utf8.RuneCountInString(key); size < 1 || size > 200 {
		return "", errors.New("idempotency_key must contain 1 to 200 characters")
	}
	return key, nil
}

func validateGovernedPlanInsertInput(body map[string]any) error {
	if _, err := normalizePlanInsertIdempotencyKey(stringFrom(body, "idempotency_key")); err != nil {
		return err
	}
	if size := utf8.RuneCountInString(strings.TrimSpace(stringFrom(body, "title"))); size < 1 || size > 200 {
		return errors.New("title must contain 1 to 200 characters")
	}
	if size := utf8.RuneCountInString(strings.TrimSpace(stringFrom(body, "target_user"))); size < 1 || size > 80 {
		return errors.New("target_user must contain 1 to 80 characters")
	}
	if size := utf8.RuneCountInString(strings.TrimSpace(stringFrom(body, "reason"))); size < 3 || size > 500 {
		return errors.New("reason must contain 3 to 500 characters")
	}
	if hours := numFromAny(body["estimate_hours"]); hours < 0 || hours > 24 {
		return errors.New("estimate_hours must be between 0 and 24")
	}
	if value := strings.ToLower(strings.TrimSpace(stringFrom(body, "plan_kind"))); value != "" && value != "initiative" && value != "routine" {
		return errors.New("plan_kind must be initiative or routine")
	}
	if value := strings.ToLower(strings.TrimSpace(stringFrom(body, "value_level"))); value != "" && value != "high" && value != "normal" {
		return errors.New("value_level must be high or normal")
	}
	if value := strings.ToLower(strings.TrimSpace(stringFrom(body, "deliverable_type"))); value != "" && value != "note" && value != "file" && value != "link" && value != "data" {
		return errors.New("deliverable_type must be note, file, link or data")
	}
	if strings.TrimSpace(stringFrom(body, "recurrence")) != "" || strings.TrimSpace(stringFrom(body, "due_at")) != "" || len(normalizeAttachments(body["attachments"])) > 0 {
		return errors.New("recurrence, due_at and attachments are not supported by governed plan insertion")
	}
	return nil
}

func planInsertRequestHash(task TaskRecord) (string, error) {
	metadata := make(map[string]any, len(task.Metadata))
	for key, value := range task.Metadata {

		if key == "transitions" || key == "creator_authority" || key == "accepted_at" || key == "started_at" {
			continue
		}

		if key == "workbench_task" && value != nil {
			metadata[key] = map[string]string{"id": stringFromAny(mapFromAny(value)["id"])}
			continue
		}
		if key == "workbench_goal" && value != nil {
			body, _ := json.Marshal(value)
			var goal WorkbenchGoal
			if err := json.Unmarshal(body, &goal); err != nil {
				return "", err
			}
			metadata[key] = map[string]string{"project_id": goal.ProjectID, "cycle_id": goal.CycleID}
			continue
		}
		metadata[key] = value
	}
	payload := struct {
		Title       string         `json:"title"`
		Description string         `json:"description"`
		Assignee    string         `json:"assignee"`
		DueAt       string         `json:"due_at"`
		Metadata    map[string]any `json:"metadata"`
	}{
		Title: task.Title, Description: task.Description, Assignee: task.Assignee,
		DueAt: task.DueAt, Metadata: metadata,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

func (s *Service) priorPlanInsertGoal(ctx context.Context, actor, key string) (any, error) {
	if s.db == nil || key == "" {
		return nil, nil
	}
	var taskID string
	err := s.db.QueryRowContext(ctx, `SELECT task_legacy_id FROM agent_plan_insert_requests WHERE actor_username=$1 AND idempotency_key=$2`, normalizeUsername(actor), key).Scan(&taskID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, found, err := s.tasks.Get(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errors.New("recorded plan insertion task missing")
	}
	return rec.Metadata["workbench_goal"], nil
}

func (s *Service) createPlanInsertIdempotent(ctx context.Context, actor, key string, task TaskRecord) (TaskRecord, bool, string, error) {
	if s.db == nil {
		return TaskRecord{}, false, "", errors.New("database unavailable for durable plan insertion")
	}
	store, ok := s.tasks.(callSummaryTaskStore)
	if !ok {
		return TaskRecord{}, false, "", errors.New("SQL task store unavailable")
	}
	key, err := normalizePlanInsertIdempotencyKey(key)
	if err != nil {
		return TaskRecord{}, false, "", err
	}
	requestHash, err := planInsertRequestHash(task)
	if err != nil {
		return TaskRecord{}, false, "", err
	}
	actor = normalizeUsername(actor)
	task.ID = "task-plan-" + uuid.NewString()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TaskRecord{}, false, "", err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `
INSERT INTO agent_plan_insert_requests(actor_username,idempotency_key,request_hash,task_legacy_id)
VALUES ($1,$2,$3,$4)
ON CONFLICT (actor_username,idempotency_key) DO NOTHING`, actor, key, requestHash, task.ID)
	if err != nil {
		return TaskRecord{}, false, "", err
	}
	inserted, _ := result.RowsAffected()
	if inserted == 0 {
		var previousHash, taskID string
		if err := tx.QueryRowContext(ctx, `
SELECT request_hash,task_legacy_id
FROM agent_plan_insert_requests
WHERE actor_username=$1 AND idempotency_key=$2`, actor, key).Scan(&previousHash, &taskID); err != nil {
			return TaskRecord{}, false, "", err
		}
		if previousHash != requestHash {
			return TaskRecord{}, false, "", &planInsertConflictError{message: "idempotency_key already belongs to another plan insertion"}
		}
		existing, found, err := store.get(ctx, tx, taskID)
		if err != nil {
			return TaskRecord{}, false, "", err
		}
		if !found {
			return TaskRecord{}, false, "", fmt.Errorf("idempotent plan insertion task %s not found", taskID)
		}
		if err := tx.Commit(); err != nil {
			return TaskRecord{}, false, "", err
		}
		return existing, true, taskPlanInsertedEffectJobID(existing.ID), nil
	}

	created, err := store.CreateTx(ctx, tx, task)
	if err != nil {
		return TaskRecord{}, false, "", err
	}
	effectJobID, err := s.enqueueTaskPlanInsertedEffectTx(ctx, tx, created)
	if err != nil {
		return TaskRecord{}, false, "", err
	}
	if err := tx.Commit(); err != nil {
		return TaskRecord{}, false, "", err
	}
	recordCommittedTaskStoreWrite(s.tasks)
	return created, false, effectJobID, nil
}
