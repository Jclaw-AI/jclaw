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
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

type planSettleContinueCommand struct {
	SourceID        string
	Actor           string
	ExpectedOwner   string
	IdempotencyKey  string
	RequestDigest   string
	ExpectedVersion time.Time
	ContinueDate    string
	ContinueHours   float64
	ActualHours     float64
	PhaseNote       string
	MaxRollovers    int
	CapRatio        float64
}

type planSettleContinueResult struct {
	Settled  TaskRecord
	Next     TaskRecord
	Replayed bool
}

type planSettleDomainError struct {
	Message   string
	Remaining float64
	Limit     bool
}

func (e *planSettleDomainError) Error() string { return e.Message }

func planSettleRequestDigest(sourceID, expectedVersion, continueDate string, continueHours, actualHours float64, phaseNote string, allowRestDay bool) string {
	body, _ := json.Marshal(struct {
		SourceID        string  `json:"source_id"`
		ExpectedVersion string  `json:"expected_version"`
		ContinueDate    string  `json:"continue_date"`
		ContinueHours   float64 `json:"continue_hours"`
		ActualHours     float64 `json:"actual_hours"`
		PhaseNote       string  `json:"phase_note"`
		AllowRestDay    bool    `json:"allow_rest_day"`
	}{sourceID, expectedVersion, continueDate, continueHours, actualHours, phaseNote, allowRestDay})
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func planSettleReceipt(rec TaskRecord) map[string]any {
	return mapFromAny(rec.Metadata["settle_continue_receipt"])
}

func replayPlanSettleFromTasks(tasks map[string]TaskRecord, cmd planSettleContinueCommand) (planSettleContinueResult, bool, error) {
	for _, rec := range tasks {
		receipt := planSettleReceipt(rec)
		if normalizeUsername(stringFromAny(receipt["actor"])) != cmd.Actor || stringFromAny(receipt["idempotency_key"]) != cmd.IdempotencyKey {
			continue
		}
		if rec.ID != cmd.SourceID || stringFromAny(receipt["request_digest"]) != cmd.RequestDigest {
			return planSettleContinueResult{}, true, &planSettleDomainError{Message: "idempotency_key 已用于其他结算请求"}
		}
		nextID := strings.TrimSpace(stringFromAny(receipt["next_task_id"]))
		next, ok := tasks[nextID]
		if nextID == "" || !ok {
			return planSettleContinueResult{}, true, errors.New("settle-continue receipt is incomplete")
		}
		return planSettleContinueResult{Settled: normalizeTask(rec), Next: normalizeTask(next), Replayed: true}, true, nil
	}
	return planSettleContinueResult{}, false, nil
}

func preparePlanSettleContinue(current TaskRecord, blocks []TaskRecord, cmd planSettleContinueCommand, now time.Time) (TaskRecord, TaskRecord, error) {
	current = normalizeTask(current)
	if !isPlanItem(current) {
		return TaskRecord{}, TaskRecord{}, &planSettleDomainError{Message: "计划项不存在"}
	}
	if planItemOwner(current) != cmd.ExpectedOwner {
		return TaskRecord{}, TaskRecord{}, &planSettleDomainError{Message: "计划项负责人已变化，请重新查询后再确认"}
	}
	if !cmd.ExpectedVersion.IsZero() && !current.UpdatedAt.Equal(cmd.ExpectedVersion) {
		return TaskRecord{}, TaskRecord{}, &planSettleDomainError{Message: "计划项已被更新，请重新查询后再确认"}
	}
	curStatus := firstString(stringFromAny(current.Metadata["plan_status"]), "draft")
	if strings.EqualFold(current.Status, "done") {
		return TaskRecord{}, TaskRecord{}, &planSettleDomainError{Message: "该计划项已结算"}
	}
	if !strings.EqualFold(current.Status, "open") {
		return TaskRecord{}, TaskRecord{}, &planSettleDomainError{Message: "只有进行中的计划项才能结算续做"}
	}
	if !strings.EqualFold(curStatus, "approved") {
		return TaskRecord{}, TaskRecord{}, &planSettleDomainError{Message: "只有已通过(进行中)的计划项才能结算续做"}
	}
	seriesID := planSeriesID(current)
	if limitErr, remaining := settleContinueLimitError(blocks, current, seriesID, cmd.ActualHours, cmd.ContinueHours, cmd.MaxRollovers, cmd.CapRatio); limitErr != "" {
		return TaskRecord{}, TaskRecord{}, &planSettleDomainError{Message: limitErr, Remaining: remaining, Limit: true}
	}

	ts := now.UTC().Format(time.RFC3339Nano)
	nextID := newTaskID()
	settlePatch := map[string]any{
		"status": "done", "completed_at": ts, "completed_by": cmd.Actor,
		"settled_at": ts, "series_id": seriesID, "rolled_over": true,
		"note": "settled by @" + cmd.Actor,
		"settle_continue_receipt": map[string]any{
			"actor": cmd.Actor, "idempotency_key": cmd.IdempotencyKey,
			"request_digest": cmd.RequestDigest, "next_task_id": nextID,
			"source_version": cmd.ExpectedVersion.UTC().Format(time.RFC3339Nano), "committed_at": ts,
		},
	}
	if cmd.PhaseNote != "" {
		settlePatch["completion_note"] = cmd.PhaseNote
	}
	if cmd.ActualHours > 0 {
		settlePatch["actual_hours"] = cmd.ActualHours
	}
	settlePatch["transitions"] = appendTransitionList(current.Metadata["transitions"], ts, cmd.Actor, "settle", curStatus, "done", cmd.PhaseNote)
	settled := applyTaskPatch(current, settlePatch)
	settled.UpdatedAt = now.UTC()

	m := current.Metadata
	planKind := normalizePlanKind(stringFromAny(m["plan_kind"]))
	valueLevel := firstString(stringFromAny(m["value_level"]), "normal")
	cd, _ := time.ParseInLocation("2006-01-02", cmd.ContinueDate, workerLocation())
	next := normalizeTask(TaskRecord{
		ID: nextID, Title: current.Title, Description: current.Description,
		Status: "open", Priority: firstString(current.Priority, "normal"),
		Creator: cmd.ExpectedOwner, Assignee: cmd.ExpectedOwner, CreatedAt: now.UTC(), UpdatedAt: now.UTC(),
		Metadata: map[string]any{
			"source": firstString(stringFromAny(m["source"]), "self"), "assignees": []any{cmd.ExpectedOwner},
			"plan_kind": planKind, "value_level": valueLevel,
			"quadrant":       firstString(stringFromAny(m["quadrant"]), planQuadrant(planKind, valueLevel)),
			"estimate_hours": cmd.ContinueHours, "week_of": isoWeekOf(cd), "plan_date": cmd.ContinueDate,
			"plan_status": "approved", "deliverable_expected": stringFromAny(m["deliverable_expected"]),
			"deliverable_type": firstString(stringFromAny(m["deliverable_type"]), "note"),
			"recurrence":       stringFromAny(m["recurrence"]), "series_id": seriesID, "continues_from": current.ID,
			"transitions": appendTransitionList(nil, ts, cmd.Actor, "continue", "", "approved", "续做自 "+current.ID),
		},
	})
	planAutoStartMeta(next.Metadata, nil, cmd.ExpectedOwner, now)
	if m["workbench_goal"] != nil {
		next.Metadata["workbench_goal"] = m["workbench_goal"]
		next.Metadata["inserted_by"] = firstString(stringFromAny(m["inserted_by"]), current.Creator)
	}

	if m["workbench_task"] != nil {
		next.Metadata["workbench_task"] = m["workbench_task"]
	}
	return settled, next, nil
}

func (s *Service) settleContinueAtomic(ctx context.Context, cmd planSettleContinueCommand) (planSettleContinueResult, error) {
	if s.db != nil {
		return s.settleContinueAtomicSQL(ctx, cmd)
	}
	store := unwrapFileTaskStore(s.tasks)
	if store == nil {
		return planSettleContinueResult{}, errors.New("task store does not support atomic settle-continue")
	}
	result, err := store.settleContinueAtomic(ctx, cmd)
	if err == nil && !result.Replayed {
		recordCommittedTaskStoreWrite(s.tasks)
	}
	return result, err
}

func (s *Service) lookupSettleContinueReplay(ctx context.Context, cmd planSettleContinueCommand) (planSettleContinueResult, bool, error) {
	if s.db != nil {
		var sourceID, nextID, digest string
		err := s.db.QueryRowContext(ctx, `
SELECT source_task_id,COALESCE(next_task_id,''),request_digest
FROM plan_settle_continue_runs WHERE actor=$1 AND idempotency_key=$2`, cmd.Actor, cmd.IdempotencyKey).
			Scan(&sourceID, &nextID, &digest)
		if errors.Is(err, sql.ErrNoRows) {
			return planSettleContinueResult{}, false, nil
		}
		if err != nil {
			return planSettleContinueResult{}, false, err
		}
		if sourceID != cmd.SourceID || digest != cmd.RequestDigest {
			return planSettleContinueResult{}, true, &planSettleDomainError{Message: "idempotency_key 已用于其他结算请求"}
		}
		if nextID == "" {
			return planSettleContinueResult{}, true, errors.New("settle-continue receipt is incomplete")
		}
		settled, settledFound, err := s.tasks.Get(ctx, sourceID)
		if err != nil || !settledFound {
			return planSettleContinueResult{}, true, firstError(err, errors.New("settled task not found"))
		}
		next, nextFound, err := s.tasks.Get(ctx, nextID)
		if err != nil || !nextFound {
			return planSettleContinueResult{}, true, firstError(err, errors.New("continuation task not found"))
		}
		return planSettleContinueResult{Settled: settled, Next: next, Replayed: true}, true, nil
	}
	store := unwrapFileTaskStore(s.tasks)
	if store == nil {
		return planSettleContinueResult{}, false, errors.New("task store does not support settle-continue replay")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	tasks, err := store.loadLocked()
	if err != nil {
		return planSettleContinueResult{}, false, err
	}
	return replayPlanSettleFromTasks(tasks, cmd)
}

func unwrapFileTaskStore(store TaskStore) *FileTaskStore {
	if file, ok := store.(*FileTaskStore); ok {
		return file
	}
	if generation, ok := store.(*generationTaskStore); ok {
		if file, ok := generation.TaskStore.(*FileTaskStore); ok {
			return file
		}
	}
	return nil
}

func (s *FileTaskStore) settleContinueAtomic(_ context.Context, cmd planSettleContinueCommand) (planSettleContinueResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.loadLocked()
	if err != nil {
		return planSettleContinueResult{}, err
	}
	if replay, found, err := replayPlanSettleFromTasks(db, cmd); found {
		return replay, err
	}
	current, found := db[cmd.SourceID]
	if !found {
		return planSettleContinueResult{}, &planSettleDomainError{Message: "计划项不存在"}
	}
	seriesID := planSeriesID(current)
	blocks := make([]TaskRecord, 0)
	for _, rec := range db {
		if isPlanItem(rec) && planItemOwner(rec) == cmd.ExpectedOwner && planSeriesID(rec) == seriesID && !strings.EqualFold(rec.Status, "cancelled") {
			blocks = append(blocks, rec)
		}
	}
	settled, next, err := preparePlanSettleContinue(current, blocks, cmd, time.Now().UTC())
	if err != nil {
		return planSettleContinueResult{}, err
	}
	db[settled.ID] = settled
	db[next.ID] = next
	if err := s.saveLocked(db); err != nil {
		return planSettleContinueResult{}, err
	}
	return planSettleContinueResult{Settled: settled, Next: next}, nil
}

func (s *Service) settleContinueAtomicSQL(ctx context.Context, cmd planSettleContinueCommand) (planSettleContinueResult, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		result, err := s.settleContinueAtomicSQLOnce(ctx, cmd)
		if err == nil || !planSettleRetriableTransactionFailure(err) {
			return result, err
		}
		lastErr = err
	}
	return planSettleContinueResult{}, lastErr
}

func planSettleRetriableTransactionFailure(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == "40001" || pgErr.Code == "40P01")
}

func (s *Service) settleContinueAtomicSQLOnce(ctx context.Context, cmd planSettleContinueCommand) (result planSettleContinueResult, err error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return result, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	insert, err := tx.ExecContext(ctx, `
INSERT INTO plan_settle_continue_runs(actor,idempotency_key,source_task_id,request_digest,expected_version)
VALUES ($1,$2,$3,$4,$5)
ON CONFLICT(actor,idempotency_key) DO NOTHING`, cmd.Actor, cmd.IdempotencyKey, cmd.SourceID, cmd.RequestDigest, cmd.ExpectedVersion)
	if err != nil {
		return result, err
	}
	if changed, _ := insert.RowsAffected(); changed == 0 {
		var sourceID, nextID, digest string
		if err = tx.QueryRowContext(ctx, `SELECT source_task_id,COALESCE(next_task_id,''),request_digest FROM plan_settle_continue_runs WHERE actor=$1 AND idempotency_key=$2`, cmd.Actor, cmd.IdempotencyKey).Scan(&sourceID, &nextID, &digest); err != nil {
			return result, err
		}
		if sourceID != cmd.SourceID || digest != cmd.RequestDigest {
			return result, &planSettleDomainError{Message: "idempotency_key 已用于其他结算请求"}
		}
		if nextID == "" {
			return result, errors.New("settle-continue receipt is incomplete")
		}
		store := NewSQLTaskStore(s.db)
		var found bool
		if result.Settled, found, err = store.get(ctx, tx, sourceID); err != nil || !found {
			return result, firstError(err, errors.New("settled task not found"))
		}
		if result.Next, found, err = store.get(ctx, tx, nextID); err != nil || !found {
			return result, firstError(err, errors.New("continuation task not found"))
		}
		result.Replayed = true
		if err = tx.Commit(); err != nil {
			return result, err
		}
		return result, nil
	}

	store := NewSQLTaskStore(s.db)
	currentSnapshot, found, err := store.get(ctx, tx, cmd.SourceID)
	if err != nil {
		return result, err
	}
	if !found {
		return result, &planSettleDomainError{Message: "计划项不存在"}
	}

	blocks, err := store.listPlanSeriesForUpdate(ctx, tx, cmd.ExpectedOwner, planSeriesID(currentSnapshot))
	if err != nil {
		return result, err
	}
	current, found, err := store.getForUpdate(ctx, tx, cmd.SourceID)
	if err != nil {
		return result, err
	}
	if !found {
		return result, &planSettleDomainError{Message: "计划项不存在"}
	}
	settled, next, err := preparePlanSettleContinue(current, blocks, cmd, time.Now().UTC())
	if err != nil {
		return result, err
	}
	if err = store.updateRecordTx(ctx, tx, settled); err != nil {
		return result, err
	}
	if next, err = store.CreateTx(ctx, tx, next); err != nil {
		return result, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE plan_settle_continue_runs SET next_task_id=$3,committed_at=now() WHERE actor=$1 AND idempotency_key=$2`, cmd.Actor, cmd.IdempotencyKey, next.ID); err != nil {
		return result, err
	}
	if err = tx.Commit(); err != nil {
		return result, err
	}
	recordCommittedTaskStoreWrite(s.tasks)
	return planSettleContinueResult{Settled: settled, Next: next}, nil
}

func firstError(err error, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}

func (s *SQLTaskStore) getForUpdate(ctx context.Context, tx *sql.Tx, id string) (TaskRecord, bool, error) {
	row := tx.QueryRowContext(ctx, `
SELECT t.legacy_id,t.title,t.description,t.status,t.priority,COALESCE(assignee.username,''),COALESCE(creator.username,''),COALESCE(t.due_at::text,''),COALESCE(t.metadata,'{}'::jsonb)::text,t.created_at,t.updated_at,COALESCE(t.completed_at::text,'')
FROM tasks t LEFT JOIN users assignee ON assignee.id=t.assignee_user_id LEFT JOIN users creator ON creator.id=t.creator_user_id
WHERE `+taskRefWhereT+` LIMIT 1 FOR UPDATE OF t`, id)
	rec, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskRecord{}, false, nil
	}
	return rec, err == nil, err
}

func (s *SQLTaskStore) listPlanSeriesForUpdate(ctx context.Context, tx *sql.Tx, owner, seriesID string) ([]TaskRecord, error) {
	rows, err := tx.QueryContext(ctx, `
SELECT t.legacy_id,t.title,t.description,t.status,t.priority,COALESCE(assignee.username,''),COALESCE(creator.username,''),COALESCE(t.due_at::text,''),COALESCE(t.metadata,'{}'::jsonb)::text,t.created_at,t.updated_at,COALESCE(t.completed_at::text,'')
FROM tasks t
JOIN users assignee ON assignee.id=t.assignee_user_id
LEFT JOIN users creator ON creator.id=t.creator_user_id
WHERE assignee.username=$1 AND COALESCE(NULLIF(t.metadata->>'series_id',''),t.legacy_id)=$2 AND COALESCE(t.metadata->>'plan_kind','')<>'' AND t.status<>'cancelled'
ORDER BY t.legacy_id
FOR UPDATE OF t`, owner, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaskRecord
	for rows.Next() {
		rec, scanErr := scanTask(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *SQLTaskStore) updateRecordTx(ctx context.Context, tx *sql.Tx, rec TaskRecord) error {
	metadata, _ := json.Marshal(rec.Metadata)
	result, err := tx.ExecContext(ctx, `
UPDATE tasks SET title=$2,description=$3,status=$4,priority=$5,due_at=NULLIF($6,'')::timestamptz,completed_at=NULLIF($7,'')::timestamptz,metadata=$8::jsonb,updated_at=$9
WHERE `+taskRefWhere, rec.ID, rec.Title, rec.Description, rec.Status, rec.Priority, rec.DueAt, rec.CompletedAt, string(metadata), rec.UpdatedAt)
	if err != nil {
		return err
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return fmt.Errorf("settle source update affected %d rows", changed)
	}
	return nil
}
