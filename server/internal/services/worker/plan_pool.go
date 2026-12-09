package worker

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"
)

func workerDeptOf(employees map[string]map[string]any, username string) string {
	if employees == nil {
		return ""
	}
	return strings.TrimSpace(stringFromAny(employees[normalizeUsername(username)]["department"]))
}

func sameDept(a, b string) bool {
	return a != "" && b != "" && strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

func (s *Service) resolvePoolDepartment(body map[string]any, creator string, isAdmin bool) string {
	if isAdmin {
		if d := strings.TrimSpace(stringFrom(body, "department")); d != "" {
			return d
		}
	}
	employees, err := s.loadWorkerEmployees()
	if err != nil {
		return ""
	}
	return workerDeptOf(employees, creator)
}

func (s *Service) poolItemDepartment(rec TaskRecord, fallbackUser string) string {
	if d := strings.TrimSpace(stringFromAny(rec.Metadata["department"])); d != "" {
		return d
	}
	employees, err := s.loadWorkerEmployees()
	if err != nil {
		return ""
	}
	return workerDeptOf(employees, fallbackUser)
}

func (s *Service) allDepartments() []string {
	employees, err := s.loadWorkerEmployees()
	if err != nil {
		return []string{}
	}
	seen := map[string]struct{}{}
	out := []string{}
	for username := range employees {
		d := workerDeptOf(employees, username)
		if d == "" {
			continue
		}
		if _, ok := seen[d]; ok {
			continue
		}
		seen[d] = struct{}{}
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

func (s *Service) handlePlanPool(w http.ResponseWriter, r *http.Request) {

	if _, restricted := s.taskOnlyUser(r); restricted {
		writeJSON(w, http.StatusOK, map[string]any{"error": taskOnlyPoolError})
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	viewer := normalizeUsername(identity.Username)

	items, err := s.planItemsNarrowed(r.Context(), "plan-pool", "", "", false, func(q *TaskQuery) { q.PoolCandidates = true })
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	scope := "dept"
	viewerDept := ""
	departments := []string{}
	if s.workerAdminLikeIdentity(r.Context(), identity) {
		scope = "all"
		departments = s.allDepartments()
	} else {
		employees, empErr := s.loadWorkerEmployees()
		if empErr != nil {
			employees = nil
		}
		viewerDept = workerDeptOf(employees, viewer)
		if viewerDept != "" {
			departments = []string{viewerDept}
		}
		filtered := make([]TaskRecord, 0, len(items))
		for _, it := range items {
			owner := planItemOwner(it)
			if owner == viewer {
				filtered = append(filtered, it)
				continue
			}

			dept := strings.TrimSpace(stringFromAny(it.Metadata["department"]))
			if dept == "" {
				dept = workerDeptOf(employees, owner)
			}
			if viewerDept != "" && sameDept(viewerDept, dept) {
				filtered = append(filtered, it)
			}
		}
		items = filtered
	}

	company, viewerHQ, err := s.taskCompanyScope(r.Context(), identity)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"})
		return
	}
	audience, err := s.taskAudienceFor(r.Context(), viewer)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify task audience"})
		return
	}
	if audience.active() {
		kept := items[:0:0]
		for _, it := range items {
			if audience.allowsRecord(it) {
				kept = append(kept, it)
			}
		}
		items = kept
	}
	if company != nil {
		kept := items[:0:0]
		for _, it := range items {
			if taskRecordCompanyVisible(taskRecordPeople(it), company, viewerHQ) {
				kept = append(kept, it)
			}
		}
		items = kept
		if scope == "all" {
			if names, err := s.companyDepartmentNames(r.Context(), identity); err == nil {
				departments = filterDepartmentNames(departments, names)
			}
		}
	}
	views := make([]map[string]any, 0, len(items))
	for _, it := range items {
		if !poolRelevantItem(it) {
			continue
		}
		views = append(views, planItemView(it))
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "scope": scope, "viewer_dept": viewerDept, "departments": departments, "items": views, "count": len(views)})
}

func poolPlanAdoptionMeta(rec TaskRecord, preferDate string, preferHours float64) map[string]any {
	m := rec.Metadata
	if m == nil {
		m = map[string]any{}
	}
	planKind := normalizePlanKind(firstString(strings.TrimSpace(stringFromAny(m["plan_kind"])), "initiative"))
	valueLevel := firstString(strings.ToLower(strings.TrimSpace(stringFromAny(m["value_level"]))), "normal")
	planDate := validPlanDate(preferDate)
	if planDate == "" {
		planDate = validPlanDate(stringFromAny(m["plan_date"]))
	}
	if planDate == "" {
		planDate = workerLocalToday(time.Now())
	}
	weekOf := ""
	if t, err := time.ParseInLocation("2006-01-02", planDate, workerLocation()); err == nil {
		weekOf = isoWeekOf(t)
	}
	hours := preferHours
	if hours <= 0 {
		hours = planEstimateHours(m)
	}
	if hours <= 0 {
		hours = 1
	}
	return map[string]any{
		"plan_kind":      planKind,
		"plan_status":    "approved",
		"plan_date":      planDate,
		"week_of":        weekOf,
		"estimate_hours": hours,
		"value_level":    valueLevel,
		"quadrant":       firstString(strings.TrimSpace(stringFromAny(m["quadrant"])), planQuadrant(planKind, valueLevel)),
		"pool_origin":    firstString(strings.TrimSpace(stringFromAny(m["pool_origin"])), rec.ID),
	}
}

func (s *Service) adoptPoolTaskIntoPlan(r *http.Request, rec TaskRecord, actor, target string, body map[string]any, action string) (TaskRecord, string, string) {
	poolStatus := strings.ToLower(strings.TrimSpace(stringFromAny(rec.Metadata["pool_status"])))
	if poolStatus != "available" && poolStatus != "claimed" {
		return TaskRecord{}, "", "条目不存在或不是计划项"
	}
	if !workerTaskStatusActive(rec.Status) {
		return TaskRecord{}, "", "条目已结束或已取消,不能操作"
	}
	if owner := planItemOwner(rec); owner != "" && owner != target {
		return TaskRecord{}, "", "任务已被 @" + owner + " 领取,不能再操作"
	}
	meta := poolPlanAdoptionMeta(rec, stringFrom(body, "plan_date"), floatFromBody(body, "estimate_hours"))
	meta["pool_status"] = "claimed"
	planAutoStartMeta(meta, rec.Metadata, target, time.Now())
	meta["department"] = s.poolItemDepartment(rec, target)
	if action == "dispatch_from_pool" {
		meta["source"] = "assigned"
		meta["inserted_by"] = actor
	} else {
		meta["source"] = firstString(strings.TrimSpace(stringFromAny(rec.Metadata["source"])), "self")
	}
	updated, ok, err := s.tasks.Update(r.Context(), rec.ID, map[string]any{
		"assignees": []string{target},
		"metadata":  meta,
	})
	if err != nil {
		return TaskRecord{}, "", err.Error()
	}
	if !ok {
		return TaskRecord{}, "", "条目不存在或不是计划项"
	}
	_ = s.syncPlanRecurringTemplate(r.Context(), updated)
	note := "池任务被 @" + actor + " 领取纳入计划"
	if action == "dispatch_from_pool" {
		note = "池任务被 @" + actor + " 分派给 @" + target
	}
	s.recordTransition(r.Context(), rec.ID, actor, action, rec.Status, "approved", note)

	s.recomputePlanTimeline(r.Context(), target, time.Now().UTC(), nil)
	return updated, "", ""
}

func (s *Service) poolTakeItemLegacy(r *http.Request, actor, target string, body map[string]any, action string, trustedRoles ...string) (TaskRecord, string, string) {
	id := strings.TrimSpace(stringFrom(body, "id"))
	if id == "" {
		return TaskRecord{}, "", "id 必填"
	}
	rec, found, err := s.tasks.Get(r.Context(), id)
	if err != nil {
		return TaskRecord{}, "", err.Error()
	}
	if !found {
		return TaskRecord{}, "", "条目不存在或不是计划项"
	}
	if !isPlanItem(rec) {
		return s.adoptPoolTaskIntoPlan(r, rec, actor, target, body, action)
	}
	if !workerTaskStatusActive(rec.Status) {
		return TaskRecord{}, "", "条目已结束或已取消,不能操作"
	}
	oldStatus := strings.TrimSpace(stringFromAny(rec.Metadata["plan_status"]))
	if oldStatus == "approved" {
		return TaskRecord{}, "", "已被纳入计划,不能领取"
	}

	hours := floatFromBody(body, "estimate_hours")
	if hours <= 0 {
		hours = planEstimateHours(rec.Metadata)
	}
	if hours <= 0 {
		hours = 1
	}
	planDate := validPlanDate(stringFrom(body, "plan_date"))
	if planDate == "" {
		planDate = workerLocalToday(time.Now())
	}
	weekOf := ""
	if t, perr := time.ParseInLocation("2006-01-02", planDate, workerLocation()); perr == nil {
		weekOf = isoWeekOf(t)
	}
	valueLevel := firstString(strings.ToLower(strings.TrimSpace(stringFromAny(rec.Metadata["value_level"]))), "normal")
	planKind := normalizePlanKind(stringFromAny(rec.Metadata["plan_kind"]))
	source := "self"
	if action == "dispatch_from_pool" {
		source = "assigned"
	}
	meta := map[string]any{
		"source":               source,
		"assignees":            []any{target},
		"plan_kind":            planKind,
		"value_level":          valueLevel,
		"quadrant":             firstString(strings.TrimSpace(stringFromAny(rec.Metadata["quadrant"])), planQuadrant(planKind, valueLevel)),
		"estimate_hours":       hours,
		"week_of":              weekOf,
		"plan_date":            planDate,
		"plan_status":          "approved",
		"deliverable_expected": strings.TrimSpace(stringFromAny(rec.Metadata["deliverable_expected"])),
		"deliverable_type":     firstString(strings.TrimSpace(stringFromAny(rec.Metadata["deliverable_type"])), "note"),
		"recurrence":           strings.TrimSpace(stringFromAny(rec.Metadata["recurrence"])),
		"attachments":          normalizeAttachments(rec.Metadata["attachments"]),
		"pool_origin":          rec.ID,
		"department":           s.poolItemDepartment(rec, target),
	}
	if action == "dispatch_from_pool" {
		meta["inserted_by"] = actor
	}
	planAutoStartMeta(meta, nil, target, time.Now())
	created, err := s.createTaskWithVoiceReminders(r.Context(), TaskRecord{
		Title:       rec.Title,
		Description: rec.Description,
		Status:      "open",
		Priority:    firstString(rec.Priority, "normal"),
		Creator:     actor,
		Assignee:    target,
		Metadata:    meta,
	}, trustedRoles...)
	if err != nil {
		return TaskRecord{}, "", err.Error()
	}
	_ = s.syncPlanRecurringTemplate(r.Context(), created)
	s.recordTransition(r.Context(), created.ID, actor, action, "", "approved", "来自任务池 "+rec.ID)

	if updated, _, uerr := s.tasks.Update(r.Context(), rec.ID, map[string]any{"status": "cancelled"}); uerr == nil {
		_ = s.syncPlanRecurringTemplate(r.Context(), updated)
	}
	note := "被 @" + actor + " 领取"
	if action == "dispatch_from_pool" {
		note = "被 @" + actor + " 分派给 @" + target
	}
	s.recordTransition(r.Context(), rec.ID, actor, "pool_claimed", oldStatus, "cancelled", note)

	s.recomputePlanTimeline(r.Context(), target, time.Now().UTC(), nil)
	return created, rec.ID, ""
}

type planPoolTxStore interface {
	CreateTx(context.Context, *sql.Tx, TaskRecord) (TaskRecord, error)
	get(context.Context, sqlTaskQueryer, string) (TaskRecord, bool, error)
	GetForUpdateTx(context.Context, *sql.Tx, string) (TaskRecord, bool, error)
	UpdateTx(context.Context, *sql.Tx, string, map[string]any) (TaskRecord, bool, error)
}

type planPoolActionRequest struct {
	Action        string  `json:"action"`
	SourceID      string  `json:"source_id"`
	Target        string  `json:"target"`
	PlanDate      string  `json:"plan_date"`
	EstimateHours float64 `json:"estimate_hours"`
	AuditReason   string  `json:"audit_reason"`
}

type planPoolActionReceipt struct {
	Item      TaskRecord `json:"item"`
	RemovedID string     `json:"removed_id"`
}

type planPoolTakeResult struct {
	Item        TaskRecord
	RemovedID   string
	Deduped     bool
	EffectJobID string
}

type planPoolTakeError struct {
	Status  int
	Message string
}

func (e *planPoolTakeError) Error() string { return e.Message }

func newPlanPoolTakeError(status int, message string) error {
	return &planPoolTakeError{Status: status, Message: message}
}

func planPoolRequestHash(request planPoolActionRequest) string {
	body, _ := json.Marshal(request)
	digest := sha256.Sum256(body)
	return hex.EncodeToString(digest[:])
}

func (s *Service) planPoolSourceAllowed(actor string, adminLike bool, rec TaskRecord) (bool, error) {
	if adminLike || planItemOwner(rec) == actor {
		return true, nil
	}
	employees, err := s.loadWorkerEmployees()
	if err != nil {
		return false, err
	}
	actorDept := workerDeptOf(employees, actor)
	itemDept := strings.TrimSpace(stringFromAny(rec.Metadata["department"]))
	if itemDept == "" {
		itemDept = workerDeptOf(employees, planItemOwner(rec))
	}

	return sameDept(actorDept, itemDept), nil
}

func appendPlanPoolTransition(rec TaskRecord, actor, action, from, to, note string) []any {
	return appendTransitionList(rec.Metadata["transitions"], time.Now().UTC().Format(time.RFC3339Nano), actor, action, from, to, note)
}

func (s *Service) poolTakeItemTransactional(
	r *http.Request,
	actor, target string,
	body map[string]any,
	action string,
	adminLike bool,
) (planPoolTakeResult, error) {
	if s.db == nil {
		return planPoolTakeResult{}, newPlanPoolTakeError(http.StatusServiceUnavailable, "database unavailable")
	}
	store, ok := s.tasks.(planPoolTxStore)
	if !ok {
		return planPoolTakeResult{}, newPlanPoolTakeError(http.StatusServiceUnavailable, "SQL task store unavailable")
	}
	id := strings.TrimSpace(stringFrom(body, "id"))
	if id == "" {
		return planPoolTakeResult{}, newPlanPoolTakeError(http.StatusBadRequest, "id 必填")
	}
	idempotencyKey := strings.TrimSpace(stringFrom(body, "idempotency_key"))
	if idempotencyKey != "" {
		var err error
		idempotencyKey, err = callSummaryTaskIdempotencyKey(idempotencyKey)
		if err != nil {
			return planPoolTakeResult{}, newPlanPoolTakeError(http.StatusBadRequest, err.Error())
		}
	}
	request := planPoolActionRequest{
		Action: action, SourceID: id, Target: target,
		PlanDate:      validPlanDate(stringFrom(body, "plan_date")),
		EstimateHours: floatFromBody(body, "estimate_hours"),
		AuditReason:   strings.TrimSpace(stringFrom(body, "audit_reason")),
	}
	requestHash := planPoolRequestHash(request)

	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return planPoolTakeResult{}, err
	}
	defer tx.Rollback()

	if idempotencyKey != "" {

		if _, err := tx.ExecContext(r.Context(), `
SELECT pg_advisory_xact_lock(hashtextextended($1,0) # hashtextextended($2,1))`, actor, idempotencyKey); err != nil {
			return planPoolTakeResult{}, err
		}
		var storedHash, responseJSON string
		err := tx.QueryRowContext(r.Context(), `
SELECT request_hash,response::text
FROM plan_pool_action_runs
WHERE actor_username=$1 AND idempotency_key=$2`, actor, idempotencyKey).Scan(&storedHash, &responseJSON)
		if err == nil {
			if storedHash != requestHash {
				return planPoolTakeResult{}, newPlanPoolTakeError(http.StatusConflict, "idempotency_key 已用于不同的任务池操作")
			}
			var receipt planPoolActionReceipt
			if err := json.Unmarshal([]byte(responseJSON), &receipt); err != nil {
				return planPoolTakeResult{}, err
			}
			if err := tx.Commit(); err != nil {
				return planPoolTakeResult{}, err
			}
			return planPoolTakeResult{Item: receipt.Item, RemovedID: receipt.RemovedID, Deduped: true}, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return planPoolTakeResult{}, err
		}
	}

	rec, found, err := store.GetForUpdateTx(r.Context(), tx, id)
	if err != nil {
		return planPoolTakeResult{}, err
	}
	if !found {
		return planPoolTakeResult{}, newPlanPoolTakeError(http.StatusNotFound, "条目不存在或不是计划项")
	}
	allowed, err := s.planPoolSourceAllowed(actor, adminLike, rec)
	if err != nil {
		return planPoolTakeResult{}, err
	}
	if !allowed {
		return planPoolTakeResult{}, newPlanPoolTakeError(http.StatusForbidden, "该条目不在你的可操作范围")
	}
	if !workerTaskStatusActive(rec.Status) {
		return planPoolTakeResult{}, newPlanPoolTakeError(http.StatusConflict, "条目已结束或已取消,不能操作")
	}

	var result planPoolTakeResult
	if !isPlanItem(rec) {
		poolStatus := strings.ToLower(strings.TrimSpace(stringFromAny(rec.Metadata["pool_status"])))
		if poolStatus != "available" && poolStatus != "claimed" {
			return planPoolTakeResult{}, newPlanPoolTakeError(http.StatusConflict, "条目不存在或不是可领取任务池任务")
		}
		if owner := planItemOwner(rec); owner != "" && owner != target {
			return planPoolTakeResult{}, newPlanPoolTakeError(http.StatusConflict, "任务已被 @"+owner+" 领取,不能再操作")
		}
		meta := poolPlanAdoptionMeta(rec, request.PlanDate, request.EstimateHours)
		meta["pool_status"] = "claimed"
		planAutoStartMeta(meta, rec.Metadata, target, time.Now())
		meta["department"] = s.poolItemDepartment(rec, target)
		note := "池任务被 @" + actor + " 领取纳入计划"
		if action == "dispatch_from_pool" {
			meta["source"] = "assigned"
			meta["inserted_by"] = actor
			note = "池任务被 @" + actor + " 分派给 @" + target
		} else {
			meta["source"] = firstString(strings.TrimSpace(stringFromAny(rec.Metadata["source"])), "self")
		}
		if request.AuditReason != "" {
			note += ": " + request.AuditReason
		}
		meta["transitions"] = appendPlanPoolTransition(rec, actor, action, poolStatus, "approved", note)
		updated, changed, err := store.UpdateTx(r.Context(), tx, rec.ID, map[string]any{
			"assignees": []string{target}, "metadata": meta,
		})
		if err != nil {
			return planPoolTakeResult{}, err
		}
		if !changed {
			return planPoolTakeResult{}, newPlanPoolTakeError(http.StatusConflict, "任务池条目已发生变化")
		}
		result.Item = updated
	} else {
		if !poolRelevantItem(rec) {
			return planPoolTakeResult{}, newPlanPoolTakeError(http.StatusConflict, "条目不属于任务池")
		}
		oldStatus := strings.ToLower(strings.TrimSpace(stringFromAny(rec.Metadata["plan_status"])))
		if oldStatus == "approved" {
			return planPoolTakeResult{}, newPlanPoolTakeError(http.StatusConflict, "已被纳入计划,不能领取")
		}
		hours := request.EstimateHours
		if hours <= 0 {
			hours = planEstimateHours(rec.Metadata)
		}
		if hours <= 0 {
			hours = 1
		}
		planDate := request.PlanDate
		if planDate == "" {
			planDate = workerLocalToday(time.Now())
		}
		weekOf := ""
		if parsed, parseErr := time.ParseInLocation("2006-01-02", planDate, workerLocation()); parseErr == nil {
			weekOf = isoWeekOf(parsed)
		}
		valueLevel := firstString(strings.ToLower(strings.TrimSpace(stringFromAny(rec.Metadata["value_level"]))), "normal")
		planKind := normalizePlanKind(stringFromAny(rec.Metadata["plan_kind"]))
		source := "self"
		if action == "dispatch_from_pool" {
			source = "assigned"
		}
		createdNote := "来自任务池 " + rec.ID
		if request.AuditReason != "" {
			createdNote += ": " + request.AuditReason
		}
		meta := map[string]any{
			"source": source, "assignees": []any{target}, "plan_kind": planKind,
			"value_level":    valueLevel,
			"quadrant":       firstString(strings.TrimSpace(stringFromAny(rec.Metadata["quadrant"])), planQuadrant(planKind, valueLevel)),
			"estimate_hours": hours, "week_of": weekOf, "plan_date": planDate,
			"plan_status": "approved", "deliverable_expected": strings.TrimSpace(stringFromAny(rec.Metadata["deliverable_expected"])),
			"deliverable_type": firstString(strings.TrimSpace(stringFromAny(rec.Metadata["deliverable_type"])), "note"),
			"recurrence":       strings.TrimSpace(stringFromAny(rec.Metadata["recurrence"])),
			"attachments":      normalizeAttachments(rec.Metadata["attachments"]),
			"pool_origin":      rec.ID, "department": s.poolItemDepartment(rec, target),
			"transitions": appendTransitionList(nil, time.Now().UTC().Format(time.RFC3339Nano), actor, action, "", "approved", createdNote),
		}
		if action == "dispatch_from_pool" {
			meta["inserted_by"] = actor
		}
		planAutoStartMeta(meta, nil, target, time.Now())
		created, err := store.CreateTx(r.Context(), tx, TaskRecord{
			Title: rec.Title, Description: rec.Description, Status: "open",
			Priority: firstString(rec.Priority, "normal"), Creator: actor, Assignee: target, Metadata: meta,
		})
		if err != nil {
			return planPoolTakeResult{}, err
		}
		sourceNote := "被 @" + actor + " 领取"
		if action == "dispatch_from_pool" {
			sourceNote = "被 @" + actor + " 分派给 @" + target
		}
		if request.AuditReason != "" {
			sourceNote += ": " + request.AuditReason
		}
		sourceTransitions := appendPlanPoolTransition(rec, actor, "pool_claimed", oldStatus, "cancelled", sourceNote)
		_, changed, err := store.UpdateTx(r.Context(), tx, rec.ID, map[string]any{
			"status": "cancelled", "metadata": map[string]any{"transitions": sourceTransitions},
		})
		if err != nil {
			return planPoolTakeResult{}, err
		}
		if !changed {
			return planPoolTakeResult{}, newPlanPoolTakeError(http.StatusConflict, "任务池条目已发生变化")
		}
		result.Item = created
		result.RemovedID = rec.ID
	}

	if action == "dispatch_from_pool" {
		effectTask := result.Item
		effectTask.Creator = actor
		result.EffectJobID, err = s.enqueueTaskPlanInsertedEffectTx(r.Context(), tx, effectTask)
		if err != nil {
			return planPoolTakeResult{}, err
		}
	}
	if idempotencyKey != "" {
		receiptJSON, err := json.Marshal(planPoolActionReceipt{Item: result.Item, RemovedID: result.RemovedID})
		if err != nil {
			return planPoolTakeResult{}, err
		}
		if _, err := tx.ExecContext(r.Context(), `
INSERT INTO plan_pool_action_runs(
  actor_username,idempotency_key,action,request_hash,source_task_id,target_username,
  result_task_id,removed_source_id,response
) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb)`,
			actor, idempotencyKey, action, requestHash, rec.ID, target,
			result.Item.ID, result.RemovedID, string(receiptJSON)); err != nil {
			return planPoolTakeResult{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return planPoolTakeResult{}, err
	}
	recordCommittedTaskStoreWrite(s.tasks)
	_ = s.syncPlanRecurringTemplate(r.Context(), result.Item)
	s.recomputePlanTimeline(r.Context(), target, time.Now().UTC(), nil)
	return result, nil
}

func (s *Service) handlePlanPoolClaim(w http.ResponseWriter, r *http.Request) {

	if _, restricted := s.taskOnlyUser(r); restricted {
		writeJSON(w, http.StatusOK, map[string]any{"error": taskOnlyPoolError})
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	actor := normalizeUsername(identity.Username)
	body := readOptionalJSONMap(r)

	if id := strings.TrimSpace(stringFrom(body, "id")); id != "" {
		if rec, found, err := s.tasks.Get(r.Context(), id); err == nil && found {
			company, viewerHQ, scopeErr := s.taskCompanyScope(r.Context(), identity)
			if scopeErr != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"})
				return
			}
			if !taskRecordCompanyVisible(taskRecordPeople(rec), company, viewerHQ) {
				writeWorkerCrossCompany(w, "不能领取其他公司的条目")
				return
			}
		}
	}

	if rec, found, err := s.tasks.Get(r.Context(), strings.TrimSpace(stringFrom(body, "id"))); err == nil && found {
		if reason := s.poolClaimOutOfScope(r, identity, rec); reason != "" {
			writeJSON(w, http.StatusOK, map[string]any{"error": reason})
			return
		}
	}
	if s.db == nil {
		created, removedID, errMsg := s.poolTakeItemLegacy(r, actor, actor, body, "claim_from_pool", identity.Roles)
		if errMsg != "" {
			writeJSON(w, http.StatusOK, map[string]any{"error": errMsg})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item": planItemView(created), "removed_id": removedID, "deduped": false})
		return
	}
	result, err := s.poolTakeItemTransactional(r, actor, actor, body, "claim_from_pool",
		s.workerAdminLikeIdentity(r.Context(), identity))
	if err != nil {
		writePlanPoolTakeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "item": planItemView(result.Item), "removed_id": result.RemovedID, "deduped": result.Deduped,
	})
}

func (s *Service) handlePlanPoolDispatch(w http.ResponseWriter, r *http.Request) {

	if _, restricted := s.taskOnlyUser(r); restricted {
		writeJSON(w, http.StatusOK, map[string]any{"error": taskOnlyPoolError})
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	if !s.workerAdminLikeIdentity(r.Context(), identity) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "权限不足:仅部长/社长/管理员可分派"})
		return
	}
	actor := normalizeUsername(identity.Username)
	body := readOptionalJSONMap(r)
	target := normalizeUsername(stringFrom(body, "target_user"))
	if target == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "target_user 必填"})
		return
	}
	if s.db == nil {
		created, removedID, errMsg := s.poolTakeItemLegacy(r, actor, target, body, "dispatch_from_pool", identity.Roles)
		if errMsg != "" {
			writeJSON(w, http.StatusOK, map[string]any{"error": errMsg})
			return
		}
		s.recordFeed(r.Context(), FeedNotification{
			Recipients: []string{target}, Kind: feedPlanInserted, Title: feedTitleKey(feedPlanInserted),
			RefType: "task", RefID: created.ID, Actor: actor,
			Payload: map[string]any{"task_id": created.ID, "task_title": created.Title, "actor": actor, "url": taskFeedURL(created.ID)},
		})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item": planItemView(created), "removed_id": removedID, "deduped": false})
		return
	}
	authz, err := s.taskCreateAuthorization(r.Context(), identity, r)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !authz.CanCreate {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "没有创建任务权限"})
		return
	}
	allowed, err := s.taskCreateTargetsAllowed(r.Context(), authz, actor, []string{target})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "没有该分派目标范围权限"})
		return
	}
	active, err := activeTaskAssignee(r.Context(), s.db, target)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !active {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "目标员工不可用"})
		return
	}
	result, err := s.poolTakeItemTransactional(r, actor, target, body, "dispatch_from_pool", true)
	if err != nil {
		writePlanPoolTakeError(w, err)
		return
	}
	if result.EffectJobID != "" && !result.Deduped {
		_, _ = s.processTaskAssignedEffectJob(r.Context(), result.EffectJobID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "item": planItemView(result.Item), "removed_id": result.RemovedID, "deduped": result.Deduped,
	})
}

func writePlanPoolTakeError(w http.ResponseWriter, err error) {
	var actionErr *planPoolTakeError
	if errors.As(err, &actionErr) {
		writeJSON(w, actionErr.Status, map[string]any{"error": actionErr.Message})
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
}

func (s *Service) filterPoolTasksByDept(tasks []map[string]any, viewer string) []map[string]any {
	employees, err := s.loadWorkerEmployees()
	if err != nil {
		return tasks
	}
	viewerDept := workerDeptOf(employees, viewer)
	out := make([]map[string]any, 0, len(tasks))
	for _, task := range tasks {
		creator := normalizeUsername(firstString(stringFromAny(task["creator"]), stringFromAny(task["created_by"])))
		dept := strings.TrimSpace(stringFromAny(task["department"]))
		if dept == "" {
			dept = workerDeptOf(employees, creator)
		}
		if dept == "" || creator == viewer || sameDept(viewerDept, dept) {
			out = append(out, task)
		}
	}
	return out
}

func poolRelevantItem(rec TaskRecord) bool {

	if strings.TrimSpace(stringFromAny(rec.Metadata["pool_origin"])) != "" {
		return true
	}
	desc := rec.Description
	hasSource := strings.Contains(desc, "来源：")
	if hasSource {
		return true
	}
	raw := strings.TrimSpace(stringFromAny(rec.Metadata["plan_status"]))
	if raw != "draft" && raw != "returned" {
		return false
	}
	deliverable := strings.TrimSpace(stringFromAny(rec.Metadata["deliverable_expected"]))
	return deliverable == "" || deliverable == "待补全"
}
